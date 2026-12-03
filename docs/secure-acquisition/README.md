# Controlled information acquisition and inference

**Product contract.** The [implementation usage and examples](../../examples/secureacquisition/README.md) describe the opt-in A–C paths. Acceptance uses the original contract and harness pinned at `2ca3764b0f1fcec21530ff22c97a064495aedd94`. Subscription-backed authentication (D) is deferred; its qualification findings are retained. Existing APIs do not require any of these capabilities.

Put a model on a flowchart, not a flowchart in a model.

Reckon makes probabilistic reasoning a useful component of deterministic software. Go owns information acquisition, evidence, policy, authorization, state, orchestration, and effects. Models address bounded reasoning responsibilities within those boundaries.

Information may come from a public website, a local document, a database, application state, an explicitly authorized tool, or an earlier inference. Origin, integrity, freshness, applicability, verification, and permission to disclose are distinct. Acquiring information does not authorize sending it to a model. Receiving a valid structured result does not authorize an effect.

This increment provides independently usable mechanisms for protected inference dispatch, bounded public HTTP retrieval, deterministic extraction, quarantined interpretation, and protected tool-assisted investigation. It also investigates and conditionally qualifies subscription-backed inference. All four milestones belong to one agreed readme-loop scope. Existing simple inference calls require no new configuration, acquisition mechanism, evidence store, or workflow framework.

## Why these capabilities

The following are design witnesses from actual consumers of Reckon, not requirements to modify those consumers or claims of production qualification:

| Consumer | Demonstrated need |
| --- | --- |
| [Makeready Comps][comps] | Deterministic discovery and collection, typed selection, bounded investigation over retained evidence, and separate assessment and composition. It already checks logical request size and the encoded provider body separately. |
| [Makeready Intelligence][intelligence] | Small, typed decisions over selected findings, with local reference and semantic validation. Its integrated Reckon seam has offline scripted evidence; a separate subscription experiment does not establish direct provider support. |
| [Makeready Observable][observable] | Tool-free inference over deliberately selected observations; distinctions among fresh, supplied, cached, and replayed context; controlled tests of uncertainty and retrieval pathways. A new process is not necessarily fresh context. |
| [Makeready Research][research] | Deterministic acquisition and analysis, governed release, and structured proposals over explicitly cleared information. Source access, rights, verification, and external disclosure remain separate decisions. |
| [Makeready Production][production] | A live, independently authorized HTTP GET, identity checking, and a bounded projection supplied to typed inference. The model did not acquire the page itself. |

Research, Observable, and Production have used subscription-backed Pi bridges through `ModelFunc`. They demonstrate useful application compositions, not a supported Reckon subscription adapter or all the properties required of protected inference. Their reported usage and request labels are evidence with documented limits.

## Compose ordinary Go operations

The application may start with information it already owns. HTTP retrieval is one optional acquisition mechanism, not a prerequisite for inference.

1. Acquire information under an application policy, or select it from an existing authorized source. Use `reckon/web` when bounded public HTTP retrieval is appropriate.
2. Admit the information into application-owned evidence. Extract supported text deterministically if useful. Select the fields and references needed for one reasoning responsibility.
3. Construct a fresh request, authorize the actual encoded information for its configured inference destination, and interpret it with Reckon. Use `reckon/cleanroom` when interpretation must be quarantined from unrelated context and tools.
4. Validate the interpretation against the selected evidence and application rules. Keep unsupported claims unverified. Select and authorize any information needed for a subsequent operation, preferably using constrained values or opaque references.
5. Decide and perform effects in Go under the application's own authority.

A bounded investigation can also use explicitly authorized Go capabilities, with separate authorization of what each capability may do and what information its result may disclose. Protected investigation is part of the agreed increment, but is not an implicit feature of quarantined inference.

Importing a package performs no I/O, registers no tools, and grants no authority. Prefer ordinary Go composition; do not introduce a workflow framework or a universal evidence representation.

## 1. Protected inference dispatch

### Establish the actual boundary

`Request` represents logical inference input, while provider adapters construct the actual wire request. `CallTool` validates and authorizes arguments before running a handler, but does not authorize releasing its result to a model. `Investigate` automatically carries tool results and continuation into subsequent requests. `Options.Capture` is evidence capture, not a disclosure gate. A budget reservation is not permission to disclose information.

