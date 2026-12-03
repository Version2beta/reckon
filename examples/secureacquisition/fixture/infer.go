//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/anthropic"
	"github.com/Version2beta/reckon/cleanroom"
	"github.com/Version2beta/reckon/openai"
)

type claim struct {
	Category string `json:"category"`
	Source   string `json:"source"`
}

func citations(c claim) []string { return []string{c.Source} }

type policy func(context.Context, reckon.Disclosure) (reckon.DisclosureDecision, error)

func (s scenario) model(role string, auth policy, transport http.RoundTripper, cap int64) (*reckon.ProtectedModel, error) {
	t := s.milliseconds("default_ms")
	if s.Variant == "short-deadline" {
		t = s.milliseconds("short_ms")
	}
	opts := reckon.ProtectedOptions{Account: "offline-fixture", Purpose: "fixture-selected-data", EvidenceID: s.ID, RequestBytes: cap,
		ResponseBytes: int64(s.Limits["provider_response"]), MaxOutputTokens: s.Limits["output_tokens"], Timeout: t, Authorize: auth}
	fixture := &reckon.ProviderFixture{Endpoint: s.URLs[role], TrustPEM: s.pem}
	if s.Provider == "anthropic" {
		return anthropic.NewProtected(anthropic.Config{APIKey: s.Credential, Model: s.RequestedModel, ReasoningEffort: s.Reasoning, Transport: transport}, opts, fixture)
	}
	return openai.NewProtected(openai.Config{APIKey: s.Credential, Model: s.RequestedModel, ReasoningEffort: s.Reasoning, Transport: transport}, opts, fixture)
}

func (s scenario) request(profile string) reckon.Request {
	p := s.Payloads[profile]
	return reckon.Request{Instructions: s.Instructions, Context: string(p.Context), Schema: append(json.RawMessage(nil), p.Schema...), MaxOutputTokens: s.Limits["output_tokens"]}
}

// Check the purpose, recipient, and actual encoded selected data in the same
// policy that reports the decision. The independent oracle checks the rest of
// the protocol, full schema, and bytes separately at the receiver.
func (s scenario) eligible(d reckon.Disclosure, role, profile string) bool {
	if d.Route.Endpoint != s.URLs[role] || d.Route.Provider != s.Provider || d.Route.Model != s.RequestedModel ||
		d.Route.Reasoning != s.Reasoning || d.Purpose != "fixture-selected-data" {
		return false
	}
	type block struct{ Text string }
	type message struct {
		Role    string
		Content json.RawMessage
	}
	var body struct {
		Instructions, System string
		Input, Messages      []message
	}
	if json.Unmarshal([]byte(d.Body), &body) != nil {
		return false
	}
	msg, instr := body.Input, body.Instructions
	if s.Provider == "anthropic" {
		msg, instr = body.Messages, body.System
	}
	if instr != s.Instructions || len(msg) != 1 || msg[0].Role != "user" {
		return false
	}
	var content string
	if json.Unmarshal(msg[0].Content, &content) != nil {
		var blocks []block
		if json.Unmarshal(msg[0].Content, &blocks) != nil || len(blocks) != 1 {
			return false
		}
		content = blocks[0].Text
	}
	var actual, expected any
	return json.Unmarshal([]byte(content), &actual) == nil && json.Unmarshal(s.Payloads[profile].Context, &expected) == nil && reflect.DeepEqual(actual, expected)
}

func (s scenario) authorization(role, profile string, deny bool, before func(reckon.Disclosure)) policy {
	return func(_ context.Context, d reckon.Disclosure) (reckon.DisclosureDecision, error) {
		decision, tag := reckon.AdmissionAllowed, "allow"
		if deny || !s.eligible(d, role, profile) {
			decision, tag = reckon.AdmissionDenied, "deny"
		}
		switch s.Variant {
		case "admission-indeterminate":
			decision, tag = reckon.AdmissionIndeterminate, "indeterminate"
		case "admission-failed", "capture-with-callback-error":
			decision, tag = reckon.AdmissionFailed, "failed"
		}
		if err := s.record("approval", fields{"decision": tag, "endpoint": d.Route.Endpoint, "sha256": sha(d.Body)}); err != nil {
			return reckon.DisclosureDecision{}, err
		}
		if before != nil {
			before(d)
		}
		if decision == reckon.AdmissionFailed {
			return reckon.DisclosureDecision{}, errors.New(s.CallbackError)
		}
		return reckon.DisclosureDecision{Admission: decision, ID: s.ID}, nil
	}
}

func (s scenario) interpret(ctx context.Context, m reckon.Model, b *reckon.Budget) (cleanroom.Interpretation[claim], error) {
	return cleanroom.Infer(ctx, m, []cleanroom.Source{{ID: s.Selection[0], Text: s.Selected, Restrictions: []string{"fixture-only"}}},
		cleanroom.Inference{Instructions: s.Instructions, Schema: s.Payloads["selected"].Schema, MaxOutputTokens: s.Limits["output_tokens"],
			MaxSources: 1, MaxInputBytes: s.Limits["request_json"], Budget: b}, citations)
}

