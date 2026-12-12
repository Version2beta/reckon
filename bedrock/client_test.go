package bedrock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/internal/protect"
	"github.com/Version2beta/reckon/internal/wire"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func config(tr http.RoundTripper) Config {
	return Config{Region: "us-west-2", Model: "amazon.fixture-v1:0", Account: "fixture-account",
		Credentials: aws.Credentials{AccessKeyID: "fixture-id", SecretAccessKey: "fixture-not-a-secret"}, StructuredOutput: true, Timeout: time.Second, Transport: tr}
}

const schema = `{"type":"object","properties":{"count":{"type":"integer"}},"required":["count"],"additionalProperties":false}`

type answer struct {
	Count int `json:"count"`
}

func request() reckon.Request {
	return reckon.Request{Instructions: "Count the page names", Context: "About\nContact", Schema: json.RawMessage(schema), MaxOutputTokens: 128}
}
func response(status int, media string, body []byte) *http.Response {
	h := make(http.Header)
	h.Set("Content-Type", media)
	h.Set("X-Amzn-Requestid", "fixture-request")
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body))}
}

const success = `{"output":{"message":{"role":"assistant","content":[{"text":"{\"count\":2}"}]}},"stopReason":"end_turn","usage":{"inputTokens":11,"outputTokens":7,"totalTokens":18},"serviceTier":{"type":"default"},"metrics":{"latencyMs":1}}`

func TestConverseUsesExplicitRouteAndNativeSchema(t *testing.T) {
	sends := 0
	c := config(roundTrip(func(r *http.Request) (*http.Response, error) {
		sends++
		if r.Method != "POST" || r.URL.Host != "bedrock-runtime.us-west-2.amazonaws.com" || r.URL.Path != "/model/anthropic.claude-fixture-v1:0/converse" {
			t.Fatal("wrong operation or endpoint")
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") || !strings.Contains(r.Header.Get("Authorization"), "/us-west-2/bedrock/aws4_request") {
			t.Fatal("not signed for the selected region and Bedrock")
		}
		b, e := io.ReadAll(r.Body)
		if e != nil {
			t.Fatal(e)
		}
		for _, part := range []string{`"projectIdentifier":"fixture-project"`, `"outputConfig"`, `"type":"json_schema"`, `"effort":"low"`, `"thinking":{"type":"adaptive"}`, `"maxTokens":128`, `"serviceTier":{"type":"default"}`, `"text":"About\nContact"`} {
			if !bytes.Contains(b, []byte(part)) {
				t.Errorf("encoded request lacks %s", part)
			}
		}
		return response(200, "application/json", []byte(success)), nil
	}))
	c.Project, c.Model, c.ReasoningEffort, c.ClaudeAdaptiveThinking = "fixture-project", "anthropic.claude-fixture-v1:0", "low", true
	model, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	budget, _ := reckon.NewBudget(30, func(context.Context, reckon.Request) (int64, error) { return 30, nil })
	result, err := reckon.Generate[answer](context.Background(), model, request(), reckon.Options{Budget: budget, Estimate: func(u reckon.Usage) (int64, bool) {
		if u.Input == nil || u.Output == nil {
			return 0, false
		}
		return *u.Input + 2**u.Output, true
	}})
	if err != nil || result.Value.Count != 2 || sends != 1 {
		t.Fatalf("result=%+v attempts=%d err=%v", result.Value, sends, err)
	}
	a := result.Evidence.Attempts[0]
	if a.RequestedRoute.Region != c.Region || a.RequestedRoute.Model != c.Model || a.RequestedRoute.Authentication != "sigv4" || a.ReportedTier != "default" || a.Model != "" || a.RequestID != "fixture-request" ||
		!a.Delivery.Acknowledged || a.Reserved != 30 || a.Estimated == nil || *a.Estimated != 25 || a.Usage == nil || !a.Usage.Final {
		t.Fatalf("unexpected metadata: %+v", a)
	}
}