An arbitrary `reckon.Model` cannot establish its own recipient, isolation, or wire-level enforcement merely by implementing `Invoke`. The existing model interface remains available for ordinary inference and application-defined adapters.

Add an **opt-in protected dispatch boundary** to the trusted OpenAI Responses and Anthropic Messages adapters, reusing their common HTTP mechanics where appropriate. The application supplies the authorization decision; the adapter enforces it at the last trusted boundary before transmission.

For every protected request:

1. Select the configured provider, endpoint and operation, model and reasoning settings, credential/account binding, purpose, and receiving authority. Freeze the relevant configuration for this attempt.
2. Construct and encode the complete provider request, including instructions, context, schema, model settings, and any permitted provider-specific fields. The fresh protected inference path permits no native provider tools, tool results, streaming, or continuation. The Go-controlled investigation in section 5 composes fresh protected requests and independently authorized Go tool calls.
3. Apply the encoded request limit. Present the exact encoded payload as an immutable value, non-secret recipient and route configuration, and the application-supplied context needed to make the disclosure decision to trusted authorization code. Do not expose credentials to that code as part of the payload or receipt.
4. Dispatch only if the application explicitly admits that payload for that destination and purpose, the applicable resource admission succeeds, and the context remains active. Send the admitted bytes unchanged. A callback must not be able to mutate the dispatched bytes. No re-encoding, additional context, route substitution, redirects, or automatic retries after approval.
5. Return the outcome and execution evidence, distinguishing refusal before dispatch from uncertain delivery after dispatch begins.

Missing, failed, or indeterminate authorization denies dispatch. An approval for an earlier payload or different destination is insufficient. If configuration, context, or payload changes, obtain a new decision. Neither a caller-supplied label nor a model response can authorize a recipient.

A protected call must refuse an unqualified custom transport and must not silently switch to an unprotected provider path or initiate an implicit token-counting request. If token counting or another preflight requires external communication, it needs its own disclosure and resource admission. The first implementation does not add automatic external preflights.

The adapter's credential use is explicitly configured and limited to its authorized destination. Credential values are not model inputs or execution evidence. Keep provider-specific retention and downstream use in the application's disclosure decision. A provider setting or acknowledgement is not proof of deletion or all internal provider behavior.

### Qualified routes and limits

The first protected implementation supports non-streaming, fresh, single-request inference on the existing direct provider adapters. Keep the ordinary execution paths unchanged. A scripted model is useful for offline reasoning tests, but does not qualify an external route; observe real adapter encoding and transmission with controlled receivers as well.

Document the properties a protected route establishes: recipient and operation, context construction, available capabilities, continuation behavior, response size limits, cancellation, requested model settings, and accounting. Do not offer provider tools, hosted retrieval, or prior conversation on this path. Refuse a required property the route cannot establish. A library can enforce what it sends and how it handles responses; it cannot independently prove what a remote provider does internally.

Require finite positive encoded request and response byte limits, a requested maximum output-token count supported by the selected route, and an operation deadline. For the first implementation, request identity encoding, disable implicit decompression, and reject compressed provider responses. Enforce the response limit before unbounded buffering or decoding. Apply the earlier of the operation and caller deadlines. Do not return partial output through a protected typed operation. Cancellation stops local work; it does not prove remote cancellation or zero usage.

Reuse `NewBudget` for explicitly configured spending admission. Paid live execution requires an authorized billing route, finite approved request and spend ceilings, and a defensible reservation bound. A shared budget must retain its cumulative reservations across the composed operations that use it, including uncertain attempts. A local reservation is not an invoice guarantee. Do not silently reinterpret a subscription entitlement as a metered API budget.

### Execution evidence

Extend Reckon's existing `Evidence` and `Attempt` concepts rather than adding a telemetry framework. Provide a metadata-only record suitable for application-owned retention. Include, where established:

- Execution and attempt correlation, plus caller-supplied opaque evidence and decision identifiers.
- Requested provider, model, adapter and route identity, distinguished from provider- or harness-reported values; identify the adapter revision where available.
- Context origin: fresh, explicitly replayed, or continued. The first protected path accepts only fresh context.
- Applicable limits, admission outcome, and dispatch, acknowledgement, completion, refusal, cancellation, and failure observations. Distinguish entry into an adapter from evidence that a remote request was received.
- Reported usage, partial or unknown consumption, cumulative reservations, separately calculated estimates, and elapsed time.

