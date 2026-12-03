package secureacquisition_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/cleanroom"
	"github.com/Version2beta/reckon/openai"
)

func Example_extraction() {
	limits := cleanroom.ExtractLimits{InputBytes: 4096, OutputBytes: 512, Items: 128, Timeout: time.Second}
	d, err := cleanroom.Extract(context.Background(), "bulletin-3", "text/html", []byte(`<p>The notice is open.</p><script>displayMore()</script>`), limits)
	if err != nil {
		panic(err)
	}
	fmt.Println(d.SourceID, d.Method, d.Text)
	// Output: bulletin-3 static-html-text The notice is open.
}

func Example_refusingProviderDisclosure() {
	// This disposable value is not a usable credential. The application denies
	// this disclosure, so the example cannot enter the HTTP transport.
	m, err := openai.NewProtected(openai.Config{Model: "chosen-model", APIKey: "placeholder"}, reckon.ProtectedOptions{
		Purpose: "classify a notice", Account: "unapproved-destination", RequestBytes: 4096, ResponseBytes: 4096, MaxOutputTokens: 128, Timeout: time.Second,
		Authorize: func(_ context.Context, d reckon.Disclosure) (reckon.DisclosureDecision, error) {
			fmt.Println(d.Route.Provider, d.Purpose)
			return reckon.DisclosureDecision{Admission: reckon.AdmissionDenied}, nil
		},
	}, nil)
	if err != nil {
		panic(err)
	}
	type result struct {
		Source string `json:"source"`
	}
	v, err := cleanroom.Infer(context.Background(), m, []cleanroom.Source{{ID: "notice", Text: "Evidence to classify"}}, cleanroom.Inference{
		Instructions: "Name the source", MaxSources: 1, MaxInputBytes: 1024, MaxOutputTokens: 128,
		Schema: json.RawMessage(`{"type":"object","properties":{"source":{"type":"string"}},"required":["source"],"additionalProperties":false}`),
	}, func(r result) []string { return []string{r.Source} })
	fmt.Println(errors.Is(err, reckon.ErrDisclosure), v.Evidence.Attempts[0].Dispatch)
	// Output:
	// openai classify a notice
	// true not_dispatched
}
