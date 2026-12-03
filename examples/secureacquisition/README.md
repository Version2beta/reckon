# Controlled information acquisition and inference

Reckon leaves selection, rights, policy, state, and effects in Go. The new paths are opt-in. Ordinary `Generate`, `Execute`, `CallTool`, and `Investigate` calls need no new configuration; in particular, `Investigate` does not become a protected tool loop.

## Run offline

```sh
go test -run '^Example_' ./examples/secureacquisition
```

The examples extract static text from application-owned bytes and refuse a provider disclosure before entering transport. For successful real transport, the [acceptance binding](fixture/) exercises both providers, retrieval, cleanroom interpretation, and separately authorized fresh requests through controlled receivers. It is an offline application example, not a provider or orchestration runtime. Run it with the owner-approved [fixture commands](../../docs/secure-acquisition/acceptance/README.md):

```sh
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o /tmp/reckon-binding ./examples/secureacquisition/fixture
```

Use the approved fixture revision, its private Linux network and roots, and a separately installed binding. Do not point the fixture binding at a live service. No usable credentials or live calls are needed for either example.

## Compose the public operations

1. Supply a purpose, exact destination policy, and finite limits to `web.New`. `Fetch` returns an admitted artifact and a receipt, or no artifact on failure. The artifact contains decoded bytes; its digest binds those bytes, not the truth, rights, or freshness of their contents. The policy sees the canonical URL and exact escaped path and query of each admitted hop.
2. Use `cleanroom.Extract` with source identity, MIME type, bytes, and input/output/item/time limits. It accepts UTF-8 plain text and a conservative static HTML lexical subset, omitting script, style, template, title, and textarea content. Unmodeled HTML text contexts and malformed constructs that cannot be delimited are rejected. This is not a browser, a document sandbox, or a visibility/accessibility analysis. Byte ranges refer to the derivative, not to original HTML.
3. Construct `openai.NewProtected` or `anthropic.NewProtected` with an explicit API key, model configuration, and `reckon.ProtectedOptions`. Set the account label and purpose, request and response byte limits, supported maximum requested output tokens and a timeout. The application is responsible for confirming the configured model supports the chosen cap; requested caps are not attestation of remote operation. The exact-payload callback receives an immutable JSON body and the configured route, without credential headers. A missing, failed, indeterminate or negative decision stops dispatch. Approved bodies are not re-encoded. There are no custom transports, proxies, automatic retries, redirects, streaming, native tools, or continuation on this path. TLS validates the fixed direct endpoint; `ProviderFixture` is only for isolated HTTPS `.test` receivers using explicit replacement roots and disposable keys.
4. Call `cleanroom.Infer` with application-selected sources, a schema, bounds and a citation accessor for the typed result. Only selected IDs and text enter the data envelope. Restrictions remain with the local lineage and the interpretation is unverified, even when the schema and citations are valid. For release, pick a smaller projection and send it as a fresh protected `Generate` only after a new app disclosure decision for the configured recipient.
5. For a Go-controlled investigation, read a typed proposal as data. Call `web.Retriever.Tool` to construct an explicit retrieval capability, and `reckon.CallTool` to validate and authorize its execution. Reserve capacity for the next request before approving the dependent handler. The retention callback stores the artifact and returns an operation-scoped reference, never a document body. Separately authorize lookup, projection or diagnostic disclosure and then the next exact provider payload. See `fixture/investigate.go` for the complete positive and refusal paths. Share the configured `Budget` across the protected calls that draw on it; uncertain attempts still count. The application owns aggregate quotas and the reference store.

The HTTP retriever accepts only direct GET on HTTP (explicitly enabled) or HTTPS, addresses in its public-address policy, and one complete HTTP/1.1 200 response. It uses a fresh connection to an admitted numeric address with no DNS re-resolution or address fallback. Its URL subset disallows credentials, fragments, ambiguous numeric hosts, dot segments, encoded separators and encoded percent signs in paths. Origin-specific decoding policies are still owned by the application. The header limit covers the whole status-and-header block. Encoded and decoded limits count representation bytes independently; HTTP body framing and TLS traffic are not part of those limits. One complete gzip member is supported. Egress policy remains necessary on deployments where apparently public addresses reach sensitive services.

Protected evidence records transport entry, local write completion, and acknowledgement separately. None is proof of remote completion, definitive usage, or backend model identity. Payload capture is off on protected calls even when legacy capture is supplied. Stored metadata, including provider labels, URLs and IDs, still needs application-owned retention policy. Model output and external documents remain untrusted and cannot grant execution or disclosure authority.

Subscription-backed authentication is deferred. The existing qualification findings remain unchanged.
