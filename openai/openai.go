// Package openai implements the OpenAI Responses API with explicit API-key
// authentication and stateless replay (store=false).
package openai

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/internal/protect"
	"github.com/Version2beta/reckon/internal/wire"
)

type Config struct {
	APIKey, Model   string
	ReasoningEffort string            // Empty omits reasoning configuration.
	Transport       http.RoundTripper // Optional trusted transport; no proxy by default.
}

type Client struct {
	http                 *wire.Client
	model, effort, route string
}

const endpoint = "https://api.openai.com/v1/responses"

func New(c Config) (*Client, error) {
	if strings.TrimSpace(c.Model) != c.Model || c.Model == "" {
		return nil, errors.New("choose an OpenAI model")
	}
	tr, e := wire.New(endpoint, c.APIKey, false, c.Transport)
	if e != nil {
		return nil, e
	}
	return &Client{http: tr, model: c.Model, effort: c.ReasoningEffort, route: "openai:" + rand.Text()}, nil
}

// NewProtected binds the direct Responses route to exact-payload admission.
// A non-nil fixture is for offline tests with explicitly scoped credentials.
func NewProtected(c Config, o reckon.ProtectedOptions, fixture *reckon.ProviderFixture) (*reckon.ProtectedModel, error) {
	if c.Transport != nil || strings.TrimSpace(c.Model) != c.Model || c.Model == "" {
		return nil, reckon.ErrProtection
	}
	tr, destination, err := wire.NewProtected(endpoint, c.APIKey, false, fixture)
	if err != nil {
		return nil, err
	}
	m := &Client{http: tr, model: c.Model, effort: c.ReasoningEffort}
	return reckon.BindProtected(protect.AdapterKey(), m, reckon.ProviderRoute{Provider: "openai", Endpoint: destination,
		Model: c.Model, Reasoning: c.ReasoningEffort, Account: o.Account, Fixture: fixture != nil}, o)
}

type envelope struct {
	Status, Model string
	Output        []json.RawMessage
	Usage         *struct {
		Input        *int64 `json:"input_tokens"`
		Output       *int64 `json:"output_tokens"`
		InputDetails struct {
			Cached  *int64 `json:"cached_tokens"`
			Written *int64 `json:"cache_write_tokens"`
		} `json:"input_tokens_details"`
		OutputDetails struct {
			Reasoning *int64 `json:"reasoning_tokens"`
		} `json:"output_tokens_details"`
	}
}

func usage(e envelope, terminal bool) *reckon.Usage {
	if e.Usage == nil {
		return nil
	}
	u := e.Usage
	return wire.Usage(reckon.Usage{Input: u.Input, Output: u.Output, CacheRead: u.InputDetails.Cached, CacheWrite: u.InputDetails.Written, Reasoning: u.OutputDetails.Reasoning, Final: terminal})
}