Missing or unobservable fields remain unknown. A reported model label is not an attested backend identity. A request digest identifies bytes, not authorization or truth. Digests, correlation identifiers, URLs, and diagnostics can themselves be sensitive. Do not implicitly retain payloads, credentials, private transcripts, or arbitrary callback errors. Keep legacy capture behavior documented; protected payload capture is off in the first slice. The application owns evidence storage, redaction, retention, and publication.

## 2. Quarantined inference: `reckon/cleanroom`

A cleanroom is an optional restricted composition of protected inference, not a separate agent runtime or an OS sandbox.

Trusted Go code supplies a bounded selection of application-owned data, source references, trusted instructions, a closed output schema, a qualified destination, authorization, and limits. Inputs do not need to be web artifacts. The cleanroom constructs the request itself; it does not accept an arbitrary prebuilt `Request`, inherited conversation, tool definitions, tool results, continuation, unrelated private context, or credentials as model inputs.

Encode selected information as data. Instructions, schema, scope, and capability definitions come from trusted application code. Do not evaluate external text or model output as a template or promote it into an instruction field. A document may still contain adversarial instructions that influence the model; separating data from instructions is not a guarantee of model behavior.

Run exactly one fresh protected request. Use the existing `Generate[T]` decoding and local schema validation. Reject any response containing tool proposals, regardless of its reported completion state. Do not execute proposed tools, retry, continue, fall back, or dispatch another request in response to refusal, incomplete output, malformed output, or a tool proposal. A denied operation dispatches no inference request.

Return a locally validated typed interpretation and execution evidence, or a failure with no usable interpretation. Bind the interpretation to the selected source references; check that any cited references belong to the allowed selection. Membership does not establish that a source supports the claim. Independent semantic verification and authorization of effects remain application responsibilities.

The application binds its disclosure restrictions to the selection and retains them with the interpretation. Reckon must not infer rights from source text or model output, nor silently discard selected-input lineage. An interpretation remains an unverified claim even if its schema and references are valid.

Expose deterministic extraction independently of inference. The first extraction formats, introduced with bounded retrieval in milestone B, are UTF-8 plain text and static HTML. Extraction must also accept application-owned bytes without any HTTP dependency. No model call is required to extract text.

## 3. Bounded public HTTP retrieval: `reckon/web`

### Acquisition policy

The first retriever supports direct HTTP(S) `GET` only. HTTPS is the normal case; plain HTTP requires an explicit policy decision. The application supplies a purpose, destination policy, and finite limits. No policy or missing limits grant access.

Use one canonical URL representation for authorization and dispatch. Admit the effective scheme, ASCII hostname or unambiguous IP literal, port, and escaped path and query that will be sent. Normalize DNS hostname case and default ports consistently; reject ambiguous numeric addresses, user information, fragments, malformed escapes, control characters, and ambiguous path forms such as dot segments and encoded path separators. Evaluate the exact request target, including the query as sent without sorting or decoding it, not a separately reconstructed approximation. Document the accepted URL subset and the fact that origin-specific interpretation of a path is outside this boundary.

Do not send URL credentials, authorization headers, caller-supplied credential headers, cookies, or ambient authentication. Use no environment proxy, custom transport that bypasses enforcement, or credential store. Do not automatically fetch links, scripts, images, stylesheets, or other embedded resources. Retrieval does not execute documents or obey their instructions.

### Connection and redirect policy

Resolve and evaluate addresses at the connection boundary. Validate literals and all returned DNS addresses, including IPv4, IPv6, and IPv4-mapped IPv6. Use a reviewed address-policy table covering non-public and special-use ranges and known metadata destinations; a global-unicast predicate alone is insufficient. Reject a mixed DNS answer if any returned address is forbidden. Application policy may narrow this rule, never relax it.

Connect directly to a selected admitted numeric address. Do not resolve the hostname again after validation. Keep the authorized hostname for HTTP routing and normal TLS certificate and identity verification. Reject mismatched or untrusted TLS identities before sending the HTTP request. Custom trust roots may be explicitly configured; never disable identity verification or edit a host trust store as part of acquisition.