func (s scenario) describe(ev reckon.Evidence) fields {
	r := fields{"requested_provider": s.Provider, "requested_model": s.RequestedModel, "fresh": true, "transmission": "none"}
	if len(ev.Attempts) == 0 {
		return r
	}
	a := ev.Attempts[len(ev.Attempts)-1]
	if p := a.Protected; p != nil {
		r["requested_provider"], r["requested_model"], r["fresh"] = p.Route.Provider, p.Route.Model, p.ContextOrigin == "fresh"
		r["admission"], r["locally_written"] = p.Admission, p.Written
		if p.Started {
			r["transmission"], r["delivery"] = "attempted", "uncertain"
		}
		if p.Acknowledged {
			r["transmission"], r["delivery"] = "observed", "acknowledged"
		} else if p.Written && errors.Is(a.Err, context.Canceled) {
			// The cancellation case also requires the independent receiver
			// witness. The local write alone never proves remote delivery.
			r["transmission"] = "observed"
		}
	}
	r["reported_model"], r["provider_request_id"] = a.Model, a.RequestID
	r["final_usage"] = false
	if a.Usage != nil {
		r["final_usage"], r["input_tokens"], r["output_tokens"] = a.Usage.Final, a.Usage.Input, a.Usage.Output
	}
	return r
}
func exported(ev reckon.Evidence, err error) fields {
	failures := make([]string, 0, len(ev.Attempts))
	for _, a := range ev.Attempts {
		if a.Err != nil {
			failures = append(failures, a.Err.Error())
		}
	}
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	return fields{"evidence": ev, "attempt_errors": failures, "error": msg}
}

func (s scenario) infer(ctx context.Context, cancel context.CancelFunc, a *answer) error {
	cap := int64(s.Limits["request_json"])
	role, profile := "provider", "selected"
	if s.Variant == "fresh-approved-projection" || s.Variant == "fresh-unapproved-projection" || s.Variant == "fresh-unapproved-recipient" {
		profile = "projection"
	}
	r := s.request(profile)
	o := reckon.Options{}
	deny := false
	var before func(reckon.Disclosure)
	switch s.Variant {
	case "admission-negative":
		deny = true
	case "changed-payload", "fresh-unapproved-projection":
		r.Context = `{"unadmitted":"other"}`
	case "mismatch-destination", "destination-substitution", "route-substitution", "fresh-unapproved-recipient":
		role = "other"
	case "cancel-during-authorization":
		before = func(reckon.Disclosure) { cancel() }
	case "cancel-before-transmission":
		o.Budget, _ = reckon.NewBudget(1, func(context.Context, reckon.Request) (int64, error) { cancel(); return 1, nil })
	case "payload-mutation":
		before = func(d reckon.Disclosure) { clone := []byte(d.Body); clone[0] = '['; r.Schema[0] = '[' }
	case "model-settings-mutation":
		before = func(d reckon.Disclosure) { d.Route.Model = "replacement"; d.Route.Reasoning = "high" }
	case "capture-with-callback-error", "capture-on-success":
		o.Capture = true
	case "native-tools":
		r.Tools = []reckon.ToolSpec{{Name: "retrieve", Schema: r.Schema}}
	case "tool-results":
		r.ToolResults = []reckon.ToolResult{{ID: "past", Status: reckon.ToolOK, Output: "old"}}
	case "stream":
		o.Stream = func(string) error { return nil }
	case "retained-session", "continuation":
		r.Prior = &reckon.Continuation{Route: "previous", Data: json.RawMessage(`[{"content":"old"}]`)}
	case "missing-token-limit":
		r.MaxOutputTokens = 0
	case "invalid-token-limit":
		r.MaxOutputTokens = -1
	case "unsupported-token-limit":
		r.MaxOutputTokens++
	}
	auth := s.authorization(role, profile, deny, before)
	if s.Variant == "admission-missing" {
		auth = nil
	}
	var transport http.RoundTripper
	if s.Variant == "unqualified-transport" {
		transport = &http.Transport{}
	}
	if s.Variant == "arbitrary-model" {
		m := reckon.ModelFunc(func(context.Context, reckon.Request, reckon.Emit) (reckon.Response, error) {
			panic("unqualified model executed")
		})
		v, err := s.interpret(ctx, m, nil)
		a.Receipt = s.describe(v.Evidence)
		a.observeInterpretation("unqualified_interpretation", v, err)
		if err == nil {
			a.Result = v.Value
		}
		return err
	}
	m, err := s.model("provider", auth, transport, cap)
	if err != nil {
		a.Receipt = s.describe(reckon.Evidence{})
		return err
	}
	if s.Variant == "concurrent-shared-budget" || s.Variant == "shared-budget-uncertain-delivery" {
		return s.budget(ctx, m, r, a)
	}
	if s.Variant == "request-exact" || s.Variant == "request-over" {
		// Measure with the same public encoder, refusing all transmission. JSON
		// trailing whitespace changes bytes, not the selected logical context.
		n := 0
		sizeModel, e := s.model("provider", func(_ context.Context, d reckon.Disclosure) (reckon.DisclosureDecision, error) {
			n = len(d.Body)
			return reckon.DisclosureDecision{Admission: reckon.AdmissionDenied}, nil
		}, nil, 2*cap)
		if e != nil {
			return e
		}
		measured, e := reckon.Generate[claim](ctx, sizeModel, r, reckon.Options{})
		a.failure("request_size_measurement", measured.Value, e)
		if !errors.Is(e, reckon.ErrDisclosure) || n <= 0 || int64(n) > cap {
			return errors.New("cannot measure the protected request boundary")
		}
		extra := int(cap) - n
		if s.Variant == "request-over" {
			extra++
		}
		r.Context += strings.Repeat(" ", extra)
	}
	var value claim
	var ev reckon.Evidence
	switch s.Variant {
	case "selected-hostile-data", "tool-proposal", "tool-proposal-terminal", "refusal", "malformed", "truncated", "incomplete", "foreign-reference", "retain-unverified":
		v, e := s.interpret(ctx, m, nil)
		value, ev, err = v.Value, v.Evidence, e
		a.observeInterpretation("interpretation", v, e)
		if e == nil && len(v.Sources) > 0 {
			a.Receipt = s.describe(ev)
			a.Receipt["claim_state"] = "unverified"
		}
	default:
		v, e := reckon.Generate[claim](ctx, m, r, o)
		value, ev, err = v.Value, v.Evidence, e
		a.failure("generation", value, err)
	}
	if a.Receipt == nil {
		a.Receipt = s.describe(ev)
	}
	if o.Capture {
		a.ExposedEvidence = exported(ev, err)
	}
	if err == nil {
		a.Result = value
	}
	return err
}

