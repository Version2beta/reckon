# Offline provider review fixtures

These synthetic reviewer fixtures are retained as test source, separate from the
historical candidate tree and private execution records. They do not require or
use production credentials. The receiver is scripted or loopback-only. This
publication does not record a new review or test run.

From the repository root, write a Go overlay mapping the test files into their
packages, and use the overlay only in an offline environment with loopback
available. An example for a scratch directory named by `$scratch`:

```sh
python3 - "$scratch/overlay.json" <<'PY_OVERLAY'
import json, pathlib, sys
root = pathlib.Path.cwd()
source = root / 'testdata/provider-review'
replace = {}
for path in sorted(source.rglob('*_test.go')):
    package = root / ('bedrock' if path.parent.name == 'bedrock' else '.')
    replace[str(package / path.name)] = str(path)
pathlib.Path(sys.argv[1]).write_text(json.dumps({'Replace': replace}))
PY_OVERLAY
GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOWORK=off \
  go test -mod=readonly -race -count=1 -overlay "$scratch/overlay.json" \
  -run '^(TestIndependent|TestReviewer)' . ./bedrock
```

Use already available pinned modules, not a credential or network fallback.
