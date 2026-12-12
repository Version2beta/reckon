# reckon

*Put a model on a flowchart, not a flowchart in a model.*

Probabilistic reasoning in deterministic software: A code-first inference library for Go. Compose deterministic software and probabilistic reasoning into simple, secure, and demonstrably correct applications.

reckon makes model inference a practical part of ordinary Go programming. Use it when software needs judgment, interpretation, classification, extraction, selection, or bounded investigation. Keep the surrounding application, its state, its rules, and its authority in conventional code.

reckon is not an agent framework. A bounded agent is one way to implement an inference operation, not the architecture of the application.

## The approach

Code-first agentic architecture[^code-first] uses deterministic software to collect evidence, reduce problems, establish constraints, and act on results. Models address the remaining problems that require judgment.

Prefer small inference operations with one well-defined reasoning responsibility. Decompose complex work along meaningful boundaries, materialize intermediate results as typed data, and accumulate useful knowledge rather than repeatedly reconstructing it from conversation history. Combine these results through ordinary code and verify them independently wherever practical.

Decomposition is a design preference, not a requirement to maximize model calls. Balance correctness, clarity, latency, and total cost.

The same principles apply to this library: reduce complexity before introducing abstractions, and introduce abstractions when actual use demonstrates their value.

## Using reckon

An application might use a model to select useful pages from a deterministically constructed website inventory:

```go
func selectPages(ctx context.Context, inventory SiteInventory) (PageSelection, error) {
    request := buildSelectionRequest(inventory)
    result, err := reckon.Generate[PageSelection](ctx, model, request)
    if err != nil {
        return PageSelection{}, err
    }
    if err := validateSelection(inventory, result.Value); err != nil {
        return PageSelection{}, err
    }
    return result.Value, nil
}
```

This example is illustrative, not a prescribed API. The application owns its domain types, context construction, semantic validation, and subsequent actions. The library handles model communication, typed response decoding, and execution evidence.

If selecting pages requires further investigation, the implementation can expose narrowly scoped tools and use a bounded model-and-tool loop. The surrounding application's contract need not change.

Applications can also use model execution and tool execution independently and compose their own execution strategies in Go.

## Initial capabilities

### Model execution

Provide direct model requests without requiring an agent, session, workflow, or persistent storage. Support complete responses and streaming, with explicit cancellation and documented handling of partial responses, errors, and usage.

OpenAI, Anthropic, and Amazon Bedrock have independently usable provider adapters. See [direct OpenAI and Bedrock execution](docs/provider-execution.md) for explicit API billing routes and the offline comparison. Official provider SDKs may be used. Preserve access to relevant provider-specific capabilities without requiring a comprehensive common model catalog or lowest-common-denominator interface.

Select the provider, model, reasoning settings, and authorized authentication route explicitly. Do not silently substitute models, change billing routes, or fall back to another provider. Do not depend on a third-party agent harness.

### Typed inference and context

Make it straightforward to encode Go values as model inputs and obtain validated, typed Go outputs. Support explicit structured response schemas and use provider-native structured output where supported. Validate responses locally; do not silently coerce invalid values or present malformed, refused, or incomplete responses as successful typed results.

Context engineering starts by defining the structure of the information required for a particular reasoning responsibility. The application's domain model, the typed context selected for an inference, and the encoding dispatched to the model are distinct. Applications construct the context for each invocation from whichever data they choose.

Support interchangeable encodings, including JSON, ordinary Go text templates, and application-defined encoders. Developers can experiment with context structures and encodings without changing the reasoning task or output contract. Make the context actually dispatched inspectable subject to application disclosure and retention policies. Do not introduce a context framework, universal knowledge representation, automatic context optimizer, or additional templating language.

A conversation is optional, not the primary representation of application knowledge. Do not implicitly append history, compact context, retrieve knowledge, or persist data.

Support explicit continuation within a bounded investigation. Preserve provider-specific continuation information where needed; cross-provider translation of opaque state is not an initial requirement.

Typed results must be usable independently of their execution history, including as inputs to subsequent deterministic or probabilistic operations.

### Tools and bounded investigation

Expose ordinary application-defined Go capabilities to models through explicit tool descriptions and validated arguments. The underlying capabilities remain independently callable and testable without a model.

Provide a simple, bounded model-and-tool execution loop, using the same publicly accessible mechanisms available for custom Go execution strategies. Tools must be explicitly made available for an execution; application authorization must be enforceable before dispatch. Invalid, denied, and failed calls must be distinguishable. Never execute incomplete streamed tool arguments.

No built-in shell, filesystem, browser, or network tools are required. The application determines which capabilities exist and what they may do. There is no implied permission to execute external effects merely because a model proposes them.

### Limits and execution evidence

Make model execution observable and resource consumption accountable, including on failed or canceled executions. Provide structured evidence of requests, responses, tool proposals and outcomes, termination, usage, timing, and errors as applicable. Correlate evidence with its invocation so applications can associate it with intermediate and final results.

