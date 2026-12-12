package reckon_test

import (
	"context"
	"encoding/pem"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/bedrock"
	"github.com/Version2beta/reckon/openai"
	"github.com/aws/aws-sdk-go-v2/aws"
)

func TestProtectedAdmissionUsesEffectiveAttemptContext(t *testing.T) {
	// Only a trust root is needed: these cases must never enter the transport.
	// The fixture addresses cannot select either real provider.
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	root := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	constructors := map[string]func(reckon.ProtectedOptions, time.Duration) (*reckon.ProtectedModel, error){
		"OpenAI": func(o reckon.ProtectedOptions, timeout time.Duration) (*reckon.ProtectedModel, error) {
			return openai.NewProtected(openai.Config{Model: "fixture", APIKey: "fixture-only", Timeout: timeout}, o,
				&reckon.ProviderFixture{Endpoint: "https://no-dispatch.test/v1/responses", TrustPEM: root})
		},
		"Bedrock": func(o reckon.ProtectedOptions, timeout time.Duration) (*reckon.ProtectedModel, error) {
			return bedrock.NewProtected(bedrock.Config{Region: "us-west-2", Model: "arn:aws:bedrock:us-west-2::foundation-model/amazon.fixture-v1:0",
				Account: o.Account, Timeout: timeout, Credentials: aws.Credentials{AccessKeyID: "fixture-id", SecretAccessKey: "fixture-only"}}, o,
				&reckon.ProviderFixture{Endpoint: "https://no-dispatch.test", TrustPEM: root})
		},
	}
	for name, newProtected := range constructors {
		t.Run(name, func(t *testing.T) {
			for _, stage := range []string{"disclosure", "budget"} {
				for _, limit := range []string{"adapter", "caller", "protected", "cancel"} {
					t.Run(stage+"/"+limit, func(t *testing.T) {
						const short, long = 75 * time.Millisecond, 2 * time.Second
						adapter, caller, protected := long, long, long
						switch limit {
						case "adapter":
							adapter = short
						case "caller":
							caller = short
						case "protected":
							protected = short
						}
						ctx, cancel := context.WithTimeout(context.Background(), caller)
						defer cancel()
						start := time.Now()
						want := error(context.DeadlineExceeded)
						if limit == "cancel" {
							want = context.Canceled
						}
						checkDeadline := func(ctx context.Context) {
							t.Helper()
							d, ok := ctx.Deadline()
							if !ok || limit != "cancel" && d.Sub(start) > 500*time.Millisecond {
								t.Errorf("callback did not receive the earlier deadline: %v (present=%v)", d.Sub(start), ok)
							}
						}
						interrupt := func(ctx context.Context) {
							if limit == "cancel" {
								cancel()
							}
							<-ctx.Done()
							if !errors.Is(ctx.Err(), want) {
								t.Errorf("callback cancellation = %v, want %v", ctx.Err(), want)
							}
						}
						approvals, bounds := 0, 0
						o := reckon.ProtectedOptions{Account: "fixture-account", Purpose: "deadline check", Timeout: protected,
							RequestBytes: 4096, ResponseBytes: 4096, MaxOutputTokens: 32,
							Authorize: func(ctx context.Context, _ reckon.Disclosure) (reckon.DisclosureDecision, error) {
								approvals++
								checkDeadline(ctx)
								if stage == "disclosure" {
									interrupt(ctx)
								}
								return reckon.DisclosureDecision{Admission: reckon.AdmissionAllowed}, nil
							}}
						m, err := newProtected(o, adapter)
						if err != nil {
							t.Fatal(err)
						}
						budget, err := reckon.NewBudget(10, func(ctx context.Context, _ reckon.Request) (int64, error) {
							bounds++
							checkDeadline(ctx)
							interrupt(ctx)
							return 10, nil
						})
						if err != nil {
							t.Fatal(err)
						}
						response, ev, err := reckon.Execute(ctx, m, reckon.Request{Context: "synthetic", MaxOutputTokens: 32}, reckon.Options{Budget: budget})
						a := ev.Attempts[0]
						if !errors.Is(err, want) || approvals != 1 || bounds > 1 || (bounds == 1) != (stage == "budget") || budget.Reserved() != 0 ||
							a.Dispatch != reckon.NotDispatched || a.Protected == nil || a.Protected.Started || response.Delivery == nil || response.Delivery.Started {
							t.Fatalf("interrupted admission: err=%v approvals=%d bounds=%d reserved=%d dispatch=%v delivery=%+v", err, approvals, bounds, budget.Reserved(), a.Dispatch, response.Delivery)
						}
					})
				}
			}
			if name == "OpenAI" {
				t.Run("token floor before disclosure", func(t *testing.T) {
					m, err := newProtected(reckon.ProtectedOptions{Account: "fixture-account", Purpose: "minimum check", Timeout: time.Second,
						RequestBytes: 4096, ResponseBytes: 4096, MaxOutputTokens: 32,
						Authorize: func(context.Context, reckon.Disclosure) (reckon.DisclosureDecision, error) {
							t.Fatal("below-minimum request reached disclosure approval")
							return reckon.DisclosureDecision{}, nil
						}}, time.Second)
					if err != nil {
						t.Fatal(err)
					}
					_, ev, err := reckon.Execute(context.Background(), m, reckon.Request{Context: "synthetic", MaxOutputTokens: 15}, reckon.Options{})
					if !errors.Is(err, reckon.ErrNotSent) || ev.Attempts[0].Dispatch != reckon.NotDispatched {
						t.Fatalf("below-minimum request was not refused: %v", err)
					}
				})
			}
		})
	}
}
