# Go API and verification

Use `JSONContext`, `TemplateContext`, or your own Go encoder to fill
`Request.Context`. `Generate[T]` validates a complete response against an
explicit schema and the Go type. For raw responses, including partial text,
use `Execute`. `CallTool` validates and authorizes a proposal for custom
orchestration; `Investigate[T]` adds a bounded loop. The
[four runnable examples](../example_test.go) cover direct typed requests,
templated context, composition, and a bounded investigation with a Go tool.
They use `ModelFunc` without credentials. The [Comps example](../examples/comps/) includes a check
against the actual Comps CLI with a scripted model and local site.

The initial schema subset uses closed objects (all properties required)
at the root and when nested, homogeneous arrays, strings (optionally
enumerated), integers, numbers and booleans. Integer values use JSON
integer syntax. Unsupported schema keywords
are rejected, not ignored. Use ordinary Go to check application rules.
An adapter sends the explicit schema to the provider; choose a model that
supports the requested features. A provider rejection does not trigger
unstructured output or a fallback request.

`openai.New` uses the Responses API with an explicit project API key;
`anthropic.New` uses the Messages API with an explicit Claude Console API
key. Anthropic requests need nonempty user context or tool results.
Neither reads credential stores or environment variables. Choose the
account, model and reasoning settings before making calls. The optional
HTTP transport is trusted application code and must honor the same
credential, cancellation, and no-retry rules.

Use `Options.Stream` for synchronous provisional text deltas. A complete
provider terminal response is still required for typed output; a stopped
read does not establish remote cancellation or zero usage. Raw responses
can carry a sensitive `Continuation` for explicit replay on the same
adapter instance. OpenAI requests use `store: false`; provider retention
policies are separate. Do not accept continuation data from untrusted callers.

Evidence captures metadata by default. `Options.Capture` also returns the
instructions, encoded current context, response text and tool payloads;
leave it off if they should not be retained. The model and tools already see the data
they are given. Callers own any retention, disclosure, or logging of
evidence, including errors returned from their own callbacks. A dispatched
attempt is not proof of remote execution. Inspect `Attempt.Dispatch` for
admission rather than inferring it from an error returned by your stream
observer. Missing usage remains unknown, and usage from a partial stream is
marked nonfinal.

For a spending ceiling, pass `NewBudget` a trusted per-request bound in
nanoUSD that covers the chosen billing route, replay and tools as input,
and the maximum output. Without a positive bound the budget will not admit
dispatch. Reservations are cumulative, including when usage is unknown;
they are not reconciled or treated as actual provider charges. An optional
estimate is reported separately from provider token counts and
reservations. Supply deadlines through Go contexts.

Run `go test -race -count=1 ./...` and `go vet ./...` for offline checks.
The local tests cover controlled provider transports, not live API access.
See the [Comps integration instructions](../examples/comps/README.md) for the
cross-repository check. Neither runs a live model.

## Proposed live smoke check (not authorized or run)

Run one non-streaming `Generate` per provider. Count two synthetic page
names with the small closed-object schema from the examples; require
`count=2` and record the provider request ID, model and reported usage.
Use at most 256 output tokens and a 30-second context deadline per attempt.
No tools, replay, caching directives, retries, fallback, or sensitive data.
Stop after the first attempt on each route, even if delivery is uncertain.

| Provider and exact model | Billing route | Base input / output per million tokens | Reservation for one request |
| --- | --- | --- | --- |
| [OpenAI GPT-5 nano](https://developers.openai.com/api/docs/models/gpt-5-nano), `gpt-5-nano-2025-08-07` | Direct Responses API, owner-approved project key and default service tier; minimal reasoning | $0.05 / $0.40 | 21,000,000 nanoUSD ($0.021) |
| [Claude Haiku 4.5](https://platform.claude.com/docs/en/models/haiku-4-5/overview), `claude-haiku-4-5-20251001` | Direct Claude Messages API, owner-approved Console workspace key and standard global pricing; no extended thinking | $1 / $5 | 202,000,000 nanoUSD ($0.202) |

These reservations round up the full published context window at uncached
input rates (400,000 and 200,000 tokens respectively), plus 256 billable
output tokens. Using a full context rather than an estimated prompt size
allows for schema and provider-added input tokens. Use a separate
`NewBudget` for each exact route with a ceiling and per-request reservation
equal to its table amount. Total proposed reservation: **$0.223**. These
are pre-tax usage bounds under the stated pricing, not estimates of the
tiny prompts' invoices. Recheck availability and the account's pricing
before dispatch; do not use a subscription or harness credential as a
substitute. The owner must name the billing project/workspace and approve
credential use and the limits before any model call.
