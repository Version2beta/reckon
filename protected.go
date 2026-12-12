package reckon

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Version2beta/reckon/internal/protect"
)

// ProviderRoute describes the actual configured recipient, not the provider's
// reported model identity. Account is an application-supplied non-secret label.
type ProviderRoute struct {
	Provider, Endpoint, Model, Reasoning, Account                        string
	Authentication, Region, Organization, Project, ServiceTier, Thinking string
	ThinkingBudget                                                       int
	Fixture                                                              bool
}

type Admission string

const (
	AdmissionMissing       Admission = "missing"
	AdmissionAllowed       Admission = "allowed"
	AdmissionDenied        Admission = "negative"
	AdmissionFailed        Admission = "failed"
	AdmissionIndeterminate Admission = "indeterminate"
)

var (
	ErrProtection = errors.New("request does not meet protected inference requirements")
	ErrDisclosure = errors.New("provider disclosure not authorized")
	ErrWireLimit  = errors.New("provider byte limit exceeded")
)

// Disclosure is the exact, immutable encoded body and the destination for
// this attempt. The policy authorizes only this body for this route and purpose.
type Disclosure struct {
	Body                string
	Route               ProviderRoute
	Purpose, EvidenceID string
}

type DisclosureDecision struct {
	Admission Admission
	ID        string // Optional, non-secret correlation identifier.
}

// ProviderFixture substitutes a controlled HTTPS .test receiver only. Use
// disposable fixture credentials and trust roots, not a live provider key.
type ProviderFixture struct {
	Endpoint string
	TrustPEM []byte
}

type ProtectedOptions struct {
	Account, Purpose, EvidenceID string
	RequestBytes, ResponseBytes  int64
	MaxOutputTokens              int
	Timeout                      time.Duration
	Authorize                    func(context.Context, Disclosure) (DisclosureDecision, error)
}

// ProtectedAttempt is payload-free. Started reports entry into HTTP transport;
// Written reports a completed local write and Acknowledged reports response
// headers. None establishes provider execution or final usage.
type ProtectedAttempt struct {
	Route                           ProviderRoute
	Purpose, EvidenceID, DecisionID string
	ContextOrigin                   string
	Admission                       Admission
	RequestBytes, ResponseBytes     int64
	Timeout                         time.Duration
	RouteOutputLimit                int
	Started, Written, Acknowledged  bool
}

// ProtectedModel can only be qualified by the built-in provider adapters.
// Construct one with a supported adapter's NewProtected constructor.
type ProtectedModel struct {
	route   ProviderRoute
	model   Model
	options ProtectedOptions
}

// BindProtected is for Reckon's adapters only. An application-supplied model
// or transport cannot obtain the adapter key.
func BindProtected(key *protect.Key, model Model, route ProviderRoute, options ProtectedOptions) (*ProtectedModel, error) {
	if !protect.Valid(key) || model == nil || route.Endpoint == "" || route.Account == "" || options.Purpose == "" ||
		options.RequestBytes <= 0 || options.ResponseBytes <= 0 || options.ResponseBytes >= int64(^uint64(0)>>1) ||
		options.MaxOutputTokens <= 0 || options.Timeout <= 0 {
		return nil, ErrProtection
	}
	return &ProtectedModel{route, model, options}, nil
}

// Qualified reports whether a model is one of Reckon's opt-in protected adapters.
func Qualified(m Model) bool {
	p, ok := m.(*ProtectedModel)
	return ok && p != nil && p.model != nil
}

func (p *ProtectedModel) Invoke(ctx context.Context, r Request, emit Emit) (Response, error) {
	v, _, err := Execute(ctx, p, r, Options{Stream: emit})
	return v, err
}

