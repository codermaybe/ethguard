"""Run the public-client memory cases in separate, sequential Linux processes.

This command compiles Go once and therefore belongs to the coordinator's sole
Go execution token. --list is read-only and does not invoke Go. A nonempty output
directory is rejected so failed runs and raw evidence are never overwritten.
"""

import argparse
import hashlib
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import time


CASES = (
    "block-native-n1-k1-observe-same",
    "block-adapter-n3-k1-enforce-same",
    "block-native-n3-k2-enforce-distinct",
    "block-adapter-n5-k2-observe-distinct",
    "subscriptions-n3-observe",
    "subscriptions-n3-enforce",
    "http-n1-k4-observe-slow",
    "http-n3-k40-enforce-admission",
    "http-n5-k1-enforce-slow",
    "http-n5-k12-observe-cancel",
    "ws-n1-observe-fragmented",
    "ws-n1-enforce-fragmented",
    "ws-n1-observe-long-error",
    "ws-n1-enforce-long-error",
    "ws-n1-observe-long-path",
)
REPRESENTATIVES = frozenset((
    "block-native-n1-k1-observe-same",
    "http-n3-k40-enforce-admission",
    "subscriptions-n3-enforce",
))
RETIREMENT_FIELDS = (
    "ActiveBytes", "ResidentBytes", "EvidenceActiveBytes", "ObservedRoots",
    "ActiveWorkItems", "ResidentOwners", "EvidenceOwners", "LocalActivities",
    "Entries", "Waiters",
)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def write_json(path, record):
    path.write_text(json.dumps(record, indent=2, sort_keys=True) + "\n", encoding="utf-8")


def git(repo, *args):
    return subprocess.run(["git", "-C", str(repo), *args], check=True, capture_output=True).stdout


def input_manifest(repo, output):
    names = git(repo, "ls-files", "-z", "--cached", "--others", "--exclude-standard").decode().split("\0")
    files = {}
    for name in sorted(set(names)):
        if not name or name == "repo.bundle" or name.startswith("docs/tmp/"):
            continue
        path = repo / name
        if path.is_relative_to(output) or not path.is_file():
            continue
        files[name] = digest(path.read_bytes())
    return files


def manifest_hash(files):
    return digest(json.dumps(files, sort_keys=True, separators=(",", ":")).encode())


def check_frozen(repo, output, frozen):
    current = input_manifest(repo, output)
    if current != frozen:
        changed = sorted(name for name in current.keys() | frozen.keys() if current.get(name) != frozen.get(name))
        raise RuntimeError("measurement inputs changed: " + ", ".join(changed))


def run_process(command, repo, env, timeout, log):
    started = time.monotonic()
    with log.open("w", encoding="utf-8") as stream:
        stream.write(json.dumps({"command": command, "cwd": str(repo), "timeout_seconds": timeout}) + "\n")
        stream.flush()
        process = subprocess.Popen(command, cwd=repo, env=env, stdout=stream,
                                   stderr=subprocess.STDOUT, start_new_session=True)
        timed_out = False
        try:
            process.wait(timeout=timeout)
        except subprocess.TimeoutExpired:
            timed_out = True
            os.killpg(process.pid, signal.SIGKILL)
            process.wait()
            stream.write("\nRunner timeout: process group terminated; partial evidence retained.\n")
    return {"exit_code": process.returncode, "timed_out": timed_out,
            "wall_seconds": time.monotonic() - started, "log": log.name}


def validate_report(report, case, manifest):
    errors = []
    if report.get("case") != case or report.get("input_manifest_sha256") != manifest:
        errors.append("case/input identity mismatch")
    if not report.get("passed"):
        errors.append("Go case reported failed assertions")
    if len(report.get("fixture_sha256", "")) != 64:
        errors.append("missing complete fixture hash")
    expected = report.get("parameters", {}).get("expected_outcomes")
    actual = report.get("outcomes", {})
    if not isinstance(expected, dict) or any(expected.get(k, 0) != actual.get(k, 0) for k in (expected or {}).keys() | actual.keys()):
        errors.append("actual outcomes differ from expected outcomes")
    if report.get("operation_count") != sum(actual.values()):
        errors.append("operation denominator mismatch")
    memory = report.get("final", {}).get("memory", {})
    if not memory.get("Closed") or any(memory.get(key) != 0 for key in RETIREMENT_FIELDS):
        errors.append("actual dynamic ownership did not retire")
    if memory.get("EverOverflow") or memory.get("CurrentOverflow"):
        errors.append("nominal memory accounting overflowed")
    if memory.get("PeakTotalBytes", 0) < report.get("heap_alloc_peak", 0):
        errors.append("nominal peak does not cover sampled HeapAlloc")
    if report.get("sample_count", 0) < 2 or report.get("rss_peak", 0) == 0:
        errors.append("missing process samples")
    return errors


