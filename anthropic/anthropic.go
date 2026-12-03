// Package anthropic implements the Anthropic Messages API using explicit API-key
// authentication and client-owned replay of message content.
package anthropic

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
	ThinkingBudget  int               // Manual budget for older models; zero leaves it unset.
	ReasoningEffort string            // Nonempty selects adaptive thinking with this effort.
	Transport       http.RoundTripper // Optional trusted transport; no proxy by default.
}

type Client struct {
	http                 *wire.Client
	model, route, effort string
	thinking             int
}

const endpoint = "https://api.anthropic.com/v1/messages"

func validate(c Config) error {
	if strings.TrimSpace(c.Model) != c.Model || c.Model == "" || c.ThinkingBudget < 0 {
		return errors.New("choose an Anthropic model and valid thinking budget")
	}
	if c.ThinkingBudget > 0 {
		if c.ReasoningEffort != "" {
			return errors.New("choose a manual thinking budget or adaptive reasoning effort, not both")
		}
		if c.ThinkingBudget < 1024 {
			return errors.New("Anthropic thinking budget must be at least 1024")
		}
	}
	return nil
}

func New(c Config) (*Client, error) {
	if err := validate(c); err != nil {
		return nil, err
	}
	tr, err := wire.New(endpoint, c.APIKey, true, c.Transport)
	if err != nil {
		return nil, err
	}
	return &Client{http: tr, model: c.Model, route: "anthropic:" + rand.Text(), thinking: c.ThinkingBudget, effort: c.ReasoningEffort}, nil
}

// NewProtected binds the direct Messages route to exact-payload admission.
// A non-nil fixture is for offline tests with explicitly scoped credentials.
func NewProtected(c Config, o reckon.ProtectedOptions, fixture *reckon.ProviderFixture) (*reckon.ProtectedModel, error) {
	if c.Transport != nil || validate(c) != nil {
		return nil, reckon.ErrProtection
	}
	tr, destination, err := wire.NewProtected(endpoint, c.APIKey, true, fixture)
	if err != nil {
		return nil, err
	}
	m := &Client{http: tr, model: c.Model, effort: c.ReasoningEffort, thinking: c.ThinkingBudget}
	return reckon.BindProtected(protect.AdapterKey(), m, reckon.ProviderRoute{Provider: "anthropic", Endpoint: destination,
		Model: c.Model, Reasoning: c.ReasoningEffort, ThinkingBudget: c.ThinkingBudget, Account: o.Account, Fixture: fixture != nil}, o)
}

type usageCounts struct {
	Input         *int64 `json:"input_tokens"`
	Output        *int64 `json:"output_tokens"`
	Read          *int64 `json:"cache_read_input_tokens"`
	Write         *int64 `json:"cache_creation_input_tokens"`
	OutputDetails struct {
		Thinking *int64 `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
}

func (u *usageCounts) merge(x *usageCounts) {
	if x == nil {
		return
	}
	if x.Input != nil {
		u.Input = x.Input
	}
	if x.Output != nil {
		u.Output = x.Output
	}
	if x.Read != nil {
		u.Read = x.Read
	}
	if x.Write != nil {
		u.Write = x.Write
	}
	if x.OutputDetails.Thinking != nil {
		u.OutputDetails.Thinking = x.OutputDetails.Thinking
	}
}
func (u *usageCounts) reported(terminal bool) *reckon.Usage {
	if u == nil {
		return nil
	}
	return wire.Usage(reckon.Usage{Input: u.Input, Output: u.Output, CacheRead: u.Read, CacheWrite: u.Write, Reasoning: u.OutputDetails.Thinking, Final: terminal})
}

type envelope struct {
	Model   string
	Stop    string `json:"stop_reason"`
	Content []json.RawMessage
	Usage   *usageCounts
}

func (c *Client) Invoke(ctx context.Context, r reckon.Request, emit reckon.Emit) (reckon.Response, error) {
	var out reckon.Response
	if err := r.Validate(); err != nil {
		return out, wire.NotSent(err.Error())
	}
	if c.thinking >= r.MaxOutputTokens {
		return out, wire.NotSent("thinking budget must be below maximum output tokens")
	}
	messages, err := wire.History(r, c.route)
	if err != nil {
		return out, err
	}
	var user []map[string]any
	for _, result := range r.ToolResults {
		user = append(user, map[string]any{"type": "tool_result", "tool_use_id": result.ID, "content": wire.ResultText(result), "is_error": result.Status != reckon.ToolOK})
	}
	if r.Context != "" {
		user = append(user, map[string]any{"type": "text", "text": r.Context})
	}
	if len(user) == 0 {
		return out, wire.NotSent("Anthropic needs context or tool results")
	}
	messages = append(messages, wire.Raw(map[string]any{"role": "user", "content": user}))
	body := map[string]any{"model": c.model, "max_tokens": r.MaxOutputTokens, "messages": messages, "stream": emit != nil}
	if r.Instructions != "" {
		body["system"] = r.Instructions
	}
	outputConfig := map[string]any{}
	if c.effort != "" {
		body["thinking"] = map[string]string{"type": "adaptive"}
		outputConfig["effort"] = c.effort
	} else if c.thinking > 0 {
		body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": c.thinking}
	}
	if len(r.Schema) > 0 {
		outputConfig["format"] = map[string]any{"type": "json_schema", "schema": r.Schema}
	}
	if len(outputConfig) > 0 {
		body["output_config"] = outputConfig
	}
	if len(r.Tools) > 0 {
		tools := make([]map[string]any, 0, len(r.Tools))
		for _, tool := range r.Tools {
			tools = append(tools, map[string]any{"name": tool.Name, "description": tool.Description, "input_schema": tool.Schema})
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
		out.Text, err = readStream(ctx, b, &e, emit)
	}
	out.Model, out.Usage = e.Model, e.Usage.reported(err == nil && e.Stop != "")
	if err != nil {
		out.State = reckon.Incomplete
		return out, err
	}
	return c.finish(out, e, messages)
}

func (c *Client) finish(out reckon.Response, e envelope, messages []json.RawMessage) (reckon.Response, error) {
	var text strings.Builder
	var calls []reckon.ToolCall
	for _, raw := range e.Content {
		var block struct {
			Type, Text, ID, Name string
			Input                json.RawMessage
		}
		if err := wire.Unmarshal(raw, &block); err != nil {
			return out, err
		}
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "tool_use":
			calls = append(calls, reckon.ToolCall{ID: block.ID, Name: block.Name, Arguments: block.Input})
		case "thinking", "redacted_thinking": // Replay only.
		default:
			return out, wire.ErrProtocol
		}
	}
	out.Text = text.String()
	switch e.Stop {
	case "end_turn":
		if len(calls) > 0 || text.Len() == 0 {
			return out, wire.ErrProtocol
		}
		out.State = reckon.Complete
	case "tool_use":
		if len(calls) == 0 || !wire.CheckCalls(calls) {
			return out, wire.ErrProtocol
		}
		out.State, out.Calls = reckon.NeedsTools, calls
	case "refusal":
		out.State = reckon.Refused
	case "max_tokens", "model_context_window_exceeded", "pause_turn":
		out.State = reckon.Incomplete
	default:
		return out, wire.ErrProtocol
	}
	if !c.http.Protected() && (out.State == reckon.NeedsTools || out.State == reckon.Complete) {
		assistant := wire.Raw(map[string]any{"role": "assistant", "content": e.Content})
		out.Continuation = wire.Continue(c.route, messages, []json.RawMessage{assistant}, out.Calls)
	}
	return out, nil
}
