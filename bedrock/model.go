package bedrock

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/internal/jsonvalue"
	"github.com/Version2beta/reckon/internal/protect"
	"github.com/Version2beta/reckon/internal/wire"
	"github.com/aws/aws-sdk-go-v2/aws"
	sdk "github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	smithydoc "github.com/aws/smithy-go/document"
	"github.com/aws/smithy-go/transport/http/protocol/restjson1"
)

// Retain only the text, client tool proposals and tool results this adapter
// can replay faithfully. Reasoning blocks are never exposed as answer text.
type message struct {
	Role   types.ConversationRole
	Blocks []block
}
type block struct {
	Text   *string
	Call   *reckon.ToolCall
	Result *reckon.ToolResult
	Hidden bool // Unsupported for replay, e.g. signed model reasoning.
}

func (c *Client) Invoke(ctx context.Context, r reckon.Request, emit reckon.Emit) (out reckon.Response, err error) {
	trace := &invocation{stream: emit != nil}
	defer func() {
		trace.delivery.Written = trace.written.Load()
		out.Delivery = &trace.delivery
		out.RequestID = trace.requestID
		// The route check uses the reported value internally, but an
		// arbitrary provider label must not enter public evidence.
		if !knownTier(out.ReportedTier) {
			out.ReportedTier = ""
		}
		if !trace.sent && err != nil {
			err = errors.Join(reckon.ErrNotSent, err)
		} else if err == wire.ErrProtocol {
			err = diagnostic(InvalidResponse, "", wire.ErrProtocol)
		}
	}()
	ctx, stop := context.WithTimeout(ctx, c.cfg.Timeout)
	defer stop()
	if err = ctx.Err(); err != nil {
		return out, err
	}
	if expired(c.cfg.Credentials) {
		return out, ErrCredentialsExpired
	}
	if r.Validate() != nil || r.MaxOutputTokens > math.MaxInt32 {
		return out, diagnostic(InvalidRequest, "", ErrConfiguration)
	}
	if directGPTOSS20B(c.cfg.Region, c.cfg.Model) && r.MaxOutputTokens > 16_384 {
		return out, diagnostic(IncompatibleModel, "", ErrConfiguration)
	}
	if int64(len(r.Context))+int64(len(r.Instructions))+int64(len(r.Schema)) > c.cfg.RequestBytes {
		return out, reckon.ErrWireLimit
	}
	history, input, err := c.request(r)
	if err != nil {
		return out, err
	}
	ctx = context.WithValue(ctx, invocationKey{}, trace)
	if emit != nil {
		sr := &sdk.ConverseStreamInput{ModelId: input.ModelId, Messages: input.Messages, System: input.System,
			InferenceConfig: input.InferenceConfig, ToolConfig: input.ToolConfig, OutputConfig: input.OutputConfig,
			AdditionalModelRequestFields: input.AdditionalModelRequestFields, ServiceTier: input.ServiceTier, ProjectIdentifier: input.ProjectIdentifier}
		resp, e := c.sdk.ConverseStream(ctx, sr, func(o *sdk.Options) {
			// The SDK's REST JSON event codec owns decode state. Use one
			// per stream while retaining the SDK's request and event shapes.
			o.Protocol = eventJSONProtocol{restjson1.New(nil)}
		})
		if e != nil {
			return out, attemptError(ctx, trace, e)
		}
		return c.readStream(ctx, history, resp.GetStream(), trace.body, emit)
	}
	resp, e := c.sdk.Converse(ctx, input)
	if e != nil {
		return out, attemptError(ctx, trace, e)
	}
	out.Usage = usage(resp.Usage, true)
	out.ReportedTier = tier(resp.ServiceTier)
	msg, ok := resp.Output.(*types.ConverseOutputMemberMessage)
	if !ok || msg.Value.Role != types.ConversationRoleAssistant {
		return out, wire.ErrProtocol
	}
	if e = ctx.Err(); e != nil {
		return out, e
	}
	content, e := received(msg.Value.Content)
	if e != nil {
		return out, e
	}
	return c.finish(ctx, out, history, content, resp.StopReason)
}

