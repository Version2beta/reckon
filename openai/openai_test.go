package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/openai"
)

type trip func(*http.Request) (*http.Response, error)

func (f trip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const shape = `{"type":"object","properties":{"count":{"type":"integer"}},"required":["count"],"additionalProperties":false}`
const valid = `{"id":"out-1","status":"completed","model":"fixture-version","service_tier":"priority","output":[{"type":"message","content":[{"type":"output_text","text":"{\"count\":2}"}]}],"usage":{"input_tokens":11,"output_tokens":3}}`

type count struct {
	Count int `json:"count"`
}

func request() reckon.Request {
	return reckon.Request{Instructions: "Count selected titles", Context: "About\nContact", Schema: json.RawMessage(shape), MaxOutputTokens: 40}
}
func response(s int, media, body string) *http.Response {
	h := make(http.Header)
	h.Set("Content-Type", media)
	h.Set("X-Request-Id", "fixture-req")
	return &http.Response{StatusCode: s, Header: h, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
}

func TestFixedProjectAndTierArePartOfAttemptEvidence(t *testing.T) {
	calls := 0
	m, e := openai.New(openai.Config{Model: "fixture-model", APIKey: "fixture-placeholder", Organization: "org_fixture", Project: "proj_fixture", ServiceTier: "fast", ReasoningEffort: "none", Timeout: time.Second,
		Transport: trip(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.String() != "https://api.openai.com/v1/responses" || r.Method != "POST" || r.Header.Get("OpenAI-Organization") != "org_fixture" || r.Header.Get("OpenAI-Project") != "proj_fixture" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
				t.Error("wrong direct API authority")
			}
			var b struct {
				Model     string
				Max       int    `json:"max_output_tokens"`
				Tier      string `json:"service_tier"`
				Reasoning struct{ Effort string }
				Store     bool
			}
			if e := json.NewDecoder(r.Body).Decode(&b); e != nil {
				t.Fatal(e)
			}
			if b.Model != "fixture-model" || b.Tier != "fast" || b.Reasoning.Effort != "none" || b.Max != 40 || b.Store {
				t.Errorf("wrong immutable request settings: %+v", b)
			}
			return response(200, "application/json", valid), nil
		})})
	if e != nil {
		t.Fatal(e)
	}
	v, e := reckon.Generate[count](context.Background(), m, request(), reckon.Options{})
	a := v.Evidence.Attempts[0]
	if e != nil || v.Value.Count != 2 || calls != 1 || a.RequestedRoute.Project != "proj_fixture" || a.RequestedRoute.Authentication != "api-key" || a.RequestedRoute.ServiceTier != "fast" || a.ReportedTier != "priority" || a.Model != "fixture-version" || a.Delivery.HTTPStatus != 200 || a.Usage == nil || !a.Usage.Final {
		t.Fatalf("bad result or evidence: %+v, %v", a, e)
	}
}

func TestNoRetryOnProviderRejectionAndExplicitAttemptsChargeSeparately(t *testing.T) {
	sends := 0
	m, e := openai.New(openai.Config{Model: "fixture", APIKey: "fixture", ServiceTier: "priority", Transport: trip(func(*http.Request) (*http.Response, error) {
		sends++
		if sends == 1 {
			return response(429, "application/json", `{"error":{"message":"synthetic unavailable"}}`), nil
		}
		return response(200, "application/json", valid), nil
	})})
	if e != nil {
		t.Fatal(e)
	}
	b, _ := reckon.NewBudget(20, func(context.Context, reckon.Request) (int64, error) { return 10, nil })
	o := reckon.Options{Budget: b}
	first, e := reckon.Generate[count](context.Background(), m, request(), o)
	var h *reckon.HTTPError
	a := first.Evidence.Attempts[0]
	if !errors.As(e, &h) || h.Status != 429 || sends != 1 || a.Usage != nil || a.Reserved != 10 || !a.Delivery.Acknowledged {
		t.Fatalf("throttle did not stop the attempt: %v %+v", e, a)
	}
	second, e := reckon.Generate[count](context.Background(), m, request(), o)
	if e != nil || second.Value.Count != 2 || second.Evidence.ID == first.Evidence.ID || sends != 2 || b.Reserved() != 20 {
		t.Fatalf("explicit next attempt not accounted: %v %+v", e, second)
	}
	third, e := reckon.Generate[count](context.Background(), m, request(), o)
	if !errors.Is(e, reckon.ErrBudget) || sends != 2 || third.Evidence.Attempts[0].Dispatch != reckon.NotDispatched || third.Evidence.Attempts[0].RequestedRoute.Model != "fixture" {
		t.Fatalf("spending refusal did not protect route: %v %+v", e, third.Evidence)
	}
}

