# Reckon A–C: independent review corrections

The corrected candidate passed the frozen offline suite and the separate checks below. It is ready for acceptance-owner review; the independent verdict is not yet recorded. D remains deferred. No live provider calls, consumer changes, merge, or release were performed.

| Pin | Value |
| --- | --- |
| Corrected candidate branch | `candidate/controlled-information-acquisition-corrected` |
| Corrected commit | `01186b510bcef6dbd751a6e06aec717f5a7fc51c` |
| Exact tested tree | `0c38c08aca5ff7f3194f4ac488c1030d47691084` |
| Previous candidate | [`7360f1d1c0d45e9c209999380717f23805658bc8`](https://github.com/Version2beta/reckon/commit/7360f1d1c0d45e9c209999380717f23805658bc8) |
| Previous evidence | [`d46ecac1af08ef2dd5664bdcb7dbbd2cfefeb925`](https://github.com/Version2beta/reckon/tree/d46ecac1af08ef2dd5664bdcb7dbbd2cfefeb925/docs/secure-acquisition/candidate-review) |
| Frozen acceptance revision | `2ca3764b0f1fcec21530ff22c97a064495aedd94` (same acceptance-directory tree object in both candidates) |
| Tested Linux/arm64 binding SHA-256 | `1bb9c869339d0f6d35e8caeb1b42930694053503ae86fef83e917d46aa243da6` |
| Tested source archive SHA-256 | `23cef33941c5202762f164735c87bc15723cd56d38c3cf584810db0161a3fa7d` |

## Findings, corrections, and evidence

| Finding | Correction | Independent observation or rejection control |
| --- | --- | --- |
| 1. The binding erased values accompanying errors. | Remove the global clearing and observe typed generation, interpretation, acquisition, extraction, and tool failure values at their API boundary, including intermediate calls. A legitimate typed zero with an error is not advertised as a result; nonzero values and non-nil artifact pointers are reported. Preserve interpretation lineage without treating expected error evidence as a value. | Four deliberately faulty library return paths, built only in disposable controls, returned a typed claim, an interpretation with a bad citation, an artifact, or a derivative alongside an actual error. The real binding exposed each value and the **unchanged** oracle rejected all four. The corrected candidate exposed none on those same negative cases. See `partial:*` records. |
| 2. Driver cancellation could close a product socket. | Keep the actual caller context alive through the runner's release handshake. Only explicit signal, deadline, or callback-cancellation stimuli can end it earlier. No acquisition, inference, or investigation stage now adds post-return caller cancellation for the product. | The original recorder still requires peer EOF while the driver is alive. The supplement checks whether the actual caller survived in each applicable case. A control build cancels that caller immediately after return; the frozen recorder still sees closure, but the supplemental verdict rejects the intervention. The original 38 calibrations independently include a driver that retains a socket until process exit. |
| 3. The contender entered after the reserved capacity had already been used. | Reserve the dependent request seat and, when configured, earmark the known bound in the application spending ledger **before** tool authorization returns. While the investigation is paused and before its handler runs, a separate operation competes for that same spend allowance. The held request later uses the existing Reckon wire budget. | The fixture detects denial of request capacity and separately denial of spending capacity when a request seat remains, with no handler or retrieval effects. In contention, the recorder observes the hold, the contender's actual denial with only the first wire charge recorded, then the handler and successful held request. The previous binding passes the original case but fails this additional early-contention assertion. |
| 4. A text context could impersonate a template delimiter. | In the bounded HTML projection, `title` and `textarea` are suppressed text contexts that recognize only their own closing tags. Unmodeled text contexts fail explicitly. The static projection version is now `2`; the plain-text projection is unchanged. | The exact supplied HTML returns only `Visible content`, through both the public extraction regression and a separate fixture case with source-digest and derivative byte-range checks. The Go regression also covers `title` and an unsupported context with no returned derivative. |

## Results and artifacts

- [Frozen verdicts](candidate.jsonl): **194/194** (A 97, B 82, C 15; no skips or missing cases). [Original oracle calibrations](calibration.jsonl): **38/38**.
- [Supplemental results](supplement.jsonl): **25 candidate checks and 6 rejection controls**, all passed. A passing negative control contains a failed inner verdict. Supplemental expectations and control mutations are separately reviewable in [`supplement.py`](supplement.py) and [`build-controls.py`](build-controls.py); neither is part of the tested product tree or a modification to the frozen suite.
- [Regressions](regressions.log): `go test -race -count=1 -v ./...`, `go vet ./...`, Linux/arm64 binding build/vet/execution, and the pinned Comps integration at `3dc7a0bcdf4d8e22f1861cbd1571d9d83adf442d` passed. Comps was run from a disposable archive. The final frozen run took 85 seconds; the supplement took 17 seconds. Toolchain was Go 1.27.2 on Darwin/arm64 plus the existing Linux/arm64 Lima guest.
- [Binding sources](../../../examples/secureacquisition/fixture/) and [source checksums](binding-sources.sha256). [Artifact checksums](SHA256SUMS) cover the original logs and locally retained executables/archive. The executables, archive, and generated manifest are not stored in Git. `supplement.stderr` was empty.

## Reproduce

Use a read-only export of the owner-pinned fixture at `2ca3764` and separate exports of the corrected and previous candidates. Verify the committed tree and frozen directory pins, then build the corrected and previous binding from exports using:

```sh
GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
  go build -trimpath -o /tmp/reckon-binding ./examples/secureacquisition/fixture
```

Build the two supplemental controls with `python3 -B build-controls.py /path/to/corrected-source-export /path/to/outputs`. It injects faults only into disposable build copies. Install the final binding and controls root-owned in a separate location from the frozen runner, compare executable and fixture digests, then run the frozen `calibrate` and `candidate` commands from its acceptance handoff. Run the supplemental command in the same isolated Lima setup, with all five paths inside the VM:

```sh
sudo -n unshare --net --mount --propagation private -- python3 -B /path/to/supplement.py \
  /path/to/frozen-fixture /path/to/binding /path/to/partial-control \
  /path/to/early-cleanup-control /path/to/previous-binding
```

Verify the published bytes from the evidence branch root:

```sh
shasum -a256 -c docs/secure-acquisition/candidate-corrections/binding-sources.sha256
(cd docs/secure-acquisition/candidate-corrections && \
  grep -vE '  (candidate-source\.tar\.gz|binding|partial-control|early-cleanup-control|manifest\.json)$' SHA256SUMS | shasum -a256 -c -)
```

All fixture credential material is synthetic; no live keys, provider payload captures, or private transcripts are included. The completed checks support the four corrections on the tested offline boundaries. They do not constitute live provider qualification or final acceptance-owner approval.
