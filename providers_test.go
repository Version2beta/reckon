package reckon_test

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
	"github.com/Version2beta/reckon/anthropic"
	"github.com/Version2beta/reckon/openai"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func reply(status int, media, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {media}, "X-Request-Id": {"oa-1"}, "Request-Id": {"an-1"}}, Body: io.NopCloser(strings.NewReader(body))}
}
func sse(events ...string) string {
	var b strings.Builder
	for _, e := range events {
		fmt.Fprintf(&b, "data: %s\r\n\r\n", e)
	}
	return b.String()
}
func provider(t *testing.T, name string, tr roundTrip) reckon.Model {
	t.Helper()
	switch name {
	case "openai":
		m, err := openai.New(openai.Config{APIKey: "fixture", Model: "approved-model", Transport: tr})
		if err != nil {
			t.Fatal(err)
		}
		return m
	case "anthropic":
		m, err := anthropic.New(anthropic.Config{APIKey: "fixture", Model: "approved-model", Transport: tr})
		if err != nil {
			t.Fatal(err)
		}
		return m
	default:
		t.Fatal(name)
		return nil
	}
}

const openComplete = `{"status":"completed","model":"approved-model","output":[{"type":"message","status":"completed","content":[{"type":"output_text","text":"{\"count\":2}"}]}],"usage":{"input_tokens":12,"output_tokens":4,"input_tokens_details":{"cached_tokens":2},"output_tokens_details":{"reasoning_tokens":1}}}`
const anthComplete = `{"type":"message","model":"approved-model","stop_reason":"end_turn","content":[{"type":"text","text":"{\"count\":2}"}],"usage":{"input_tokens":12,"output_tokens":4,"cache_read_input_tokens":2}}`

func TestProviderRawExecutionWithExplicitReasoning(t *testing.T) {
	for _, name := range []string{"openai", "anthropic"} {
		t.Run(name, func(t *testing.T) {
			var model reckon.Model
			var err error
			tr := roundTrip(func(r *http.Request) (*http.Response, error) {
				raw, e := io.ReadAll(r.Body)
				if e != nil {
					t.Fatal(e)
				}
				if name == "openai" {
					if !strings.Contains(string(raw), `"reasoning":{"effort":"low"}`) || strings.Contains(string(raw), `"json_schema"`) {
						t.Fatalf("unexpected wire options: %s", raw)
					}
					return reply(200, "application/json", `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"plain text"}]}]}`), nil
				}
				if !strings.Contains(string(raw), `"thinking":{"budget_tokens":1024,"type":"enabled"}`) || strings.Contains(string(raw), `"json_schema"`) {
					t.Fatalf("unexpected wire options: %s", raw)
				}
				return reply(200, "application/json", `{"stop_reason":"end_turn","content":[{"type":"text","text":"plain text"}]}`), nil
			})
			switch name {
			case "openai":
				model, err = openai.New(openai.Config{APIKey: "fixture", Model: "approved-model", ReasoningEffort: "low", Transport: tr})
			case "anthropic":
				model, err = anthropic.New(anthropic.Config{APIKey: "fixture", Model: "approved-model", ThinkingBudget: 1024, Transport: tr})
			}
			if err != nil {
				t.Fatal(err)
			}
			resp, ev, err := reckon.Execute(context.Background(), model, reckon.Request{Context: "test", MaxOutputTokens: 2048}, reckon.Options{})
			if err != nil || resp.State != reckon.Complete || resp.Text != "plain text" || len(ev.Attempts) != 1 || ev.Attempts[0].Text != nil {
				t.Fatalf("%+v %+v %v", resp, ev, err)
			}
		})
	}
}

func TestAnthropicRejectsConflictingThinkingModes(t *testing.T) {
	_, err := anthropic.New(anthropic.Config{
		APIKey: "fixture", Model: "claude-haiku-5-5", ThinkingBudget: 1024, ReasoningEffort: "low",
	})
	if err == nil {
		t.Fatal("accepted manual and adaptive thinking together")
	}
}