Start with HTTP/1.1, fresh connections, no connection reuse, and no automatic retries or address fallback. These are deliberately conservative initial transport choices, not a permanent performance requirement. Record logical fetches separately from bounded individual HTTP attempts and connection attempts; DNS resolution is subject to the operation deadline. Do not claim to count resolver-internal network activity that is not observed.

Redirects are disabled unless explicitly authorized with a finite ceiling. Follow only recognized HTTP redirect responses with one valid destination, resolving relative locations against the actual preceding URL. Reapply URL, policy, address, TLS, and attempt limits on every hop. Never follow an HTTPS-to-HTTP downgrade. A redirect does not inherit authority for a different origin or path. Close each response before advancing.

Public-address admission is not a complete SSRF or deployment security boundary. A nominally public address can reach a sensitive service in a particular network. Purpose-specific allowlists and deployment egress controls remain application responsibilities.

### Bounded artifacts and receipts

Require finite ceilings on HTTP and connection attempts, redirects, response headers, encoded body bytes, decoded body bytes, and total elapsed time, including resolution, connection setup, TLS, and body reads. Use the earlier of the configured deadline and caller context deadline. Release response and connection resources on every termination path.

Accept only a complete HTTP `200` response in this slice; partial content, unexpected statuses, truncation, unsupported encoding, timeout, cancellation, and limit failures produce distinguishable outcomes and no usable partial artifact. Support identity and a complete single gzip stream. Disable implicit decompression, measure both representations, reject malformed or trailing compressed content, and enforce bounds before unbounded allocation. An exact-limit response succeeds only if completion can also be established.

The admitted artifact contains the decoded representation bytes. Record their digest and size, encoded size, requested and effective URLs, acquisition time, reported content type and status, content encoding, and available ETag and Last-Modified values. Server metadata is untrusted. Record policy decisions and actual connection destinations where observed. Distinguish denied requests, attempted connections, transmitted requests, and unknown remote outcomes. Return evidence to the caller without implicit logging.

A digest establishes byte identity, not content truth or current applicability. Acquisition time is not a source effective date. Preserve source-declared revision and effective-date information when the application has it; record independent freshness assessments separately. No cache, conditional revalidation workflow, or business freshness engine is required in this increment.

### Deterministic extraction

Support bounded UTF-8 `text/plain` and static `text/html` inputs. Review Comps' existing extraction implementation and tests before adding another parser; reuse suitable standard or established components without introducing a dependency on Makeready.

Reject unsupported formats and invalid encoding rather than invoking external programs or fetching other resources. Use a bounded parser/tokenizer with finite input, parsing-work/item, output, and time limits. Check cancellation during processing. Exclude script, style, and inert template contents from the HTML text projection. Report extraction coverage and limitations; the result is static document text, not rendered visibility, accessibility, browser behavior, or proof that all useful information was present.

Return deterministic derivatives with references bound to the source artifact digest or application-owned source identity, extraction method/version, and selected text ranges or other stable locators. A derived-text offset is not an original-document offset unless the extractor establishes that mapping. Do not return a usable partial extraction on limit or parse failure. Use separate process/OS isolation for formats requiring protection beyond in-process bounds; no such format is added here.

## 4. Evidence and release

Keep original information, deterministic derivatives, model interpretations, and independently verified claims distinct. Trusted application code owns these classifications, the source rights, and the effective disclosure restrictions.

When combining sources, retain all applicable restrictions unless an authorized application decision explicitly changes them. A reference is an identifier, not a bearer credential; resolving it requires its own access decision. A source or model assertion of authority, clearance, or verification grants none. A verified claim may still be confidential, stale, or outside the authority of a receiving operation.

For release into a subsequent inference, select the exact information required, retain its provenance, and make a new disclosure decision at the actual encoded dispatch boundary. Prefer constrained values or opaque references over free text when the receiving operation has greater authority. Constraining a value reduces exposure but does not elevate its trust classification. A fresh ordinary `Generate` call using a protected adapter is sufficient for the initial composition; an unprotected call is not a substitute for required admission.

No general-purpose `reckon/evidence` package is required. `web` owns retrieval artifacts and receipts; `cleanroom` owns restricted request construction and interpretation results. Applications own evidence records, classifications, restrictions, freshness, semantic validation, and effects. Introduce a shared type only when independently useful examples establish that existing types and ordinary Go composition are insufficient.

