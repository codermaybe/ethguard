#!/usr/bin/env bash
# Run the fixed independent primitive fixtures on the current checkout.
set -euo pipefail

if [[ $# -ne 1 ]]; then
    echo "usage: scripts/bench_protocol.sh OUTPUT_FILE" >&2
    exit 2
fi
git diff --exit-code HEAD -- internal/ethprotocol >/dev/null
{
    printf 'commit: %s\n' "$(git rev-parse HEAD)"
    printf 'toolchain: %s\n' "$(go version)"
    printf 'command: GOMAXPROCS=1 go test ./internal/ethprotocol -run ^$ -bench ^BenchmarkProtocolPrimitives$ -benchmem -benchtime=500ms -count=5 -cpu=1\n'
    printf 'benchmark_sha256: %s\n' "$(sha256sum internal/ethprotocol/primitives_bench_test.go | cut -d ' ' -f1)"
    GOMAXPROCS=1 go test ./internal/ethprotocol -run '^$' -bench '^BenchmarkProtocolPrimitives$' -benchmem -benchtime=500ms -count=5 -cpu=1
} > "$1"
