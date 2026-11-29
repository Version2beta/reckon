package reckon

import (
	"context"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"
)

type ToolSpec struct {
	Name, Description string
	Schema            json.RawMessage
}

func validToolName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

type ToolCall struct {
	ID, Name  string
	Arguments json.RawMessage
}

type Tool struct {
	Spec ToolSpec
	Run  func(context.Context, json.RawMessage) (string, error)
}

type ToolStatus string

const (
	ToolOK       ToolStatus = "ok"
	ToolInvalid  ToolStatus = "invalid"
	ToolDenied   ToolStatus = "denied"
	ToolFailed   ToolStatus = "failed"
	ToolCanceled ToolStatus = "canceled"
)

type ToolResult struct {
	ID     string
	Status ToolStatus
	Output string
}

type ToolEvidence struct {
	ID, Name   string
	Start      time.Time
	Duration   time.Duration
	Status     ToolStatus
	Dispatched bool
	Arguments  json.RawMessage
	Output     *string
	Err        error
}

// Authorize is the application's permission decision for validated arguments.
// A nil Authorize denies every call. Treat arguments as read-only.
type Authorize func(context.Context, ToolCall) bool

// CallTool provides the same validation and authorization for custom loops.
// Run is not retried, and a dispatched failure may have had side effects.
func CallTool(ctx context.Context, tools []Tool, auth Authorize, call ToolCall, capture bool) (ToolResult, ToolEvidence) {
	a := ToolEvidence{ID: call.ID, Name: call.Name, Start: time.Now()}
	if capture {
		a.Arguments = append(json.RawMessage(nil), call.Arguments...)
	}
	finish := func(state ToolStatus, out string, err error) (ToolResult, ToolEvidence) {
		a.Status, a.Err, a.Duration = state, err, time.Since(a.Start)
		if capture && state == ToolOK {
			a.Output = &out
		}
		return ToolResult{ID: call.ID, Status: state, Output: out}, a
	}
	if err := ctx.Err(); err != nil {
		return finish(ToolCanceled, "", err)
	}
	var tool *Tool
	for i := range tools {
		if tools[i].Spec.Name == call.Name {
			if tool != nil {
				return finish(ToolInvalid, "", errors.New("ambiguous tool"))
			}
			tool = &tools[i]
		}
	}
	if call.ID == "" || !validToolName(call.Name) || tool == nil || tool.Run == nil {
		return finish(ToolInvalid, "", errors.New("tool unavailable or unidentified"))
	}
	s, err := compile(tool.Spec.Schema)
	if err == nil {
		err = s.check(call.Arguments)
	}
	if err != nil {
		return finish(ToolInvalid, "", err)
	}
	// Dispatch the same handler and arguments selected before consulting policy.
	run := tool.Run
	args := append(json.RawMessage(nil), call.Arguments...)
	call.Arguments = append(json.RawMessage(nil), args...)
	if auth == nil || !auth(ctx, call) {
		return finish(ToolDenied, "", errors.New("tool not authorized"))
	}
	if err := ctx.Err(); err != nil {
		return finish(ToolCanceled, "", err)
	}
	a.Dispatched = true
	text, err := run(ctx, args)
	if ctx.Err() != nil {
		return finish(ToolCanceled, "", errors.Join(err, ctx.Err()))
	}
	if err != nil {
		return finish(ToolFailed, "", err)
	}
	if !utf8.ValidString(text) {
		return finish(ToolFailed, "", errors.New("tool returned invalid UTF-8"))
	}
	return finish(ToolOK, text, nil)
}

// Limits are hard per-investigation ceilings, counting all tool proposals,
// including invalid and denied ones. Requests must be positive, ToolCalls may be zero.
type Limits struct{ Requests, ToolCalls int }

// Investigate uses explicit tools and limits. It stops without running any of a
// batch when the batch exceeds remaining capacity or no request slots remain.
func Investigate[T any](ctx context.Context, m Model, r Request, tools []Tool, auth Authorize, limits Limits, o Options) (out Result[T], err error) {
	out.Evidence.ID = newID()
	defer func() { out.Evidence.Err = err }()
	if limits.Requests <= 0 || limits.ToolCalls < 0 {
		return out, ErrLimit
	}
	if len(r.Tools) > 0 {
		return out, errors.New("pass investigation tools separately")
	}
	s, err := compile(r.Schema)
	if err != nil {
		return out, err
	}
	r.Tools = make([]ToolSpec, len(tools))
	for i, t := range tools {
		if t.Run == nil {
			return out, errors.New("missing tool handler")
		}
		r.Tools[i] = t.Spec
	}
	seen := map[string]bool{}
	if r.Prior != nil {
		for _, id := range r.Prior.Pending {
			seen[id] = true
		}
	}
	for i := 0; i < limits.Requests; i++ {
		resp, e := attempt(ctx, m, r, o, &out.Evidence)
		if e != nil {
			return out, e
		}
		if resp.State == Complete {
			out.Value, err = typed[T](s, resp)
			return out, err
		}
		if i+1 == limits.Requests || len(resp.Calls) > limits.ToolCalls-len(out.Evidence.Tools) {
			return out, ErrLimit
		}
		for _, c := range resp.Calls {
			if c.ID == "" || seen[c.ID] {
				return out, ErrResponse
			}
			seen[c.ID] = true
		}
		r.Prior = resp.Continuation
		r.Context = ""
		r.ToolResults = make([]ToolResult, 0, len(resp.Calls))
		for _, c := range resp.Calls {
			result, ev := CallTool(ctx, tools, auth, c, o.Capture)
			out.Evidence.Tools = append(out.Evidence.Tools, ev)
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			r.ToolResults = append(r.ToolResults, result)
		}
	}
	return out, ErrLimit
}
