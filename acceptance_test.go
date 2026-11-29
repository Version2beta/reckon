package reckon_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"text/template"

	"github.com/Version2beta/reckon"
)

type answer struct {
	Count int `json:"count"`
}

const countSchema = `{"type":"object","properties":{"count":{"type":"integer"}},"required":["count"],"additionalProperties":false}`

func request() reckon.Request {
	return reckon.Request{Instructions: "Count entries", MaxOutputTokens: 64, Schema: json.RawMessage(countSchema)}
}

func TestTypedCompositionAndEncodings(t *testing.T) {
	ctx := context.Background()
	type selected struct{ Items []string }
	model := reckon.ModelFunc(func(_ context.Context, r reckon.Request, _ reckon.Emit) (reckon.Response, error) {
		if r.Instructions != "Count entries" {
			t.Fatal(r.Instructions)
		}
		n := ""
		switch r.Context {
		case `{"Items":["a","b"]}`:
			n = "2"
		case `previous total: 2`:
			n = "4"
		case `prior=4`:
			n = "8"
		default:
			t.Fatalf("unexpected dispatched context: %q", r.Context)
		}
		return reckon.Response{Text: `{"count":` + n + `}`, State: reckon.Complete}, nil
	})
	r := request()
	var err error
	r.Context, err = reckon.JSONContext(selected{[]string{"a", "b"}})
	if err != nil {
		t.Fatal(err)
	}
	first, err := reckon.Generate[answer](ctx, model, r, reckon.Options{})
	if err != nil || first.Value.Count != 2 || first.Evidence.Attempts[0].Context != nil {
		t.Fatalf("%+v %v", first, err)
	}
	r.Context, err = reckon.TemplateContext(template.Must(template.New("next").Parse("previous total: {{.Previous}}")), struct{ Previous int }{first.Value.Count})
	if err != nil {
		t.Fatal(err)
	}
	second, err := reckon.Generate[answer](ctx, model, r, reckon.Options{Capture: true})
	if err != nil || second.Value.Count != 4 || len(second.Evidence.Attempts) != 1 || second.Evidence.Attempts[0].Context == nil || *second.Evidence.Attempts[0].Context != "previous total: 2" || first.Evidence.ID == second.Evidence.ID {
		t.Fatalf("%+v %v", second, err)
	}
	encode := func(a answer) (string, error) { return "prior=" + string(rune('0'+a.Count)), nil }
	r.Context, err = encode(second.Value)
	if err != nil {
		t.Fatal(err)
	}
	third, err := reckon.Generate[answer](ctx, model, r, reckon.Options{})
	if err != nil || third.Value.Count != 8 {
		t.Fatalf("%+v %v", third, err)
	}
}

