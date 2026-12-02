#!/usr/bin/env bash
# Run the fixed independent primitive fixtures on the current checkout.
set -euo pipefail

if [[ $# -ne 1 ]]; then
    echo "usage: scripts/bench_protocol.sh OUTPUT_FILE" >&2
    exit 2
fi
# Keep this list aligned with protocolPrimitiveCases/readReferenceVectors:
# package sources, local fixtures and provenance, external official inputs,
# module resolution, and this runner. Ignore unrelated checkout changes.
inputs=(
    ':(glob)internal/protocol/*.go'
    internal/protocol/rlp
    internal/protocol/testdata
    internal/protocol/spec/SOURCE.json
    internal/protocol/spec/vectors/official-python.json
    go.mod go.sum
    scripts/bench_protocol.sh
)
dirty_inputs="$(git status --porcelain --untracked-files=all -- "${inputs[@]}")"
if [[ -n "$dirty_inputs" ]]; then
    printf 'benchmark inputs must match HEAD; staged, unstaged or untracked changes found:\n%s\n' "$dirty_inputs" >&2
    exit 1
fi
# Module identity comes from this checkout, not a parent workspace or vendor
# directory. readonly also prevents the benchmark from rewriting go.mod/sum.
export GOWORK=off
# go env includes persisted GOFLAGS when the environment value is empty.
# Flags such as -modfile and -overlay would bypass the input identity gate.
effective_goflags="$(go env GOFLAGS)"
if [[ -n "$effective_goflags" ]]; then
    echo 'benchmark inputs require empty effective GOFLAGS (environment and go env configuration)' >&2
    exit 1
fi
{
    printf 'commit: %s\n' "$(git rev-parse HEAD)"
    printf 'toolchain: %s\n' "$(go version)"
    printf 'command: GOWORK=off GOMAXPROCS=1 go test -mod=readonly ./internal/protocol -run ^$ -bench ^BenchmarkProtocolPrimitives$ -benchmem -benchtime=500ms -count=5 -cpu=1\n'
    printf 'benchmark_sha256: %s\n' "$(sha256sum internal/protocol/primitives_bench_test.go | cut -d ' ' -f1)"
    GOMAXPROCS=1 go test -mod=readonly ./internal/protocol -run '^$' -bench '^BenchmarkProtocolPrimitives$' -benchmem -benchtime=500ms -count=5 -cpu=1
} > "$1"
