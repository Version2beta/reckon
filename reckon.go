// Package reckon makes bounded model calls and decodes typed results without
// owning application orchestration, persistence, or authority.
package reckon

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"
)

// Model is a single attempt. A non-nil emit requests text streaming; invoke it
// synchronously with provisional deltas and propagate its errors. Return any
// available partial response and usage alongside failures. Do not retry.
type Model interface {
	Invoke(context.Context, Request, Emit) (Response, error)
}

// ModelFunc adapts a function into a Model, notably for deterministic tests.
type ModelFunc func(context.Context, Request, Emit) (Response, error)

func (f ModelFunc) Invoke(ctx context.Context, r Request, emit Emit) (Response, error) {
	return f(ctx, r, emit)
}

// Emit observes unvalidated text as it arrives. Returning an error stops reading;
// it does not establish that the provider stopped or that usage is zero.
type Emit func(string) error

type Request struct {
	Instructions    string
	Context         string
	MaxOutputTokens int
	Schema          json.RawMessage
	Tools           []ToolSpec
	Prior           *Continuation
	ToolResults     []ToolResult
}

// Continuation is sensitive, provider-specific replay data. Pass it explicitly
// to the same model configuration; do not create it from untrusted input.
type Continuation struct {
	Route   string
	Data    json.RawMessage
	Pending []string
}

type State string

const (
	Complete   State = "complete"
	Incomplete State = "incomplete"
	Refused    State = "refused"
	NeedsTools State = "needs_tools"
)

type Response struct {
	Text         string
	State        State
	Calls        []ToolCall
	Continuation *Continuation
	Usage        *Usage
	Model        string // Provider-reported model.
	RequestID    string // Provider request ID, if available.
	ReportedTier string // Provider-reported serving tier, if available.
	Delivery     *Delivery
}

// Delivery records local transport entry/write and received response headers.
// Neither a completed write nor an acknowledgement proves remote execution or usage.
type Delivery struct {
	Started, Written, Acknowledged bool
	HTTPStatus                     int // Zero when no headers were observed.
}

// Usage holds provider-reported token counts. Nil fields were not reported.
// Anthropic input excludes cache reads and writes; OpenAI input includes both.
// Bedrock reports input, output, and any cache counts separately; verify the
// chosen model's published pricing semantics before estimating. Do not add
// reported reasoning to output a second time.
type Usage struct {
	Input, Output, CacheRead, CacheWrite, Reasoning *int64
	Final                                           bool // The counts came from a terminal response, not a partial stream.
}

// Options apply to one Execute, Generate, or Investigate invocation.
// Capture retains sensitive context, text, tool arguments and outcomes in
// returned evidence. Continuations are never copied into evidence.
type Options struct {
	Capture  bool
	Stream   Emit
	Budget   *Budget
	Estimate func(Usage) (nanoUSD int64, known bool)
}

type Dispatch string

const (
	NotDispatched Dispatch = "not_dispatched"
	Dispatched    Dispatch = "dispatched"
)

// Attempt describes one model admission decision. Dispatched means Invoke was
// entered, not that the provider definitely received or executed the request.
type Attempt struct {
	Start                       time.Time
	Duration                    time.Duration
	Dispatch                    Dispatch
	MaxOutputTokens             int
	Instructions, Context, Text *string
	RequestID, Model            string
	State                       State
	ProposedTools               int
	Proposals                   []ToolCall
	Usage                       *Usage
	Reserved                    int64  // nanoUSD
	Estimated                   *int64 // nanoUSD; not an invoice
	Protected                   *ProtectedAttempt
	RequestedRoute              *ProviderRoute
	ReportedTier                string
	Delivery                    *Delivery
	Err                         error
}

type Evidence struct {
	ID       string
	Attempts []Attempt
	Tools    []ToolEvidence
	Err      error
}

type Result[T any] struct {
	Value    T
	Evidence Evidence
}

var (
	ErrNotSent       = errors.New("provider request not sent")
	ErrBudget        = errors.New("spending admission refused")
	ErrLimit         = errors.New("investigation limit reached")
	ErrResponse      = errors.New("invalid typed response")
	ErrIncomplete    = errors.New("provider response incomplete")
	ErrRefused       = errors.New("provider refused request")
	ErrRouteMismatch = errors.New("provider reported a different serving tier")
)

// Budget is a shared, cumulative reservation ceiling in nanoUSD. Its trusted
// application-supplied bound must cover the configured route, all input
// (including replay and tools), max output, and any other billable work.
// The bound treats its request as read-only and must support concurrent use
// when the budget is shared. No reservation is released. Do not copy a Budget.
type Budget struct {
	mu              sync.Mutex
	limit, reserved int64
	bound           func(context.Context, Request) (int64, error)
}

func NewBudget(limit int64, bound func(context.Context, Request) (int64, error)) (*Budget, error) {
	if limit < 0 || bound == nil {
		return nil, ErrBudget
	}
	return &Budget{limit: limit, bound: bound}, nil
}

func (b *Budget) Reserved() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reserved
}