func TestProviderTypedRequests(t *testing.T) {
	const luna = `{"status":"completed","model":"gpt-6-luna","output":[{"type":"message","status":"completed","phase":"commentary","content":[{"type":"output_text","text":"Checking."}]},{"type":"message","status":"completed","phase":"final_answer","content":[{"type":"output_text","text":"{\"count\":2}"}]}],"usage":{"input_tokens":2048,"output_tokens":4,"input_tokens_details":{"cached_tokens":2,"cache_write_tokens":3},"output_tokens_details":{"reasoning_tokens":0}}}`
	const haiku = `{"type":"message","model":"claude-haiku-5-5","stop_reason":"end_turn","content":[{"type":"thinking","thinking":"","signature":"fixture-signature"},{"type":"text","text":"{\"count\":2}"}],"usage":{"input_tokens":2048,"output_tokens":4,"cache_read_input_tokens":2,"cache_creation_input_tokens":3,"output_tokens_details":{"thinking_tokens":1}}}`
	for _, tc := range []struct {
		name, model, response string
		reasoning             int64
	}{
		{"openai", "gpt-6-luna", luna, 0},
		{"anthropic", "claude-haiku-5-5", haiku, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			transport := roundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				var body map[string]any
				if err := json.Unmarshal(raw, &body); err != nil {
					t.Fatal(err)
				}
				if r.Method != "POST" || r.URL.Scheme != "https" || r.GetBody != nil || body["model"] != tc.model || body["stream"] != false {
					t.Fatalf("%s %s %s", r.Method, r.URL, raw)
				}
				assertFormat := func(v map[string]any) {
					b, _ := json.Marshal(v["schema"])
					var want map[string]any
					json.Unmarshal([]byte(countSchema), &want)
					s, _ := json.Marshal(want)
					if v["type"] != "json_schema" || string(b) != string(s) {
						t.Fatalf("unexpected format: %s", raw)
					}
				}
				if tc.name == "openai" {
					if r.URL.String() != "https://api.openai.com/v1/responses" || r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("x-api-key") != "" || body["store"] != false || body["service_tier"] != "default" || body["instructions"] != "Count entries" || body["max_output_tokens"] != float64(64) || !strings.Contains(string(raw), `"content":"actual context"`) {
						t.Fatalf("unexpected OpenAI route/body: %s %s", r.URL, raw)
					}
					format := body["text"].(map[string]any)["format"].(map[string]any)
					if body["reasoning"].(map[string]any)["effort"] != "none" || format["strict"] != true {
						t.Fatalf("unexpected Luna reasoning or schema options: %s", raw)
					}
					assertFormat(format)
					return reply(200, "application/json", tc.response), nil
				}
				if r.URL.String() != "https://api.anthropic.com/v1/messages" || r.Header.Get("x-api-key") != "fixture" || r.Header.Get("Authorization") != "" || r.Header.Get("anthropic-version") != "2023-06-01" || body["system"] != "Count entries" || body["max_tokens"] != float64(64) || !strings.Contains(string(raw), `"text":"actual context"`) {
					t.Fatalf("unexpected Anthropic route/body: %s %s", r.URL, raw)
				}
				cfg := body["output_config"].(map[string]any)
				thinking, _ := body["thinking"].(map[string]any)
				if cfg["effort"] != "low" || thinking["type"] != "adaptive" || len(thinking) != 1 {
					t.Fatalf("unexpected Haiku thinking options: %s", raw)
				}
				assertFormat(cfg["format"].(map[string]any))
				return reply(200, "application/json", tc.response), nil
			})
			var m reckon.Model
			var err error
			if tc.name == "openai" {
				m, err = openai.New(openai.Config{Model: tc.model, APIKey: "fixture", ReasoningEffort: "none", Transport: transport})
			} else {
				m, err = anthropic.New(anthropic.Config{Model: tc.model, APIKey: "fixture", ReasoningEffort: "low", Transport: transport})
			}
			if err != nil {
				t.Fatal(err)
			}
			r := request()
			r.Context = "actual context"
			got, err := reckon.Generate[answer](context.Background(), m, r, reckon.Options{Capture: true, Estimate: func(u reckon.Usage) (int64, bool) { return 42, u.Input != nil }})
			if err != nil || got.Value.Count != 2 || calls != 1 {
				t.Fatalf("%+v %v", got, err)
			}
			a := got.Evidence.Attempts[0]
			if a.Model != tc.model || a.RequestID == "" || a.Estimated == nil || *a.Estimated != 42 || a.Context == nil || *a.Context != "actual context" || a.Text == nil || *a.Text != `{"count":2}` {
				t.Fatalf("%+v", a)
			}
			u := a.Usage
			if u == nil || !u.Final || u.Input == nil || *u.Input != 2048 || u.Output == nil || *u.Output != 4 || u.CacheRead == nil || *u.CacheRead != 2 || u.CacheWrite == nil || *u.CacheWrite != 3 || u.Reasoning == nil || *u.Reasoning != tc.reasoning {
				t.Fatalf("%+v", a)
			}
		})
	}
}

