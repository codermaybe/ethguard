"""Verify a git-archive baseline plus explicitly listed benchmark-only overlays.

No Go commands, compilation, network, or production file mutation. The output
identifies the exact inputs; it is not a benchmark result.
"""
import argparse
import hashlib
import json
from pathlib import Path
import zipfile

BASELINE = "3853cbe06be0cdd4921b89ad4d1d9ce2b929cc4b"
OVERLAYS = (
    "internal/ethobject/block/memory_budget_bench_test.go",
    "internal/sources/transport/jsonrpc/rpcwire/memory_budget_bench_test.go",
    "internal/sources/transport/wss/adapters/native/memory_budget_bench_test.go",
)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--baseline-root", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    root = args.baseline_root.resolve()
    source = root / "source"
    archive = root / "source.zip"
    expected = {}
    with zipfile.ZipFile(archive) as frozen:
        if frozen.comment.decode("ascii").strip() != BASELINE:
            raise SystemExit("archive commit comment does not match baseline")
        for entry in frozen.infolist():
            if entry.is_dir():
                continue
            expected[entry.filename] = digest(frozen.read(entry))
    errors = []
    for name, want in expected.items():
        path = source / name
        if not path.is_file() or digest(path.read_bytes()) != want:
            errors.append("baseline file changed/missing: " + name)
    actual = {p.relative_to(source).as_posix() for p in source.rglob("*") if p.is_file()}
    for extra in sorted(actual - expected.keys() - set(OVERLAYS)):
        errors.append("unexpected source file: " + extra)
    repo = Path(__file__).resolve().parent.parent
    overlays = {}
    for name in OVERLAYS:
        want = digest((repo / name).read_bytes())
        if not (source / name).is_file() or digest((source / name).read_bytes()) != want:
            errors.append("benchmark overlay differs/missing: " + name)
        overlays[name] = want
    if errors:
        raise SystemExit("\n".join(errors))
    record = {
        "baseline_commit": BASELINE,
        "archive_sha256": digest(archive.read_bytes()),
        "baseline_file_count": len(expected),
        "baseline_file_manifest_sha256": digest(json.dumps(expected, sort_keys=True).encode("utf-8")),
        "benchmark_overlays_sha256": overlays,
        "runner_sha256": {
            name: digest((repo / name).read_bytes())
            for name in ("scripts/memory-budget-baseline.ps1", "scripts/memory-budget-inputs.py")
        },
    }
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(record, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    print(f"Verified {len(expected)} archived files and {len(overlays)} benchmark overlays; {args.output}")


if __name__ == "__main__":
    main()