func (c *Client) request(r reckon.Request) ([]json.RawMessage, *sdk.ConverseInput, error) {
	if len(r.Schema) > 0 && !c.cfg.StructuredOutput {
		return nil, nil, diagnostic(UnsupportedParameter, "", ErrConfiguration)
	}
	history, err := wire.History(r, c.instance)
	if err != nil {
		return nil, nil, err
	}
	user := message{Role: types.ConversationRoleUser}
	for _, result := range r.ToolResults {
		v := result
		user.Blocks = append(user.Blocks, block{Result: &v})
	}
	if r.Context != "" {
		text := r.Context
		user.Blocks = append(user.Blocks, block{Text: &text})
	}
	if len(user.Blocks) == 0 {
		return nil, nil, diagnostic(InvalidRequest, "", ErrConfiguration)
	}
	history = append(history, wire.Raw(user))
	input := &sdk.ConverseInput{ModelId: aws.String(c.cfg.Model), InferenceConfig: &types.InferenceConfiguration{MaxTokens: aws.Int32(int32(r.MaxOutputTokens))},
		ServiceTier: &types.ServiceTier{Type: types.ServiceTierType(c.cfg.ServiceTier)}}
	if c.cfg.Project != "" {
		input.ProjectIdentifier = aws.String(c.cfg.Project)
	}
	var size int64
	for _, raw := range history {
		if int64(len(raw)) > c.cfg.RequestBytes-size {
			return nil, nil, reckon.ErrWireLimit
		}
		size += int64(len(raw))
		var m message
		if wire.Unmarshal(raw, &m) != nil {
			return nil, nil, wire.ErrProtocol
		}
		msg, e := sendable(m)
		if e != nil {
			return nil, nil, e
		}
		input.Messages = append(input.Messages, msg)
	}
	if r.Instructions != "" {
		input.System = []types.SystemContentBlock{&types.SystemContentBlockMemberText{Value: r.Instructions}}
	}
	if len(r.Schema) > 0 || c.cfg.ReasoningEffort != "" {
		input.OutputConfig = &types.OutputConfig{}
		if c.cfg.ReasoningEffort != "" {
			input.OutputConfig.Effort = aws.String(c.cfg.ReasoningEffort)
		}
		if len(r.Schema) > 0 {
			input.OutputConfig.TextFormat = &types.OutputFormat{Type: types.OutputFormatTypeJsonSchema,
				Structure: &types.OutputFormatStructureMemberJsonSchema{Value: types.JsonSchemaDefinition{Name: aws.String("result"), Schema: aws.String(string(r.Schema))}}}
		}
	}
	if c.cfg.ClaudeAdaptiveThinking {
		input.AdditionalModelRequestFields = document.NewLazyDocument(map[string]any{"thinking": map[string]string{"type": "adaptive"}})
	}
	if len(r.Tools) > 0 {
		input.ToolConfig = &types.ToolConfiguration{}
		for _, spec := range r.Tools {
			schema, e := sdkDocument(spec.Schema)
			if e != nil {
				return nil, nil, e
			}
			tool := &types.ToolSpecification{Name: aws.String(spec.Name), InputSchema: &types.ToolInputSchemaMemberJson{Value: schema}}
			if spec.Description != "" {
				tool.Description = aws.String(spec.Description)
			}
			input.ToolConfig.Tools = append(input.ToolConfig.Tools, &types.ToolMemberToolSpec{Value: *tool})
		}
	}
	return history, input, nil
}

func sendable(m message) (types.Message, error) {
	out := types.Message{Role: m.Role}
	if (m.Role != types.ConversationRoleUser && m.Role != types.ConversationRoleAssistant) || len(m.Blocks) == 0 {
		return out, wire.ErrProtocol
	}
	for _, b := range m.Blocks {
		switch {
		case b.Hidden:
			return out, wire.ErrProtocol
		case b.Text != nil && b.Call == nil && b.Result == nil:
			out.Content = append(out.Content, &types.ContentBlockMemberText{Value: *b.Text})
		case b.Call != nil && b.Text == nil && b.Result == nil && m.Role == types.ConversationRoleAssistant:
			input, e := sdkDocument(b.Call.Arguments)
			if e != nil {
				return out, e
			}
			out.Content = append(out.Content, &types.ContentBlockMemberToolUse{Value: types.ToolUseBlock{
				Name: aws.String(b.Call.Name), ToolUseId: aws.String(b.Call.ID), Input: input}})
		case b.Result != nil && b.Text == nil && b.Call == nil && m.Role == types.ConversationRoleUser:
			// ToolResultBlock.status is model-specific (currently Claude). Send a
			// normalized text payload universally, including the failure disposition.
			out.Content = append(out.Content, &types.ContentBlockMemberToolResult{Value: types.ToolResultBlock{
				ToolUseId: aws.String(b.Result.ID), Content: []types.ToolResultContentBlock{&types.ToolResultContentBlockMemberText{Value: wire.ResultText(*b.Result)}}}})
		default:
			return out, wire.ErrProtocol
		}
	}
	return out, nil
}

