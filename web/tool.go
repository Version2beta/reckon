package web

import (
	"context"
	"encoding/json"
	"errors"
	"unicode/utf8"

	"github.com/Version2beta/reckon"
)

const fetchSchema = `{"type":"object","properties":{"url":{"type":"string"}},"required":["url"],"additionalProperties":false}`

// Tool explicitly constructs a retrieval tool. retain is application code that
// admits and stores the artifact in the current operation and returns an opaque
// reference. Neither successful acquisition nor the reference grants disclosure.
func (r *Retriever) Tool(name string, retain func(context.Context, *Artifact, Receipt) (string, error), observe func(Receipt)) (reckon.Tool, error) {
	if r == nil || r.cfg.Authorize == nil || name == "" || retain == nil {
		return reckon.Tool{}, ErrConfig
	}
	return reckon.Tool{Spec: reckon.ToolSpec{Name: name, Description: "Acquire one authorized public document; return an evidence reference", Schema: json.RawMessage(fetchSchema)},
		Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var args struct {
				URL string `json:"url"`
			}
			if err := json.Unmarshal(raw, &args); err != nil || args.URL == "" {
				return "", ErrConfig
			}
			value, receipt, err := r.Fetch(ctx, args.URL)
			if observe != nil {
				observe(receipt)
			}
			if err != nil {
				return "", err
			}
			if err := ctx.Err(); err != nil {
				return "", err
			}
			ref, err := retain(ctx, value, receipt)
			if err != nil {
				return "", err
			}
			if ref == "" || len(ref) > 256 || !utf8.ValidString(ref) {
				return "", errors.New("invalid evidence reference")
			}
			return ref, nil
		}}, nil
}
