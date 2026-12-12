package bedrock

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Version2beta/reckon"
	"github.com/aws/aws-sdk-go-v2/aws"
)

func TestIndependentNextBedrockWireAndAmbiguousDelivery(t *testing.T) {
	const model = "arn:aws:bedrock:us-east-2::foundation-model/openai.gpt-oss-20b-1:0"
	const shape = `{"type":"object","properties":{"count":{"type":"integer"}},"required":["count"],"additionalProperties":false}`
	const instructions = "Count the synthetic page names in the context. Return the count as JSON, with no explanation."
	const synthetic = "Red Kite\nBlue Moon"
	const bound = int64(131072*70 + 16384*300)
	var sends atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends.Add(1)
		b, e := io.ReadAll(r.Body)
		if e != nil {
			t.Error(e)
		}
		var got map[string]any
		e = json.Unmarshal(b, &got)
		want := map[string]any{
			"inferenceConfig": map[string]any{"maxTokens": float64(4096)},
			"messages":        []any{map[string]any{"role": "user", "content": []any{map[string]any{"text": synthetic}}}},
			"system":          []any{map[string]any{"text": instructions}},
			"serviceTier":     map[string]any{"type": "default"},
			"outputConfig":    map[string]any{"textFormat": map[string]any{"type": "json_schema", "structure": map[string]any{"jsonSchema": map[string]any{"name": "result", "schema": shape}}}},
		}
		if e != nil || !reflect.DeepEqual(got, want) || r.URL.Path != "/model/"+model+"/converse" || r.Method != "POST" {
			t.Errorf("unexpected wire shape: path=%q method=%q body=%s", r.URL.Path, r.Method, b)
		}
		conn, _, e := w.(http.Hijacker).Hijack()
		if e != nil {
			t.Error(e)
			return
		}
		conn.Close()
	}))
	defer srv.Close()
	u, e := url.Parse(srv.URL)
	if e != nil {
		t.Fatal(e)
	}
	tr := &http.Transport{DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	c, e := New(Config{Region: "us-east-2", Model: model, Account: "synthetic", Credentials: aws.Credentials{AccessKeyID: "fixture", SecretAccessKey: "fixture-only"}, StructuredOutput: true, RequestBytes: 4096, ResponseBytes: 262144, Timeout: time.Second, Transport: reviewRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "bedrock-runtime.us-east-2.amazonaws.com" || r.URL.Scheme != "https" {
			t.Error("generated route not pinned to Ohio HTTPS")
		}
		next := r.Clone(r.Context())
		next.URL.Scheme, next.URL.Host = u.Scheme, u.Host
		next.Host = ""
		return tr.RoundTrip(next)
	})})
	if e != nil {
		t.Fatal(e)
	}
	b, e := reckon.NewBudget(bound, func(context.Context, reckon.Request) (int64, error) { return bound, nil })
	if e != nil {
		t.Fatal(e)
	}
	type answer struct {
		Count int `json:"count"`
	}
	v, e := reckon.Generate[answer](context.Background(), c, reckon.Request{Context: synthetic, Instructions: instructions, Schema: json.RawMessage(shape), MaxOutputTokens: 4096}, reckon.Options{Budget: b})
	a := v.Evidence.Attempts[0]
	var d *Diagnostic
	if !errors.As(e, &d) || d.Kind != ExecutionUncertain || sends.Load() != 1 || v.Value.Count != 0 || a.Usage != nil || a.Estimated != nil || b.Reserved() != bound || a.Reserved != bound || !a.Delivery.Written || a.Delivery.Acknowledged {
		t.Errorf("value=%+v error=%v sends=%d evidence=%+v delivery=%+v", v.Value, e, sends.Load(), a, a.Delivery)
	}
}
