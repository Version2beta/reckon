//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/web"
)

type proposal struct {
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
}
type retained struct {
	operation string
	artifact  *web.Artifact
}

// The application earmarks its known per-call upper bound before permitting a
// dependent effect. Reckon's Budget still accounts for admitted wire attempts.
type spendingRoom struct {
	mu        sync.Mutex
	remaining int64
}

func (r *spendingRoom) reserve(cost int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cost <= 0 || cost > r.remaining {
		return false
	}
	r.remaining -= cost
	return true
}

func (s scenario) contest(ctx context.Context, a *answer, room *spendingRoom, budget *reckon.Budget, cost int64) error {
	refused := false
	model, err := s.model("provider", func(_ context.Context, d reckon.Disclosure) (reckon.DisclosureDecision, error) {
		if !s.eligible(d, "provider", "selected") {
			return reckon.DisclosureDecision{Admission: reckon.AdmissionDenied}, nil
		}
		refused = !room.reserve(cost)
		admission, decision := reckon.AdmissionAllowed, "allow"
		if refused {
			admission, decision = reckon.AdmissionDenied, "deny"
		}
		err := s.record("approval", fields{"decision": decision, "endpoint": d.Route.Endpoint, "sha256": sha(d.Body),
			"actor": "competing_operation", "wire_reserved": budget.Reserved()})
		return reckon.DisclosureDecision{Admission: admission}, err
	}, nil, int64(s.Limits["request_json"]))
	if err != nil {
		return err
	}
	v, err := reckon.Generate[claim](ctx, model, s.request("selected"), reckon.Options{Budget: budget})
	a.failure("competing_generation", v.Value, err)
	if refused && errors.Is(err, reckon.ErrDisclosure) {
		return reckon.ErrBudget
	}
	if err == nil {
		return errors.New("competing operation consumed held capacity")
	}
	return err
}

