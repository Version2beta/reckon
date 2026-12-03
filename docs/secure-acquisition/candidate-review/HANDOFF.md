# Reckon A–C implementation handoff

**A–C implemented; the full frozen offline suite passed. Independent candidate acceptance and live-provider qualification are distinct and remain outstanding.** D is deferred, with its previously documented blocker for the reviewed subscription bridges unchanged. No subscription research, live provider calls, new dependencies, consumer repository changes, commit, or push were performed in this implementation run.

## Candidate and acceptance pins

- Base/acceptance revision: `2ca3764b0f1fcec21530ff22c97a064495aedd94`, unchanged `docs/secure-acquisition/acceptance/`.
- Tested candidate: uncommitted Git tree `07771dcb0216e9f9f2d39566d73c85cb9a0593d7`, exported in `candidate-source.tar.gz`. The working source was verified against that tree after acceptance. The actual repository index and branch were not changed.
- Public-API binding source: `examples/secureacquisition/fixture/` inside that tree and archive. The four source checksums are in `binding-sources.sha256`. The binary built from the export and installed outside the frozen fixture in Lima had SHA-256 `0cb37b18403794be0ffcd4f90e85fa6b9b261729e3542e550f96e01ad09da096`. The source archive SHA-256 is `d96a379e1dc7d24d9d8d9f237146be78ccceab941e6339c942da696b58bb0af1`. `SHA256SUMS` also pins results and earlier failed runs.

## What changed

- **A:** The existing direct OpenAI Responses and Anthropic Messages adapters have opt-in `NewProtected` constructors using explicit API keys. The gate receives immutable encoded bytes and the fixed recipient before resource admission and transmission. Evidence records transport entry, local write, acknowledgement, and reported usage separately. The protected route has no arbitrary transports, provider tools, streaming, retries, or replay. `cleanroom.Infer` runs one fresh structured operation over selected source data, validates citations against the selection, and retains restrictions in local lineage rather than sending them implicitly.
- **B:** `web.Retriever` offers policy-bound GET, numeric connection admission after checking all resolved addresses, per-hop redirect policy, TLS verification, independent header and body limits, and acquisition receipts. `cleanroom.Extract` provides a bounded UTF-8 plain-text and conservative static HTML projection without document execution or resource acquisition.
- **C:** `web.Retriever.Tool` wraps acquisition with application-owned scoped reference retention. The runnable fixture application uses typed proposals, `CallTool`, separate reference/projection authorization, capacity admission before the dependent handler, and fresh protected requests. The library does not orchestrate the investigation or provide an evidence store. Ordinary inference and tool APIs do not require any of the protected configuration.

See `examples/secureacquisition/README.md` in the candidate for usage. Run `go test -run '^Example_' ./examples/secureacquisition` for credential-free extraction and refusal examples. The approved fixture binding demonstrates positive real-socket composition without real provider credentials.

## Results and reproducibility

Go 1.27.2 on Darwin/arm64, standard-library Go only. The fixture used the existing `reckon-acceptance` Lima VM and its Linux/arm64 private network and mount namespaces. The approved fixture files and generated manifest were compared to the pinned export; the binding digest was compared before invocation. Fixture source and recorder files were not edited and the candidate ran without privileges. The VM was stopped after the run.

| Evidence | Outcome |
| --- | --- |
| `calibration.jsonl` | 38 passed |
| `candidate.jsonl` | 194 passed: A 97, B 82, C 15; no missing or skipped cases |
| `regressions.log` | Go race tests, `go vet`, Linux binding vet, and pinned Comps integration passed |

Build and run with the approved acceptance handoff's digest and isolation checks. The tested candidate was built from its unpacked source archive, with `GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off`, as:

```sh
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o /tmp/reckon-binding ./examples/secureacquisition/fixture
go test -race -count=1 -v ./...
go vet ./...
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go vet ./examples/secureacquisition/fixture
```

The fixture runner used `sudo -n unshare --net --mount --propagation private -- python3 -B /opt/reckon-acceptance-review.hLahUU/run.py calibrate` and `candidate` pointed at the separately installed binding. The Comps check used the README procedure at `3dc7a0bcdf4d8e22f1861cbd1571d9d83adf442d` in a disposable archive, with the candidate source as the Reckon replacement. No consumer working tree was modified.

The final calibration and integrated candidate commands took 87 seconds. The parallel regression command took about 5 seconds. The full implementation wall clock and model charges were not instrumented; no extra execution route or incremental spend figure is asserted. There were zero live Reckon provider requests.

## Corrections and remaining review

Implementation self-review and iteration corrected distinct effects, not just case labels:

- Early cancellation cases closed the socket but could race response headers. Local-write observation is now separate from acknowledgement, and the fixture still requires independently witnessed receipt. Caller HTTP tracing hooks do not inherit into the protected transport, where they could see credential headers.
- A separate raw socket deadline could report a generic TLS failure before the earlier context deadline published its error. One context now owns retrieval cancellation and closure, and a return at the expired deadline is classified as such.
- The stale composition now checks source identity against an application-owned digest/status record; remote timestamps and model text do not establish currency. The overlapping budget case synchronizes two distinct admissions using the real shared mutex-protected budget. Protected typed inference checks the deadline through local decoding.

`iteration-local-write.jsonl` and `iteration-deadline.jsonl` preserve the diagnostic failed runs; only `candidate.jsonl` is the verdict on the final tree. There was no independent candidate or binding review in this single-agent invocation. Acceptance ownership remains with the owner: review the binding's variant-to-API mapping, placement of actual policy callbacks, and receipt/evidence normalization before independently counting acceptance. Any findings can be corrected in the same continuing implementation context. Offline success does not establish provider-side operation, model obedience, billing accuracy, remote cancellation or production readiness. The public-address filter also does not replace deployment egress policy; the HTML projection is not a browser or a sandbox.
