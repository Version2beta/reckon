package anthropic

import (
	"context"
	"encoding/json"
	"io"
	"strings"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/internal/wire"
)

type block struct {
	fields                          map[string]json.RawMessage
	kind                            string
	text, args, thinking, signature strings.Builder
}

func readStream(ctx context.Context, body io.Reader, e *envelope, emit reckon.Emit) (string, error) {
	var current *block
	var partial strings.Builder
	started, stopping := false, false
	err := wire.SSE(ctx, body, func(raw []byte) (bool, error) {
		var v struct {
			Type    string
			Index   *int
			Message *envelope
			Block   map[string]json.RawMessage `json:"content_block"`
			Delta   struct {
				Type, Text, Thinking, Signature string
				Args                            string `json:"partial_json"`
				Stop                            string `json:"stop_reason"`
			}
			Usage *usageCounts
		}
		if err := wire.Unmarshal(raw, &v); err != nil {
			return false, err
		}
		validIndex := v.Index != nil && *v.Index == len(e.Content)
		switch v.Type {
		case "ping":
			return false, nil
		case "error":
			return false, wire.ErrProtocol
		case "message_start":
			if started || v.Message == nil || len(v.Message.Content) != 0 || v.Message.Stop != "" {
				return false, wire.ErrProtocol
			}
			*e = *v.Message
			if e.Usage == nil {
				e.Usage = &usageCounts{}
			}
			started = true
		case "content_block_start":
			if !started || stopping || current != nil || !validIndex {
				return false, wire.ErrProtocol
			}
			current = &block{fields: v.Block}
			if err := wire.Unmarshal(v.Block["type"], &current.kind); err != nil {
				return false, err
			}
			switch current.kind {
			case "text":
				var initial string
				if err := wire.Unmarshal(v.Block["text"], &initial); err != nil {
					return false, err
				}
				if initial != "" {
					current.text.WriteString(initial)
					partial.WriteString(initial)
					if err := emit(initial); err != nil {
						return false, err
					}
				}
			case "tool_use", "thinking", "redacted_thinking":
			default:
				return false, wire.ErrProtocol
			}
		case "content_block_delta":
			if current == nil || !validIndex {
				return false, wire.ErrProtocol
			}
			switch {
			case current.kind == "text" && v.Delta.Type == "text_delta":
				current.text.WriteString(v.Delta.Text)
				partial.WriteString(v.Delta.Text)
				return false, emit(v.Delta.Text)
			case current.kind == "tool_use" && v.Delta.Type == "input_json_delta":
				current.args.WriteString(v.Delta.Args)
			case current.kind == "thinking" && v.Delta.Type == "thinking_delta":
				current.thinking.WriteString(v.Delta.Thinking)
			case current.kind == "thinking" && v.Delta.Type == "signature_delta":
				current.signature.WriteString(v.Delta.Signature)
			default:
				return false, wire.ErrProtocol
			}
		case "content_block_stop":
			if current == nil || !validIndex {
				return false, wire.ErrProtocol
			}
			switch current.kind {
			case "text":
				current.fields["text"] = wire.Raw(current.text.String())
			case "tool_use":
				if current.args.Len() > 0 {
					args := json.RawMessage(current.args.String())
					if !json.Valid(args) {
						return false, wire.ErrProtocol
					}
					current.fields["input"] = args
				}
			case "thinking":
				if current.thinking.Len() > 0 {
					current.fields["thinking"] = wire.Raw(current.thinking.String())
				}
				if current.signature.Len() > 0 {
					current.fields["signature"] = wire.Raw(current.signature.String())
				}
			}
			e.Content = append(e.Content, wire.Raw(current.fields))
			current = nil
		case "message_delta":
			if !started || current != nil {
				return false, wire.ErrProtocol
			}
			e.Usage.merge(v.Usage)
			if v.Delta.Stop != "" {
				if stopping {
					return false, wire.ErrProtocol
				}
				e.Stop = v.Delta.Stop
				stopping = true
			}
		case "message_stop":
			if !stopping || current != nil {
				return false, wire.ErrProtocol
			}
			return true, nil
		default:
			return false, wire.ErrProtocol
		}
		return false, nil
	})
	return partial.String(), err
}