func TestProviderStreamingTerminalAndInterruption(t *testing.T) {
	oaDelta := `{"type":"response.output_text.delta","delta":"{\"count\":2}"}`
	anStart := `{"type":"message_start","message":{"model":"approved-model","content":[],"usage":{"input_tokens":12}}}`
	anThinking := sse(
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"fixture-signature"}}`,
		`{"type":"content_block_stop","index":0}`,
	)
	anStartText := `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`
	anDelta := `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"{\"count\":2}"}}`
	for _, tc := range []struct{ name, partial, ending string }{
		{"openai", sse(oaDelta), sse(`{"type":"response.completed","response":` + openComplete + `}`)},
		{"anthropic", sse(anStart) + anThinking + sse(anStartText, anDelta), sse(`{"type":"content_block_stop","index":1}`, `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4,"output_tokens_details":{"thinking_tokens":1}}}`, `{"type":"message_stop"}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, mode := range []string{"complete", "truncated", "observer", "observer_not_sent", "cancel"} {
				t.Run(mode, func(t *testing.T) {
					ctx, cancel := context.WithCancel(context.Background())
					defer cancel()
					stop := errors.New("caller stopped reading")
					raw := tc.partial
					if mode != "truncated" {
						raw += tc.ending
					}
					calls := 0
					m := provider(t, tc.name, func(r *http.Request) (*http.Response, error) {
						calls++
						if r.Header.Get("Accept") != "text/event-stream" {
							t.Fatal("missing Accept")
						}
						return reply(200, "text/event-stream", raw), nil
					})
					r := request()
					r.Context = "test"
					var seen string
					got, err := reckon.Generate[answer](ctx, m, r, reckon.Options{Capture: true, Stream: func(text string) error {
						seen += text
						switch mode {
						case "observer":
							return stop
						case "observer_not_sent":
							return reckon.ErrNotSent
						}
						if mode == "cancel" {
							cancel()
						}
						return nil
					}})
					if calls != 1 || seen != `{"count":2}` {
						t.Fatalf("calls=%d seen=%q", calls, seen)
					}
					a := got.Evidence.Attempts[0]
					if a.Dispatch != reckon.Dispatched || a.Text == nil || *a.Text != seen {
						t.Fatalf("missing text evidence: %+v", a)
					}
					switch mode {
					case "complete":
						if err != nil || got.Value.Count != 2 || a.Usage == nil || !a.Usage.Final || a.Usage.Output == nil || *a.Usage.Output != 4 || a.Usage.Reasoning == nil || *a.Usage.Reasoning != 1 {
							t.Fatalf("%+v %v", got, err)
						}
					case "truncated":
						if !errors.Is(err, reckon.ErrIncomplete) || got.Value.Count != 0 {
							t.Fatalf("%+v %v", got, err)
						}
					case "observer", "observer_not_sent":
						want := stop
						if mode == "observer_not_sent" {
							want = reckon.ErrNotSent
						}
						if !errors.Is(err, want) || got.Value.Count != 0 {
							t.Fatalf("%+v %v", got, err)
						}
					case "cancel":
						if !errors.Is(err, context.Canceled) || got.Value.Count != 0 {
							t.Fatalf("%+v %v", got, err)
						}
					}
				})
			}
		})
	}
}

