#!/usr/bin/env bash
# Build a pre-tag snapshot. Only dist/assets/ crosses the publish boundary.
set -euo pipefail

fail() {
    echo "release_build: $*" >&2
    exit 1
}

usage() {
    echo 'usage: bash scripts/release_build.sh [--keep-artifacts | --verify-artifacts]'
}

if (( $# > 1 )); then usage >&2; exit 2; fi
case ${1:-} in
    '') mode=build ;;
    --keep-artifacts) mode=keep ;;
    --verify-artifacts) mode=verify ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; exit 2 ;;
esac

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
# shellcheck source=scripts/ci_tools.sh
source scripts/ci_tools.sh
require_tools jq sha256sum
select_go
inventory=$(go run ./scripts/release_matrix.go)
shopt -s dotglob nullglob

verify_artifacts() (
    [[ -d dist && ! -L dist && -d dist/assets && ! -L dist/assets ]] || fail 'expected a real dist/assets directory'
    cd dist/assets
    entries=(*)
    (( ${#entries[@]} == ${#binaries[@]} + 1 )) || fail 'unexpected number of release assets'
    for file in checksums.sha256 "${binaries[@]}"; do
        [[ -f $file && ! -L $file ]] || fail "missing regular, non-symlink asset: $file"
    done
    # Hash only configured paths. Comparing the entire multiset rejects missing,
    # duplicate and unexpected entries, including paths outside this directory.
    actual=$(sha256sum -- "${binaries[@]}")
    jq -Rne --arg actual "$actual" '([inputs] | sort) == ($actual | split("\n") | sort)' checksums.sha256 >/dev/null ||
        fail 'asset names or SHA-256 digests differ from checksums.sha256'
)

if [[ $mode != verify ]]; then
    # Never use --clean: an existing path may contain artifacts owned by the caller.
    [[ ! -e dist && ! -L dist ]] || fail 'dist already exists; move/remove it explicitly before building'
    [[ $(uname -sm) == 'Linux x86_64' ]] || fail 'smoke checks require a Linux amd64 host'
    require_tools goreleaser
    echo '==> checking and building pre-tag snapshot (no publishing or tag creation)'
    goreleaser check --config .goreleaser.yaml
    goreleaser release --config .goreleaser.yaml --snapshot
    mkdir dist/assets
    ln -- dist/checksums.sha256 dist/assets/
    echo '==> staging assets and smoke checking Linux amd64 help entrypoints'
fi

binaries=()
while IFS=$'\t' read -r name target id; do
    asset="${name}_${target}"
    binaries+=("$asset")
    if [[ $mode == verify ]]; then continue; fi
    # GoReleaser appends the architecture variant to each build directory.
    candidates=(dist/"${id}_${target}"_*/"$name")
    [[ ${#candidates[@]} == 1 && -f ${candidates[0]} && ! -L ${candidates[0]} ]] ||
        fail "expected one isolated build for $name on $target ($id)"
    ln -- "${candidates[0]}" "dist/assets/$asset"
    if [[ $target == linux_amd64 ]]; then
        "./dist/assets/$asset" -h
    fi
done <<< "$inventory"
verify_artifacts
echo "verified ${#binaries[@]} binaries and checksums.sha256"
if [[ $mode == build ]]; then
    rm -r -- dist
fi
