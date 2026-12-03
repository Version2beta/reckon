//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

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
	if s.Variant == "operation-overlap-budget" {
		budget, err = reckon.NewBudget(int64(s.Limits["budget"]), func(context.Context, reckon.Request) (int64, error) { return int64(s.Limits["reservation"]), nil })
		if err != nil {
			return err
		}
	}
	p, err := reckon.Generate[proposal](ctx, m, first, reckon.Options{Budget: budget})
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
	var controlErr error
	q, ev := reckon.CallTool(ctx, []reckon.Tool{t}, func(_ context.Context, call reckon.ToolCall) bool {
		var args struct{ URL string }
		allow := json.Unmarshal(call.Arguments, &args) == nil && args.URL == s.URLs["web"] && s.Variant != "denied-execution"
		if !allow {
			controlErr = s.record("tool-policy", fields{"decision": "deny"})
			return false
		}
		if slots == 0 {
			capacityRefused = true
			controlErr = s.record("capacity", fields{"decision": "deny"})
			return false
		}
		slots-- // An authorized dependent tool consumes the next request's capacity.
		controlErr = s.record("capacity", fields{"decision": "allow"})
		if controlErr != nil {
			return false
		}
		controlErr = s.record("tool-policy", fields{"decision": "allow"})
		return controlErr == nil
	}, reckon.ToolCall{ID: rand.Text(), Name: p.Value.Tool, Arguments: p.Value.Arguments}, false)
	if controlErr != nil {
		return controlErr
	}
	if capacityRefused {
		return reckon.ErrLimit
	}
	if q.Status != reckon.ToolOK {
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
	if budget == nil {
		v, err := reckon.Generate[claim](ctx, follow, next, reckon.Options{})
		a.Receipt = s.describe(v.Evidence)
		if err != nil {
			return err
		}
		a.Result = v.Value
		return nil
	}
	// Start a distinct call while the investigation still holds its next
	// request seat. Its policy gives the held operation priority, but both
	// calls submit to the same real spending ceiling at dispatch.
	overlap, stop := context.WithCancel(ctx)
	defer stop()
	ready, done := make(chan struct{}), make(chan error, 1)
	authorizePeer := s.authorization("provider", "selected", false, nil)
	peer, err := s.model("provider", func(ctx context.Context, d reckon.Disclosure) (reckon.DisclosureDecision, error) {
		decision, err := authorizePeer(ctx, d)
		close(ready)
		if err != nil || decision.Admission != reckon.AdmissionAllowed {
			return decision, err
		}
		timer := time.NewTicker(time.Millisecond)
		defer timer.Stop()
		for budget.Reserved() < int64(s.Limits["budget"]) {
			select {
			case <-timer.C:
			case <-ctx.Done():
				return reckon.DisclosureDecision{}, ctx.Err()
			}
		}
		return decision, nil
	}, nil, int64(s.Limits["request_json"]))
	if err != nil {
		return err
	}
	go func() {
		_, err := reckon.Generate[claim](overlap, peer, s.request("selected"), reckon.Options{Budget: budget})
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ready:
	}
	v, err := reckon.Generate[claim](ctx, follow, next, reckon.Options{Budget: budget})
	if err != nil {
		stop()
	}
	competing := <-done
	var reservations []int64
	var sum int64
	for _, entry := range append(p.Evidence.Attempts, v.Evidence.Attempts...) {
		if entry.Reserved > 0 {
			sum += entry.Reserved
			reservations = append(reservations, sum)
		}
	}
	a.Receipt = fields{"reserved": budget.Reserved(), "reservations": reservations}
	if err != nil {
		return err
	}
	return competing
}