func (b *Budget) reserve(ctx context.Context, r Request) (int64, error) {
	if b.bound == nil {
		return 0, ErrBudget
	}
	cost, err := b.bound(ctx, r)
	if canceled := ctx.Err(); canceled != nil {
		return 0, canceled
	}
	if err != nil || cost <= 0 {
		return 0, ErrBudget
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if cost > b.limit-b.reserved {
		return 0, ErrBudget
	}
	b.reserved += cost
	return cost, nil
}

// Validate checks provider-independent request requirements without dispatch.
func (r Request) Validate() error {
	if r.MaxOutputTokens <= 0 || !utf8.ValidString(r.Context) || !utf8.ValidString(r.Instructions) {
		return errors.New("invalid model request")
	}
	if r.Schema != nil {
		if _, err := compile(r.Schema); err != nil {
			return fmt.Errorf("response schema: %w", err)
		}
	}
	if len(r.ToolResults) > 0 && r.Prior == nil {
		return errors.New("tool results require continuation")
	}
	seen := map[string]bool{}
	for _, spec := range r.Tools {
		if !validToolName(spec.Name) || seen[spec.Name] || !utf8.ValidString(spec.Description) {
			return errors.New("invalid or duplicate tool description")
		}
		seen[spec.Name] = true
		if _, err := compile(spec.Schema); err != nil {
			return fmt.Errorf("tool schema: %w", err)
		}
	}
	return nil
}

// HTTPError exposes a provider HTTP rejection without retaining its body.
// A status alone does not establish whether usage was incurred.
type HTTPError struct{ Status int }

func (e *HTTPError) Error() string { return fmt.Sprintf("provider HTTP status %d", e.Status) }

func newID() string { return rand.Text() }

// Execute is the evidence-producing single-attempt boundary. Raw responses
// (including partial text and continuation) are intentionally returned; do not
// use tool proposals unless err is nil and State is NeedsTools.
func Execute(ctx context.Context, m Model, r Request, o Options) (Response, Evidence, error) {
	ev := Evidence{ID: newID()}
	resp, err := attempt(ctx, m, r, o, &ev)
	ev.Err = err
	return resp, ev, err
}

func attempt(ctx context.Context, m Model, r Request, o Options, ev *Evidence) (resp Response, err error) {
	if p, ok := m.(*ProtectedModel); ok {
		return p.attempt(ctx, r, o, ev)
	}
	a := Attempt{Start: time.Now(), Dispatch: NotDispatched, MaxOutputTokens: r.MaxOutputTokens}
	defer func() {
		a.Duration = time.Since(a.Start)
		a.State, a.Usage, a.Model, a.RequestID = resp.State, resp.Usage, resp.Model, resp.RequestID
		a.ReportedTier, a.Delivery = resp.ReportedTier, resp.Delivery
		a.ProposedTools = len(resp.Calls)
		a.Err = err
		if o.Capture && a.Dispatch == Dispatched {
			a.Instructions = &r.Instructions
			a.Context = &r.Context
			a.Text = &resp.Text
			for _, call := range resp.Calls {
				call.Arguments = append(json.RawMessage(nil), call.Arguments...)
				a.Proposals = append(a.Proposals, call)
			}
		}
		if o.Estimate != nil && a.Usage != nil {
			if nanos, ok := o.Estimate(*a.Usage); ok && nanos >= 0 {
				a.Estimated = &nanos
			}
		}
		ev.Attempts = append(ev.Attempts, a)
	}()
	if err = ctx.Err(); err != nil {
		return
	}
	if m == nil {
		return resp, errors.New("missing model")
	}
	// Ordinary adapters may report their configured route without I/O.
	// This metadata does not qualify an arbitrary Model for protection.
	if m, ok := m.(interface{ ProviderRoute() ProviderRoute }); ok {
		route := m.ProviderRoute()
		a.RequestedRoute = &route
	}
	if err = r.Validate(); err != nil {
		return
	}
	if o.Budget != nil {
		a.Reserved, err = o.Budget.reserve(ctx, r)
		if err != nil {
			return
		}
	}
	if err = ctx.Err(); err != nil {
		return
	}
	a.Dispatch = Dispatched
	emitted := false
	emit := o.Stream
	if emit != nil {
		emit = func(delta string) error {
			emitted = true
			return o.Stream(delta)
		}
	}
	resp, err = m.Invoke(ctx, r, emit)
	// An observer's error is not evidence about transport admission.
	if !emitted && errors.Is(err, ErrNotSent) {
		a.Dispatch = NotDispatched
	}
	if ctx.Err() != nil {
		err = errors.Join(err, ctx.Err())
	}
	if err != nil {
		return
	}
	switch resp.State {
	case Complete:
		if len(resp.Calls) != 0 {
			return resp, ErrResponse
		}
	case NeedsTools:
		if len(resp.Calls) == 0 || resp.Continuation == nil {
			return resp, ErrResponse
		}
	case Refused:
		return resp, ErrRefused
	case Incomplete:
		return resp, ErrIncomplete
	default:
		return resp, ErrResponse
	}
	return
}

// Generate performs one request and validates a complete JSON response against
// the explicit schema and Go type. On error Value is always the zero value.
func Generate[T any](ctx context.Context, m Model, r Request, o Options) (Result[T], error) {
	var out Result[T]
	protected := Qualified(m)
	if protected {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, m.(*ProtectedModel).options.Timeout)
		defer cancel()
	}
	s, err := compile(r.Schema)
	if err != nil {
		out.Evidence = Evidence{ID: rand.Text(), Err: err}
		return out, err
	}
	resp, ev, err := Execute(ctx, m, r, o)
	out.Evidence = ev
	if err == nil {
		out.Value, err = typed[T](s, resp)
		if protected {
			if err != nil {
				err = ErrResponse
			}
			if e := ctx.Err(); e != nil {
				var zero T
				out.Value, err = zero, e
			}
		}
	}
	out.Evidence.Err = err
	return out, err
}

func typed[T any](s *schema, r Response) (T, error) {
	var zero T
	if r.State != Complete {
		return zero, ErrResponse
	}
	v, err := decode[T](s, r.Text)
	if err != nil {
		return zero, fmt.Errorf("%w: %w", ErrResponse, err)
	}
	return v, nil
}