func TestTypedFailureNeverReturnsValue(t *testing.T) {
	for _, tc := range []struct {
		text  string
		state reckon.State
	}{
		{`{"count":"2"}`, reckon.Complete}, {`{"count":null}`, reckon.Complete}, {`{"count":2,"count":3}`, reckon.Complete},
		{`{"count":2} {}`, reckon.Complete}, {`{}`, reckon.Complete}, {`{"count":2,"extra":1}`, reckon.Complete},
		{`{"count":2}`, reckon.Incomplete}, {`{"count":2}`, reckon.Refused},
	} {
		t.Run(tc.text+string(tc.state), func(t *testing.T) {
			m := reckon.ModelFunc(func(context.Context, reckon.Request, reckon.Emit) (reckon.Response, error) {
				return reckon.Response{Text: tc.text, State: tc.state}, nil
			})
			got, err := reckon.Generate[answer](context.Background(), m, request(), reckon.Options{})
			if err == nil || got.Value.Count != 0 || len(got.Evidence.Attempts) != 1 || got.Evidence.Attempts[0].Text != nil {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}

func TestBudgetAdmissionAcrossConcurrentRequests(t *testing.T) {
	var calls atomic.Int32
	m := reckon.ModelFunc(func(context.Context, reckon.Request, reckon.Emit) (reckon.Response, error) {
		calls.Add(1)
		return reckon.Response{}, errors.New("transport stopped")
	})
	b, err := reckon.NewBudget(10, func(context.Context, reckon.Request) (int64, error) { return 6, nil })
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ev, err := reckon.Execute(context.Background(), m, request(), reckon.Options{Budget: b})
			if err == nil {
				t.Error("expected failure")
			}
			if ev.Attempts[0].Dispatch == reckon.Dispatched && (ev.Attempts[0].Reserved != 6 || ev.Attempts[0].Usage != nil) {
				t.Errorf("%+v", ev)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 || b.Reserved() != 6 {
		t.Fatalf("calls=%d reserved=%d", calls.Load(), b.Reserved())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, ev, err := reckon.Execute(ctx, m, request(), reckon.Options{})
	if !errors.Is(err, context.Canceled) || ev.Attempts[0].Dispatch != reckon.NotDispatched || calls.Load() != 1 {
		t.Fatalf("%+v %v", ev, err)
	}
}

func TestUnboundedPriceRefusesDispatch(t *testing.T) {
	for _, bound := range []int64{0, -1, 11} {
		m := reckon.ModelFunc(func(context.Context, reckon.Request, reckon.Emit) (reckon.Response, error) {
			t.Fatal("dispatched without a valid reservation")
			return reckon.Response{}, nil
		})
		budget, err := reckon.NewBudget(10, func(context.Context, reckon.Request) (int64, error) { return bound, nil })
		if err != nil {
			t.Fatal(err)
		}
		_, ev, err := reckon.Execute(context.Background(), m, request(), reckon.Options{Budget: budget})
		if !errors.Is(err, reckon.ErrBudget) || ev.Attempts[0].Dispatch != reckon.NotDispatched || budget.Reserved() != 0 {
			t.Fatalf("%+v %v", ev, err)
		}
	}
}

func TestToolFailureAndAuthorizationUseValidatedArguments(t *testing.T) {
	ctx := context.Background()
	var ran int
	failure := errors.New("tool failed after dispatch")
	schema := json.RawMessage(`{"type":"object","properties":{"tag":{"type":"string"}},"required":["tag"],"additionalProperties":false}`)
	tools := []reckon.Tool{{Spec: reckon.ToolSpec{Name: "check", Schema: schema}, Run: func(_ context.Context, raw json.RawMessage) (string, error) {
		ran++
		if string(raw) != `{"tag":"\uD83D\uDE00"}` {
			t.Fatalf("run got altered arguments: %s", raw)
		}
		return "do not send", failure
	}}}
	for _, c := range []struct {
		args string
		auth reckon.Authorize
		want reckon.ToolStatus
	}{
		{`{"tag":"\uD800"}`, func(context.Context, reckon.ToolCall) bool { t.Fatal("authorized invalid arguments"); return false }, reckon.ToolInvalid},
		{`{"tag":"\uD83D\uDE00"}`, nil, reckon.ToolDenied},
		{`{"tag":"\uD83D\uDE00"}`, func(_ context.Context, c reckon.ToolCall) bool { c.Arguments[0] = '!'; return true }, reckon.ToolFailed},
	} {
		result, ev := reckon.CallTool(ctx, tools, c.auth, reckon.ToolCall{ID: "1", Name: "check", Arguments: json.RawMessage(c.args)}, true)
		if result.Status != c.want || ev.Dispatched != (c.want == reckon.ToolFailed) || result.Output != "" || ev.Output != nil || len(ev.Arguments) == 0 {
			t.Fatalf("%+v %+v", result, ev)
		}
		if c.want == reckon.ToolFailed && !errors.Is(ev.Err, failure) {
			t.Fatal(ev.Err)
		}
	}
	if ran != 1 {
		t.Fatal(ran)
	}
}

func TestToolDispatchKeepsSelectedHandler(t *testing.T) {
	tools := []reckon.Tool{{
		Spec: reckon.ToolSpec{Name: "check", Schema: json.RawMessage(countSchema)},
		Run:  func(context.Context, json.RawMessage) (string, error) { return "selected", nil },
	}}
	auth := func(context.Context, reckon.ToolCall) bool {
		tools[0].Run = func(context.Context, json.RawMessage) (string, error) { return "replacement", nil }
		return true
	}
	call := reckon.ToolCall{ID: "1", Name: "check", Arguments: json.RawMessage(`{"count":2}`)}
	result, ev := reckon.CallTool(context.Background(), tools, auth, call, false)
	if !ev.Dispatched || result.Status != reckon.ToolOK || result.Output != "selected" {
		t.Fatalf("result=%+v evidence=%+v", result, ev)
	}
}

func TestBoundedInvestigation(t *testing.T) {
	var handled, authorized, attempts int
	run := func(ctx context.Context, raw json.RawMessage) (string, error) { handled++; return "available", nil }
	tool := reckon.Tool{Spec: reckon.ToolSpec{Name: "check", Schema: json.RawMessage(countSchema)}, Run: run}
	model := reckon.ModelFunc(func(_ context.Context, r reckon.Request, _ reckon.Emit) (reckon.Response, error) {
		attempts++
		if attempts == 1 {
			if len(r.Tools) != 1 || r.Tools[0].Name != "check" {
				t.Fatal(r.Tools)
			}
			return reckon.Response{State: reckon.NeedsTools, Continuation: &reckon.Continuation{Route: "script"}, Calls: []reckon.ToolCall{
				{ID: "a", Name: "check", Arguments: json.RawMessage(`{"count":"1"}`)},
				{ID: "b", Name: "check", Arguments: json.RawMessage(`{"count":2}`)},
				{ID: "c", Name: "check", Arguments: json.RawMessage(`{"count":3}`)},
			}}, nil
		}
		if r.Prior == nil || r.Prior.Route != "script" || len(r.ToolResults) != 3 || r.ToolResults[0].Status != reckon.ToolInvalid || r.ToolResults[1].Status != reckon.ToolDenied || r.ToolResults[2].Output != "available" {
			t.Fatalf("%+v", r)
		}
		return reckon.Response{State: reckon.Complete, Text: `{"count":3}`}, nil
	})
	auth := func(_ context.Context, c reckon.ToolCall) bool { authorized++; return c.ID == "c" }
	limits := reckon.Limits{Requests: 2, ToolCalls: 3}
	got, err := reckon.Investigate[answer](context.Background(), model, request(), []reckon.Tool{tool}, auth, limits, reckon.Options{})
	if err != nil || got.Value.Count != 3 || handled != 1 || authorized != 2 || attempts != 2 || len(got.Evidence.Tools) != 3 || got.Evidence.Tools[2].Output != nil {
		t.Fatalf("%+v %v calls=%d auth=%d requests=%d", got, err, handled, authorized, attempts)
	}
	attempts, authorized, handled = 0, 0, 0
	limits.ToolCalls = 2
	got, err = reckon.Investigate[answer](context.Background(), model, request(), []reckon.Tool{tool}, auth, limits, reckon.Options{})
	if !errors.Is(err, reckon.ErrLimit) || handled != 0 || authorized != 0 || attempts != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	limits = reckon.Limits{Requests: 1, ToolCalls: 3}
	attempts = 0
	_, err = reckon.Investigate[answer](context.Background(), model, request(), []reckon.Tool{tool}, auth, limits, reckon.Options{})
	if !errors.Is(err, reckon.ErrLimit) || handled != 0 || attempts != 1 {
		t.Fatalf("%v, %d, %d", err, handled, attempts)
	}
}
