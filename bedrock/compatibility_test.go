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
	"github.com/aws/smithy-go"
)

func TestRegionalGPTOSS20BRequiresDefaultReasoning(t *testing.T) {
	for _, id := range []string{"openai.gpt-oss-20b-1:0", "arn:aws:bedrock:us-east-2::foundation-model/openai.gpt-oss-20b-1:0"} {
		t.Run(id, func(t *testing.T) {
			sends := 0
			c := config(roundTrip(func(r *http.Request) (*http.Response, error) {
				sends++
				var body struct {
					OutputConfig struct {
						TextFormat struct{ Type string }
						Effort     *string
					}
					AdditionalModelRequestFields json.RawMessage
					InferenceConfig              struct{ MaxTokens int }
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if body.OutputConfig.TextFormat.Type != "json_schema" || body.OutputConfig.Effort != nil || body.AdditionalModelRequestFields != nil || body.InferenceConfig.MaxTokens != 4096 {
					t.Fatal("request must retain native schema and the explicit total output cap, but not send effort")
				}
				if strings.HasSuffix(r.URL.Path, "/converse-stream") {
					var b bytes.Buffer
					frame(t, &b, "messageStart", `{"role":"assistant"}`)
					frame(t, &b, "contentBlockDelta", `{"contentBlockIndex":0,"delta":{"text":"{\"count\":2}"}}`)
					frame(t, &b, "contentBlockStop", `{"contentBlockIndex":0}`)
					frame(t, &b, "messageStop", `{"stopReason":"end_turn"}`)
					frame(t, &b, "metadata", streamMetadata)
					return response(200, "application/vnd.amazon.eventstream", b.Bytes()), nil
				}
				return response(200, "application/json", []byte(success)), nil
			}))
			c.Region, c.Model, c.ReasoningEffort = "us-east-2", id, "low"
			if m, err := New(c); m != nil || !errors.Is(err, ErrConfiguration) || sends != 0 {
				t.Fatalf("explicit unsupported effort admitted: sends=%d err=%v", sends, err)
			}
			c.ReasoningEffort = ""
			m, err := New(c)
			if err != nil {
				t.Fatal(err)
			}
			r := request()
			r.MaxOutputTokens = 4096
			for _, emit := range []reckon.Emit{nil, func(string) error { return nil }} {
				v, err := reckon.Generate[answer](context.Background(), m, r, reckon.Options{Stream: emit})
				if err != nil || v.Value.Count != 2 || !v.Evidence.Attempts[0].Usage.Final {
					t.Fatalf("default route failed: value=%+v err=%v", v.Value, err)
				}
			}
			if sends != 2 {
				t.Fatalf("sent %d requests, want two", sends)
			}
		})
	}
}

func TestHTTPRejectionsRetainOnlySafeClassAndRequestID(t *testing.T) {
	const privateText = "fixture private error detail"
	for _, tc := range []struct {
		name, code, wantClass, wantID string
		ids                           []string
	}{
		{"modeled", "ValidationException", "ValidationException", "fixture-request-17", []string{"fixture-request-17"}},
		{"unknown class", "FixtureUnknownError", "", "fixture-request-18", []string{"fixture-request-18"}},
		{"unsafe id", "ValidationException", "ValidationException", "", []string{privateText}},
		{"ambiguous id", "ValidationException", "ValidationException", "", []string{"fixture-1", "fixture-2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sends := 0
			m, err := New(config(roundTrip(func(r *http.Request) (*http.Response, error) {
				sends++
				_, _ = io.Copy(io.Discard, r.Body)
				res := response(400, "application/json", []byte(`{"message":"`+privateText+`"}`))
				res.Header.Set("X-Amzn-Errortype", tc.code)
				res.Header["X-Amzn-Requestid"] = tc.ids
				return res, nil
			})))
			if err != nil {
				t.Fatal(err)
			}
			for _, emit := range []reckon.Emit{nil, func(string) error { t.Error("HTTP rejection emitted text"); return nil }} {
				v, err := reckon.Generate[answer](context.Background(), m, request(), reckon.Options{Stream: emit})
				var status *reckon.HTTPError
				var classified *ProviderError
				var sdkError smithy.APIError
				if !errors.As(err, &status) || status.Status != 400 || errors.As(err, &sdkError) || strings.Contains(err.Error(), privateText) || strings.Contains(err.Error(), "FixtureUnknownError") {
					t.Fatalf("unexpected error: %v", err)
				}
				if errors.As(err, &classified) != (tc.wantClass != "") || classified != nil && (classified.Class != tc.wantClass || classified.Status != 400) {
					t.Fatalf("unexpected classification: %v", classified)
				}
				a := v.Evidence.Attempts[0]
				if a.RequestID != tc.wantID || !a.Delivery.Acknowledged || a.Delivery.HTTPStatus != 400 || a.Usage != nil || v.Value != (answer{}) {
					t.Fatal("HTTP failure changed delivery, accounting or typed-result semantics")
				}
			}
			if sends != 2 {
				t.Fatalf("sent %d requests, want two", sends)
			}
		})
	}
}