func TestProviderTierChangeIsNotSilentlyAccepted(t *testing.T) {
	sends := 0
	m, e := openai.New(openai.Config{Model: "fixture", APIKey: "fixture", ServiceTier: "flex", Transport: trip(func(*http.Request) (*http.Response, error) {
		sends++
		return response(200, "application/json", valid), nil
	})})
	if e != nil {
		t.Fatal(e)
	}
	v, e := reckon.Generate[count](context.Background(), m, request(), reckon.Options{})
	a := v.Evidence.Attempts[0]
	if !errors.Is(e, reckon.ErrRouteMismatch) || v.Value != (count{}) || sends != 1 || a.RequestedRoute.ServiceTier != "flex" || a.ReportedTier != "priority" || a.Usage == nil {
		t.Fatalf("wrong route mismatch: %v %+v", e, a)
	}
}

func TestOpenAIStreamingRetainsOnlyObservedUsageAndRequiresTerminalIdentity(t *testing.T) {
	observerErr := errors.New("observer stopped")
	const begin = `{"type":"response.created","sequence_number":0,"response":{"id":"out-1","status":"in_progress","usage":{"input_tokens":11}}}`
	const delta = `{"type":"response.output_text.delta","sequence_number":1,"delta":"{\"count\":2}"}`
	const final = `{"type":"response.completed","sequence_number":2,"response":` + valid + `}`
	for _, tc := range []struct {
		name, final string
		observer    bool
		wantErr     bool
		wantFinal   bool
	}{
		{"complete", final, false, false, true},
		{"stream closed", "", false, true, false},
		{"different response", strings.Replace(final, "out-1", "out-2", 1), false, true, false},
		{"non-monotonic event", strings.Replace(final, `"sequence_number":2`, `"sequence_number":1`, 1), false, true, false},
		{"local observer", final, true, true, false},
		{"terminal omits usage", strings.Replace(final, `,"usage":{"input_tokens":11,"output_tokens":3}`, "", 1), false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "data: " + begin + "\n\ndata: " + delta + "\n\n"
			if tc.final != "" {
				body += "data: " + tc.final + "\n\n"
			}
			m, e := openai.New(openai.Config{Model: "fixture", APIKey: "fixture", ServiceTier: "priority", Transport: trip(func(*http.Request) (*http.Response, error) { return response(200, "text/event-stream", body), nil })})
			if e != nil {
				t.Fatal(e)
			}
			v, e := reckon.Generate[count](context.Background(), m, request(), reckon.Options{Stream: func(string) error {
				if tc.observer {
					return observerErr
				}
				return nil
			}})
			a := v.Evidence.Attempts[0]
			if (e != nil) != tc.wantErr || tc.observer && !errors.Is(e, observerErr) || a.Usage == nil || a.Usage.Final != tc.wantFinal || (!tc.wantErr && v.Value.Count != 2) || (tc.wantErr && v.Value != (count{})) {
				t.Fatalf("wrong stream outcome: %v %+v %+v", e, v.Value, a)
			}
		})
	}
}

func TestResponsesOutputTokenMinimum(t *testing.T) {
	sends := 0
	m, err := openai.New(openai.Config{Model: "fixture", APIKey: "fixture", Transport: trip(func(r *http.Request) (*http.Response, error) {
		sends++
		var b struct {
			Max int `json:"max_output_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil || b.Max != 16 {
			t.Fatalf("request below the minimum reached the transport: max=%d err=%v", b.Max, err)
		}
		return response(200, "application/json", strings.Replace(valid, `"priority"`, `"default"`, 1)), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	r := request()
	r.MaxOutputTokens = 15
	v, err := reckon.Generate[count](context.Background(), m, r, reckon.Options{})
	if !errors.Is(err, reckon.ErrNotSent) || sends != 0 || v.Evidence.Attempts[0].Dispatch != reckon.NotDispatched {
		t.Fatalf("below-minimum request not refused locally: %v, sends=%d", err, sends)
	}
	r.MaxOutputTokens = 16
	v, err = reckon.Generate[count](context.Background(), m, r, reckon.Options{})
	if err != nil || v.Value.Count != 2 || sends != 1 {
		t.Fatalf("minimum request not accepted: %v, sends=%d", err, sends)
	}
}

func TestConfiguredTimeoutDoesNotExtendCallerDeadline(t *testing.T) {
	m, e := openai.New(openai.Config{Model: "fixture", APIKey: "fixture", Timeout: time.Second, Transport: trip(func(r *http.Request) (*http.Response, error) { <-r.Context().Done(); return nil, r.Context().Err() })})
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	v, e := reckon.Generate[count](ctx, m, request(), reckon.Options{})
	a := v.Evidence.Attempts[0]
	if !errors.Is(e, context.DeadlineExceeded) || !a.Delivery.Started || a.Delivery.Acknowledged || a.Usage != nil {
		t.Fatalf("wrong deadline: %v %+v", e, a)
	}
}