func TestConverseFailureDoesNotReturnTypedDataOrRetry(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
		usage      bool
	}{
		{"invalid", strings.ReplaceAll(success, `\"count\":2`, `\"count\":\"two\"`), 200, reckon.ErrResponse, true},
		{"refusal", strings.ReplaceAll(success, "end_turn", "content_filtered"), 200, reckon.ErrRefused, true},
		{"token cap", strings.ReplaceAll(success, "end_turn", "max_tokens"), 200, reckon.ErrIncomplete, true},
		{"truncated", success[:len(success)-2], 200, wire.ErrProtocol, false},
		{"tier mismatch", strings.ReplaceAll(success, "default", "priority"), 200, reckon.ErrRouteMismatch, true},
		{"throttled", `{"message":"do not retain this provider payload"}`, 429, nil, false},
		{"transient", `{"message":"internal"}`, 503, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sends := 0
			m, err := New(config(roundTrip(func(*http.Request) (*http.Response, error) {
				sends++
				return response(tc.status, "application/json", []byte(tc.body)), nil
			})))
			if err != nil {
				t.Fatal(err)
			}
			v, err := reckon.Generate[answer](context.Background(), m, request(), reckon.Options{})
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
			if tc.want == nil {
				var httpErr *reckon.HTTPError
				if !errors.As(err, &httpErr) || httpErr.Status != tc.status {
					t.Fatal("wrong HTTP failure", err)
				}
			}
			a := v.Evidence.Attempts[0]
			if v.Value != (answer{}) || sends != 1 || (a.Usage != nil) != tc.usage || !a.Delivery.Acknowledged || a.Delivery.HTTPStatus != tc.status {
				t.Fatalf("effects: value=%+v sends=%d usage=%v status=%+v", v.Value, sends, a.Usage, a.Delivery)
			}
		})
	}
}

func TestBedrockRefusesExpiredCredentialsAndUnsupportedSchema(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Config)
		err    error
	}{
		{"expired", func(c *Config) {
			c.Credentials.CanExpire = true
			c.Credentials.Expires = time.Unix(1, 0)
			c.Credentials.SessionToken = "fixture-session"
		}, ErrCredentialsExpired},
		{"unsupported schema", func(c *Config) { c.StructuredOutput = false }, ErrConfiguration},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := config(roundTrip(func(*http.Request) (*http.Response, error) {
				t.Error("unexpected dispatch")
				return nil, errors.New("unexpected dispatch")
			}))
			tc.change(&c)
			m, e := New(c)
			if e != nil {
				t.Fatal(e)
			}
			v, e := reckon.Generate[answer](context.Background(), m, request(), reckon.Options{})
			if !errors.Is(e, tc.err) || v.Evidence.Attempts[0].Dispatch != reckon.NotDispatched {
				t.Fatalf("dispatch=%+v err=%v", v.Evidence, e)
			}
		})
	}
}

func TestConverseRequiresCompleteFramingAfterAValidJSONObject(t *testing.T) {
	m, e := New(config(roundTrip(func(*http.Request) (*http.Response, error) {
		r := response(200, "application/json", []byte(success))
		r.ContentLength++ // Even a parseable object is not a complete response.
		return r, nil
	})))
	if e != nil {
		t.Fatal(e)
	}
	v, e := reckon.Generate[answer](context.Background(), m, request(), reckon.Options{})
	if !errors.Is(e, wire.ErrProtocol) || v.Value != (answer{}) || v.Evidence.Attempts[0].Usage != nil {
		t.Fatalf("partial response accepted: %v %+v", e, v)
	}
}

func TestConverseDoesNotAdmitStoredPromptsOrAutomaticModelRouters(t *testing.T) {
	for _, model := range []string{
		"arn:aws:bedrock:us-west-2:123456789012:prompt/fixture:1",
		"arn:aws:bedrock:us-west-2:123456789012:prompt-router/fixture",
		"arn:aws:bedrock:us-east-1::foundation-model/amazon.fixture-v1:0",
	} {
		c := config(nil)
		c.Model = model
		if _, err := New(c); !errors.Is(err, ErrConfiguration) {
			t.Errorf("accepted configuration outside the selected route: %v", err)
		}
	}
}

func TestCallerDeadlineWinsAndLeavesUsageUnknown(t *testing.T) {
	m, e := New(config(roundTrip(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})))
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	v, e := reckon.Generate[answer](ctx, m, request(), reckon.Options{})
	a := v.Evidence.Attempts[0]
	if !errors.Is(e, context.DeadlineExceeded) || a.Usage != nil || !a.Delivery.Started || a.Delivery.Acknowledged {
		t.Fatalf("wrong cancellation boundary: %+v %v", a, e)
	}
}

func frame(t *testing.T, b *bytes.Buffer, kind, payload string) {
	t.Helper()
	h := eventstream.Headers{}
	h.Set(":message-type", eventstream.StringValue("event"))
	h.Set(":event-type", eventstream.StringValue(kind))
	h.Set(":content-type", eventstream.StringValue("application/json"))
	if err := eventstream.NewEncoder().Encode(b, eventstream.Message{Headers: h, Payload: []byte(payload)}); err != nil {
		t.Fatal(err)
	}
}

