// This comparative example invokes both official wire adapters against local
// in-process receivers. It has no live mode and never reads credentials.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/bedrock"
	"github.com/Version2beta/reckon/openai"
	"github.com/aws/aws-sdk-go-v2/aws"
)

// A run uses a caller-selected adapter, budget, and estimation policy. Both
// routes see the same synthetic task. There is no fallback or implicit retry.
func evaluate(ctx context.Context, m reckon.Model, budget *reckon.Budget, estimate func(reckon.Usage) (int64, bool)) (report, error) {
	if budget == nil {
		return report{}, errors.New("comparison requires an explicit attempt budget")
	}
	type count struct {
		Count int `json:"count"`
	}
	v, err := reckon.Generate[count](ctx, m, reckon.Request{
		Instructions: "Count the page names and return the count.", Context: "About\nContact", MaxOutputTokens: 32,
		Schema: json.RawMessage(`{"type":"object","properties":{"count":{"type":"integer"}},"required":["count"],"additionalProperties":false}`),
	}, reckon.Options{Budget: budget, Estimate: estimate})
	if len(v.Evidence.Attempts) != 1 {
		return report{}, errors.New("expected an attempt receipt")
	}
	a := v.Evidence.Attempts[0]
	r := report{Route: a.RequestedRoute, RequestID: a.RequestID, ReportedModel: a.Model, ReportedTier: a.ReportedTier,
		Usage: a.Usage, ReservedNanoUSD: a.Reserved, EstimatedNanoUSD: a.Estimated, Delivery: a.Delivery, Elapsed: a.Duration.String()}
	if err != nil {
		return r, err
	}
	r.Count = &v.Value.Count
	if v.Value.Count != 2 {
		return r, errors.New("comparison returned an incorrect count")
	}
	return r, nil
}

type report struct {
	Route                                  *reckon.ProviderRoute
	RequestID, ReportedModel, ReportedTier string
	Usage                                  *reckon.Usage
	ReservedNanoUSD                        int64
	EstimatedNanoUSD                       *int64
	Delivery                               *reckon.Delivery
	Elapsed                                string
	Count                                  *int
}

type receiver struct {
	body     string
	requests int
}

func (r *receiver) RoundTrip(req *http.Request) (*http.Response, error) {
	r.requests++
	if r.requests != 1 {
		return nil, errors.New("comparison attempted a second request")
	}
	h := make(http.Header)
	h.Set("Content-Type", "application/json")
	h.Set("X-Request-Id", "fixture-openai")
	h.Set("X-Amzn-Requestid", "12345678-abcd-4321-abcd-1234567890ab")
	return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(r.body)), ContentLength: int64(len(r.body))}, nil
}

func offline(ctx context.Context) ([]report, error) {
	first := &receiver{body: `{"status":"completed","model":"fixture-openai","service_tier":"default","output":[{"type":"message","content":[{"type":"output_text","text":"{\"count\":2}"}]}],"usage":{"input_tokens":11,"output_tokens":3}}`}
	second := &receiver{body: `{"output":{"message":{"role":"assistant","content":[{"text":"{\"count\":2}"}]}},"stopReason":"end_turn","usage":{"inputTokens":13,"outputTokens":4,"totalTokens":17},"metrics":{"latencyMs":1},"serviceTier":{"type":"default"}}`}
	direct, err := openai.New(openai.Config{APIKey: "fixture", Model: "fixture-openai", Project: "proj_fixture", ReasoningEffort: "none", Timeout: time.Second, Transport: first})
	if err != nil {
		return nil, err
	}
	awsModel, err := bedrock.New(bedrock.Config{Region: "us-west-2", Model: "amazon.fixture", Account: "fixture-only", StructuredOutput: true, Timeout: time.Second,
		Credentials: aws.Credentials{AccessKeyID: "fixture", SecretAccessKey: "not-a-secret"}, Transport: second})
	if err != nil {
		return nil, err
	}
	var result []report
	for _, m := range []reckon.Model{direct, awsModel} {
		// Synthetic unit prices and ceilings for this fixture, not live rates.
		const reserve = 2048*5 + 32*17
		b, err := reckon.NewBudget(reserve, func(context.Context, reckon.Request) (int64, error) { return reserve, nil })
		if err != nil {
			return result, err
		}
		r, err := evaluate(ctx, m, b, func(u reckon.Usage) (int64, bool) {
			if u.Input == nil || u.Output == nil || !u.Final || *u.Input > 2048 || *u.Output > 32 {
				return 0, false
			}
			return *u.Input*5 + *u.Output*17, true
		})
		result = append(result, r)
		if err != nil {
			return result, err
		}
	}
	if first.requests != 1 || second.requests != 1 {
		return result, errors.New("comparison did not reach both receivers")
	}
	return result, nil
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	reports, err := offline(ctx)
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	if e := out.Encode(struct {
		Mode     string
		Attempts []report
	}{"offline-synthetic-not-billing", reports}); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
