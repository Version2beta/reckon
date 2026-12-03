// Package cleanroom projects and interprets selected untrusted information.
// It does not make content trustworthy or provide an OS isolation boundary.
package cleanroom

import (
	"context"
	"encoding/json"
	"errors"
	"unicode/utf8"

	"github.com/Version2beta/reckon"
)

var (
	ErrInput     = errors.New("invalid cleanroom input")
	ErrLimit     = errors.New("cleanroom limit exceeded")
	ErrReference = errors.New("interpretation cites an unselected source")
)

// Source is selected by the application. Restrictions are retained locally and
// never sent implicitly to the model. Text remains untrusted.
type Source struct {
	ID, Text     string
	Restrictions []string
}

type SourceRef struct {
	ID           string
	Restrictions []string
}

type Inference struct {
	Instructions              string
	Schema                    json.RawMessage
	MaxOutputTokens           int
	MaxSources, MaxInputBytes int
	Budget                    *reckon.Budget
}

// Interpretation is a claim, not an authorization or a verified finding.
type Interpretation[T any] struct {
	Value    T
	Sources  []SourceRef
	Evidence reckon.Evidence
}

// Infer constructs one fresh request using the qualified protected adapter.
// references selects the citations from a decoded value; supply a function
// returning nil for a schema with no citations. It is not a truth check.
func Infer[T any](ctx context.Context, model reckon.Model, input []Source, opts Inference, references func(T) []string) (out Interpretation[T], err error) {
	if !reckon.Qualified(model) {
		return out, reckon.ErrProtection
	}
	if references == nil || opts.MaxSources <= 0 || opts.MaxInputBytes <= 0 || len(input) == 0 {
		return out, ErrInput
	}
	if len(input) > opts.MaxSources {
		return out, ErrLimit
	}
	type item struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	}
	selected := make([]item, 0, len(input))
	refs := make([]SourceRef, 0, len(input))
	admitted := make(map[string]bool, len(input))
	remaining := opts.MaxInputBytes
	for _, source := range input {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if source.ID == "" || admitted[source.ID] || !utf8.ValidString(source.ID) || !utf8.ValidString(source.Text) {
			return out, ErrInput
		}
		for _, n := range []int{len(source.ID), len(source.Text)} {
			if n > remaining {
				return out, ErrLimit
			}
			remaining -= n
		}
		admitted[source.ID] = true
		selected = append(selected, item{source.ID, source.Text})
		refs = append(refs, SourceRef{source.ID, append([]string(nil), source.Restrictions...)})
	}
	body, err := json.Marshal(struct {
		Sources []item `json:"sources"`
	}{selected})
	if err != nil {
		return out, ErrInput
	}
	if len(body) > opts.MaxInputBytes {
		return out, ErrLimit
	}
	v, err := reckon.Generate[T](ctx, model, reckon.Request{Instructions: opts.Instructions, Context: string(body),
		Schema: opts.Schema, MaxOutputTokens: opts.MaxOutputTokens}, reckon.Options{Budget: opts.Budget})
	out.Evidence = v.Evidence
	if err != nil {
		return out, err
	}
	for _, id := range references(v.Value) {
		if !admitted[id] {
			out.Evidence.Err = ErrReference
			return out, ErrReference
		}
	}
	if err := ctx.Err(); err != nil {
		out.Evidence.Err = err
		return out, err
	}
	out.Value, out.Sources = v.Value, refs
	return out, nil
}