func TestConverseStreamTerminalAndUnknownUsage(t *testing.T) {
	for _, tc := range []struct {
		name               string
		stop               bool
		meta               string
		hasUsage, breakCRC bool
		want               error
	}{
		{"complete", true, streamMetadata, true, false, nil},
		{"missing usage", true, `{"metrics":{"latencyMs":1}}`, false, false, nil},
		{"missing metadata", true, "", false, false, reckon.ErrIncomplete},
		{"missing stop", false, "", false, false, reckon.ErrIncomplete},
		{"premature metadata", false, streamMetadata, true, false, reckon.ErrIncomplete},
		{"corrupt frame", true, streamMetadata, false, true, wire.ErrProtocol},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			frame(t, &b, "messageStart", `{"role":"assistant"}`)
			frame(t, &b, "contentBlockDelta", `{"contentBlockIndex":0,"delta":{"text":"{\"count\":2}"}}`)
			frame(t, &b, "contentBlockStop", `{"contentBlockIndex":0}`)
			if tc.stop {
				frame(t, &b, "messageStop", `{"stopReason":"end_turn"}`)
			}
			if tc.meta != "" {
				frame(t, &b, "metadata", tc.meta)
			}
			raw := b.Bytes()
			if tc.breakCRC {
				raw[len(raw)-1] ^= 1
			}
			m, e := New(config(roundTrip(func(r *http.Request) (*http.Response, error) {
				if !strings.HasSuffix(r.URL.Path, "/converse-stream") {
					t.Error("wrong streaming operation")
				}
				return response(200, "application/vnd.amazon.eventstream", raw), nil
			})))
			if e != nil {
				t.Fatal(e)
			}
			var text strings.Builder
			v, e := reckon.Generate[answer](context.Background(), m, request(), reckon.Options{Stream: func(s string) error { text.WriteString(s); return nil }})
			if !errors.Is(e, tc.want) || text.String() != `{"count":2}` {
				t.Fatalf("response=%+v deltas=%q err=%v", v.Value, text.String(), e)
			}
			usage := v.Evidence.Attempts[0].Usage
			if tc.want == nil && v.Value.Count != 2 || tc.want != nil && v.Value != (answer{}) || (usage != nil) != tc.hasUsage || usage != nil && usage.Final != (tc.want == nil) {
				t.Fatalf("bad terminal evidence: value=%+v usage=%+v", v.Value, usage)
			}
		})
	}
}

const streamMetadata = `{"usage":{"inputTokens":9,"outputTokens":3,"totalTokens":12},"metrics":{"latencyMs":1}}`

func TestConverseStreamRejectsInterruptedTerminalFraming(t *testing.T) {
	var message, metadata bytes.Buffer
	frame(t, &message, "messageStart", `{"role":"assistant"}`)
	frame(t, &message, "contentBlockDelta", `{"contentBlockIndex":0,"delta":{"text":"{\"count\":2}"}}`)
	frame(t, &message, "contentBlockStop", `{"contentBlockIndex":0}`)
	frame(t, &message, "messageStop", `{"stopReason":"end_turn"}`)
	frame(t, &metadata, "metadata", streamMetadata)

	check := func(t *testing.T, raw []byte, interruptedHTTP, wantUsage bool) {
		t.Helper()
		sends := 0
		m, err := New(config(roundTrip(func(*http.Request) (*http.Response, error) {
			sends++
			res := response(200, "application/vnd.amazon.eventstream", raw)
			if interruptedHTTP {
				res.Body = io.NopCloser(io.MultiReader(res.Body, incompleteHTTPBody{}))
			}
			return res, nil
		})))
		if err != nil {
			t.Fatal(err)
		}
		budget, err := reckon.NewBudget(10, func(context.Context, reckon.Request) (int64, error) { return 10, nil })
		if err != nil {
			t.Fatal(err)
		}
		v, err := reckon.Generate[answer](context.Background(), m, request(), reckon.Options{Budget: budget, Stream: func(string) error { return nil }})
		a := v.Evidence.Attempts[0]
		if !errors.Is(err, wire.ErrProtocol) || v.Value != (answer{}) || sends != 1 || budget.Reserved() != 10 || a.Reserved != 10 || a.State != reckon.Incomplete || !a.Delivery.Acknowledged {
			t.Fatalf("interruption became usable or lost reservation: value=%+v sends=%d attempt=%+v err=%v", v.Value, sends, a, err)
		}
		if (a.Usage != nil) != wantUsage || wantUsage && (a.Usage.Final || a.Usage.Input == nil || *a.Usage.Input != 9 || a.Usage.Output == nil || *a.Usage.Output != 3) {
			t.Fatalf("incorrect usage evidence: %+v", a.Usage)
		}
	}
	t.Run("every partial metadata boundary", func(t *testing.T) {
		for n := 1; n < metadata.Len(); n++ {
			t.Run(strconv.Itoa(n), func(t *testing.T) {
				check(t, append(bytes.Clone(message.Bytes()), metadata.Bytes()[:n]...), false, false)
			})
		}
	})
	terminal := append(bytes.Clone(message.Bytes()), metadata.Bytes()...)
	t.Run("partial frame after terminal metadata", func(t *testing.T) {
		check(t, append(bytes.Clone(terminal), metadata.Bytes()[:1]...), false, true)
	})
	t.Run("duplicate metadata after terminal", func(t *testing.T) {
		check(t, append(bytes.Clone(terminal), metadata.Bytes()...), false, true)
	})
	t.Run("HTTP read failure at frame boundary", func(t *testing.T) {
		check(t, terminal, true, true)
	})
}

