"""Verify a git-archive baseline plus explicitly listed benchmark-only overlays.

No Go commands, compilation, network, or production file mutation. The output
identifies the exact inputs; it is not a benchmark result.
"""
import argparse
import hashlib
import io
import json
from pathlib import Path
import subprocess
import zipfile

BASELINE = "3853cbe06be0cdd4921b89ad4d1d9ce2b929cc4b"
HISTORICAL_IDENTITIES = {
    BASELINE: "c07e32dda684ec30bc12ad4fb06836d85fd39bcc",
    "ce8c48b": "3be99deeda738e890c981592b41079d4e2c37879",
}
OVERLAYS = (
    "internal/ethobject/block/memory_budget_bench_test.go",
    "internal/sources/transport/jsonrpc/rpcwire/memory_budget_bench_test.go",
    "internal/sources/transport/wss/adapters/native/memory_budget_bench_test.go",
)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def git_object(repo, revision, kind):
    result = subprocess.run(
        ["git", "-C", str(repo), "rev-parse", "--verify", revision + "^{" + kind + "}"],
        check=False, capture_output=True, text=True,
    )
    return result.stdout.strip() if result.returncode == 0 else None


def resolve_identity(repo, requested):
    history, mapped = requested, None
    for original, imported in HISTORICAL_IDENTITIES.items():
        if len(requested) >= 7 and (original.startswith(requested) or imported.startswith(requested) or requested == original):
            history, mapped = original, imported
            break
    historical_commit = git_object(repo, history, "commit")
    mapped_commit = git_object(repo, mapped, "commit") if mapped else None
    if historical_commit and mapped_commit:
        if git_object(repo, historical_commit, "tree") != git_object(repo, mapped_commit, "tree"):
            raise ValueError("historical and mapped commits have different trees; refusing identity equivalence")
    resolved = mapped_commit or historical_commit
    if resolved is None:
        raise ValueError("neither historical nor mapped commit is available: " + history)
    return {
        "historical_commit": history,
        "historical_resolved_commit": historical_commit,
        "mapped_commit": mapped,
        "resolved_commit": resolved,
        "resolved_tree": git_object(repo, resolved, "tree"),
        "both_trees_verified_equal": bool(historical_commit and mapped_commit),
    }


def archive_manifest(frozen):
    return {entry.filename: digest(frozen.read(entry)) for entry in frozen.infolist() if not entry.is_dir()}


def resolved_archive_manifest(repo, commit):
    archived = subprocess.run(["git", "-C", str(repo), "archive", "--format=zip", commit],
                              check=True, capture_output=True).stdout
    with zipfile.ZipFile(io.BytesIO(archived)) as frozen:
        return archive_manifest(frozen)


def verify_archive(repo, archive, identity):
    accepted_comments = {identity["historical_commit"], identity["resolved_commit"],
                         identity["historical_resolved_commit"], identity["mapped_commit"]}
    with zipfile.ZipFile(archive) as frozen:
        comment = frozen.comment.decode("ascii").strip()
        if comment not in accepted_comments:
            raise ValueError("archive commit comment does not match historical/resolved baseline")
        expected = archive_manifest(frozen)
    if expected != resolved_archive_manifest(repo, identity["resolved_commit"]):
        raise ValueError("archive files do not match resolved baseline tree")
    return expected, comment


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--baseline-root", type=Path)
    parser.add_argument("--output", type=Path)
    parser.add_argument("--resolve-commit", help="print historical/resolved identity JSON without creating files")
    args = parser.parse_args()
    repo = Path(__file__).resolve().parent.parent
    if args.resolve_commit:
        try:
            print(json.dumps(resolve_identity(repo, args.resolve_commit), indent=2, sort_keys=True))
        except ValueError as error:
            raise SystemExit(str(error)) from error
        return
    if args.baseline_root is None or args.output is None:
        parser.error("--baseline-root and --output are required for archive verification")
    root = args.baseline_root.resolve()
    source = root / "source"
    archive = root / "source.zip"
    try:
        identity = resolve_identity(repo, BASELINE)
        expected, archive_comment = verify_archive(repo, archive, identity)
    except (ValueError, UnicodeError, zipfile.BadZipFile) as error:
        raise SystemExit(str(error)) from error
    errors = []
    for name, want in expected.items():
        path = source / name
        if not path.is_file() or digest(path.read_bytes()) != want:
            errors.append("baseline file changed/missing: " + name)
    actual = {p.relative_to(source).as_posix() for p in source.rglob("*") if p.is_file()}
    for extra in sorted(actual - expected.keys() - set(OVERLAYS)):
        errors.append("unexpected source file: " + extra)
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
        "baseline_identity": identity,
        "archive_commit_comment": archive_comment,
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