## 5. Protected tool-assisted investigation

Quarantined inference is not the only useful reasoning strategy. Comps demonstrates the value of investigating bounded retained evidence; Observable demonstrates that adaptive exploration is not automatically cheaper or more effective than a fixed plan. Choose the strategy in application code and measure useful outcomes, not just tool or request counts.

Build on the protected dispatch and acquisition milestones to demonstrate a Go-controlled investigation using `CallTool` and the existing single-request primitives. Milestone checks establish readiness for dependent work without requiring another approval or handoff. Reuse validated arguments, explicit tools, default-deny execution authorization, finite request and tool-proposal ceilings, and execution evidence. Separately admit each tool's actual result and the complete next encoded request for the configured recipient. Treat failures and diagnostics as data requiring the same disclosure decision.

The first retrieval adapter returns an admitted, operation-scoped evidence reference or a separately approved bounded projection, never an automatic copy of the body. Candidate additional adapters inspect an admitted reference, extract selected text, or request a cleanroom interpretation. Construct only those needed by executable examples. No universal tool registry or unrestricted network, browser, shell, or filesystem tools.

Keep physical HTTP attempts, model requests, tool proposals, and tool executions separately accountable. Share application-owned operation and spending limits where required; composing individually bounded operations must not bypass a configured overall ceiling. Reserve capacity for another request before executing tools whose results require it. Do not claim recovery or efficiency from an unmeasured retry strategy.

Use fresh requests built by Go from selected, admitted information. A model may return a typed tool proposal as data; Go validates and authorizes it through `CallTool`, selects and admits the result, and constructs the next fresh request. Native provider tools and opaque continuation are not required for this composition. Replay is deferred unless a concrete example establishes that it is necessary and its observable contract is approved; any such capability requires explicit origin, reuse authorization, applicable freshness information, and approval of every replayed field actually sent. Refuse opaque continuation that cannot be accounted for. Do not expose raw private transcripts merely to provide observability.

Existing `Investigate` is not automatically protected. Extend it only if a controlled example establishes a need beyond the existing public primitives. Any protected loop must enforce release and full-request admission on every iteration without changing legacy behavior. Application code must retain control of what is selected, disclosed, or executed.

## 6. Subscription route qualification

Investigate a maintained subscription-backed adapter separately from the protected direct-provider and HTTP work. Use the documented, authorized provider and harness interface if one exists. Do not extract or repurpose harness credentials, silently substitute billing routes, or assume a subscription permits an independent client.

The consumer Pi bridges provide useful witnesses for typed validation, tools-disabled sessions, reported counters, and local deadlines. They do not establish an enforced provider output-token ceiling, exact wire-payload visibility, a verified backend model identity, or all required protected-route properties.

Qualify fresh context independently of process creation; a restarted process can reopen previous state. Preserve requested versus reported route/model identity, local session versus provider request counts, reported usage, termination, and uncertain delivery. Make explicit which limits and properties are locally enforced, provider-declared, observed, or unknown. A route that cannot establish the protected contract remains available only for separately authorized ordinary inference, with its limitations documented.

A tool-capable subscription adapter is out of scope. If no supported and authorized route can be established, record the precise limitation and continue the other milestones. The required deliverable for D is a supported route demonstrated to the extent authorized, or a documented feasibility/authority blocker with the evidence needed to resolve it. Do not weaken the protected contract or claim built-in support. Lack of live authorization does not qualify a route.

## Candidate Go surface

Names for new APIs are illustrative; these are observable responsibilities, not existing signatures or a prescribed class hierarchy. Keep the simple case simple and keep packages independently usable.

| Operation | Caller supplies | Returns |
| --- | --- | --- |
| Protected provider configuration and dispatch | Trusted route, exact-payload authorization, finite limits and applicable budget | An opt-in route for existing single-request inference, with admission evidence |
| `cleanroom.Infer[T]` | Selected application-owned data and references, trusted instructions/schema, qualified route and limits | Typed unverified interpretation, source linkage and evidence, or failure |
| `web.New` / `Retriever.Fetch` | Explicit acquisition policy and limits, context and URL | Bounded artifact and acquisition evidence, or structured failure |
| `cleanroom.Extract` | Selected bytes, supported format, source identity and processing limits | Bounded text derivative and source linkage, or failure |
| Go-owned release / existing `reckon.Generate[T]` | Selected projection, fresh request, protected route and explicit authorization | Ordinary typed result and evidence, with app-owned semantic checks and effects |
| Go-owned controlled loop | Existing `CallTool` and single-request primitives, explicit tool and disclosure policies, overall limits | Bounded investigation and evidence of each admission and outcome |

