#!/usr/bin/env bash
# Run the Linux push gates locally, or select one gate for its CI job.
set -euo pipefail

repo_root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd -- "${repo_root}"

usage() {
    echo "usage: bash scripts/ci_check.sh [release-config|release-assets|quality|coverage|verification|build|linktime|lint|govulncheck|race|release]" >&2
}

if [[ "$#" -gt 1 ]]; then
    usage
    exit 2
fi
stage="${1:-all}"
case "${stage}" in
    all|release-config|release-assets|quality|coverage|verification|build|linktime|lint|govulncheck|race|release) ;;
    *)
        usage
        echo "ci_check: unknown stage: ${stage}" >&2
        exit 2
        ;;
esac

# Candidate-gate tests invoke jq through Go's exec.LookPath; Bash's jq
# function/alias is not sufficient because the test process needs an executable.
if [[ "${stage}" == all || "${stage}" == coverage || "${stage}" == release ]]; then
    if ! jq_path="$(type -P jq)" || [[ ! -x "${jq_path}" ]]; then
        echo 'ci_check: jq executable is required on PATH for the full Linux push and release gates' >&2
        exit 1
    fi
fi

# Keep script-owned temporary output separate from Go's normal build temp and
# cache. Coverage profiles use this directory locally and are removed on exit.
work_dir="$(mktemp -d /tmp/ethguard-ci.XXXXXX)"
trap 'rm -rf -- "${work_dir}"' EXIT
export GOTMPDIR="${work_dir}/go-work"
mkdir -p -- "${GOTMPDIR}"

# `go env` may select and download the toolchain declared by go.mod. Put that
# selected toolchain first so nested go/gofmt commands cannot return to an old
# launcher later in a GOTOOLCHAIN=local process.
go_launcher="$(command -v go || true)"
if [[ -z "${go_launcher}" ]]; then
    echo 'ci_check: Go is required' >&2
    exit 1
fi
go_root="$("${go_launcher}" env GOROOT)"
if [[ ! -x "${go_root}/bin/go" ]]; then
    echo "ci_check: selected Go toolchain has no executable at ${go_root}/bin/go" >&2
    exit 1
fi
export PATH="${go_root}/bin:${PATH}"
hash -r