Distinguish provider-reported usage, estimated expenditure, reserved resources, and unknown consumption. Where an application supplies a spending limit, enforce admission before dispatch using a defensible reservation bound; refuse dispatch when such a bound cannot be established. A local estimate is not a guarantee of the provider's invoice.

Bound investigations by finite request and tool-call limits and support deadlines through Go contexts. Account for every dispatched attempt. Do not silently retry a request or tool action that may already have taken effect. Distinguish known non-execution from uncertain execution and preserve that uncertainty in the result.

Make evidence available to callers without requiring a database or telemetry service. Sensitive payload capture and retention must be deliberate; do not expose credentials or silently log prompts and tool results.

### Testing and evaluation

Applications must be able to substitute a scripted model and test inference behavior, context construction, tool authorization, resource limits, and failure handling without making live model calls.

A valid structured response does not establish that its claims are true. Semantic validation and objective satisfaction belong to application-defined evaluation. The library should make alternative models, instructions, contexts, tools, and execution strategies independently measurable without introducing an evaluation framework.

## Boundaries

Go is the orchestrator. The library does not provide a workflow language, graph engine, business process manager, general-purpose agent hierarchy, autonomous planning framework, knowledge database, general-purpose retrieval system, durable execution engine, or sandbox. Optional mechanisms for bounded HTTP acquisition and protected inference fit this boundary: Go still selects sources, authorizes disclosures, and owns effects.

Application code owns business rules, application state, knowledge representations, authorization decisions, persistence, and orchestration. The library supplies execution mechanisms and enforceable boundaries for model interactions. It is not a substitute for application-level security or isolation.

Keep the simple case simple. Do not require an operation-definition object, callback system, global registry, or configuration framework merely to make one typed inference request. More sophisticated capabilities must be independently accessible. Favor narrow interfaces, explicit ownership, ordinary Go composition, and minimal dependencies.

## First consumer and acceptance

Makeready Comps is the first intended consumer. It discovers websites and constructs inventories and evidence using deterministic code. The model helps select pages worth collecting and returns a structured selection with reasons.

The integrated application must support explicit page selection without a model, a requested page count, and model-selected page counts within an independently enforced collection ceiling. Comps owns URL validation, network access policy, collection budgets, fetching, and report generation. The library must not contain website-specific logic.

Initial library acceptance must demonstrate:

- A typed single-request inference, usable without an agent or persistence.
- Multiple inference operations composed with ordinary Go, including a typed intermediate result and freshly constructed context.
- A bounded tool-assisted inference, including denied or invalid tool calls and exhausted limits.
- Observable cancellation, provider failures, uncertain usage, and malformed or incomplete results, with no unauthorized retries or effects.
- Provider adapters exercised against controlled transports, plus a small authorized live demonstration for each supported initial provider.
- The Comps selection use case, with independently validated output and no model calls in explicit-selection mode.

Use focused behavioral tests and native Go checks, including race tests where concurrency is involved. Live requests require separate authorization, supported credentials and agreed limits. If unavailable, report the live acceptance obligation as unverified rather than substituting offline evidence.

## Optional controlled information acquisition and inference

Use opt-in authorization of the exact encoded request before direct provider dispatch, fresh tool-free interpretation in `reckon/cleanroom`, and policy-bound public HTTP retrieval in `reckon/web`. A Go-controlled investigation can authorize a tool call separately from disclosing its result. Existing inference and tool APIs do not require protected configuration.

See the [usage and offline examples](examples/secureacquisition/README.md) and the [controlled information acquisition contract](docs/secure-acquisition/README.md). The acceptance owner [approved A–C against the offline behavioral contract](docs/secure-acquisition/acceptance-decision.md). Live provider qualification is separate and remains unverified. Subscription-backed authentication is deferred.

## Development status

This is the initial product contract. The public API is provisional and may evolve as we learn from Comps and other real consumers. Do not introduce compatibility infrastructure for an API that has not yet stabilized.

The repository and Go module path is `github.com/Version2beta/reckon`, with package name `reckon`. The project is initialized on `main` and licensed under MIT. Subscription-backed access is not assumed to be available or authorized for independent clients.

Develop the initial scope using readme-loop v0.2.0: agree through the README, implement freely, and accept through independently owned behavioral evidence. Keep preparation and verification proportional to risk. Do not introduce infrastructure for deferred capabilities merely to anticipate their eventual use.

See [Go API usage and verification](docs/usage.md) for the provisional implementation and offline checks. Live provider acceptance is separate.

[^code-first]: M. Robert Martin, [Code-First Agentic Architecture](https://github.com/Version2beta/version2beta/blob/ad4d58d82e2fa26f32df8ce8a2afacda9b2dd1dc/content/writing/code-first-agentic-architecture.md).
