package reckon_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/bedrock"
	"github.com/Version2beta/reckon/openai"
	"github.com/aws/aws-sdk-go-v2/aws"
)

func TestReviewerProtectedProviderBoundary(t *testing.T) {
	if os.Getenv("REVIEW_LOCAL_FIXTURE") != "1" {
		t.Skip("requires the review loopback-only namespace")
	}
	type answer struct {
		Count int `json:"count"`
	}
	r := reckon.Request{Context: "About\nContact", MaxOutputTokens: 32, Schema: json.RawMessage(`{"type":"object","properties":{"count":{"type":"integer"}},"required":["count"],"additionalProperties":false}`)}
	const regional = "arn:aws:bedrock:us-west-2::foundation-model/amazon.fixture-v1:0"
	for _, provider := range []string{"openai", "bedrock"} {
		t.Run(provider, func(t *testing.T) {
			routes := map[string]string{"openai": "/v1/responses", "bedrock": "/model/" + regional + "/converse"}
			var sends, redirect, connections atomic.Int32
			var approved atomic.Value
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, h *http.Request) {
				if h.URL.Path == "/unexpected" {
					redirect.Add(1)
					w.WriteHeader(500)
					return
				}
				n := sends.Add(1)
				data, e := io.ReadAll(h.Body)
				if e != nil || string(data) != approved.Load() || h.Method != "POST" || h.URL.Path != routes[provider] {
					t.Error("unexpected payload or route at TLS receiver")
				}
				if provider == "openai" {
					if h.Header.Get("Authorization") != "Bearer fixture-only" || h.Header.Get("OpenAI-Organization") != "org_fixture" || h.Header.Get("OpenAI-Project") != "proj_fixture" {
						t.Error("wrong authentication or billing headers")
					}
				} else {
					if !strings.Contains(h.Header.Get("Authorization"), "Credential=fixture-id/") || !strings.Contains(h.Header.Get("Authorization"), "/us-west-2/bedrock/aws4_request") || h.Header.Get("X-Amz-Security-Token") != "fixture-session" || !strings.Contains(string(data), `"projectIdentifier":"default"`) {
						t.Error("wrong signing scope, session or project")
					}
				}
				if n == 1 {
					http.Redirect(w, h, "/unexpected", http.StatusTemporaryRedirect)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if provider == "openai" {
					io.WriteString(w, `{"id":"response-fixture","status":"completed","service_tier":"default","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"{\"count\":2}"}]}]}`)
				} else {
					io.WriteString(w, `{"output":{"message":{"role":"assistant","content":[{"text":"{\"count\":2}"}]}},"stopReason":"end_turn","serviceTier":{"type":"default"}}`)
				}
			}))
			key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			if e != nil {
				t.Fatal(e)
			}
			tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"fixture.test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
			cert, e := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
			if e != nil {
				t.Fatal(e)
			}
			srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{cert}, PrivateKey: key}}}
			srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
				if state == http.StateNew {
					connections.Add(1)
				}
			}
			srv.StartTLS()
			defer srv.Close()
			origin := strings.Replace(srv.URL, "127.0.0.1", "fixture.test", 1)
			fixtureURL := origin
			if provider == "openai" {
				fixtureURL += routes[provider]
			}
			fixture := &reckon.ProviderFixture{Endpoint: fixtureURL, TrustPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})}
			setup := func(o reckon.ProtectedOptions, timeout time.Duration) *reckon.ProtectedModel {
				t.Helper()
				var m *reckon.ProtectedModel
				var e error
				if provider == "openai" {
					m, e = openai.NewProtected(openai.Config{Model: "fixture-model", APIKey: "fixture-only", Organization: "org_fixture", Project: "proj_fixture", Timeout: timeout}, o, fixture)
				} else {
					m, e = bedrock.NewProtected(bedrock.Config{Region: "us-west-2", Model: regional, Account: o.Account, Project: "default", Credentials: aws.Credentials{AccessKeyID: "fixture-id", SecretAccessKey: "fixture-secret", SessionToken: "fixture-session", CanExpire: true, Expires: time.Now().Add(time.Hour)}, StructuredOutput: true, Timeout: timeout}, o, fixture)
				}
				if e != nil {
					t.Fatal(e)
				}
				return m
			}
			o := reckon.ProtectedOptions{Account: "fixture-account", Purpose: "offline review", RequestBytes: 4096, ResponseBytes: 4096, MaxOutputTokens: 32, Timeout: 350 * time.Millisecond}
			o.Authorize = func(_ context.Context, d reckon.Disclosure) (reckon.DisclosureDecision, error) {
				if d.Route.Endpoint != fixtureURL || !d.Route.Fixture || strings.Contains(d.Body, "fixture-session") || strings.Contains(d.Body, "fixture-only") {
					t.Error("incorrect approval evidence")
				}
				approved.Store(d.Body)
				return reckon.DisclosureDecision{Admission: reckon.AdmissionAllowed}, nil
			}
			m := setup(o, 300*time.Millisecond)
			b, _ := reckon.NewBudget(20, func(context.Context, reckon.Request) (int64, error) { return 10, nil })
			opts := reckon.Options{Budget: b, Estimate: func(reckon.Usage) (int64, bool) { t.Error("estimated wholly unknown usage"); return 0, true }}
			v, e := reckon.Generate[answer](context.Background(), m, r, opts)
			var h *reckon.HTTPError
			if !errors.As(e, &h) || h.Status != 307 || v.Value.Count != 0 || sends.Load() != 1 || redirect.Load() != 0 || b.Reserved() != 10 || v.Evidence.Attempts[0].Usage != nil {
				t.Fatalf("redirect boundary: v=%+v err=%v sends=%d redirects=%d reserved=%d", v.Value, e, sends.Load(), redirect.Load(), b.Reserved())
			}
			v, e = reckon.Generate[answer](context.Background(), m, r, opts)
			if e != nil || v.Value.Count != 2 || sends.Load() != 2 || b.Reserved() != 20 || v.Evidence.Attempts[0].Usage != nil {
				t.Fatalf("explicit second call: v=%+v err=%v sends=%d reserved=%d", v.Value, e, sends.Load(), b.Reserved())
			}
			v, e = reckon.Generate[answer](context.Background(), m, r, opts)
			if !errors.Is(e, reckon.ErrBudget) || v.Value.Count != 0 || sends.Load() != 2 || b.Reserved() != 20 {
				t.Fatalf("spent budget: v=%+v err=%v sends=%d reserved=%d", v.Value, e, sends.Load(), b.Reserved())
			}
			approvedOptions := o
			t.Run("approval_deadline", func(t *testing.T) {
				var observed time.Duration
				o.Authorize = func(ctx context.Context, _ reckon.Disclosure) (reckon.DisclosureDecision, error) {
					d, _ := ctx.Deadline()
					observed = time.Until(d)
					<-ctx.Done()
					return reckon.DisclosureDecision{Admission: reckon.AdmissionAllowed}, nil
				}
				p := setup(o, 25*time.Millisecond)
				started := time.Now()
				v, e := reckon.Generate[answer](context.Background(), p, r, reckon.Options{})
				elapsed := time.Since(started)
				if !errors.Is(e, context.DeadlineExceeded) || sends.Load() != 2 || v.Value.Count != 0 || observed > 40*time.Millisecond {
					t.Errorf("adapter timeout 25ms, approval remaining %v, elapsed %v, err=%v, sends=%d", observed, elapsed, e, sends.Load())
				}
			})
			for _, stage := range []string{"approval", "budget"} {
				for _, mode := range []string{"adapter", "protected", "caller", "cancel"} {
					t.Run(stage+"/"+mode, func(t *testing.T) {
						const short, long = 45 * time.Millisecond, 450 * time.Millisecond
						c := approvedOptions
						c.Timeout = long
						adapter, caller := long, long
						switch mode {
						case "adapter":
							adapter = short
						case "caller":
							caller = short
						case "protected":
							c.Timeout = short
						}
						ctx, cancel := context.WithTimeout(context.Background(), caller)
						defer cancel()
						start := time.Now()
						callerDeadline, _ := ctx.Deadline()
						want := error(context.DeadlineExceeded)
						if mode == "cancel" {
							want = context.Canceled
						}
						wait := func(ctx context.Context) {
							if want == context.Canceled {
								cancel()
							}
							<-ctx.Done()
							if !errors.Is(ctx.Err(), want) {
								t.Errorf("callback context: %v", ctx.Err())
							}
						}
						var approvalDeadline, budgetDeadline time.Time
						baseApproval := c.Authorize
						c.Authorize = func(ctx context.Context, d reckon.Disclosure) (reckon.DisclosureDecision, error) {
							approvalDeadline, _ = ctx.Deadline()
							if stage == "approval" {
								wait(ctx)
							}
							return baseApproval(ctx, d)
						}
						budget, _ := reckon.NewBudget(10, func(ctx context.Context, _ reckon.Request) (int64, error) {
							budgetDeadline, _ = ctx.Deadline()
							wait(ctx)
							return 10, nil
						})
						p := setup(c, adapter)
						connectionCount := connections.Load()
						sendCount := sends.Load()
						v, e := reckon.Generate[answer](ctx, p, r, reckon.Options{Budget: budget})
						a := v.Evidence.Attempts[0]
						if !errors.Is(e, want) || v.Value.Count != 0 || budget.Reserved() != 0 || connections.Load() != connectionCount || sends.Load() != sendCount || a.Dispatch != reckon.NotDispatched || a.Protected.Started {
							t.Errorf("admission escaped: err=%v connects=%d/%d posts=%d/%d reserved=%d", e, connections.Load(), connectionCount, sends.Load(), sendCount, budget.Reserved())
						}
						if approvalDeadline.IsZero() || (mode != "cancel" && approvalDeadline.Sub(start) > 2*short) || (mode == "caller" && !approvalDeadline.Equal(callerDeadline)) {
							t.Errorf("wrong approval deadline after %v: %v", mode, approvalDeadline.Sub(start))
						}
						if (stage == "budget" && !budgetDeadline.Equal(approvalDeadline)) || (stage == "approval" && !budgetDeadline.IsZero()) {
							t.Errorf("budget got %v, approval got %v", budgetDeadline, approvalDeadline)
						}
					})
				}
			}
			if provider == "openai" {
				t.Run("invalid caps never connect", func(t *testing.T) {
					c := approvedOptions
					approvals := 0
					base := c.Authorize
					c.Authorize = func(ctx context.Context, d reckon.Disclosure) (reckon.DisclosureDecision, error) {
						approvals++
						return base(ctx, d)
					}
					p := setup(c, time.Second)
					bounds := 0
					b, _ := reckon.NewBudget(20, func(context.Context, reckon.Request) (int64, error) { bounds++; return 10, nil })
					connStart := connections.Load()
					sendStart := sends.Load()
					for _, cap := range []int{-1, 0, 1, 15, 33} {
						bad := r
						bad.MaxOutputTokens = cap
						v, e := reckon.Generate[answer](context.Background(), p, bad, reckon.Options{Budget: b})
						if e == nil || v.Value.Count != 0 || v.Evidence.Attempts[0].Dispatch != reckon.NotDispatched {
							t.Errorf("cap %d not refused locally: %v", cap, e)
						}
					}
					if approvals != 0 || bounds != 0 || connections.Load() != connStart || sends.Load() != sendStart {
						t.Errorf("invalid caps reached admission/network: approve=%d bound=%d connects=%d sends=%d", approvals, bounds, connections.Load()-connStart, sends.Load()-sendStart)
					}
					good := r
					good.MaxOutputTokens = 16
					v, e := reckon.Generate[answer](context.Background(), p, good, reckon.Options{Budget: b})
					if v.Value.Count != 2 || e != nil || approvals != 1 || bounds != 1 || connections.Load() != connStart+1 || sends.Load() != sendStart+1 || !strings.Contains(approved.Load().(string), `"max_output_tokens":16`) {
						t.Errorf("minimum did not take the wire path: value=%v err=%v", v.Value, e)
					}
				})
			}
		})
	}
}
