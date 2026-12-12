package bedrock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/internal/protect"
	"github.com/Version2beta/reckon/internal/wire"
	"github.com/aws/smithy-go"
)

const receiptID = "12345678-abcd-4321-abcd-1234567890ab"

func requireDiagnostic(t *testing.T, err error, kind FailureKind, code string) {
	t.Helper()
	var d *Diagnostic
	if !errors.As(err, &d) || d.Kind != kind || d.Code != code {
		t.Fatalf("want diagnostic (%s, %s), got %v", kind, code, err)
	}
	var raw smithy.APIError
	if errors.As(err, &raw) {
		t.Fatal("raw AWS error escaped through the error chain")
	}
}

func TestProtectedBedrockRejectionsReturnOnlySafeDiagnostics(t *testing.T) {
	const secret = "synthetic-private-text"
	const reflected = "abcdef01-2222-3333-4444-555555555555"
	const throttle = `{"__type":"ThrottlingException","message":"` + secret + `"}`
	for _, tc := range []struct {
		name                       string
		status                     int
		wireCode, code, id, wantID string
		kind                       FailureKind
		bodyOverride               string
	}{
		{"generic validation", 400, "ValidationException", "ValidationException", receiptID, receiptID, ValidationRejected, ""},
		{"serialization", 400, "SerializationException", "SerializationException", receiptID, receiptID, InvalidRequest, ""},
		{"denied", 403, "AccessDeniedException", "AccessDeniedException", receiptID, receiptID, AuthorizationFailed, ""},
		{"throttled", 429, "ThrottlingException", "ThrottlingException", receiptID, receiptID, Throttled, ""},
		{"model not ready", 429, "ModelNotReadyException", "ModelNotReadyException", receiptID, receiptID, ModelUnavailable, ""},
		{"model failure", 424, "ModelErrorException", "ModelErrorException", receiptID, receiptID, ProviderFailure, ""},
		{"unknown code", 400, secret, "", secret, "", ValidationRejected, ""},
		{"no code", 429, "", "", receiptID, receiptID, HTTPRejected, ""},
		{"reflected UUID", 400, "ValidationException", "ValidationException", reflected, "", ValidationRejected, ""},
		{"reflected UUID with different case", 400, "ValidationException", "ValidationException", strings.ToUpper(reflected), "", ValidationRejected, ""},
		{"valid body code", 429, "", "ThrottlingException", receiptID, receiptID, Throttled, throttle + " \n"},
		{"body code with extra value", 429, "", "", receiptID, receiptID, HTTPRejected, throttle + " {}"},
		{"body code with malformed suffix", 400, "", "", receiptID, receiptID, ValidationRejected, throttle + " invalid"},
		{"body code with incomplete suffix", 429, "", "", receiptID, receiptID, HTTPRejected, throttle + " {"},
		{"valid header with malformed body", 403, "AccessDeniedException", "AccessDeniedException", receiptID, receiptID, AuthorizationFailed, throttle + " {"},
		{"caller cancellation after admission and before headers", 0, "", "", "", "", ExecutionUncertain, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sends := 0
			var admitted string
			c := config(nil)
			c.Model = "arn:aws:bedrock:us-west-2::foundation-model/amazon.fixture-v1:0"
			client, err := newClient(c, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			client.sdk.Options().HTTPClient.(*transport).next.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				sends++
				body, err := io.ReadAll(req.Body)
				if err != nil || string(body) != admitted || !strings.Contains(admitted, secret) {
					t.Error("approval did not bind the sent body")
				}
				if tc.status == 0 {
					cancel()
					return nil, errors.New(secret)
				}
				reply, _ := json.Marshal(map[string]any{"message": secret + " unsupported parameter maxTokens", "resourceName": secret,
					"originalStatusCode": 418, "echo": string(body)})
				if tc.bodyOverride != "" {
					reply = []byte(tc.bodyOverride)
				}
				out := response(tc.status, "application/json", reply)
				out.Header.Set("X-Amzn-Requestid", tc.id)
				if tc.wireCode != "" {
					out.Header.Set("X-Amzn-Errortype", tc.wireCode)
				}
				return out, nil
			})
			p, err := reckon.BindProtected(protect.AdapterKey(), client, client.route, reckon.ProtectedOptions{
				Account: c.Account, Purpose: "diagnostic test", Timeout: time.Second, MaxOutputTokens: 128, RequestBytes: 4096, ResponseBytes: 4096,
				Authorize: func(_ context.Context, d reckon.Disclosure) (reckon.DisclosureDecision, error) {
					admitted = d.Body
					return reckon.DisclosureDecision{Admission: reckon.AdmissionAllowed}, nil
				}})
			if err != nil {
				t.Fatal(err)
			}
			r := request()
			r.Context = secret + " " + reflected
			budget, _ := reckon.NewBudget(7, func(context.Context, reckon.Request) (int64, error) { return 7, nil })
			out, ev, err := reckon.Execute(ctx, p, r, reckon.Options{Budget: budget, Capture: true,
				Estimate: func(reckon.Usage) (int64, bool) { t.Error("estimated missing usage"); return 0, true }})
			requireDiagnostic(t, err, tc.kind, tc.code)
			if tc.status == 0 {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("lost cancellation identity: %v", err)
				}
			} else {
				var status *reckon.HTTPError
				if !errors.As(err, &status) || status.Status != tc.status {
					t.Fatalf("lost HTTP status: %v", err)
				}
			}
			a := ev.Attempts[0]
			if a.RequestID != tc.wantID || out.RequestID != tc.wantID || a.Usage != nil || a.Estimated != nil ||
				out.Text != "" || !a.Delivery.Started || a.Delivery.Acknowledged != (tc.status != 0) || a.Delivery.HTTPStatus != tc.status ||
				sends != 1 || a.Reserved != 7 || budget.Reserved() != 7 || a.Context != nil || a.Instructions != nil || a.Text != nil {
				t.Fatalf("incorrect dispatch, evidence or accounting: sends=%d attempt=%+v err=%v", sends, a, err)
			}
			serialized, encodeErr := json.Marshal(struct {
				Response reckon.Response
				Evidence reckon.Evidence
			}{out, ev})
			if encodeErr != nil || strings.Contains(string(serialized)+fmt.Sprint(err), secret) || strings.Contains(strings.ToLower(string(serialized)), reflected) {
				t.Fatal("protected evidence retained provider-controlled content")
			}
		})
	}
}