run_release_config() {
    local goreleaser_bin version_info
    goreleaser_bin="$(command -v goreleaser || true)"
    if [[ -z "${goreleaser_bin}" ]]; then
        echo 'ci_check: GoReleaser v2.20.0 is required on PATH' >&2
        return 1
    fi
    version_info="$("${goreleaser_bin}" --version)"
    if [[ ! "${version_info}" =~ GitVersion:[[:space:]]+v?2\.20\.0([[:space:]]|$) ]]; then
        echo 'ci_check: GoReleaser v2.20.0 is required' >&2
        echo "${version_info}" >&2
        return 1
    fi

    echo '==> validating GoReleaser configuration'
    "${goreleaser_bin}" check
    echo '==> checking shell syntax'
    for script in scripts/*.sh; do
        bash -n "${script}"
    done
    echo '==> checking GitHub Actions workflows with actionlint v1.7.12'
    go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12
}

run_release_assets() {
    echo '==> building and smoke checking the release snapshot'
    bash ./scripts/release_build.sh
}

run_quality() {
    local python311
    python311="$(go run ./internal/protocol/gen --print-python)"

    printf '==> checking Go toolchain\n'
    go version
    printf '==> checking Python protocol toolchain\n'
    "${python311}" --version
    printf '==> checking formatting\n'
    unformatted="$(gofmt -l .)"
    if [[ -n "${unformatted}" ]]; then
        echo 'files not formatted with gofmt:' >&2
        echo "${unformatted}" >&2
        return 1
    fi
    printf '==> checking module consistency\n'
    go mod tidy -diff
    printf '==> checking generated public types\n'
    generated_types="${work_dir}/types.gen.go"
    generated_audit="${work_dir}/types.audit.json"
    generated_response="${work_dir}/response"
    generated_typed_response="${work_dir}/typedresponse"
    mkdir -p -- "${generated_response}" "${generated_typed_response}"
    go run ./internal/rpcschema/gen -out "${generated_types}" -audit-out "${generated_audit}" -response-out "${generated_response}" -typed-response-out "${generated_typed_response}"
    if ! cmp -s "${generated_types}" ethapi/types.gen.go; then
        echo 'ethapi/types.gen.go is stale; run go generate ./ethapi' >&2
        diff -u ethapi/types.gen.go "${generated_types}"
        return 1
    fi
    if ! cmp -s "${generated_audit}" ethapi/types.audit.json; then
        echo 'ethapi/types.audit.json is stale; run go generate ./ethapi' >&2
        diff -u ethapi/types.audit.json "${generated_audit}"
        return 1
    fi
    for response_file in readers.gen.go results.gen.go; do
        if ! cmp -s "${generated_response}/${response_file}" "internal/rpcschema/response/${response_file}"; then
            echo "internal/rpcschema/response/${response_file} is stale; run go generate ./ethapi" >&2
            diff -u "internal/rpcschema/response/${response_file}" "${generated_response}/${response_file}"
            return 1
        fi
    done
    if ! cmp -s "${generated_typed_response}/block.gen.go" internal/rpcschema/typedresponse/block.gen.go; then
        echo 'internal/rpcschema/typedresponse/block.gen.go is stale; run go generate ./ethapi' >&2
        diff -u internal/rpcschema/typedresponse/block.gen.go "${generated_typed_response}/block.gen.go"
        return 1
    fi
    printf '==> checking generated protocol and extraction rules\n'
    "${python311}" internal/protocol/gen/generate.py --check
    "${python311}" -m unittest discover -s internal/protocol/gen -p 'test_*.py'
    printf '==> running static analysis\n'
    go vet ./...
    printf '==> checking the Windows package graph (cross-platform build and vet)\n'
    GOOS=windows GOARCH=amd64 go build ./...
    GOOS=windows GOARCH=amd64 go vet ./...
    printf '==> compiling the opt-in anvil tests without starting a chain\n'
    go test -tags anvil -run '^$' ./...
}

run_coverage() {
    # Go appends each package's coverage while specsync snapshots the checkout.
    # Runner temp survives this script so the next step can upload both profiles.
    local coverage_dir="${RUNNER_TEMP:-${work_dir}}"

    echo '==> running race-enabled package-local coverage'
    ETHGUARD_REQUIRE_COMPLETE=1 go test -race -covermode=atomic -coverprofile="${coverage_dir}/coverage.out" ./...
    echo '==> running cross-package coverage without race instrumentation'
    ETHGUARD_REQUIRE_COMPLETE=1 go test -covermode=atomic -coverpkg=./... -coverprofile="${coverage_dir}/coverage-cross.out" ./...
    echo '==> summarizing coverage'
    go tool cover -func="${coverage_dir}/coverage.out" | tail -1
    go tool cover -func="${coverage_dir}/coverage-cross.out" | tail -1
}

run_verification() {
    echo '==> running TestVerification race ×2 shuffled'
    go test ./internal/verification/integration -run '^TestVerification' -race -count=2 -shuffle=on
}

run_build() {
    echo '==> building all packages'
    go build ./...
}

run_linktime() {
    local native_packages
    echo '==> checking native execution graph excludes geth and ethadapter'
    native_packages="$(go list -deps . ./internal/runtime ./internal/sources/pool ./internal/rpccall/adjudication ./rpc ./ethapi ./internal/sources/transport/wss)"
    if grep -Eq '^github\.com/(ethereum/go-ethereum|codermaybe/ethguard/ethadapter)(/|$)' <<< "${native_packages}"; then
        echo '::error::the native execution graph links geth or ethadapter' >&2
        grep -E '^github\.com/(ethereum/go-ethereum|codermaybe/ethguard/ethadapter)(/|$)' <<< "${native_packages}" >&2
        return 1
    fi

    echo '==> checking geth oracle remains in internal testkit'
    local oracle_packages
    oracle_packages="$(go list -deps ./internal/verification/testkit/gethoracle)"
    if ! grep -q 'go-ethereum/ethclient' <<< "${oracle_packages}"; then
        echo '::error::the internal geth oracle does not expose its comparison client' >&2
        return 1
    fi

    echo '==> running native transport and oracle tests'
    go test ./internal/verification/testkit/gethoracle ./internal/sources/transport/http/... ./internal/sources/transport/jsonrpc/streamrpc/... ./internal/sources/transport/wss/... ./internal/sources/transport/ipc/...
}

run_lint() {
    bash ./scripts/lint.sh
}

run_govulncheck() {
    bash ./scripts/govulncheck.sh
}

run_race_suite() {
    echo '==> running uninstrumented full-suite race detector'
    ETHGUARD_REQUIRE_COMPLETE=1 go test -race ./...
}

run_release() {
    run_quality
    run_lint
    run_build
    run_race_suite
    run_govulncheck
    echo 'release checks passed'
}

case "${stage}" in
    all)
        run_release_config
        run_quality
        run_release_assets
        run_coverage
        run_race_suite
        run_verification
        run_build
        run_linktime
        run_lint
        run_govulncheck
        ;;
    release-config) run_release_config ;;
    release-assets) run_release_assets ;;
    quality) run_quality ;;
    coverage) run_coverage ;;
    verification) run_verification ;;
    build) run_build ;;
    linktime) run_linktime ;;
    lint) run_lint ;;
    govulncheck) run_govulncheck ;;
    race) run_race_suite ;;
    release) run_release ;;
esac
