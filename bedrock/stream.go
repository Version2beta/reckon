package bedrock

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/internal/wire"
	"github.com/aws/aws-sdk-go-v2/aws"
	sdk "github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/aws/smithy-go"
)

// ErrStreamThrottled reports a modeled stream exception, not an HTTP 429.
var ErrStreamThrottled = errors.New("Bedrock stream throttled")

type pending struct {
	content         block
	text, arguments strings.Builder
	closed          bool
}

func (c *Client) readStream(ctx context.Context, history []json.RawMessage, stream *sdk.ConverseStreamEventStream, emit reckon.Emit) (out reckon.Response, err error) {
	out.State = reckon.Incomplete
	if stream == nil {
		return out, wire.ErrProtocol
	}
	defer stream.Close()
	var started, stopped, metadata, complete bool
	var reason types.StopReason
	var partial strings.Builder
	var counters *types.TokenUsage
	blocks := map[int32]*pending{}
	at := func(idx *int32) *pending {
		if idx == nil || *idx < 0 || *idx > 65535 {
			return nil
		}
		b := blocks[*idx]
		if b == nil {
			b = &pending{}
			blocks[*idx] = b
		}
		return b
	}
	defer func() {
		if err != nil && !complete {
			out.State = reckon.Incomplete
			out.Usage = usage(counters, false)
			out.Text = partial.String()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case event, ok := <-stream.Events():
			if !ok {
				if e := ctx.Err(); e != nil {
					return out, e
				}
				if e := stream.Err(); e != nil {
					if errors.Is(e, reckon.ErrWireLimit) {
						return out, reckon.ErrWireLimit
					}
					var api smithy.APIError
					if errors.As(e, &api) && strings.EqualFold(api.ErrorCode(), "ThrottlingException") {
						return out, ErrStreamThrottled
					}
					return out, wire.ErrProtocol
				}
				if !stopped {
					return out, reckon.ErrIncomplete
				}
				order := make([]int32, 0, len(blocks))
				for idx, b := range blocks {
					if !b.closed {
						return out, reckon.ErrIncomplete
					}
					order = append(order, idx)
				}
				sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
				parts := make([]block, 0, len(order))
				for _, idx := range order {
					parts = append(parts, blocks[idx].content)
				}
				complete = true
				out.Usage = usage(counters, metadata)
				return c.finish(ctx, out, history, parts, reason)
			}
			switch v := event.(type) {
			case *types.ConverseStreamOutputMemberMessageStart:
				if started || v.Value.Role != types.ConversationRoleAssistant {
					return out, wire.ErrProtocol
				}
				started = true
			case *types.ConverseStreamOutputMemberContentBlockStart:
				if !started || stopped || v.Value.ContentBlockIndex == nil || blocks[*v.Value.ContentBlockIndex] != nil {
					return out, wire.ErrProtocol
				}
				b := at(v.Value.ContentBlockIndex)
				tool, ok := v.Value.Start.(*types.ContentBlockStartMemberToolUse)
				if b == nil || !ok {
					return out, wire.ErrProtocol
				}
				b.content.Call = &reckon.ToolCall{ID: aws.ToString(tool.Value.ToolUseId), Name: aws.ToString(tool.Value.Name)}
			case *types.ConverseStreamOutputMemberContentBlockDelta:
				if !started || stopped {
					return out, wire.ErrProtocol
				}
				b := at(v.Value.ContentBlockIndex)
				if b == nil || b.closed {
					return out, wire.ErrProtocol
				}
				switch diff := v.Value.Delta.(type) {
				case *types.ContentBlockDeltaMemberText:
					if b.content.Hidden || b.content.Call != nil {
						return out, wire.ErrProtocol
					}
					b.text.WriteString(diff.Value)
					partial.WriteString(diff.Value)
					if e := emit(diff.Value); e != nil {
						return out, e
					}
				case *types.ContentBlockDeltaMemberReasoningContent:
					if b.content.Call != nil || b.text.Len() != 0 {
						return out, wire.ErrProtocol
					}
					b.content.Hidden = true
				case *types.ContentBlockDeltaMemberToolUse:
					if b.content.Call == nil || diff.Value.Input == nil {
						return out, wire.ErrProtocol
					}
					b.arguments.WriteString(*diff.Value.Input)
				default:
					return out, wire.ErrProtocol
				}
			case *types.ConverseStreamOutputMemberContentBlockStop:
				if !started || stopped || v.Value.ContentBlockIndex == nil {
					return out, wire.ErrProtocol
				}
				b := blocks[*v.Value.ContentBlockIndex]
				if b == nil || b.closed {
					return out, wire.ErrProtocol
				}
				b.closed = true
				switch {
				case b.content.Call != nil:
					args := json.RawMessage(b.arguments.String())
					if _, e := sdkDocument(args); e != nil {
						return out, e
					}
					b.content.Call.Arguments = args
				case !b.content.Hidden:
					b.content.Text = aws.String(b.text.String())
				}
			case *types.ConverseStreamOutputMemberMessageStop:
				if !started || stopped {
					return out, wire.ErrProtocol
				}
				reason = v.Value.StopReason
				stopped = true
			case *types.ConverseStreamOutputMemberMetadata:
				if metadata {
					return out, wire.ErrProtocol
				}
				counters = v.Value.Usage
				out.ReportedTier = tier(v.Value.ServiceTier)
				metadata = stopped
			default:
				return out, wire.ErrProtocol
			}
		}
	}
}
