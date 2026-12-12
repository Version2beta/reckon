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
account, model and reasoning settings before making calls. See the [direct
provider guide](provider-execution.md) for OpenAI organization/project and
serving-tier selection, the Bedrock SigV4 adapter, and the offline comparison. For
`gpt-6-luna`, set `openai.Config.ReasoningEffort` (for example, `"none"`;
the older `"minimal"` is not supported). For `claude-haiku-5-5`, set
`anthropic.Config.ReasoningEffort` (for example, `"low"`) to explicitly use
adaptive thinking. Leaving it unset keeps the model's default, not
necessarily no thinking. `ThinkingBudget` is only for models that still
accept the [legacy manual budget](https://platform.claude.com/docs/en/models/haiku-5-5/migration-guide#configure-thinking);
do not set it together with adaptive effort. The optional HTTP transport
is trusted application code and must honor the same credential,
cancellation, and no-retry rules.

Use `Options.Stream` for synchronous provisional text deltas. A complete
provider terminal response is still required for typed output. Provisional
OpenAI deltas may include commentary; labelled commentary is excluded from
the completed answer. A stopped read does not establish remote cancellation
or zero usage. Raw responses can carry a sensitive `Continuation` for
explicit replay on the same adapter instance. Keep the Claude conversation
prefix, including instructions and tool definitions, unchanged when replaying
signed thinking blocks. OpenAI requests use `store: false`; provider
retention policies are separate. Do not accept continuation data from untrusted
callers.

Evidence captures metadata by default. `Options.Capture` also returns the
instructions, encoded current context, response text and tool payloads;
leave it off if they should not be retained. The model and tools already see the data
they are given. Callers own any retention, disclosure, or logging of
evidence, including errors returned from their own callbacks. A dispatched
attempt is not proof of remote execution. Inspect `Attempt.Dispatch` for
admission rather than inferring it from an error returned by your stream
observer. Missing usage remains unknown, and usage from a partial stream is
marked nonfinal. Add Claude cache reads and writes to the reported input
count to get total input; OpenAI's input count already includes both.
Reported reasoning is part of the output count, not an extra charge.
The adapters expose aggregate cache writes, not cache-lifetime pricing details.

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

Run one non-streaming `Generate` per provider with instructions
`Count the page names. Return the count.`, context `About\nContact` (a
newline between the names), and the closed count schema from the examples.
Require `count=2` and record the provider request ID, returned model, and
reported usage. Give each generation a 30-second context deadline. Cap the
generation JSON body at 1 KiB before network I/O and use no tools, replay,
cache directives, retries, fallback, or sensitive data. Stop after the
first generation attempt on each route, even if delivery is uncertain.

| Exact model | Direct billing route and settings | Input / output per million tokens (USD) | Output cap | Reservation |
| --- | --- | --- | ---: | ---: |
| [`gpt-6-luna`](https://developers.openai.com/api/docs/models/gpt-6-luna) | Approved OpenAI Responses project key, standard tier (`service_tier: "default"`), no regional premium, `reasoning.effort: "none"` | $0.10 / $0.50 at ≤272,000 input; $0.20 / $0.75 above | 256 | 250,000 nanoUSD ($0.00025) |
| [`claude-haiku-5-5`](https://platform.claude.com/docs/en/models/haiku-5-5/overview) | Approved Anthropic Messages workspace key, standard global pricing (verify workspace inference geography), adaptive thinking with `output_config.effort: "low"` | $0.10 / $0.50 at ≤100,000 input; $0.50 / $2.50 above | 512 | 502,000,000 nanoUSD ($0.502) |

The [OpenAI](https://developers.openai.com/api/docs/pricing) and
[Anthropic](https://platform.claude.com/docs/en/about-claude/pricing#long-context-pricing)
long-context rates apply to the full request once its input crosses the
threshold, not just to the excess tokens. Claude's threshold includes cache
reads and writes. The output caps include billable reasoning tokens.

- **OpenAI:** Require a successful [exact input-token preflight](https://developers.openai.com/api/docs/guides/token-counting)
  with at most 1,000 tokens. For this one-off check, run
  `POST /v1/responses/input_tokens` with the exact `model`, `instructions`,
  `input`, `text` (including the schema), and `reasoning` from the frozen
  generation payload, using the same approved project and route. Check
  the generation body against that preflight before sending it; refuse
  dispatch on a missing, invalid, over-limit, or mismatched count. Do not
  substitute a byte or character estimate. The 1,000-token cap also stays
  below the [1,024 visible-token minimum cacheable prefix](https://developers.openai.com/api/docs/guides/prompt-caching),
  so the bound assumes no cache write. At these limits:
  `(1,000 × $0.10 + 256 × $0.50) / 1,000,000 = $0.000228`.
- **Anthropic:** The [count endpoint](https://platform.claude.com/docs/en/build-with-claude/token-counting)
  is an estimate, not an enforceable ceiling. The same small synthetic
  body is required, but the reservation uses the model's 1,000,000-token
  context as a conservative input ceiling and the long-context rates:
  `(1,000,000 × $0.50 + 512 × $2.50) / 1,000,000 = $0.50128`.
  No prompt caching is requested. Do not use an estimate to reduce the
  reservation.

Use a separate `NewBudget` for each route, with the table's reservation
as both the per-request bound and the ceiling. Bind admission to the exact
smoke request, provider configuration and output cap; the one-off caller
owns the body check and OpenAI preflight, not the library. Total proposed
**generation** reserve: **$0.50225** before tax. This is not an invoice
estimate. Before any API call, the owner must name the billing project and
workspace, approve the credential use, and confirm model access, actual
account rates and limits. Confirm the OpenAI preflight is unbilled on the
approved route or obtain separate approval for its cost before calling it.
Do not substitute subscription or harness credentials.