func TestProviderFailureDoesNotRedirectOrRetry(t *testing.T) {
	for _, name := range []string{"openai", "anthropic"} {
		t.Run(name, func(t *testing.T) {
			for _, status := range []int{0, 307, 429, 500} {
				t.Run(fmt.Sprint(status), func(t *testing.T) {
					calls := 0
					secretError := "sensitive transport diagnostic"
					m := provider(t, name, func(*http.Request) (*http.Response, error) {
						calls++
						if status == 0 {
							return nil, errors.New(secretError)
						}
						res := reply(status, "application/json", secretError)
						res.Header.Set("Location", "https://example.invalid")
						return res, nil
					})
					r := request()
					r.Context = "test"
					_, ev, err := reckon.Execute(context.Background(), m, r, reckon.Options{})
					a := ev.Attempts[0]
					var rejection *reckon.HTTPError
					if status != 0 && (!errors.As(err, &rejection) || rejection.Status != status) {
						t.Fatalf("lost HTTP status: %v", err)
					}
					if calls != 1 || err == nil || strings.Contains(err.Error(), secretError) || a.Usage != nil || a.Dispatch != reckon.Dispatched {
						t.Fatalf("calls=%d evidence=%+v err=%v", calls, ev, err)
					}
				})
			}
		})
	}
}

func TestProviderReceivesContextCancellation(t *testing.T) {
	for _, name := range []string{"openai", "anthropic"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			entered := make(chan struct{})
			observed := make(chan error, 1)
			m := provider(t, name, func(r *http.Request) (*http.Response, error) {
				close(entered)
				<-r.Context().Done()
				observed <- r.Context().Err()
				return nil, r.Context().Err()
			})
			go func() {
				select {
				case <-entered:
					cancel()
				case <-ctx.Done():
				}
			}()
			r := request()
			r.Context = "test"
			_, ev, err := reckon.Execute(ctx, m, r, reckon.Options{})
			if !errors.Is(err, context.Canceled) || ev.Attempts[0].Dispatch != reckon.Dispatched || ev.Attempts[0].Usage != nil {
				t.Fatalf("%+v %v", ev, err)
			}
			if err := <-observed; err != context.Canceled {
				t.Fatal(err)
			}
		})
	}
}

