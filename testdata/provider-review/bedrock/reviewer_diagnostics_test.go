package bedrock

import (
	"bytes"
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
	"github.com/aws/smithy-go"
)

type reviewRoundTrip func(*http.Request) (*http.Response, error)

func (f reviewRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestIndependentProtectedDiagnosticEvidence(t *testing.T) {
	const ref = "c83fbf7d-7cab-45fe-a9e4-1832248e7938"
	const receipt = "56255e04-90c1-472a-934a-837db3c7f7ed"
	const secret = "synthetic-review-sensitive-marker"
	const okBody = `{"output":{"message":{"role":"assistant","content":[{"text":"{\"count\":2}"}]}},"stopReason":"end_turn","serviceTier":{"type":"default"}}`
	for _, tc := range []struct {
		name          string
		status        int
		hdrCode, body string
		ids           []string
		wantID        string
		kind          FailureKind
		code          string
		canceled      bool
		usage         string
	}{
		{"recognized exception redacted", 403, "AccessDeniedException", `{"message":"` + secret + `","usage":{"inputTokens":7,"outputTokens":9}}`, []string{receipt}, receipt, AuthorizationFailed, "AccessDeniedException", false, "unknown"},
		{"no credit for misleading provider prose", 400, "ValidationException", `{"message":"` + secret + ` throttling invalid model incompatible"}`, []string{receipt}, receipt, ValidationRejected, "ValidationException", false, "unknown"},
		{"duplicate IDs", 400, "", `{}`, []string{receipt, receipt}, "", ValidationRejected, "", false, "unknown"},
		{"reflected UUID exact", 400, "", `{}`, []string{ref}, "", ValidationRejected, "", false, "unknown"},
		{"reflected UUID normalized case", 400, "", `{}`, []string{strings.ToUpper(ref)}, "", ValidationRejected, "", false, "unknown"},
		{"invalid id and arbitrary code", 400, secret, `{"message":"` + secret + `"}`, []string{secret}, "", ValidationRejected, "", false, "unknown"},
		{"malformed code envelope", 400, "", `{"__type":"ThrottlingException","message":"` + secret + `"} not-json`, []string{receipt}, receipt, ValidationRejected, "", false, "unknown"},
		{"valid body-only throttle code", 429, "", `{"__type":"ThrottlingException","message":"` + secret + `"}`, []string{receipt}, receipt, Throttled, "ThrottlingException", false, "unknown"},
		{"malformed body-only throttle code", 429, "", `{"__type":"ThrottlingException","message":"` + secret + `"} {`, []string{receipt}, receipt, HTTPRejected, "", false, "unknown"},
		{"output cap stop reason", 200, "", strings.Replace(okBody, `"stopReason":"end_turn"`, `"stopReason":"max_tokens","usage":{"inputTokens":5,"outputTokens":32}`, 1), []string{receipt}, receipt, Truncated, "max_tokens", false, "final"},
		{"context-window stop reason", 200, "", strings.Replace(okBody, `"end_turn"`, `"model_context_window_exceeded"`, 1), []string{receipt}, receipt, Truncated, "model_context_window_exceeded", false, "unknown"},
		{"stop reason echo", 200, "", strings.Replace(okBody, `"end_turn"`, `"`+secret+`"`, 1), []string{receipt}, receipt, InvalidResponse, "", false, "unknown"},
		{"unacknowledged transport", 0, "", "", nil, "", ExecutionUncertain, "", false, "unknown"},
		{"caller cancels after transport entry", 0, "", "", nil, "", ExecutionUncertain, "", true, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cfg := config(nil)
			cfg.Model = "arn:aws:bedrock:us-west-2::foundation-model/amazon.fixture"
			c, e := newClient(cfg, nil, true)
			if e != nil {
				t.Fatal(e)
			}
			var approved string
			sends := 0
			c.sdk.Options().HTTPClient.(*transport).next.Transport = reviewRoundTrip(func(r *http.Request) (*http.Response, error) {
				sends++
				b, e := io.ReadAll(r.Body)
				if e != nil || string(b) != approved {
					t.Fatal("sent body not previously approved")
				}
				r.Body.Close()
				if tc.status == 0 {
					if tc.canceled {
						cancel()
					}
					return nil, fmt.Errorf("synthetic transport failure: %s", secret)
				}
				hdr := http.Header{"Content-Type": []string{"application/json"}}
				if tc.hdrCode != "" {
					hdr.Set("X-Amzn-Errortype", tc.hdrCode)
				}
				for _, id := range tc.ids {
					hdr.Add("X-Amzn-Requestid", id)
				}
				return &http.Response{StatusCode: tc.status, Header: hdr, Body: io.NopCloser(bytes.NewBufferString(tc.body)), ContentLength: int64(len(tc.body))}, nil
			})
			p, e := reckon.BindProtected(protect.AdapterKey(), c, c.route, reckon.ProtectedOptions{Account: cfg.Account, Purpose: "offline review", RequestBytes: 4096, ResponseBytes: 4096, MaxOutputTokens: 32, Timeout: time.Second, Authorize: func(_ context.Context, d reckon.Disclosure) (reckon.DisclosureDecision, error) {
				approved = d.Body
				return reckon.DisclosureDecision{Admission: reckon.AdmissionAllowed}, nil
			}})
			if e != nil {
				t.Fatal(e)
			}
			b, e := reckon.NewBudget(11, func(context.Context, reckon.Request) (int64, error) { return 11, nil })
			if e != nil {
				t.Fatal(e)
			}
			r := reckon.Request{Context: secret + " " + ref, MaxOutputTokens: 32}
			v, ev, e := reckon.Execute(ctx, p, r, reckon.Options{Budget: b, Capture: true})
			a := ev.Attempts[0]
			var d *Diagnostic
			if !errors.As(e, &d) || d.Kind != tc.kind || d.Code != tc.code {
				t.Errorf("wanted diagnostic %s/%s, got %v", tc.kind, tc.code, e)
			}
			if tc.canceled && !errors.Is(e, context.Canceled) {
				t.Errorf("lost cancellation: %v", e)
			}
			if tc.status >= 400 {
				var h *reckon.HTTPError
				if !errors.As(e, &h) || h.Status != tc.status {
					t.Errorf("lost HTTP status: %v", e)
				}
			}
			if tc.kind == Truncated && !errors.Is(e, reckon.ErrIncomplete) {
				t.Errorf("lost incomplete identity: %v", e)
			}
			if a.RequestID != tc.wantID || v.RequestID != tc.wantID {
				t.Errorf("wrong recorded request ID: attempt=%q response=%q", a.RequestID, v.RequestID)
			}
			var raw smithy.APIError
			if errors.As(e, &raw) {
				t.Error("raw Smithy API error escaped")
			}
			data, enc := json.Marshal(struct {
				Evidence reckon.Evidence
				Response reckon.Response
			}{ev, v})
			if enc != nil || strings.Contains(string(data)+fmt.Sprint(e), secret) || strings.Contains(strings.ToLower(string(data)), ref) {
				t.Error("protected error/evidence retains synthetic input content")
			}
			if a.Text != nil || a.Context != nil || a.Instructions != nil || v.Text != "" || e == nil || sends != 1 || b.Reserved() != 11 || a.Reserved != 11 || a.Delivery.Acknowledged != (tc.status != 0) || !a.Delivery.Started {
				t.Errorf("wrong evidence or effects: error=%v sends=%d reserved=%d delivery=%+v", e, sends, b.Reserved(), a.Delivery)
			}
			switch tc.usage {
			case "unknown":
				if a.Usage != nil {
					t.Errorf("unknown usage represented as %+v", a.Usage)
				}
			case "final":
				if a.Usage == nil || !a.Usage.Final || a.Usage.Input == nil || *a.Usage.Input != 5 || a.Usage.Output == nil || *a.Usage.Output != 32 {
					t.Errorf("lost final counters: %+v", a.Usage)
				}
			}
		})
	}
}