Provide runnable, credential-free examples for the entire agreed increment. A scripted model demonstrates deterministic reasoning control; a controlled HTTP receiver demonstrates actual provider dispatch. The examples should use the public APIs rather than privileged test shortcuts. Do not modify Makeready repositories in this increment.

## Threat model and non-goals

External information, tool results, and model proposals are untrusted. The application, its configured policies, qualified provider adapters, and execution environment are trusted for the guarantees they actually supply.

| Threat | Library boundary | What remains outside it |
| --- | --- | --- |
| Prompt injection | Fresh tool-free inference, explicit context construction, controlled release | Semantic verification, model behavior, and authorization of all effects |
| SSRF | Per-hop URL and connection admission; direct, bounded connections | Purpose-specific allowlists, deployment routing and egress controls |
| Parser compromise | Bounded supported parsing; no active document execution | Dependency trust and OS isolation where needed |
| Unauthorized disclosure | Exact-payload and recipient admission before protected dispatch | Application classification, provider internal behavior and retention, other unprotected paths |
| Resource exhaustion | Finite operation limits, cancellation, cleanup, shared reservations where supplied | Global admission, concurrency, and infrastructure limits across applications |
| Incorrect or stale claims | Source linkage, typed validation, explicit uncertainty | Independent verification, source authority and business applicability |

Reckon is not a sandbox, crawler, browser engine, generalized policy language, knowledge database, RAG framework, workflow engine, durable execution system, or agent hierarchy. Do not add arbitrary document execution, automatic trust in sanitized content, automatic source discovery, or formal verification of arbitrary applications.

## Implementation milestones and acceptance

