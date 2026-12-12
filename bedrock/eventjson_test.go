package bedrock

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/internal/wire"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
)

func TestEventHeaderSectionEndsOnlyAtAHeaderBoundary(t *testing.T) {
	values := []eventstream.Value{
		eventstream.BoolValue(true), eventstream.BoolValue(false),
		eventstream.Int8Value(1), eventstream.Int16Value(2), eventstream.Int32Value(3), eventstream.Int64Value(4),
		eventstream.BytesValue{1, 2}, eventstream.StringValue("synthetic"), eventstream.UUIDValue{1},
	}
	if !completeEventHeaders(nil) {
		t.Fatal("empty section is valid")
	}
	for _, value := range values {
		var buf bytes.Buffer
		h := eventstream.Headers{{Name: "test", Value: value}}
		if err := eventstream.EncodeHeaders(&buf, h); err != nil {
			t.Fatal(err)
		}
		encoded := buf.Bytes()
		if !completeEventHeaders(encoded) {
			t.Fatalf("rejected complete %T header", value)
		}
		for i := 1; i < len(encoded); i++ {
			if completeEventHeaders(encoded[:i]) {
				t.Fatalf("accepted incomplete %T header at byte %d", value, i)
			}
		}
		if completeEventHeaders(bytes.Repeat(encoded, 2)) {
			t.Fatalf("accepted repeated %T header name", value)
		}
	}
}

func TestConverseStreamCancellationStopsFurtherText(t *testing.T) {
	var b bytes.Buffer
	frame(t, &b, "messageStart", `{"role":"assistant"}`)
	frame(t, &b, "contentBlockDelta", `{"contentBlockIndex":0,"delta":{"text":"{\"count\":"}}`)
	frame(t, &b, "contentBlockDelta", `{"contentBlockIndex":0,"delta":{"text":"2}"}}`)
	frame(t, &b, "contentBlockStop", `{"contentBlockIndex":0}`)
	frame(t, &b, "messageStop", `{"stopReason":"end_turn"}`)
	frame(t, &b, "metadata", streamMetadata)
	m, err := New(config(roundTrip(func(*http.Request) (*http.Response, error) {
		return response(200, "application/vnd.amazon.eventstream", b.Bytes()), nil
	})))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	callbacks := 0
	res, err := reckon.Generate[answer](ctx, m, request(), reckon.Options{Stream: func(string) error {
		callbacks++
		cancel()
		return nil
	}})
	if !errors.Is(err, context.Canceled) || callbacks != 1 || res.Value != (answer{}) || len(res.Evidence.Attempts) != 1 {
		t.Fatalf("value=%+v callbacks=%d attempts=%d err=%v", res.Value, callbacks, len(res.Evidence.Attempts), err)
	}
	a := res.Evidence.Attempts[0]
	if a.State != reckon.Incomplete || a.Usage != nil || a.Delivery == nil || !a.Delivery.Acknowledged {
		t.Fatalf("wrong cancellation evidence: %+v", a)
	}
}

