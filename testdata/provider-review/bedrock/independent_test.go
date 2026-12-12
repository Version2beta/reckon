package bedrock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Version2beta/reckon"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
	"github.com/aws/smithy-go"
)

const reviewID = "openai.gpt-oss-20b-1:0"
const reviewARN = "arn:aws:bedrock:us-east-2::foundation-model/" + reviewID

func TestIndependentExactEffortRejection(t *testing.T) {
	for _, effort := range []string{"low", "medium", "high", "xhigh", "max"} {
		for _, model := range []string{reviewID, reviewARN} {
			c := config(roundTrip(func(*http.Request) (*http.Response, error) {
				t.Fatal("configuration refusal dispatched")
				return nil, nil
			}))
			c.Region, c.Model, c.ReasoningEffort = "us-east-2", model, effort
			if m, e := New(c); m != nil || !errors.Is(e, ErrConfiguration) {
				t.Fatalf("ordinary effort %q on %s: %v", effort, model, e)
			}
			if model == reviewARN {
				c.Transport = nil
				o := reckon.ProtectedOptions{Account: c.Account, Purpose: "offline", MaxOutputTokens: 4096, RequestBytes: 4096, ResponseBytes: 4096, Timeout: time.Second,
					Authorize: func(context.Context, reckon.Disclosure) (reckon.DisclosureDecision, error) {
						t.Fatal("configuration refusal reached authorization")
						return reckon.DisclosureDecision{}, nil
					}}
				if m, e := NewProtected(c, o, nil); m != nil || !errors.Is(e, ErrConfiguration) {
					t.Fatalf("protected effort %q: %v", effort, e)
				}
			}
		}
	}
	for _, model := range []string{"openai.gpt-oss-120b-1:0", "us." + reviewID} {
		c := config(nil)
		c.Region, c.Model, c.ReasoningEffort = "us-east-2", model, "low"
		m, e := New(c)
		if e != nil || m.ProviderRoute().Model != model || m.ProviderRoute().Reasoning != "low" {
			t.Fatalf("local match widened to %s: %v", model, e)
		}
	}
}

func TestIndependentGPTOSSWireAndReservations(t *testing.T) {
	for _, model := range []string{reviewID, reviewARN} {
		for _, stream := range []bool{false, true} {
			for _, tc := range []struct {
				name, text, stop string
				err              error
			}{
				{"typed", `{"count":2}`, "end_turn", nil},
				{"local_schema", `{"count":"two"}`, "end_turn", reckon.ErrResponse},
				{"length_stop", `{"count":2}`, "max_tokens", reckon.ErrIncomplete},
			} {
				t.Run(fmt.Sprintf("%s/stream=%t/%s", model, stream, tc.name), func(t *testing.T) {
					calls := 0
					c := config(roundTrip(func(req *http.Request) (*http.Response, error) {
						calls++
						path := "/model/" + model + "/converse"
						if stream {
							path += "-stream"
						}
						if req.Method != "POST" || req.URL.Scheme != "https" || req.URL.Host != "bedrock-runtime.us-east-2.amazonaws.com" || req.URL.Path != path || !strings.Contains(req.Header.Get("Authorization"), "/us-east-2/bedrock/aws4_request") {
							t.Fatal("incorrect signed operation or routing")
						}
						var payload struct {
							InferenceConfig              struct{ MaxTokens int }
							OutputConfig                 map[string]json.RawMessage
							AdditionalModelRequestFields json.RawMessage
						}
						if e := json.NewDecoder(req.Body).Decode(&payload); e != nil {
							t.Fatal(e)
						}
						var textFormat struct {
							Type      string
							Structure struct{ JSONSchema struct{ Name, Schema string } }
						}
						if e := json.Unmarshal(payload.OutputConfig["textFormat"], &textFormat); e != nil {
							t.Fatal(e)
						}
						if payload.InferenceConfig.MaxTokens != 4096 || len(payload.OutputConfig) != 1 || payload.AdditionalModelRequestFields != nil || textFormat.Type != "json_schema" || textFormat.Structure.JSONSchema.Name != "result" || textFormat.Structure.JSONSchema.Schema != schema {
							t.Fatal("wrong cap, native schema, or default effort")
						}
						if !stream {
							b := strings.Replace(strings.Replace(success, `"{\"count\":2}"`, fmt.Sprintf("%q", tc.text), 1), "end_turn", tc.stop, 1)
							return response(200, "application/json", []byte(b)), nil
						}
						var b bytes.Buffer
						frame(t, &b, "messageStart", `{"role":"assistant"}`)
						frame(t, &b, "contentBlockDelta", fmt.Sprintf(`{"contentBlockIndex":0,"delta":{"text":%q}}`, tc.text))
						frame(t, &b, "contentBlockStop", `{"contentBlockIndex":0}`)
						frame(t, &b, "messageStop", fmt.Sprintf(`{"stopReason":%q}`, tc.stop))
						frame(t, &b, "metadata", streamMetadata)
						return response(200, "application/vnd.amazon.eventstream", b.Bytes()), nil
					}))
					c.Region, c.Model = "us-east-2", model
					m, e := New(c)
					if e != nil {
						t.Fatal(e)
					}
					r := request()
					r.MaxOutputTokens = 4096
					budget, e := reckon.NewBudget(99, func(_ context.Context, r reckon.Request) (int64, error) {
						if r.MaxOutputTokens != 4096 {
							t.Fatal("wrong output cap at budget admission")
						}
						return 99, nil
					})
					if e != nil {
						t.Fatal(e)
					}
					o := reckon.Options{Budget: budget}
					if stream {
						o.Stream = func(string) error { return nil }
					}
					v, e := reckon.Generate[answer](context.Background(), m, r, o)
					want := answer{}
					if tc.err == nil {
						want.Count = 2
					}
					if !errors.Is(e, tc.err) || v.Value != want || calls != 1 {
						t.Fatalf("value=%+v err=%v sends=%d", v.Value, e, calls)
					}
					a := v.Evidence.Attempts[0]
					if a.Usage == nil || !a.Usage.Final || a.Reserved != 99 || budget.Reserved() != 99 || a.RequestedRoute.Model != model || a.RequestedRoute.Reasoning != "" {
						t.Fatalf("wrong usage, gross reservation or route: %+v", a)
					}
					v, e = reckon.Generate[answer](context.Background(), m, r, o)
					if !errors.Is(e, reckon.ErrBudget) || calls != 1 || v.Evidence.Attempts[0].Dispatch != reckon.NotDispatched {
						t.Fatal("reservation did not stop second dispatch")
					}
				})
			}
		}
	}
}

