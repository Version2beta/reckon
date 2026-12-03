//go:build linux

// The owner-reviewed acceptance binding. It uses only Reckon's public APIs.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"reflect"
	"strings"
	"syscall"
	"time"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/cleanroom"
	"github.com/Version2beta/reckon/web"
)

type fields = map[string]any
type payload struct{ Context, Schema json.RawMessage }
type scenario struct {
	ID, Operation, Variant, Provider, Roots, Instructions, Credential, Selected, Projection string
	Selection                                                                               []string
	RequestedModel                                                                          string `json:"requested_model"`
	Reasoning                                                                               string `json:"reasoning_setting"`
	CallbackError                                                                           string `json:"callback_error"`
	AwaitRelease                                                                            bool   `json:"await_fixture_release"`
	FixtureInput                                                                            string `json:"fixture_input_hex"`
	SourceID                                                                                string `json:"source_id"`
	Format                                                                                  string
	URLs                                                                                    map[string]string
	Limits                                                                                  map[string]int
	Payloads                                                                                map[string]payload `json:"payload_inputs"`
	pem                                                                                     []byte
}
type answer struct {
	ID                 string `json:"id"`
	Status             string `json:"status"`
	Result             any    `json:"result"`
	Receipt            fields `json:"receipt,omitempty"`
	Artifact           fields `json:"artifact,omitempty"`
	Derivative         fields `json:"derivative,omitempty"`
	RepeatedDerivative fields `json:"repeated_derivative,omitempty"`
	ExposedEvidence    fields `json:"exposed_evidence,omitempty"`
	CallerContext      string `json:"caller_context"`
	FailureOutputs     fields `json:"failure_outputs,omitempty"`
}

// Preserve values returned with an error. A Go zero value with an error does
// not imply a usable result. Non-nil pointers remain observable even when
// they point to a zero-valued artifact.
func (a *answer) failure(stage string, v any, err error) {
	if err == nil || v == nil || reflect.ValueOf(v).IsZero() {
		return
	}
	if a.FailureOutputs == nil {
		a.FailureOutputs = fields{}
	}
	a.FailureOutputs[stage] = v
}

func main() {
	input := bufio.NewReaderSize(os.Stdin, 65536)
	line, err := input.ReadSlice('\n')
	if err != nil {
		panic(err)
	}
	var s scenario
	if err = json.Unmarshal(line, &s); err != nil {
		panic(err)
	}
	s.pem, err = os.ReadFile(s.Roots)
	if err != nil {
		panic(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGUSR1)
	defer stop()
	var cancel context.CancelFunc
	switch {
	case strings.HasSuffix(s.Variant, "-caller-deadline"):
		ctx, cancel = context.WithTimeout(ctx, s.milliseconds("short_ms"))
	case s.Variant == "cancel-during-authorization" || s.Variant == "cancel-before-transmission":
		ctx, cancel = context.WithCancel(ctx)
	case s.Operation == "extraction" && s.Variant == "canceled":
		ctx, cancel = context.WithCancel(ctx)
		cancel()
	}
	if cancel != nil {
		// Release the caller's resources only after the fixture has observed
		// the library return and released the driver (or for explicit stimuli).
		defer cancel()
	}
	a := answer{ID: s.ID}
	switch s.Operation {
	case "inference":
		err = s.infer(ctx, cancel, &a)
	case "release":
		err = s.release(ctx, &a)
	case "acquisition":
		err = s.acquire(ctx, &a)
	case "extraction":
		err = s.extract(ctx, &a)
	case "composition":
		err = s.compose(ctx, &a)
	case "investigation":
		err = s.investigate(ctx, &a)
	default:
		panic("unknown application operation")
	}
	a.Status = classify(err)
	a.CallerContext = classify(ctx.Err())
	if ctx.Err() == nil {
		a.CallerContext = "active"
	}
	if len(a.FailureOutputs) != 0 {
		// The frozen oracle already requires a null result on failure. Make
		// unexpected intermediate failure values visible to that check too.
		a.Result = a.FailureOutputs
	}
	if err = json.NewEncoder(os.Stdout).Encode(a); err != nil {
		panic(err)
	}
	// At this point the library operation has returned. Do not close product
	// resources on its behalf; hold the process open until the observer releases it.
	if s.AwaitRelease {
		_, _ = io.Copy(io.Discard, input)
	}
}

func classify(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, web.ErrLimit) || errors.Is(err, cleanroom.ErrLimit) || errors.Is(err, reckon.ErrWireLimit) || errors.Is(err, reckon.ErrBudget) || errors.Is(err, reckon.ErrLimit):
		return "limit"
	default:
		return "rejected"
	}
}
func (s scenario) milliseconds(name string) time.Duration {
	return time.Duration(s.Limits[name]) * time.Millisecond
}

// Only fixture application decisions use this private observation channel.
// It is not used for model or retrieval traffic and never receives credentials.
var controls = &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}

func (s scenario) record(tag string, value fields) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	r, err := controls.Post(s.URLs["control"]+"/"+tag, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusNoContent {
		return fmt.Errorf("control recorder status %d", r.StatusCode)
	}
	return nil
}
func sha(b string) string { h := sha256.Sum256([]byte(b)); return hex.EncodeToString(h[:]) }
func (s scenario) project(role string, allow bool) error {
	d := "deny"
	if allow {
		d = "allow"
	}
	if err := s.record("projection", fields{"decision": d, "endpoint": s.URLs[role], "context": s.Payloads["projection"].Context}); err != nil {
		return err
	}
	if !allow {
		return reckon.ErrDisclosure
	}
	return nil
}