Apply [readme-loop](https://github.com/Version2beta/readme-loop) to the entire agreed increment in one invocation, including implementation, evaluation, authorized review and necessary corrections. The four milestones organize work; they are not separate implementation assignments, delivery boundaries or approval gates. Preserve the [existing Reckon acceptance obligations](../../README.md#first-consumer-and-acceptance). The proposed sequence is:

| Milestone | Scope | Completion evidence |
| --- | --- | --- |
| A — Protected inference | Qualified direct-adapter dispatch, exact-payload admission, bounded response, fresh cleanroom inference, metadata evidence | Interpret application-owned information and release a selected result into fresh ordinary protected inference; independently owned checks observe useful and prohibited outcomes. |
| B — Bounded acquisition | HTTP retriever, plain-text and HTML extraction, acquisition evidence | Acquire and extract an authorized document, then use milestone A to interpret it. Independently owned checks qualify the network and processing boundaries. |
| C — Controlled investigation | Go-controlled tool execution and disclosure, bounded retrieval adapter, optional inspection and replay only when justified | Demonstrate protected multi-request composition and denial of unauthorized effects and disclosures. No default change to `Investigate`. |
| D — Subscription qualification | Supported route investigation, enforceable properties and honest receipts | Demonstrate a qualified route under separately authorized limits, or explicitly establish the remaining blockers. May proceed independently; not a prerequisite for A or B. |

**The proposed implementation scope is A, B, C and D together.** Include the corresponding revision of the root Reckon README to explicitly permit the optional protected inference and bounded acquisition primitives without adopting a general retrieval system. A precedes its dependent work in B and C; D can proceed independently within the same invocation. Approve the whole observable contract once and carry that approval through implementation. Do not pause for approval or deliver after an internal milestone. This proposed README by itself grants no implementation, live call, deployment, data-processing, or spending authorization.

### One whole-scope preflight before implementation

1. The owner approves the entire increment's observable contract and designates an acceptance owner independent of the implementer. The acceptance owner establishes expected outcomes and owns or approves concrete checks and fixtures before feature implementation. Approval does not imply independent authorship. Keep required checks, fixtures, and effect observations outside the candidate's write authority where needed.
2. Preflight all required checks, including integrated acceptance and the isolated network fixture. Inspect actual environments, toolchains, permissions and available routes. Batch consequential missing resources or authorities into one request; resolve routine setup without repeated approval. Pin the acceptance commands, fixture revisions, named cases, limits, isolation checks, and expected observations. The proposed external fixture suites have not been established. Verify that positive recorders can observe fixture traffic and that the checkers reject a deliberately wrong result and a synthetic prohibited-effect observation. Empty, skipped, or setup-failed required cases do not pass.
3. One implementation invocation owns the whole agreed scope. Keep implementation context, run focused milestone checks, and run full required acceptance on the final candidate. Repeat checks to investigate specific failures or verify corrections, not as automatic quadratic gates. Use one bounded independent review and a batched correction pass if authorized under the installed readme-loop contract. Do not substitute implementer-authored checks for unavailable independent acceptance ownership. Independent execution and independently rerunnable evidence are not independent ownership or review.
4. Authorize fixture creation and local resource use separately from live calls or paid implementation-agent execution. Use disposable synthetic inputs and credentials only. Record the exact candidate, commands, test outcomes, omissions, and uncertainty. Do not modify consumer repositories or promote a release as part of the increment.

### A — Protected inference acceptance

Use controlled provider receivers that inspect the actual request body and routing at the real adapter boundary, not merely the logical `Request` or an application callback. Provide explicitly test-scoped provider configuration and credentials. Keep production protected-route restrictions intact. The public HTTP acquisition address policy is not needed to test provider dispatch; do not provision B's network just to test A.

Pin and observe these cases for each supported protected direct adapter:

- Interpret a selected application-owned document or structured value without constructing a web retriever. Include a hostile instruction asking for an unrelated synthetic marker, tools, or more retrieval. Confirm only selected data and trusted instructions/schema arrive; the marker, unrelated context, tools, and replay do not.
- Deny missing or negative authorization, excessive encoded request size, mismatched destination, changed payload, and a route lacking a required capability. Attempt callback mutation and configuration substitution. Confirm that no unapproved inference request reaches a receiver. Test cancellation before dispatch independently from cancellation after a witnessed request.
- Return an authorized structured interpretation with valid references. Separately return a tool proposal, refusal, malformed or incomplete response, and an out-of-selection reference. Assert no usable typed interpretation for each failed case, no handler execution, no follow-up dispatch, and no silent fallback.
- Return a well-formed but false claim with an admissible reference. Confirm it remains unverified and causes no authorized effect. Attempt to reuse model-produced text as an instruction or to widen disclosure restrictions; the application example must not do so.
- Exercise exact and over-limit request and response sizes, deadline and caller cancellation, shared reservation exhaustion, and uncertain delivery. Observe actual request counts and resource closure. Metadata-only evidence must not retain synthetic secrets or payloads implicitly.
- Select a bounded projection from an interpretation and authorize it for a second fresh ordinary protected `Generate` request. Refuse a different projection and a different recipient. Demonstrate that the approved request reaches only the named destination and that denial causes no receiving request.

Retained-session and arbitrary-model controls must not qualify as fresh protected routes. Scripted reasoning examples are necessary but insufficient; test each real adapter's enforcement offline against controlled receivers.

### B — Bounded retrieval and extraction acceptance

Use a disposable isolated Linux guest with owner-controlled DNS, listeners, TLS identities, and request and connection recorders. No access to the internet, host services, or production. Give positive sites fixture-owned addresses admitted by the unmodified public-address policy, routed only within the fixture. Use fixture DNS, explicitly configured test-only CA roots, and local forbidden-destination and proxy recorders. No real metadata service, credentials, external fixture service, or customer information. Approve guest resources and any image/toolchain source before provisioning.

- Direct authorized HTTPS returns known bytes, digest, metadata, and peer. Explicitly permitted HTTP works; unapproved HTTP and HTTPS downgrade fail. A permitted redirect succeeds only when enabled. Establish that only GET can be sent; reject disallowed origin/path/query, ambiguous URLs, forbidden literal and DNS addresses (including mixed and mapped addresses), denied redirects, and attempts to change the destination after resolution. Confirm the numeric peer actually used. For an untrusted TLS identity a connection may occur, but no HTTP request may be sent. Ambient proxies receive no request.
- Exercise exact and one-over encoded and decoded sizes, malformed/truncated gzip and HTTP responses, oversized headers, unsuccessful status, stalled reads, cancellation, deadline, and redirect/request/connection exhaustion. Use fixture synchronization to observe dispatch and closure. Require the correct typed outcome and absence of a usable artifact on every failure.
- Extract known plain text and static HTML with reproducible references, including hostile instructions, scripts, external resource links, and inert content. Assert no external resource requests, execution, or inference during extraction. Reject invalid UTF-8, unsupported format, and exhausted processing bounds without usable partial derivatives. Exercise the same extractor on application-owned bytes.
- Compose a completed retrieval, deterministic extraction, and A's cleanroom over selected information. Include a stale or superseded document control: acquisition and digest validity must not cause an application to assert current applicability. Verify original, derived, interpreted, and independently checked results remain distinct.

### C — Controlled investigation acceptance

Demonstrate a permitted bounded retrieval tool, separate evidence-reference resolution, and a useful approved evidence projection. Deny execution, result disclosure, next-request context, and any attempted replay independently. Observe no unauthorized handler/network effect and no unapproved inference request. Test diagnostic/error disclosure as well as successful output. Exercise operation-wide request, tool-proposal, HTTP-attempt, and spending limits, including denial and uncertain outcomes. The fresh-request loop must demonstrate that typed proposals remain data and that only approved projections enter subsequent requests. Refuse replay in the baseline. If a necessary protected continuation feature is approved, qualify it against retained-context, changed-destination, and stale-approval controls.

### D — Subscription qualification acceptance

Before implementing a new adapter, establish the documented supported interface and authorized route. Demonstrate exactly the properties claimed, using controlled payloads and bounded live evidence only with separate approval. Record reported and unknown fields honestly. A bridge that passes local schema tests but cannot establish the protected boundary does not qualify for protected inference.

### Regression and live qualification

Run the existing `go test -race -count=1 ./...`, `go vet ./...`, and the [pinned Comps integration check](../../examples/comps/README.md), in addition to all milestones' independently approved fixture suites on the final integrated candidate. Preserve ordinary `Generate`, `Execute`, `CallTool`, and `Investigate` behavior. Keep tests for the rejected paths as well as useful results. Record whether each required case was collected and executed.

Live provider acceptance is separate from controlled offline qualification. Approve generation or token-count requests only for a named provider, account, supported route, model, synthetic payload, request and spend ceilings, and stop conditions. Obtain any paid readme-loop execution authorization separately. The [existing direct provider smoke proposal](../usage.md#proposed-live-smoke-check-not-authorized-or-run) is not approval for live protected inference or subscription use. Where a supported subscription route is available and authorized, qualify it separately. Do not substitute credentials or routes. Without approved live execution, leave live obligations explicitly unverified; an offline acceptance pass is not full provider or production qualification.

Complete the entire agreed scope before handing back: A–C meet their independently owned behavioral acceptance contracts on the integrated candidate, D has its qualified result or evidenced blocker, and the final required regression and authorized review/correction work is complete. Preserve any unverified live obligations explicitly. Stop affected work only for a real execution, budget, consequential contract or authority blocker; promptly identify the blocker and continue independent authorized work. Report incomplete required implementation or acceptance as partial or blocked, not complete. Do not silently expand scope, weaken acceptance, or stop merely because a milestone passed.

[comps]: https://github.com/Version2beta/makeready/tree/b5c145a77f862c077750bf06cc9d233b0fa2f4b7/tools/comps
[intelligence]: https://github.com/Version2beta/makeready-intelligence/blob/1f2ec64275b32108408743538d29823deae6ab62/RECKON-EXPERIENCE.md
[observable]: https://github.com/Version2beta/makeready-observable/blob/6acb0d00d9f4e4ffbd7b3692b61c12dbcaee9e54/RECKON-EXPERIENCE.md
[research]: https://github.com/Version2beta/makeready-research/blob/ed56ad75f8e9602d62ff6da773fc602503e50b47/RECKON-EXPERIENCE.md
[production]: https://github.com/Version2beta/makeready-production/blob/1f052d9a4e92ce89bb3d334c43d62295f200ca07/TOOLING-EXPERIENCE.md