func TestBedrockIncompleteAndUnacknowledgedAreDistinct(t *testing.T) {
	const secret = "transport-must-not-escape"
	for _, tc := range []struct {
		name      string
		kind      FailureKind
		code      string
		terminal  bool
		transport func() (*http.Response, error)
	}{
		{"output cap", Truncated, "max_tokens", true, func() (*http.Response, error) {
			return response(200, "application/json", []byte(strings.Replace(success, "end_turn", "max_tokens", 1))), nil
		}},
		{"short HTTP body", Truncated, "", false, func() (*http.Response, error) {
			res := response(200, "application/json", []byte(success))
			res.ContentLength++
			return res, nil
		}},
		{"invalid response JSON", InvalidResponse, "", false, func() (*http.Response, error) {
			return response(200, "application/json", []byte(success+" {}")), nil
		}},
		{"missing acknowledgement", ExecutionUncertain, "", false, func() (*http.Response, error) { return nil, errors.New(secret) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sends := 0
			m, err := New(config(roundTrip(func(*http.Request) (*http.Response, error) { sends++; return tc.transport() })))
			if err != nil {
				t.Fatal(err)
			}
			b, _ := reckon.NewBudget(8, func(context.Context, reckon.Request) (int64, error) { return 8, nil })
			out, err := reckon.Generate[answer](context.Background(), m, request(), reckon.Options{Budget: b})
			requireDiagnostic(t, err, tc.kind, tc.code)
			if !tc.terminal && !errors.Is(err, wire.ErrProtocol) {
				t.Fatal("lost the existing error identity")
			}
			a := out.Evidence.Attempts[0]
			if out.Value != (answer{}) || sends != 1 || !a.Delivery.Started || a.Delivery.Acknowledged != (tc.kind != ExecutionUncertain) ||
				b.Reserved() != 8 || (a.Usage != nil) != tc.terminal || tc.terminal && (!a.Usage.Final || !errors.Is(err, reckon.ErrIncomplete)) || strings.Contains(err.Error(), secret) {
				t.Fatalf("wrong failure boundary: sends=%d attempt=%+v err=%v", sends, a, err)
			}
		})
	}
}

func TestGPTOSS20BLocalLimitsAndExactConverseRequest(t *testing.T) {
	for _, tc := range []struct {
		effort string
		cap    int
	}{{"", 256}, {"low", 4096}, {"", 4096}} {
		t.Run(fmt.Sprintf("cap=%d/effort=%s", tc.cap, tc.effort), func(t *testing.T) {
			sends := 0
			c := config(roundTrip(func(r *http.Request) (*http.Response, error) {
				sends++
				data, err := io.ReadAll(r.Body)
				var got struct {
					InferenceConfig struct{ MaxTokens int }
					OutputConfig    struct {
						Effort     *string
						TextFormat struct{ Type string }
					}
				}
				if err != nil || json.Unmarshal(data, &got) != nil || got.InferenceConfig.MaxTokens != tc.cap || got.OutputConfig.TextFormat.Type != "json_schema" ||
					(got.OutputConfig.Effort == nil) != (tc.effort == "") || tc.effort != "" && *got.OutputConfig.Effort != tc.effort {
					t.Error("unexpected serialization of cap, schema or effort")
				}
				return response(200, "application/json", []byte(success)), nil
			}))
			c.Region, c.Model, c.ReasoningEffort = "us-east-2", "arn:aws:bedrock:us-east-2::foundation-model/openai.gpt-oss-20b-1:0", tc.effort
			m, err := New(c)
			if err != nil {
				t.Fatal(err)
			}
			r := request()
			r.Context = "Red Kite\nBlue Moon"
			r.Instructions = "Count the synthetic page names in the context. Return the count as JSON, with no explanation."
			r.MaxOutputTokens = 16_385
			_, ev, err := reckon.Execute(context.Background(), m, r, reckon.Options{})
			requireDiagnostic(t, err, IncompatibleModel, "")
			if sends != 0 || ev.Attempts[0].Dispatch != reckon.NotDispatched {
				t.Fatal("invalid cap dispatched")
			}
			r.MaxOutputTokens = tc.cap
			if out, err := reckon.Generate[answer](context.Background(), m, r, reckon.Options{}); err != nil || out.Value.Count != 2 || sends != 1 {
				t.Fatalf("wrong local control: %v %v", out.Value, err)
			}
			for value, kind := range map[string]FailureKind{"max": IncompatibleModel, "xhigh": IncompatibleModel, "arbitrary-text": UnsupportedParameter} {
				c.ReasoningEffort = value
				_, err = New(c)
				requireDiagnostic(t, err, kind, "")
			}
		})
	}
}