func (c *Client) Invoke(ctx context.Context, r reckon.Request, emit reckon.Emit) (reckon.Response, error) {
	var out reckon.Response
	if err := r.Validate(); err != nil {
		return out, wire.NotSent(err.Error())
	}
	input, err := wire.History(r, c.route)
	if err != nil {
		return out, err
	}
	for _, result := range r.ToolResults {
		input = append(input, wire.Raw(map[string]any{"type": "function_call_output", "call_id": result.ID, "output": wire.ResultText(result)}))
	}
	if len(r.ToolResults) == 0 || r.Context != "" {
		input = append(input, wire.Raw(map[string]any{"role": "user", "content": r.Context}))
	}
	body := map[string]any{
		"model": c.model, "input": input, "max_output_tokens": r.MaxOutputTokens, "store": false, "stream": emit != nil, "service_tier": "default",
	}
	if r.Instructions != "" {
		body["instructions"] = r.Instructions
	}
	if c.effort != "" {
		body["reasoning"] = map[string]string{"effort": c.effort}
	}
	// Encrypted reasoning is requested only on the legacy replay-capable path.
	if !c.http.Protected() {
		body["include"] = []string{"reasoning.encrypted_content"}
	}
	if len(r.Schema) > 0 {
		body["text"] = map[string]any{"format": map[string]any{"type": "json_schema", "name": "result", "schema": r.Schema, "strict": true}}
	}
	if len(r.Tools) > 0 {
		tools := make([]map[string]any, 0, len(r.Tools))
		for _, tool := range r.Tools {
			tools = append(tools, map[string]any{"type": "function", "name": tool.Name, "description": tool.Description, "parameters": tool.Schema, "strict": true})
		}
		body["tools"] = tools
	}
	b, id, err := c.http.Post(ctx, body, emit != nil)
	out.RequestID = id
	if err != nil {
		return out, err
	}
	defer b.Close()
	var e envelope
	if emit == nil {
		err = wire.ReadJSON(ctx, b, &e)
	} else {
		var partial strings.Builder
		err = wire.SSE(ctx, b, func(data []byte) (bool, error) {
			var event struct {
				Type, Delta string
				Response    *envelope
			}
			if err := wire.Unmarshal(data, &event); err != nil {
				return false, err
			}
			if event.Response != nil {
				e = *event.Response
			}
			switch event.Type {
			case "response.output_text.delta":
				partial.WriteString(event.Delta)
				return false, emit(event.Delta)
			case "response.completed", "response.incomplete", "response.failed":
				if event.Response == nil || event.Type != "response."+e.Status {
					return true, wire.ErrProtocol
				}
				return true, nil
			case "error":
				return true, wire.ErrProtocol
			default:
				return false, nil
			}
		})
		out.Text = partial.String()
	}
	out.Model, out.Usage = e.Model, usage(e, err == nil && (e.Status == "completed" || e.Status == "incomplete" || e.Status == "failed"))
	if err != nil {
		out.State = reckon.Incomplete
		return out, err
	}
	return c.finish(out, e, input)
}

func (c *Client) finish(out reckon.Response, e envelope, input []json.RawMessage) (reckon.Response, error) {
	if e.Status != "completed" && e.Status != "incomplete" && e.Status != "failed" {
		return out, wire.ErrProtocol
	}
	var text strings.Builder
	var calls []reckon.ToolCall
	refused := false
	for _, raw := range e.Output {
		var item struct {
			Type, Phase, Status, Name, Arguments string
			CallID                               string `json:"call_id"`
			Content                              []struct{ Type, Text string }
		}
		if err := wire.Unmarshal(raw, &item); err != nil {
			return out, err
		}
		switch item.Type {
		case "message":
			if e.Status == "completed" && item.Status != "" && item.Status != "completed" {
				return out, wire.ErrProtocol
			}
			for _, part := range item.Content {
				switch part.Type {
				case "refusal":
					refused = true
				case "output_text":
					if item.Phase != "commentary" {
						text.WriteString(part.Text)
					}
				default:
					return out, wire.ErrProtocol
				}
			}
		case "function_call":
			if e.Status == "completed" && item.Status != "" && item.Status != "completed" {
				return out, wire.ErrProtocol
			}
			calls = append(calls, reckon.ToolCall{ID: item.CallID, Name: item.Name, Arguments: json.RawMessage(item.Arguments)})
		case "reasoning": // Retained only for explicit continuation.
		default:
			return out, wire.ErrProtocol
		}
	}
	if text.Len() != 0 || e.Status == "completed" {
		out.Text = text.String()
	}
	switch {
	case e.Status == "failed":
		out.State = reckon.Incomplete
		return out, wire.ErrProtocol
	case e.Status == "incomplete":
		out.State = reckon.Incomplete
	case refused:
		out.State = reckon.Refused
	case len(calls) > 0:
		if !wire.CheckCalls(calls) {
			return out, wire.ErrProtocol
		}
		out.State, out.Calls = reckon.NeedsTools, calls
	default:
		if len(e.Output) == 0 || text.Len() == 0 {
			return out, wire.ErrProtocol
		}
		out.State = reckon.Complete
	}
	if !c.http.Protected() && (out.State == reckon.NeedsTools || out.State == reckon.Complete) {
		out.Continuation = wire.Continue(c.route, input, e.Output, out.Calls)
	}
	return out, nil
}
