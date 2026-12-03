# Reckon A–C: independent candidate review

The candidate is ready for acceptance-owner review. A passing offline run is not independent approval or live-provider qualification. D remains deferred.

| Pin | Value |
| --- | --- |
| Candidate branch | `candidate/controlled-information-acquisition` |
| Candidate commit | `7360f1d1c0d45e9c209999380717f23805658bc8` |
| Exact tested tree | `07771dcb0216e9f9f2d39566d73c85cb9a0593d7` |
| Frozen acceptance revision | `2ca3764b0f1fcec21530ff22c97a064495aedd94` |

This evidence is on a separate branch descended from the candidate. It is not part of the tested product tree. The frozen acceptance directory is unchanged from the acceptance revision.

## Inspect

- [Candidate-facing binding source](../../../examples/secureacquisition/fixture/) and [binding source checksums](binding-sources.sha256). The same source is present in the candidate commit.
- [Implementation handoff](HANDOFF.md), including exact source and binary digests, reproduction commands, observed results, and earlier self-review findings and corrections.
- [Complete final case log](candidate.jsonl), [calibration log](calibration.jsonl), [regression log](regressions.log), and [elapsed time](elapsed.txt).
- Earlier failed runs: [local-write observation](iteration-local-write.jsonl) and [deadline classification](iteration-deadline.jsonl). These are diagnostic runs, not final verdicts.
- [Checksums from the original handoff](SHA256SUMS). The local archive and binary are intentionally not published; the handoff records their digests. The approved case manifest is regenerated from the frozen fixture, not stored a second time here.

Verify the candidate pin and the unchanged fixture from a clone:

```sh
candidate=7360f1d1c0d45e9c209999380717f23805658bc8
base=2ca3764b0f1fcec21530ff22c97a064495aedd94
fixture=docs/secure-acquisition/acceptance
test "$(git rev-parse "$candidate^{tree}")" = 07771dcb0216e9f9f2d39566d73c85cb9a0593d7
test "$(git rev-parse "$candidate:$fixture")" = "$(git rev-parse "$base:$fixture")"
```

From the evidence branch root, verify the published artifact bytes and binding source:

```sh
shasum -a 256 -c docs/secure-acquisition/candidate-review/binding-sources.sha256
(cd docs/secure-acquisition/candidate-review && \
  grep -vE '  (binding|candidate-source\.tar\.gz|manifest\.json)$' SHA256SUMS | shasum -a 256 -c -)
```

The available logs record 194/194 frozen candidate cases and 38/38 oracle calibrations. Review whether the binding maps cases to the real public APIs and reports actual effects and evidence. No live credentials, provider payload captures, or private transcripts are part of this evidence. Fixture credentials in the source are synthetic test markers.