func TestProviderTerminalFailures(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       error
	}{
		{"openai", `{"status":"completed","output":[{"type":"message","content":[{"type":"refusal","refusal":"no"}]}]}`, reckon.ErrRefused},
		{"openai", strings.Replace(openComplete, `"status":"completed"`, `"status":"incomplete","status":"completed"`, 1), nil},
		{"openai", strings.Replace(openComplete, `"status":"completed"`, `"status":"incomplete"`, 1), reckon.ErrIncomplete},
		{"anthropic", strings.Replace(anthComplete, `"end_turn"`, `"refusal"`, 1), reckon.ErrRefused},
		{"anthropic", strings.Replace(anthComplete, `"end_turn"`, `"max_tokens"`, 1), reckon.ErrIncomplete},
	} {
		t.Run(fmt.Sprintf("%s %v", tc.name, tc.want), func(t *testing.T) {
			m := provider(t, tc.name, func(r *http.Request) (*http.Response, error) { return reply(200, "application/json", tc.body), nil })
			r := request()
			r.Context = "test"
			got, err := reckon.Generate[answer](context.Background(), m, r, reckon.Options{})
			if err == nil || tc.want != nil && !errors.Is(err, tc.want) || got.Value.Count != 0 {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}

func TestProviderToolContinuation(t *testing.T) {
	openItem := `{"type":"function_call","status":"completed","call_id":"call-1","name":"check","arguments":"{\"count\":1}"}`
	oa := sse(`{"type":"response.completed","response":{"status":"completed","model":"approved-model","output":[` + openItem + `]}}`)
	an := sse(`{"type":"message_start","message":{"model":"approved-model","content":[]}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call-1","name":"check","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"cou"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"nt\":1}"}}`)
	anEnd := sse(`{"type":"content_block_stop","index":0}`, `{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`, `{"type":"message_stop"}`)
	for _, tc := range []struct{ name, first, full, toolField, resultField string }{
		{"openai", sse(`{"type":"response.function_call_arguments.delta","delta":"{\"count\":1}"}`), oa, "function_call", "function_call_output"},
		{"anthropic", an, an + anEnd, "tool_use", "tool_result"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			m := provider(t, tc.name, func(r *http.Request) (*http.Response, error) {
				calls++
				raw, _ := io.ReadAll(r.Body)
				switch calls {
				case 1:
					return reply(200, "text/event-stream", tc.first), nil
				case 2:
					if !strings.Contains(string(raw), `"name":"check"`) {
						t.Fatal("missing tool schema")
					}
					return reply(200, "text/event-stream", tc.full), nil
				case 3:
					for _, s := range []string{`"type":"` + tc.toolField + `"`, `"type":"` + tc.resultField + `"`, `"call-1"`, `"saved observation"`, `"fresh question"`} {
						if !strings.Contains(string(raw), s) {
							t.Fatalf("missing %s in replay", s)
						}
					}
					if tc.name == "openai" {
						return reply(200, "application/json", openComplete), nil
					}
					return reply(200, "application/json", anthComplete), nil
				default:
					t.Fatal("unexpected model retry")
					return nil, nil
				}
			})
			r := request()
			r.Context = "original context"
			r.Tools = []reckon.ToolSpec{{Name: "check", Schema: json.RawMessage(countSchema)}}
			r1, _, err := reckon.Execute(context.Background(), m, r, reckon.Options{Stream: func(string) error { return nil }})
			if !errors.Is(err, reckon.ErrIncomplete) || len(r1.Calls) != 0 || r1.Continuation != nil {
				t.Fatalf("%+v %v", r1, err)
			}
			r2, _, err := reckon.Execute(context.Background(), m, r, reckon.Options{Stream: func(string) error { return nil }})
			if err != nil || r2.State != reckon.NeedsTools || len(r2.Calls) != 1 || string(r2.Calls[0].Arguments) != `{"count":1}` {
				t.Fatalf("%+v %v", r2, err)
			}
			r.Prior = r2.Continuation
			r.Context = "fresh question"
			_, ev, err := reckon.Execute(context.Background(), m, r, reckon.Options{})
			if !errors.Is(err, reckon.ErrNotSent) || ev.Attempts[0].Dispatch != reckon.NotDispatched || calls != 2 {
				t.Fatalf("%+v %v", ev, err)
			}
			r.ToolResults = []reckon.ToolResult{{ID: "call-1", Status: reckon.ToolOK, Output: "saved observation"}}
			another := provider(t, tc.name, func(*http.Request) (*http.Response, error) {
				t.Fatal("foreign continuation dispatched")
				return nil, nil
			})
			_, _, err = reckon.Execute(context.Background(), another, r, reckon.Options{})
			if !errors.Is(err, reckon.ErrNotSent) {
				t.Fatal(err)
			}
			got, err := reckon.Generate[answer](context.Background(), m, r, reckon.Options{})
			if err != nil || got.Value.Count != 2 || calls != 3 {
				t.Fatalf("%+v %v calls=%d", got, err, calls)
			}
		})
	}
}