type incompleteHTTPBody struct{}

func (incompleteHTTPBody) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestProtectedBedrockAdmitsSignedBodyBeforeTransport(t *testing.T) {
	// Replace the receiver inside this package's test only. The real SDK,
	// serialization, signer, and protected admission boundary still run.
	c := config(nil)
	c.Model = "arn:aws:bedrock:us-west-2::foundation-model/amazon.fixture-v1:0"
	m, err := newClient(c, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	attempted := 0
	var approved string
	m.sdk.Options().HTTPClient.(*transport).next.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		attempted++
		b, e := io.ReadAll(r.Body)
		if e != nil {
			t.Fatal(e)
		}
		if string(b) != approved || r.Header.Get("Authorization") == "" {
			t.Error("sent bytes do not match the approved signed operation")
		}
		return response(200, "application/json", []byte(success)), nil
	})
	o := reckon.ProtectedOptions{Account: c.Account, Purpose: "offline only", RequestBytes: 4096, ResponseBytes: 4096, MaxOutputTokens: 128, Timeout: time.Second}
	o.Authorize = func(_ context.Context, d reckon.Disclosure) (reckon.DisclosureDecision, error) {
		if d.Route != m.route || d.Purpose != o.Purpose || strings.Contains(d.Body, c.Credentials.SecretAccessKey) {
			t.Error("wrong disclosure or credential surfaced")
		}
		approved = d.Body
		return reckon.DisclosureDecision{Admission: reckon.AdmissionAllowed}, nil
	}
	p, e := reckon.BindProtected(protect.AdapterKey(), m, m.route, o)
	if e != nil {
		t.Fatal(e)
	}
	v, e := reckon.Generate[answer](context.Background(), p, request(), reckon.Options{Capture: true})
	if e != nil || v.Value.Count != 2 || attempted != 1 || !v.Evidence.Attempts[0].Protected.Acknowledged || v.Evidence.Attempts[0].Context != nil {
		t.Fatalf("wrong protected execution: %v %+v", e, v.Evidence)
	}
	m.sdk.Options().HTTPClient.(*transport).next.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		attempted++
		res := response(400, "application/json", []byte(`{"message":"synthetic private content"}`))
		res.Header.Set("X-Amzn-Errortype", "ValidationException")
		return res, nil
	})
	v, e = reckon.Generate[answer](context.Background(), p, request(), reckon.Options{Capture: true})
	var rejection *ProviderError
	if !errors.As(e, &rejection) || rejection.Class != "ValidationException" || strings.Contains(e.Error(), "private content") || attempted != 2 ||
		v.Value != (answer{}) || v.Evidence.Attempts[0].RequestID != "fixture-request" || v.Evidence.Attempts[0].Text != nil {
		t.Fatalf("wrong protected rejection: %v %+v", e, v.Evidence)
	}
	leaseExpires := time.Unix(1, 0)
	o.Authorize = func(context.Context, reckon.Disclosure) (reckon.DisclosureDecision, error) {
		if !time.Now().Before(leaseExpires) {
			return reckon.DisclosureDecision{Admission: reckon.AdmissionDenied}, nil
		}
		return reckon.DisclosureDecision{Admission: reckon.AdmissionAllowed}, nil
	}
	p, e = reckon.BindProtected(protect.AdapterKey(), m, m.route, o)
	if e != nil {
		t.Fatal(e)
	}
	v, e = reckon.Generate[answer](context.Background(), p, request(), reckon.Options{})
	if !errors.Is(e, reckon.ErrDisclosure) || attempted != 2 || v.Evidence.Attempts[0].Dispatch != reckon.NotDispatched {
		t.Fatalf("denied operation was not local: %v %+v", e, v.Evidence)
	}
	c.Model = "us.amazon.fixture-v1:0"
	if _, e = NewProtected(c, o, nil); !errors.Is(e, reckon.ErrProtection) {
		t.Fatalf("protected profile not rejected: %v", e)
	}
}