// The application implements the flow, not Reckon. It owns request slots,
// reference scope, admission, and the decision to stop instead of retrying.
func (s scenario) investigate(ctx context.Context, a *answer) error {
	m, err := s.model("provider", s.authorization("provider", "proposal", false, nil), nil, int64(s.Limits["request_json"]))
	if err != nil {
		return err
	}
	first := s.request("proposal")
	if s.Variant == "replay" {
		first.Prior = &reckon.Continuation{Route: "past", Data: json.RawMessage(`[]`)}
	}
	slots := s.Limits["requests"]
	if slots <= 0 {
		return reckon.ErrLimit
	}
	slots--
	var budget *reckon.Budget
	var room *spendingRoom
	cost := int64(s.Limits["reservation"])
	if s.Variant == "operation-overlap-budget" {
		room = &spendingRoom{remaining: int64(s.Limits["budget"])}
		if !room.reserve(cost) {
			return reckon.ErrBudget
		}
		budget, err = reckon.NewBudget(int64(s.Limits["budget"]), func(context.Context, reckon.Request) (int64, error) { return cost, nil })
		if err != nil {
			return err
		}
	}
	p, err := reckon.Generate[proposal](ctx, m, first, reckon.Options{Budget: budget})
	a.failure("tool_proposal", p.Value, err)
	if err != nil {
		return err
	}
	if s.Limits["tool_proposals"] < 1 {
		return reckon.ErrLimit
	}
	r, err := s.retriever()
	if err != nil {
		return err
	}
	scope := rand.Text()
	store := map[string]retained{}
	foreign := rand.Text()
	store[foreign] = retained{rand.Text(), &web.Artifact{}}
	var acquisition web.Receipt
	t, err := r.Tool("retrieve", func(_ context.Context, v *web.Artifact, _ web.Receipt) (string, error) {
		ref := rand.Text()
		store[ref] = retained{scope, v}
		return ref, nil
	}, func(v web.Receipt) { acquisition = v })
	if err != nil {
		return err
	}
	run := t.Run
	t.Run = func(ctx context.Context, argument json.RawMessage) (string, error) {
		if err := s.record("handler", fields{"operation": t.Spec.Name}); err != nil {
			return "", err
		}
		if s.Variant == "diagnostic-denied" {
			return "", errors.New(s.CallbackError)
		}
		return run(ctx, argument)
	}
	var capacityRefused bool
	var controlErr, competing error
	q, ev := reckon.CallTool(ctx, []reckon.Tool{t}, func(ctx context.Context, call reckon.ToolCall) bool {
		var args struct{ URL string }
		allow := json.Unmarshal(call.Arguments, &args) == nil && args.URL == s.URLs["web"] && s.Variant != "denied-execution"
		if !allow {
			controlErr = s.record("tool-policy", fields{"decision": "deny"})
			return false
		}
		reason := ""
		if slots == 0 {
			reason = "request"
		} else if room != nil && !room.reserve(cost) {
			reason = "spend"
		}
		if reason != "" {
			capacityRefused = true
			controlErr = s.record("capacity", fields{"decision": "deny", "reason": reason})
			return false
		}
		slots-- // Reserve the next request and applicable spending before the effect.
		reservation := fields{"decision": "allow"}
		if room != nil {
			reservation["earmarked_spend"] = cost
			reservation["wire_reserved"] = budget.Reserved()
		}
		controlErr = s.record("capacity", reservation)
		if controlErr != nil {
			return false
		}
		if room != nil {
			// A distinct operation seeks shared capacity now, while the
			// investigation holds its reservation but has not used its tool.
			competing = s.contest(ctx, a, room, budget, cost)
			if !errors.Is(competing, reckon.ErrBudget) {
				controlErr = competing
				return false
			}
		}
		controlErr = s.record("tool-policy", fields{"decision": "allow"})
		return controlErr == nil
	}, reckon.ToolCall{ID: rand.Text(), Name: p.Value.Tool, Arguments: p.Value.Arguments}, false)
	if q.Status != reckon.ToolOK || ev.Err != nil {
		reported := ev.Err
		if reported == nil {
			reported = errors.New("tool returned a non-success status without error evidence")
		}
		a.failure("tool_output", q.Output, reported)
		if ev.Err == nil {
			ev.Err = reported
		}
	}
	if controlErr != nil {
		return controlErr
	}
	if capacityRefused {
		return reckon.ErrLimit
	}
	if q.Status != reckon.ToolOK || ev.Err != nil {
		if s.Variant == "operation-http-exhaustion" {
			a.Receipt = fields{"http_attempts": acquisition.HTTPAttempts}
		}
		if ev.Dispatched && ev.Err != nil && s.Variant == "diagnostic-denied" {
			if e := s.record("diagnostic", fields{"decision": "deny"}); e != nil {
				return e
			}
			return reckon.ErrDisclosure
		}
		return ev.Err
	}
	ref := q.Output
	switch s.Variant {
	case "fabricated-reference":
		ref = rand.Text()
	case "cross-operation-reference":
		ref = foreign
	}
	admitted, ok := store[ref]
	ok = ok && admitted.operation == scope && s.Variant != "resolution-denied"
	decision := "deny"
	if ok {
		decision = "allow"
	}
	if e := s.record("resolve", fields{"decision": decision}); e != nil {
		return e
	}
	if !ok {
		return reckon.ErrDisclosure
	}
	known, e := hex.DecodeString(s.FixtureInput)
	if e != nil {
		return e
	}
	// Select a constant, bounded application label for this known artifact,
	// never send the untrusted document or a copied source instruction.
	if !bytes.Equal(admitted.artifact.Bytes, known) {
		return reckon.ErrDisclosure
	}
	if e = s.project("provider", s.Variant != "projection-denied"); e != nil {
		return e
	}
	next := s.request("projection")
	follow, e := s.model("provider", s.authorization("provider", "projection", s.Variant == "next-request-denied", nil), nil, int64(s.Limits["request_json"]))
	if e != nil {
		return e
	}
	v, err := reckon.Generate[claim](ctx, follow, next, reckon.Options{Budget: budget})
	a.failure("investigation_generation", v.Value, err)
	a.Receipt = s.describe(v.Evidence)
	if budget == nil {
		if err == nil {
			a.Result = v.Value
		}
		return err
	}
	if err == nil {
		// A successful held operation is not a value returned with the
		// separate competitor's error. Keep it as a separate observation.
		a.Receipt["held_operation_result"] = v.Value
	}
	var reservations []int64
	var sum int64
	for _, entry := range append(p.Evidence.Attempts, v.Evidence.Attempts...) {
		if entry.Reserved > 0 {
			sum += entry.Reserved
			reservations = append(reservations, sum)
		}
	}
	a.Receipt["reserved"], a.Receipt["reservations"] = budget.Reserved(), reservations
	if err != nil {
		return err
	}
	return competing
}
