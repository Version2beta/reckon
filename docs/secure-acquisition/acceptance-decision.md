# A–C offline acceptance decision

**Accepted by the independent acceptance owner** for candidate [`01186b510bcef6dbd751a6e06aec717f5a7fc51c`](https://github.com/Version2beta/reckon/commit/01186b510bcef6dbd751a6e06aec717f5a7fc51c), tested tree `0c38c08aca5ff7f3194f4ac488c1030d47691084`. Integration into `main` preserves the accepted implementation and binding; only documentation differs from that candidate.

| Milestone | Accepted offline scope | Frozen cases passed |
| --- | --- | ---: |
| A | Protected dispatch through the direct OpenAI and Anthropic adapters, fresh cleanroom inference, and controlled release | 97 |
| B | Bounded public HTTP retrieval and deterministic extraction | 82 |
| C | Go-controlled investigation with separately authorized tool execution and result disclosure | 15 |

## Evidence pins

- The [frozen acceptance suite](https://github.com/Version2beta/reckon/tree/2ca3764b0f1fcec21530ff22c97a064495aedd94/docs/secure-acquisition/acceptance) at `2ca3764b0f1fcec21530ff22c97a064495aedd94` is unchanged. Its 194 cases and 38 oracle calibrations passed on the accepted candidate.
- The [corrected candidate evidence](https://github.com/Version2beta/reckon/tree/5931fa09fac5db3657f81a0a5b3f815e8d8bb2f6/docs/secure-acquisition/candidate-corrections) records the four review findings and corrections, binding digests, complete logs, 25 supplemental candidate checks, six rejection controls, and Go and Comps regressions.
- The [earlier review evidence](https://github.com/Version2beta/reckon/tree/d46ecac1af08ef2dd5664bdcb7dbbd2cfefeb925/docs/secure-acquisition/candidate-review) is retained separately for traceability.

This decision covers the agreed offline behavior, not live-provider qualification, production deployment, or a versioned release. No live provider calls were made. **D (subscription-backed authentication) remains deferred.** Its previous feasibility findings remain evidence about the reviewed bridges, not a conclusion about other interfaces.
