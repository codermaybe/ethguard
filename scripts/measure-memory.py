#!/usr/bin/env python3
"""Measure the current working tree and print client allocations per public call.

  python3 scripts/measure-memory.py
  python3 scripts/measure-memory.py --filter 'Native/ChainID|LargeBlock/5MiB/N1'
  python3 scripts/measure-memory.py --go /path/to/go --count 3

The filter is a Go regular expression over the displayed Method column.
Native and adapter calls use three HTTP sources, 50 calls per sample; the two
5 MiB block cases use one/three sources and one call per sample. MaxMemoryBytes
stays at its public default, zero. Setup and one warmup are excluded. The HTTP
fixture runs in a child process. Repeated samples are summarized by median.
B/op is cumulative allocation per call, not live/peak heap; ms/op includes
public pacing and scheduling in this finite request window. Results go to
stdout; the compiled binary is temporary. Requires Python 3.10+ and Go.
"""

import argparse
from collections import defaultdict
import math
import os
from pathlib import Path
import re
import shutil
import signal
import statistics
import subprocess
import sys
import tempfile


ROOT = Path(__file__).resolve().parents[1]
BENCHMARKS = {
    "BenchmarkMemoryMethods": ("Native", 76),
    "BenchmarkMemoryAdapter": ("Adapter", 43),
    "BenchmarkMemoryLargeBlock": ("LargeBlock", 2),
}


def run(command, env, timeout=1860):
    """Collect Go output; stop the fixture process too if interrupted."""
    process = subprocess.Popen(
        [str(arg) for arg in command], cwd=ROOT, env=env,
        stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
        start_new_session=(os.name == "posix"),
    )
    try:
        output, _ = process.communicate(timeout=timeout)
        if process.returncode:
            raise RuntimeError("command failed:\n" + "\n".join(output.splitlines()[-12:]))
        return output
    except BaseException:
        if os.name == "posix":
            try:
                os.killpg(process.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
        elif process.poll() is None:
            process.kill()
        process.communicate()
        raise


def parse_results(output):
    if "PASS" not in output.splitlines():
        raise RuntimeError("benchmark did not finish successfully")
    samples = defaultdict(list)
    for line in output.splitlines():
        fields = line.split()
        if not fields or not re.match(r"^BenchmarkMemory(?:Methods|Adapter|LargeBlock)/", fields[0]):
            continue
        name = re.sub(r"-\d+$", "", fields[0])
        if len(fields) < 8 or len(fields) % 2:
            raise RuntimeError(f"incomplete benchmark result: {name}")
        try:
            iterations = int(fields[1])
            metrics = {fields[i + 1]: float(fields[i]) for i in range(2, len(fields), 2)}
            values = [metrics[key] for key in ("B/op", "allocs/op", "ns/op")]
            if iterations <= 0 or any(not math.isfinite(value) or value < 0 for value in values):
                raise ValueError("invalid measurement")
        except (ValueError, KeyError) as error:
            raise RuntimeError(f"invalid benchmark result: {name}: {error}") from error
        samples[name].append((iterations, values))
    return dict(samples)


def display_name(name):
    root, method = name.split("/", 1)
    if root == "BenchmarkMemoryLargeBlock":
        method = method.removeprefix("NativeBlockByHash/")
    return BENCHMARKS[root][0] + "/" + method


def table_rows(samples, count, filtered):
    if not samples:
        raise RuntimeError("no methods matched --filter")
    if not filtered:
        for root, (_, expected) in BENCHMARKS.items():
            actual = sum(name.startswith(root + "/") for name in samples)
            if actual != expected:
                raise RuntimeError(f"{root}: got {actual} methods, expected {expected}")
    rows = []
    for name, observations in samples.items():
        iterations = 1 if name.startswith("BenchmarkMemoryLargeBlock/") else 50
        if len(observations) != count or any(n != iterations for n, _ in observations):
            raise RuntimeError(f"{name}: incomplete samples or wrong iteration count")
        values = [statistics.median(value[i] for _, value in observations) for i in range(3)]
        rows.append((display_name(name), f"{values[0]:,.1f}".removesuffix(".0"),
                     f"{values[1]:,.1f}".removesuffix(".0"), f"{values[2] / 1e6:.3f}"))
    return sorted(rows)


def positive_count(value):
    try:
        count = int(value)
        if count > 0:
            return count
    except ValueError:
        pass
    raise argparse.ArgumentTypeError("count must be a positive integer")


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--go", default="go", help="Go executable (default: go on PATH)")
    parser.add_argument("--filter", default="", help="Go regex matching the displayed Method name")
    parser.add_argument("--count", type=positive_count, default=1, help="samples per method (default: 1)")
    args = parser.parse_args()
    go = shutil.which(args.go)
    if not go:
        raise RuntimeError(f"Go executable not found: {args.go}")
    go = str(Path(go).resolve())
    env = {key: value for key, value in os.environ.items()
           if not key.startswith(("ETHGUARD_BENCH_", "ETHGUARD_COMPARE_", "ETHGUARD_LIFETIME_", "ETHGUARD_MEMORYBENCH_"))}
    env.update(GOMAXPROCS="2", GOGC="100", GOMEMLIMIT="off", GOWORK="off", GOFLAGS="-p=1", GODEBUG="")
    env["ETHGUARD_MEMORYBENCH_FILTER"] = args.filter
    version = run([go, "version"], env).strip()
    with tempfile.TemporaryDirectory(prefix="ethguard-memory-") as directory:
        binary = Path(directory) / ("memorybench.test.exe" if os.name == "nt" else "memorybench.test")
        env["TMPDIR"] = directory
        print("Compiling current working tree...", file=sys.stderr, flush=True)
        run([go, "test", "-p=1", "-mod=readonly", "-c", "-o", binary,
             "./internal/verification/memorybench"], env)
        samples = {}
        for label, pattern, iterations in (
            ("native and adapter methods", "^BenchmarkMemory(Methods|Adapter)$", 50),
            ("large blocks", "^BenchmarkMemoryLargeBlock$", 1),
        ):
            print(f"Measuring {label}...", file=sys.stderr, flush=True)
            output = run([binary, "-test.run=^$", f"-test.bench={pattern}", "-test.benchmem",
                          f"-test.benchtime={iterations}x", f"-test.count={args.count}",
                          "-test.cpu=2", "-test.parallel=1", "-test.timeout=30m"], env)
            samples.update(parse_results(output))
        rows = table_rows(samples, args.count, bool(args.filter))
    print(f"{version}; current working tree; sources=3 (large N1/N3); MaxMemoryBytes=0; "
          f"GOMAXPROCS=2 GOGC=100 GOMEMLIMIT=off; calls=50 (large=1); samples={args.count}; median")
    headers = ("Method", "B/op", "allocs/op", "ms/op")
    widths = [max(len(row[i]) for row in [headers, *rows]) for i in range(4)]
    for row in [headers, *rows]:
        print(row[0].ljust(widths[0]) + "  " + "  ".join(row[i].rjust(widths[i]) for i in range(1, 4)))
    print("B/op is cumulative allocation per call, not peak/live heap; ms/op includes pacing and scheduling.")


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        print("memory measurement interrupted", file=sys.stderr)
        sys.exit(130)
    except (OSError, RuntimeError, subprocess.TimeoutExpired) as error:
        print(f"memory measurement failed: {error}", file=sys.stderr)
        sys.exit(1)
