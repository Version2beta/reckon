package bedrock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/internal/wire"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
)

const toolSchema = `{"type":"object","properties":{"id":{"type":"integer"}},"required":["id"],"additionalProperties":false}`

func TestConverseInvestigationPreservesLargeIntegerAndExplicitToolAuthorization(t *testing.T) {
	calls, runs := 0, 0
	c := config(roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		raw, e := io.ReadAll(r.Body)
		if e != nil {
			t.Fatal(e)
		}
		switch calls {
		case 1:
			if !bytes.Contains(raw, []byte(`"toolConfig":{"tools":[{"toolSpec"`)) {
				t.Error("explicit tool schema absent")
			}
			body := `{"output":{"message":{"role":"assistant","content":[{"toolUse":{"toolUseId":"call-1","name":"lookup","input":{"id":9007199254740993}}}]}},"stopReason":"tool_use"}`
			return response(200, "application/json", []byte(body)), nil
		case 2:
			if !bytes.Contains(raw, []byte(`"id":9007199254740993`)) || !bytes.Contains(raw, []byte(`"toolResult":{"content":[{"text":"fixture result"}],"toolUseId":"call-1"}`)) {
				t.Error("tool replay lost its exact integer or paired result")
			}
			return response(200, "application/json", []byte(success)), nil
		default:
			t.Fatal("unexpected request")
			return nil, errors.New("unexpected request")
		}
	}))
	m, e := New(c)
	if e != nil {
		t.Fatal(e)
	}
	tool := reckon.Tool{Spec: reckon.ToolSpec{Name: "lookup", Schema: json.RawMessage(toolSchema)}, Run: func(_ context.Context, raw json.RawMessage) (string, error) {
		runs++
		if string(raw) != `{"id":9007199254740993}` {
			return "", errors.New("incorrect lookup ID")
		}
		return "fixture result", nil
	}}
	v, e := reckon.Investigate[answer](context.Background(), m, request(), []reckon.Tool{tool}, func(_ context.Context, call reckon.ToolCall) bool {
		return call.Name == "lookup" && string(call.Arguments) == `{"id":9007199254740993}`
	}, reckon.Limits{Requests: 2, ToolCalls: 1}, reckon.Options{})
	if e != nil || v.Value.Count != 2 || runs != 1 || calls != 2 || len(v.Evidence.Tools) != 1 {
		t.Fatalf("bounded outcome wrong: %v calls=%d runs=%d evidence=%+v", e, calls, runs, v.Evidence)
	}
}

func TestSignedReasoningIsNotDroppedToPermitAToolEffect(t *testing.T) {
	m, e := New(config(roundTrip(func(*http.Request) (*http.Response, error) {
		body := `{"output":{"message":{"role":"assistant","content":[{"reasoningContent":{"reasoningText":{"text":"private reasoning","signature":"fixture"}}},{"toolUse":{"toolUseId":"call-1","name":"lookup","input":{"id":1}}}]}},"stopReason":"tool_use"}`
		return response(200, "application/json", []byte(body)), nil
	})))
	if e != nil {
		t.Fatal(e)
	}
	tool := reckon.Tool{Spec: reckon.ToolSpec{Name: "lookup", Schema: json.RawMessage(toolSchema)}, Run: func(context.Context, json.RawMessage) (string, error) {
		t.Error("tool executed without a usable continuation")
		return "", nil
	}}
	v, e := reckon.Investigate[answer](context.Background(), m, request(), []reckon.Tool{tool}, func(context.Context, reckon.ToolCall) bool { return true }, reckon.Limits{Requests: 2, ToolCalls: 1}, reckon.Options{})
	if !errors.Is(e, wire.ErrProtocol) || len(v.Evidence.Attempts) != 1 || len(v.Evidence.Tools) != 0 {
		t.Fatalf("reasoning/tool protocol not refused: %v %+v", e, v.Evidence)
	}
}

func TestStreamNeverExecutesToolFromProvisionalArguments(t *testing.T) {
	for _, completed := range []bool{true, false} {
		var b bytes.Buffer
		frame(t, &b, "messageStart", `{"role":"assistant"}`)
		frame(t, &b, "contentBlockStart", `{"contentBlockIndex":0,"start":{"toolUse":{"toolUseId":"call-1","name":"lookup"}}}`)
		frame(t, &b, "contentBlockDelta", `{"contentBlockIndex":0,"delta":{"toolUse":{"input":"{\"id\":1}"}}}`)
		frame(t, &b, "contentBlockStop", `{"contentBlockIndex":0}`)
		if completed {
			frame(t, &b, "messageStop", `{"stopReason":"tool_use"}`)
			frame(t, &b, "metadata", `{"metrics":{"latencyMs":1}}`)
		}
		m, e := New(config(roundTrip(func(*http.Request) (*http.Response, error) {
			return response(200, "application/vnd.amazon.eventstream", b.Bytes()), nil
		})))
		if e != nil {
			t.Fatal(e)
		}
		v, _, e := reckon.Execute(context.Background(), m, request(), reckon.Options{Stream: func(string) error { t.Error("tool data emitted as text"); return nil }})
		if completed {
			if e != nil || v.State != reckon.NeedsTools || v.Continuation == nil || len(v.Calls) != 1 || string(v.Calls[0].Arguments) != `{"id":1}` {
				t.Fatalf("terminal tool output invalid: %v %+v", e, v)
			}
		} else if !errors.Is(e, reckon.ErrIncomplete) || len(v.Calls) != 0 || v.Continuation != nil {
			t.Fatalf("partial tool became usable: %v %+v", e, v)
		}
	}
}

func TestStreamThrottlingKeepsHTTPAndStreamOutcomesDistinct(t *testing.T) {
	var b bytes.Buffer
	frame(t, &b, "messageStart", `{"role":"assistant"}`)
	frame(t, &b, "metadata", `{"usage":{"inputTokens":7,"outputTokens":1,"totalTokens":8}}`)
	h := eventstream.Headers{}
	h.Set(":message-type", eventstream.StringValue("exception"))
	h.Set(":exception-type", eventstream.StringValue("throttlingException"))
	h.Set(":content-type", eventstream.StringValue("application/json"))
	if err := eventstream.NewEncoder().Encode(&b, eventstream.Message{Headers: h, Payload: []byte(`{"message":"synthetic confidential text"}`)}); err != nil {
		t.Fatal(err)
	}
	sends := 0
	m, e := New(config(roundTrip(func(*http.Request) (*http.Response, error) {
		sends++
		return response(200, "application/vnd.amazon.eventstream", b.Bytes()), nil
	})))
	if e != nil {
		t.Fatal(e)
	}
	v, e := reckon.Generate[answer](context.Background(), m, request(), reckon.Options{Stream: func(string) error { return nil }})
	a := v.Evidence.Attempts[0]
	var rejection *ProviderError
	var httpErr *reckon.HTTPError
	if !errors.Is(e, ErrStreamThrottled) || !errors.As(e, &rejection) || rejection.Class != "ThrottlingException" || rejection.Status != 0 || errors.As(e, &httpErr) ||
		sends != 1 || a.RequestID != "fixture-request" || a.Delivery.HTTPStatus != 200 || a.Usage == nil || a.Usage.Final || strings.Contains(e.Error(), "confidential") {
		t.Fatalf("stream error lost its meaning: %v %+v", e, a)
	}
}