func TestConverseStreamRequiresOneCompleteJSONDocumentPerEvent(t *testing.T) {
	type event struct{ name, payload string }
	start := event{"messageStart", `{"role":"assistant"}`}
	delta := event{"contentBlockDelta", `{"contentBlockIndex":0,"delta":{"text":"{\"count\":2}"}}`}
	closeBlock := event{"contentBlockStop", `{"contentBlockIndex":0}`}
	stop := event{"messageStop", `{"stopReason":"end_turn"}`}
	meta := event{"metadata", streamMetadata}
	valid := []event{start, delta, closeBlock, stop, meta}

	for _, tc := range []struct {
		name          string
		events        []event
		want          error
		observedUsage bool
		observedText  bool
	}{
		{"legal trailing whitespace", []event{start, delta, closeBlock, {stop.name, stop.payload + " \t\r\n"}, {meta.name, meta.payload + "\n"}}, nil, true, true},
		{"second value in messageStop", []event{start, delta, closeBlock, {stop.name, stop.payload + ` {}`}, meta}, wire.ErrProtocol, false, true},
		{"second value in metadata", []event{start, delta, closeBlock, stop, {meta.name, meta.payload + ` {}`}}, wire.ErrProtocol, false, true},
		{"malformed suffix in metadata", []event{start, delta, closeBlock, stop, {meta.name, meta.payload + ` junk`}}, wire.ErrProtocol, false, true},
		{"incomplete metadata", []event{start, delta, closeBlock, stop, {meta.name, meta.payload[:len(meta.payload)-1]}}, wire.ErrProtocol, false, true},
		{"invalid encoding in metadata", []event{start, delta, closeBlock, stop, {meta.name, `{"ignored":"` + "\xff" + `"}`}}, wire.ErrProtocol, false, true},
		{"malformed delta is not emitted", []event{start, {delta.name, delta.payload + ` []`}, closeBlock, stop, meta}, wire.ErrProtocol, false, false},
		{"malformed event after observed usage", append(append([]event(nil), valid...), event{meta.name, meta.payload + ` {`}), wire.ErrProtocol, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			for _, e := range tc.events {
				frame(t, &b, e.name, e.payload)
			}
			var text strings.Builder
			sends := 0
			m, e := New(config(roundTrip(func(*http.Request) (*http.Response, error) {
				sends++
				return response(200, "application/vnd.amazon.eventstream", b.Bytes()), nil
			})))
			if e != nil {
				t.Fatal(e)
			}
			budget, e := reckon.NewBudget(7, func(context.Context, reckon.Request) (int64, error) { return 7, nil })
			if e != nil {
				t.Fatal(e)
			}
			v, e := reckon.Generate[answer](context.Background(), m, request(), reckon.Options{Budget: budget, Stream: func(s string) error { text.WriteString(s); return nil }})
			a := v.Evidence.Attempts[0]
			if !errors.Is(e, tc.want) || (tc.want == nil && v.Value.Count != 2) || (tc.want != nil && (v.Value != (answer{}) || a.State != reckon.Incomplete)) ||
				(a.Usage != nil) != tc.observedUsage || a.Usage != nil && (a.Usage.Final != (tc.want == nil) || a.Usage.Input == nil || *a.Usage.Input != 9 || a.Usage.Output == nil || *a.Usage.Output != 3) ||
				sends != 1 || !a.Delivery.Acknowledged || budget.Reserved() != 7 || a.Reserved != 7 {
				t.Fatalf("value=%+v attempt=%+v sends=%d err=%v", v.Value, a, sends, e)
			}
			wantText := ""
			if tc.observedText {
				wantText = `{"count":2}`
			}
			if text.String() != wantText {
				t.Fatalf("observed text %q, want %q", text.String(), wantText)
			}
		})
	}
}

func TestConverseStreamValidatesExceptionJSONWithoutRequiringHeaderOnlyErrorBody(t *testing.T) {
	for _, tc := range []struct {
		name, payload string
		headerOnly    bool
		want          error
	}{
		{"modeled exception without content-type", `{"message":"synthetic error"}` + "\n", false, ErrStreamThrottled},
		{"malformed modeled exception without content-type", `{"message":"synthetic error"} {}`, false, wire.ErrProtocol},
		{"header-only error", "", true, ErrStreamThrottled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			frame(t, &b, "messageStart", `{"role":"assistant"}`)
			frame(t, &b, "metadata", streamMetadata)
			var h eventstream.Headers
			if tc.headerOnly {
				h.Set(":message-type", eventstream.StringValue("error"))
				h.Set(":error-code", eventstream.StringValue("ThrottlingException"))
			} else {
				h.Set(":message-type", eventstream.StringValue("exception"))
				h.Set(":exception-type", eventstream.StringValue("throttlingException"))
			}
			if err := eventstream.NewEncoder().Encode(&b, eventstream.Message{Headers: h, Payload: []byte(tc.payload)}); err != nil {
				t.Fatal(err)
			}
			m, e := New(config(roundTrip(func(*http.Request) (*http.Response, error) {
				return response(200, "application/vnd.amazon.eventstream", b.Bytes()), nil
			})))
			if e != nil {
				t.Fatal(e)
			}
			v, e := reckon.Generate[answer](context.Background(), m, request(), reckon.Options{Stream: func(string) error { return nil }})
			a := v.Evidence.Attempts[0]
			if !errors.Is(e, tc.want) || strings.Contains(e.Error(), "synthetic error") || a.Usage == nil || a.Usage.Final || a.Usage.Input == nil || *a.Usage.Input != 9 || v.Value != (answer{}) {
				t.Fatalf("wrong error boundary: value=%+v attempt=%+v err=%v", v.Value, a, e)
			}
		})
	}
}
