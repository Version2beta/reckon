package bedrock_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/bedrock"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
)

type localTransport struct {
	u    *url.URL
	next *http.Transport
}

func (l localTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	q := r.Clone(r.Context())
	q.URL.Scheme, q.URL.Host = l.u.Scheme, l.u.Host
	q.Host = ""
	return l.next.RoundTrip(q)
}
func TestIndependentBedrockHTTPAndSDKTermination(t *testing.T) {
	frame := func(kind, payload string) []byte {
		var b bytes.Buffer
		var h eventstream.Headers
		h.Set(":message-type", eventstream.StringValue("event"))
		h.Set(":event-type", eventstream.StringValue(kind))
		h.Set(":content-type", eventstream.StringValue("application/json"))
		if err := eventstream.NewEncoder().Encode(&b, eventstream.Message{Headers: h, Payload: []byte(payload)}); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	join := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	start := frame("messageStart", `{"role":"assistant"}`)
	delta := frame("contentBlockDelta", `{"contentBlockIndex":0,"delta":{"text":"{\"n\":2}"}}`)
	block := frame("contentBlockStop", `{"contentBlockIndex":0}`)
	stop := frame("messageStop", `{"stopReason":"end_turn"}`)
	usageJSON := `{"usage":{"inputTokens":7,"outputTokens":2,"totalTokens":9},"metrics":{"latencyMs":1}}`
	metadata := frame("metadata", usageJSON)
	payloadStart := 12 + int(binary.BigEndian.Uint32(metadata[4:8]))
	msg := join(start, delta, block, stop)
	good := join(msg, metadata)
	for _, tc := range []struct {
		name         string
		frames       []byte
		breakingHTTP bool
		success      bool
		usage        string
	}{
		{"clean chunked termination", good, false, true, "final"},
		{"clean no counters", join(msg, frame("metadata", `{"metrics":{"latencyMs":1}}`)), false, true, "unknown"},
		{"clean HTTP but no metadata", msg, false, false, "unknown"},
		{"partial metadata length", join(msg, metadata[:1]), false, false, "unknown"},
		{"partial metadata prelude CRC", join(msg, metadata[:10]), false, false, "unknown"},
		{"partial metadata payload", join(msg, metadata[:payloadStart+1]), false, false, "unknown"},
		{"partial metadata message CRC", join(msg, metadata[:len(metadata)-1]), false, false, "unknown"},
		{"partial prelude after valid metadata", join(good, metadata[:4]), false, false, "nonfinal"},
		{"missing terminating HTTP chunk after valid metadata", good, true, false, "nonfinal"},
		{"duplicate terminal metadata", join(good, metadata), false, false, "nonfinal"},
		{"extra ordinary event after metadata", join(good, start), false, false, "nonfinal"},
		{"metadata before stop", join(start, delta, block, metadata, stop), false, false, "nonfinal"},
		{"unclosed block", join(start, delta, stop, metadata), false, false, "nonfinal"},
		{"CRC-valid empty terminal metadata payload", join(msg, frame("metadata", "")), false, false, "unknown"},
		{"terminal metadata with legal trailing whitespace", join(msg, frame("metadata", usageJSON+" \t\n")), false, true, "final"},
		{"CRC-valid terminal metadata with trailing JSON", join(msg, frame("metadata", usageJSON+` {}`)), false, false, "unknown"},
		{"CRC-valid messageStop with trailing JSON", join(start, delta, block, frame("messageStop", `{"stopReason":"end_turn"} {}`), metadata), false, false, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sent.Add(1)
				conn, b, e := w.(http.Hijacker).Hijack()
				if e != nil {
					t.Error(e)
					return
				}
				defer conn.Close()
				fmt.Fprintf(b, "HTTP/1.1 200 OK\r\nContent-Type: application/vnd.amazon.eventstream\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n%x\r\n", len(tc.frames))
				b.Write(tc.frames)
				b.WriteString("\r\n")
				if !tc.breakingHTTP {
					b.WriteString("0\r\n\r\n")
				}
				if err := b.Flush(); err != nil {
					t.Error(err)
				}
			}))
			defer srv.Close()
			u, _ := url.Parse(srv.URL)
			tr := &http.Transport{DisableKeepAlives: true}
			m, e := bedrock.New(bedrock.Config{Region: "us-west-2", Model: "amazon.fixture-v1:0", Account: "offline", Credentials: aws.Credentials{AccessKeyID: "fixture-id", SecretAccessKey: "fixture"}, StructuredOutput: true, Timeout: time.Second, Transport: localTransport{u, tr}})
			if e != nil {
				t.Fatal(e)
			}
			req := reckon.Request{Context: "synthetic", MaxOutputTokens: 32, Schema: json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"],"additionalProperties":false}`)}
			b, _ := reckon.NewBudget(7, func(context.Context, reckon.Request) (int64, error) { return 7, nil })
			type answer struct {
				N int `json:"n"`
			}
			v, e := reckon.Generate[answer](context.Background(), m, req, reckon.Options{Budget: b, Stream: func(string) error { return nil }})
			a := v.Evidence.Attempts[0]
			use := "unknown"
			if a.Usage != nil {
				if a.Usage.Input == nil || *a.Usage.Input != 7 || a.Usage.Output == nil || *a.Usage.Output != 2 {
					t.Errorf("wrong observed counters: %+v", a.Usage)
				}
				use = "nonfinal"
				if a.Usage.Final {
					use = "final"
				}
			}
			if tc.success != (e == nil) || tc.success != (v.Value.N == 2) || use != tc.usage || sent.Load() != 1 || !a.Delivery.Acknowledged || b.Reserved() != 7 {
				t.Fatalf("value=%+v err=%v usage=%s sends=%d attempt=%+v", v.Value, e, use, sent.Load(), a)
			}
		})
	}
}