func TestIndependentHTTP429VersusAcceptedStreamException(t *testing.T) {
	const hidden = "synthetic arbitrary diagnostic text"
	const id = "680d105a-da23-4128-8e16-79fe6451a226"
	for _, tc := range []struct {
		name, class      string
		status           int
		stream, inStream bool
	}{
		{"429_converse", "ThrottlingException", 429, false, false},
		{"429_converse_stream", "ThrottlingException", 429, true, false},
		{"validation_inside_stream", "ValidationException", 200, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := config(roundTrip(func(*http.Request) (*http.Response, error) {
				calls++
				b := []byte(fmt.Sprintf(`{"message":%q}`, hidden))
				media := "application/json"
				if tc.inStream {
					media = "application/vnd.amazon.eventstream"
					var frames bytes.Buffer
					frame(t, &frames, "messageStart", `{"role":"assistant"}`)
					h := eventstream.Headers{}
					h.Set(":message-type", eventstream.StringValue("exception"))
					h.Set(":exception-type", eventstream.StringValue("validationException"))
					h.Set(":content-type", eventstream.StringValue("application/json"))
					if e := eventstream.NewEncoder().Encode(&frames, eventstream.Message{Headers: h, Payload: b}); e != nil {
						t.Fatal(e)
					}
					b = frames.Bytes()
				}
				res := response(tc.status, media, b)
				res.Header.Set("X-Amzn-Requestid", id)
				if !tc.inStream {
					res.Header.Set("X-Amzn-Errortype", tc.class)
				}
				return res, nil
			}))
			m, e := New(c)
			if e != nil {
				t.Fatal(e)
			}
			o := reckon.Options{Capture: true}
			if tc.stream {
				o.Stream = func(string) error { t.Fatal("rejection emitted text"); return nil }
			}
			v, e := reckon.Generate[answer](context.Background(), m, request(), o)
			var p *ProviderError
			var h *reckon.HTTPError
			var sdk smithy.APIError
			if !errors.As(e, &p) || p.Class != tc.class || errors.As(e, &h) == tc.inStream || errors.As(e, &sdk) || errors.Is(e, ErrStreamThrottled) || strings.Contains(fmt.Sprintf("%+v", v), hidden) || strings.Contains(e.Error(), hidden) {
				t.Fatalf("wrong sanitized error contract: %v", e)
			}
			if tc.inStream && p.Status != 0 || !tc.inStream && (p.Status != tc.status || h.Status != tc.status) {
				t.Fatal("wrong typed status")
			}
			a := v.Evidence.Attempts[0]
			if a.RequestID != id || a.Delivery.HTTPStatus != tc.status || !a.Delivery.Acknowledged || a.Usage != nil || calls != 1 || v.Value != (answer{}) {
				t.Fatal("wrong correlation, usage, delivery or typed result")
			}
		})
	}
}
