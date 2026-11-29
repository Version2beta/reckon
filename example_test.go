package reckon_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"text/template"

	"github.com/Version2beta/reckon"
)

type exampleCount struct {
	Count int `json:"count"`
}

func countRequest(task, input string) reckon.Request {
	return reckon.Request{
		Instructions:    task,
		Context:         input,
		MaxOutputTokens: 128,
		Schema:          json.RawMessage(`{"type":"object","properties":{"count":{"type":"integer"}},"required":["count"],"additionalProperties":false}`),
	}
}

func countReply(n int) reckon.Response {
	return reckon.Response{State: reckon.Complete, Text: fmt.Sprintf(`{"count":%d}`, n)}
}

// These examples use scripted replies to run without credentials or spending.
// The same calls accept a client created with openai.New or anthropic.New.
func replyWithCount(n int) reckon.Model {
	return reckon.ModelFunc(func(context.Context, reckon.Request, reckon.Emit) (reckon.Response, error) {
		return countReply(n), nil
	})
}

func ExampleGenerate() {
	ctx := context.Background()
	r := countRequest("Count the named pages.", "About, Contact")
	result, err := reckon.Generate[exampleCount](ctx, replyWithCount(2), r, reckon.Options{})
	if err != nil {
		panic(err)
	}
	fmt.Println(result.Value.Count)
	// Output: 2
}

func ExampleGenerate_template() {
	ctx := context.Background()
	fields := struct{ Pages []string }{Pages: []string{"About", "Contact"}}
	tmpl := template.Must(template.New("pages").Parse("Pages:\n{{range .Pages}}- {{.}}\n{{end}}"))
	input, err := reckon.TemplateContext(tmpl, fields)
	if err != nil {
		panic(err)
	}
	r := countRequest("Count the named pages.", input)
	result, err := reckon.Generate[exampleCount](ctx, replyWithCount(2), r, reckon.Options{})
	if err != nil {
		panic(err)
	}
	fmt.Println(result.Value.Count)
	// Output: 2
}

func ExampleGenerate_composition() {
	ctx := context.Background()
	// Script the first judgment. Fixture code for the second call uses only
	// the newly selected context, not the text or history from the first.
	first, err := reckon.Generate[exampleCount](ctx, replyWithCount(2),
		countRequest("Count the named pages.", "About, Contact"), reckon.Options{})
	if err != nil {
		panic(err)
	}
	type capacity struct{ Current, Limit int }
	input, err := reckon.JSONContext(capacity{Current: first.Value.Count, Limit: 5})
	if err != nil {
		panic(err)
	}
	remaining := reckon.ModelFunc(func(_ context.Context, r reckon.Request, _ reckon.Emit) (reckon.Response, error) {
		var selected capacity
		if err := json.Unmarshal([]byte(r.Context), &selected); err != nil {
			return reckon.Response{}, err
		}
		return countReply(selected.Limit - selected.Current), nil
	})
	result, err := reckon.Generate[exampleCount](ctx, remaining,
		countRequest("How many more pages fit within the limit?", input), reckon.Options{})
	if err != nil {
		panic(err)
	}
	fmt.Println(result.Value.Count)
	// Output: 3
}

func ExampleInvestigate() {
	ctx := context.Background()
	stock := []string{"red", "blue"}
	available := func() int { return len(stock) } // Ordinary Go; callable without a model.
	tool := reckon.Tool{
		Spec: reckon.ToolSpec{
			Name: "available", Description: "Read the current stock count.",
			Schema: json.RawMessage(`{"type":"object","properties":{},"required":[],"additionalProperties":false}`),
		},
		Run: func(context.Context, json.RawMessage) (string, error) { return strconv.Itoa(available()), nil },
	}
	allow := func(_ context.Context, c reckon.ToolCall) bool { return c.Name == "available" }
	model := reckon.ModelFunc(func(_ context.Context, r reckon.Request, _ reckon.Emit) (reckon.Response, error) {
		if r.Prior == nil {
			return reckon.Response{State: reckon.NeedsTools,
				Continuation: &reckon.Continuation{Route: "example", Pending: []string{"stock-1"}},
				Calls:        []reckon.ToolCall{{ID: "stock-1", Name: "available", Arguments: json.RawMessage(`{}`)}},
			}, nil
		}
		n, err := strconv.Atoi(r.ToolResults[0].Output)
		if err != nil {
			return reckon.Response{}, err
		}
		return countReply(n), nil
	})
	result, err := reckon.Investigate[exampleCount](ctx, model,
		countRequest("Find and report the current stock count.", "Use the stock tool."),
		[]reckon.Tool{tool}, allow, reckon.Limits{Requests: 2, ToolCalls: 1}, reckon.Options{})
	if err != nil {
		panic(err)
	}
	fmt.Println(result.Value.Count)
	// Output: 2
}