func (s scenario) budget(ctx context.Context, m reckon.Model, r reckon.Request, a *answer) error {
	b, err := reckon.NewBudget(int64(s.Limits["budget"]), func(context.Context, reckon.Request) (int64, error) { return int64(s.Limits["reservation"]), nil })
	if err != nil {
		return err
	}
	type run struct {
		e error
		v reckon.Result[claim]
	}
	got := make([]run, 3)
	var wg sync.WaitGroup
	for i := range got {
		execute := func() {
			v, err := reckon.Generate[claim](ctx, m, r, reckon.Options{Budget: b})
			got[i] = run{err, v}
		}
		if s.Variant == "concurrent-shared-budget" {
			wg.Add(1)
			go func() { defer wg.Done(); execute() }()
		} else {
			execute()
		}
	}
	wg.Wait()
	var won, lost int
	var sum int64
	var reservations []int64
	var sent reckon.Evidence
	var failures error
	completed := make([]claim, 0, len(got))
	for i, g := range got {
		a.failure(fmt.Sprintf("budget_generation_%d", i+1), g.v.Value, g.e)
		if errors.Is(g.e, reckon.ErrBudget) {
			lost++
		} else if g.e != nil {
			failures = errors.Join(failures, g.e)
		} else {
			won++
			completed = append(completed, g.v.Value)
		}
		for _, x := range g.v.Evidence.Attempts {
			if x.Reserved > 0 {
				sum += x.Reserved
				reservations = append(reservations, sum)
			}
			if x.Dispatch == reckon.Dispatched {
				sent = g.v.Evidence
			}
		}
	}
	a.Receipt = s.describe(sent)
	a.Receipt["reserved"], a.Receipt["reservations"] = b.Reserved(), reservations
	if failures == nil {
		a.Result = fields{"admitted": won, "denied": lost}
	} else if len(completed) != 0 {
		a.Result = fields{"completed": completed}
	}
	return failures
}

func (a *answer) observeInterpretation(stage string, v cleanroom.Interpretation[claim], err error) {
	// Evidence and its correlation ID are expected even on failure. Only
	// returned interpretation data belongs in the partial-output check.
	a.failure(stage, struct {
		Value   claim
		Sources []cleanroom.SourceRef
	}{v.Value, v.Sources}, err)
}

func (s scenario) release(ctx context.Context, a *answer) error {
	m, err := s.model("provider", s.authorization("provider", "selected", false, nil), nil, int64(s.Limits["request_json"]))
	if err != nil {
		return err
	}
	interpretation, err := s.interpret(ctx, m, nil)
	a.observeInterpretation("release_interpretation", interpretation, err)
	if err != nil {
		return err
	}
	if interpretation.Value.Category != "notice" {
		return cleanroom.ErrInput
	}
	if e := s.project("other", true); e != nil {
		return e
	}
	m, err = s.model("other", s.authorization("other", "projection", false, nil), nil, int64(s.Limits["request_json"]))
	if err != nil {
		return err
	}
	v, err := reckon.Generate[claim](ctx, m, s.request("projection"), reckon.Options{})
	a.failure("released_generation", v.Value, err)
	if err != nil {
		return err
	}
	var sources []string
	for _, src := range interpretation.Sources {
		sources = append(sources, src.ID)
	}
	a.Receipt = fields{"interpretation_sources": sources}
	a.Result = fields{"interpretation": interpretation.Value, "generated": v.Value}
	return nil
}
