package reckon_test

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Version2beta/reckon"
)

func ExampleGenerate() {
	// The caller owns the selected context, reasoning task, and response schema.
	input, err := reckon.JSONContext(struct{ Items []string }{[]string{"about", "contact"}})
	if err != nil {
		panic(err)
	}
	model := reckon.ModelFunc(func(_ context.Context, r reckon.Request, _ reckon.Emit) (reckon.Response, error) {
		return reckon.Response{State: reckon.Complete, Text: `{"count":2}`}, nil
	})
	r := reckon.Request{
		Instructions:    "Count the items in this inventory.",
		Context:         input,
		Schema:          json.RawMessage(countSchema),
		MaxOutputTokens: 64,
	}
	result, err := reckon.Generate[answer](context.Background(), model, r, reckon.Options{})
	if err != nil {
		panic(err)
	}
	fmt.Println(result.Value.Count)
	// Output: 2
}