func (p *ProtectedModel) attempt(ctx context.Context, r Request, o Options, ev *Evidence) (resp Response, err error) {
	start := time.Now()
	a := Attempt{Start: start, Dispatch: NotDispatched, MaxOutputTokens: r.MaxOutputTokens}
	defer func() {
		a.Duration = time.Since(start)
		a.State, a.Usage, a.Model, a.RequestID = resp.State, resp.Usage, resp.Model, resp.RequestID
		a.ReportedTier, a.Delivery = resp.ReportedTier, resp.Delivery
		a.Err = err
		if o.Estimate != nil && a.Usage != nil {
			if n, ok := o.Estimate(*a.Usage); ok && n >= 0 {
				a.Estimated = &n
			}
		}
		ev.Attempts = append(ev.Attempts, a)
	}()
	if p == nil || p.model == nil {
		return resp, ErrProtection
	}
	offset := p.options
	state := &ProtectedAttempt{Route: p.route, Purpose: offset.Purpose, EvidenceID: offset.EvidenceID,
		ContextOrigin: "fresh", RequestBytes: offset.RequestBytes, ResponseBytes: offset.ResponseBytes,
		Timeout: offset.Timeout, RouteOutputLimit: offset.MaxOutputTokens, Admission: AdmissionMissing}
	a.Protected = state
	ctx, cancel := context.WithTimeout(ctx, offset.Timeout)
	defer cancel()
	if err = ctx.Err(); err != nil {
		return
	}
	if o.Stream != nil || r.Prior != nil || len(r.Tools) != 0 || len(r.ToolResults) != 0 ||
		r.MaxOutputTokens <= 0 || r.MaxOutputTokens > offset.MaxOutputTokens {
		return resp, ErrProtection
	}
	if int64(len(r.Context))+int64(len(r.Instructions))+int64(len(r.Schema)) > offset.RequestBytes {
		return resp, ErrWireLimit
	}
	if r.Validate() != nil {
		return resp, ErrProtection
	}
	budgetRequest := r
	budgetRequest.Schema = append(json.RawMessage(nil), r.Schema...)
	op := &protect.Operation{ResponseBytes: offset.ResponseBytes}
	op.Admit = func(ctx context.Context, body []byte) error {
		if int64(len(body)) > offset.RequestBytes {
			return ErrWireLimit
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if offset.Authorize == nil {
			return ErrDisclosure
		}
		decision, err := offset.Authorize(ctx, Disclosure{string(body), p.route, offset.Purpose, offset.EvidenceID})
		if err != nil {
			state.Admission = AdmissionFailed
		} else {
			switch decision.Admission {
			case AdmissionAllowed, AdmissionDenied, AdmissionFailed, AdmissionIndeterminate:
				state.Admission = decision.Admission
			default:
				state.Admission = AdmissionIndeterminate
			}
		}
		state.DecisionID = decision.ID
		if canceled := ctx.Err(); canceled != nil {
			return canceled
		}
		if state.Admission != AdmissionAllowed {
			return ErrDisclosure
		}
		if o.Budget != nil {
			var e error
			a.Reserved, e = o.Budget.reserve(ctx, budgetRequest)
			if e != nil {
				return e
			}
		}
		return ctx.Err()
	}
	resp, err = p.model.Invoke(protect.WithOperation(ctx, op), r, nil)
	state.Started, state.Written, state.Acknowledged = op.Started, op.Written.Load(), op.Acknowledged
	if op.Started {
		a.Dispatch = Dispatched
	}
	// Never expose continuation, proposals, provider payloads on error, or
	// arbitrary callback errors. Usage remains separate from delivery evidence.
	calls := len(resp.Calls)
	a.ProposedTools = calls
	resp.Calls, resp.Continuation = nil, nil
	resp.Model = providerLabel(resp.Model)
	resp.RequestID = providerLabel(resp.RequestID)
	resp.ReportedTier = providerLabel(resp.ReportedTier)
	switch {
	case ctx.Err() != nil:
		if err == nil {
			err = ctx.Err()
		} else if !errors.Is(err, ctx.Err()) {
			// Built-in adapters can report safe delivery uncertainty along
			// with cancellation. Keep both without exposing provider text.
			err = errors.Join(ctx.Err(), err)
		}
	case err != nil:
	case calls != 0 || resp.State == NeedsTools:
		err = ErrResponse
	case resp.State == Refused:
		err = ErrRefused
	case resp.State == Incomplete:
		err = ErrIncomplete
	case resp.State != Complete:
		err = ErrResponse
	}
	if err != nil {
		resp.Text = ""
	}
	return
}

func providerLabel(s string) string {
	if len(s) > 256 || strings.IndexFunc(s, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
		return ""
	}
	return s
}