def ranges(runs):
    grouped = {}
    for run in runs:
        report = run.get("report")
        if report is None:
            continue
        group = grouped.setdefault(run["case"], {"repetitions": 0, "passed": True, "ranges": {}})
        group["repetitions"] += 1
        group["passed"] = group["passed"] and run["passed"]
        metrics = {key: report[key] for key in ("heap_alloc_peak", "heap_inuse_peak", "rss_peak", "elapsed_nanoseconds", "p95_nanoseconds")}
        memory = report["final"]["memory"]
        metrics.update({key: memory[key] for key in ("PeakTotalBytes", "PeakActiveBytes", "PeakResidentBytes", "PeakEvidenceActiveBytes", "WaitCount", "WaitNanosecondsTotal", "WaitNanosecondsMax")})
        for key, value in metrics.items():
            bounds = group["ranges"].setdefault(key, {"min": value, "max": value})
            bounds["min"], bounds["max"] = min(bounds["min"], value), max(bounds["max"], value)
    return grouped


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--list", action="store_true")
    parser.add_argument("--output", type=Path)
    parser.add_argument("--case", action="append", choices=CASES, dest="cases")
    parser.add_argument("--representative-repeats", type=int, choices=(1, 2, 3), default=2)
    parser.add_argument("--timeout", type=int, default=180, help="seconds per case, including fixture generation")
    parser.add_argument("--go", default="go", help="Go executable; never downloaded by this runner")
    args = parser.parse_args()
    if args.list:
        print("\n".join(CASES))
        return 0
    if not sys.platform.startswith("linux"):
        parser.error("process RSS measurement requires Linux")
    if args.output is None or args.timeout <= 0:
        parser.error("--output and a positive --timeout are required")
    repo = Path(__file__).resolve().parent.parent
    output = args.output.resolve()
    if output.exists() and any(output.iterdir()):
        parser.error("output directory is nonempty; select a fresh path to preserve prior evidence")
    output.mkdir(parents=True, exist_ok=True)
    frozen = input_manifest(repo, output)
    frozen_hash = manifest_hash(frozen)
    commit = git(repo, "rev-parse", "HEAD").decode().strip()
    write_json(output / "inputs.json", {"commit": commit, "files": frozen, "manifest_sha256": frozen_hash,
                                      "excluded": ["repo.bundle", "docs/tmp/**", "selected output directory"]})
    env = dict(os.environ)
    env.update({"GOMAXPROCS": "2", "GOGC": "100", "GOMEMLIMIT": "off", "GOWORK": "off", "GOFLAGS": "", "GODEBUG": "",
                "ETHGUARD_MEMORY_COMMIT": commit, "ETHGUARD_MEMORY_MANIFEST_SHA256": frozen_hash})
    selected = list(dict.fromkeys(args.cases or CASES))
    summary = {"schema_version": 1, "commit": commit, "manifest_sha256": frozen_hash,
               "environment": {key: env[key] for key in ("GOMAXPROCS", "GOGC", "GOMEMLIMIT", "GOWORK", "GOFLAGS", "GODEBUG")},
               "selected_cases": selected, "representative_repeats": args.representative_repeats,
               "other_case_repeats": 1, "runs": [], "passed": False,
               "scope": "isolated whole-process samples; includes fixture, server and sampler; nominal reservations are not heap/RSS bounds; small-sample p95 is descriptive"}
    try:
        binary = output / "memory-measure.test"
        command = [args.go, "test", "-c", "-p=1", "-mod=readonly", "-o", str(binary), "./internal/verification/facade"]
        summary["build"] = run_process(command, repo, env, max(300, args.timeout), output / "build.log")
        check_frozen(repo, output, frozen)
        if summary["build"]["exit_code"] != 0:
            raise RuntimeError("test binary compilation failed; see build.log")
        summary["test_binary_sha256"] = digest(binary.read_bytes())
        for case in selected:
            repetitions = args.representative_repeats if case in REPRESENTATIVES else 1
            for repetition in range(1, repetitions + 1):
                check_frozen(repo, output, frozen)
                stem = f"{case}-r{repetition}"
                report_path = output / (stem + ".json")
                case_env = dict(env, ETHGUARD_MEMORY_CASE=case, ETHGUARD_MEMORY_OUTPUT=str(report_path))
                command = [str(binary), "-test.run=^TestMemoryMeasurement$", "-test.count=1", "-test.parallel=1", f"-test.timeout={args.timeout}s", "-test.v"]
                run = run_process(command, repo, case_env, args.timeout + 5, output / (stem + ".log"))
                run.update({"case": case, "repetition": repetition, "raw_report": report_path.name})
                report, compact, errors = None, None, []
                if report_path.exists():
                    try:
                        report = json.loads(report_path.read_text(encoding="utf-8"))
                        errors = validate_report(report, case, frozen_hash)
                        compact = {key: report[key] for key in (
                            "fixture_sha256", "parameters", "outcomes", "operation_count", "resource_rejection_rate",
                            "sample_count", "configured_interval_nanoseconds", "actual_interval_min_nanoseconds",
                            "actual_interval_mean_nanoseconds", "actual_interval_max_nanoseconds", "elapsed_nanoseconds",
                            "p95_nanoseconds", "heap_alloc_peak", "heap_inuse_peak", "rss_peak", "baseline", "final")}
                    except (ValueError, TypeError, KeyError, AttributeError) as error:
                        compact = None
                        errors = ["invalid report: " + str(error)]
                else:
                    errors = ["case did not produce a complete report; raw log retained"]
                if run["exit_code"] != 0:
                    errors.append("nonzero process exit")
                run["passed"], run["errors"] = not errors, errors
                if compact is not None:
                    run["report"] = compact
                summary["runs"].append(run)
                write_json(output / "summary.json", summary)
                check_frozen(repo, output, frozen)
                print(f"{case} repetition {repetition}: {'PASS' if run['passed'] else 'FAIL'}", flush=True)
        summary["ranges"] = ranges(summary["runs"])
        summary["passed"] = all(run["passed"] for run in summary["runs"])
    except (OSError, RuntimeError, subprocess.CalledProcessError) as error:
        summary["runner_error"] = str(error)
    finally:
        write_json(output / "summary.json", summary)
    print(f"Evidence: {output / 'summary.json'}", flush=True)
    return 0 if summary["passed"] else 1


if __name__ == "__main__":
    sys.exit(main())