func sdkDocument(raw json.RawMessage) (document.Interface, error) {
	v, e := jsonvalue.Parse(raw)
	if e != nil {
		return nil, wire.ErrProtocol
	}
	if _, ok := v.(map[string]any); !ok {
		return nil, wire.ErrProtocol
	}
	return document.NewLazyDocument(normalizeNumbers(v)), nil
}

func normalizeNumbers(v any) any {
	switch v := v.(type) {
	case json.Number:
		return smithydoc.Number(v)
	case map[string]any:
		for k, value := range v {
			v[k] = normalizeNumbers(value)
		}
	case []any:
		for i, value := range v {
			v[i] = normalizeNumbers(value)
		}
	}
	return v
}

func received(content []types.ContentBlock) ([]block, error) {
	var parts []block
	for _, value := range content {
		switch v := value.(type) {
		case *types.ContentBlockMemberText:
			parts = append(parts, block{Text: aws.String(v.Value)})
		case *types.ContentBlockMemberReasoningContent:
			parts = append(parts, block{Hidden: true})
		case *types.ContentBlockMemberToolUse:
			if v.Value.Input == nil || v.Value.Type != "" {
				return nil, wire.ErrProtocol
			}
			raw, err := v.Value.Input.MarshalSmithyDocument()
			if err != nil {
				return nil, wire.ErrProtocol
			}
			if _, e := sdkDocument(raw); e != nil {
				return nil, e
			}
			parts = append(parts, block{Call: &reckon.ToolCall{ID: aws.ToString(v.Value.ToolUseId), Name: aws.ToString(v.Value.Name), Arguments: raw}})
		default:
			return nil, wire.ErrProtocol
		}
	}
	return parts, nil
}

func (c *Client) finish(ctx context.Context, out reckon.Response, history []json.RawMessage, parts []block, reason types.StopReason) (reckon.Response, error) {
	var text strings.Builder
	var calls []reckon.ToolCall
	var hidden bool
	for _, b := range parts {
		if b.Text != nil {
			text.WriteString(*b.Text)
		}
		if b.Call != nil {
			calls = append(calls, *b.Call)
		}
		hidden = hidden || b.Hidden
	}
	out.Text = text.String()
	if out.ReportedTier != "" && out.ReportedTier != c.cfg.ServiceTier {
		out.State = reckon.Incomplete
		return out, reckon.ErrRouteMismatch
	}
	switch reason {
	case types.StopReasonGuardrailIntervened, types.StopReasonContentFiltered:
		out.State = reckon.Refused
		out.Text = ""
	case types.StopReasonMaxTokens, types.StopReasonModelContextWindowExceeded:
		out.State = reckon.Incomplete
		return out, diagnostic(Truncated, string(reason), reckon.ErrIncomplete)
	case types.StopReasonMalformedModelOutput, types.StopReasonMalformedToolUse:
		out.State = reckon.Incomplete
		return out, diagnostic(InvalidResponse, string(reason), wire.ErrProtocol)
	case types.StopReasonEndTurn, types.StopReasonStopSequence:
		if len(calls) != 0 || out.Text == "" {
			return out, wire.ErrProtocol
		}
		out.State = reckon.Complete
	case types.StopReasonToolUse:
		// Never allow Investigate to run a tool if the following call could not
		// replay the assistant message's signed reasoning or tool frame safely.
		if protect.From(ctx) != nil || hidden || len(calls) == 0 || !wire.CheckCalls(calls) {
			return out, wire.ErrProtocol
		}
		out.State, out.Calls = reckon.NeedsTools, calls
	default:
		return out, diagnostic(InvalidResponse, "", wire.ErrProtocol)
	}
	if protect.From(ctx) == nil && !hidden && (out.State == reckon.NeedsTools || out.State == reckon.Complete) {
		out.Continuation = wire.Continue(c.instance, history, []json.RawMessage{wire.Raw(message{types.ConversationRoleAssistant, parts})}, calls)
	}
	return out, nil
}

func tier(v *types.ServiceTier) string {
	if v == nil {
		return ""
	}
	return string(v.Type)
}
func count(v *int32) *int64 {
	if v == nil {
		return nil
	}
	n := int64(*v)
	return &n
}
func usage(v *types.TokenUsage, final bool) *reckon.Usage {
	if v == nil {
		return nil
	}
	return wire.Usage(reckon.Usage{Input: count(v.InputTokens), Output: count(v.OutputTokens), CacheRead: count(v.CacheReadInputTokens),
		CacheWrite: count(v.CacheWriteInputTokens), Final: final})
}
