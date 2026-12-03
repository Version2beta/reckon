#!/usr/bin/env python3
"""Build deliberate failure-control variants in disposable copies, never the candidate."""
import argparse
import os
from pathlib import Path
import shutil
import subprocess
import tempfile


def change(root, file, old, new):
    p = root / file
    before = p.read_text()
    if before.count(old) != 1:
        raise SystemExit(f'{file}: calibration mutation no longer matches exactly once')
    p.write_text(before.replace(old, new))


def partial(root):
    # Return typed data with an actual provider HTTP error on the Generate path.
    change(root, 'reckon.go', '\tout.Evidence.Err = err\n\treturn out, err\n}',
           '\tvar rejected *HTTPError\n\tif protected && errors.As(err, &rejected) {\n'
           '\t\t_ = json.Unmarshal([]byte(`{"category":"notice","source":"doc-1"}`), &out.Value)\n\t}\n'
           '\tout.Evidence.Err = err\n\treturn out, err\n}')
    # Return the typed result and selection that failed citation checking.
    change(root, 'cleanroom/infer.go', '\t\t\tout.Evidence.Err = ErrReference\n',
           '\t\t\tout.Value, out.Sources = v.Value, refs\n\t\t\tout.Evidence.Err = ErrReference\n')
    # The actual truncation error still occurs; incorrectly return a pointer.
    change(root, 'web/fetch.go', 'receipt.Err = err }()',
           'receipt.Err = err; if err != nil && artifact == nil {\n'
           '\t\t\tartifact = &Artifact{Bytes: []byte("synthetic partial artifact")}\n\t\t} }()')
    change(root, 'cleanroom/extract.go', '(Derivative, error) {\n\tif id',
           '(derivative Derivative, resultErr error) {\n'
           '\tdefer func() { if resultErr != nil { derivative.Text = "synthetic partial derivative" } }()\n\tif id')


def early_cleanup(root):
    # Reintroduce caller cleanup before the observer can settle the verdict.
    # Unlike the accepted binding, the caller passed to the library is canceled
    # after return even though the fixture did not request caller cancellation.
    change(root, 'examples/secureacquisition/fixture/main.go', '\ta := answer{ID: s.ID}\n',
           '\tctx, prematureCancel := context.WithCancel(ctx)\n\ta := answer{ID: s.ID}\n')
    change(root, 'examples/secureacquisition/fixture/main.go', '\ta.Status = classify(err)\n',
           '\tprematureCancel()\n\ta.Status = classify(err)\n')


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument('candidate_source', type=Path)
    ap.add_argument('output', type=Path)
    args = ap.parse_args()
    source, output = args.candidate_source.resolve(), args.output.resolve()
    env = os.environ | dict(GOWORK='off', GOTOOLCHAIN='local', GOPROXY='off', GOSUMDB='off',
                            GOOS='linux', GOARCH='arm64', CGO_ENABLED='0')
    with tempfile.TemporaryDirectory(prefix='reckon-controls-') as tmp:
        for name, mutate in [('partial-control', partial), ('early-cleanup-control', early_cleanup)]:
            root = Path(tmp) / name
            shutil.copytree(source, root, ignore=shutil.ignore_patterns('.git'))
            mutate(root)
            subprocess.run(['go','build','-trimpath','-o',str(output/name),'./examples/secureacquisition/fixture'],
                           cwd=root,env=env,check=True)


if __name__ == '__main__':
    main()
