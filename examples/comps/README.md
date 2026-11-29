# Comps selection

Comps owns discovery, fetches, page budgets, network policy, run files, and
reporting. Use the Comps discovery results to construct a small
`[]comps.Candidate`. Call `comps.Select` with a nil explicit batch for model
selection, or a non-nil batch to bypass the model entirely. Pass the remaining
collection ceiling, and either an exact requested count or zero to let the
model choose a useful count within that ceiling. The caller checks the count,
membership, URLs, duplicates, and reasons before giving Comps any work.

Marshal the returned `[]comps.Page` and pass it on stdin to
`comps select --run DIR --from -`. Do not pass a batch after an error.
Comps still checks its own limits, URL permissions, and robots rules when it
collects pages.

## Offline integration check

The test uses the actual Comps CLI entrypoint, deterministic local site fixture,
inventory, and persisted selection. It does not change the Makeready working
tree. The model is scripted; this does not establish live selection quality.

Run from the reckon root with a sibling Makeready checkout. The fixture was
verified against Makeready `3dc7a0bcdf4d8e22f1861cbd1571d9d83adf442d` with Go
1.27.2. It uses the Comps copy of `x/net` already vendored at that revision.

```sh
set -eu
root=$PWD
rev=3dc7a0bcdf4d8e22f1861cbd1571d9d83adf442d
tmp=$(mktemp -d)
export GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off
git -C ../makeready archive "$rev" tools/comps | tar -x -C "$tmp"
cp examples/comps/testdata/makeready_test.go "$tmp/tools/comps/internal/cli/reckon_acceptance_test.go"
(
  cd "$tmp/tools/comps"
  go mod edit -require=github.com/Version2beta/reckon@v0.0.0 \
    -replace="github.com/Version2beta/reckon=$root" \
    -replace=golang.org/x/net=./vendor/golang.org/x/net
  printf 'module golang.org/x/net\n\ngo 1.27.2\n' > vendor/golang.org/x/net/go.mod
  go test -mod=mod -count=1 -v ./internal/cli -run '^(TestReckonBatchHandoff|TestSelectBatch)$'
)
```
