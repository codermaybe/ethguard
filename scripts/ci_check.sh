#!/usr/bin/env bash
# CI calls the same stages as local pre-push. No running log belongs in the checkout.
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
source scripts/ci_tools.sh
source scripts/fuzz.sh

usage() {
    echo 'usage: bash scripts/ci_check.sh [dev [PACKAGE...] | pre-push | full | check | analysis | test | stress | coverage | snapshot | fuzz-list | fuzz-smoke | fuzz | release-fuzz | inventory | deadcode]' >&2
    exit 2
}

stage=${1:-pre-push}
if (( $# > 0 )); then shift; fi
if [[ $stage != dev && $# -gt 0 ]]; then usage; fi
case $stage in
    dev|pre-push|full|check|analysis|test|stress|coverage|snapshot|fuzz-list|fuzz-smoke|fuzz|release-fuzz|inventory|deadcode) ;;
    *) usage ;;
esac

work_dir=$(mktemp -d /tmp/ethguard-ci.XXXXXXXX)
trap 'rm -rf -- "$work_dir"' EXIT
export GOTMPDIR="$work_dir" PYTHONDONTWRITEBYTECODE=1
export ETHGUARD_REQUIRE_COMPLETE=1
select_go
seed=${ETHGUARD_SHUFFLE_SEED:-$(date +%s)$RANDOM}

run_tests() {
    local cpu=2
    if [[ ${1:-} == -cpu=* ]]; then
        cpu=${1#-cpu=}
        shift
    fi
    printf '==> go test -cpu=%s -shuffle=%s' "$cpu" "$seed"
    printf ' %q' "$@"
    printf '\n'
    go test -cpu="$cpu" -shuffle="$seed" "$@"
}

check_format() {
    local unformatted
    unformatted=$(gofmt -l .)
    if [[ -n $unformatted ]]; then
        printf 'files not formatted with gofmt:\n%s\n' "$unformatted" >&2
        return 1
    fi
}

run_dev() {
    check_format
    local base=HEAD module
    local -a packages=("$@")
    if (( $# == 0 )); then
        require_tools git jq
        if git rev-parse --verify --quiet '@{upstream}' >/dev/null; then
            base=$(git merge-base HEAD '@{upstream}')
        elif git rev-parse --verify --quiet refs/remotes/origin/master >/dev/null; then
            base=$(git merge-base HEAD refs/remotes/origin/master)
        fi
        git diff --no-renames --name-only -z "$base" -- '*.go' go.mod go.sum > "$work_dir/changes"
        git ls-files --others --exclude-standard -z -- '*.go' >> "$work_dir/changes"
        if [[ ! -s $work_dir/changes ]]; then
            echo 'No local Go changes; pass explicit packages for other inputs.'
            return
        fi
        # Include test imports as well as production imports. Never use this
        # optimization to select pre-push or CI tests.
        module=$(go list -m)
        go list -json=ImportPath,Imports,TestImports,XTestImports ./... |
            jq -rs --arg mod "$module" --rawfile files "$work_dir/changes" '
                ($files | split("\u0000") | map(select(length > 0))) as $paths |
                ($paths | map($mod + "/" + . | sub("/[^/]+$"; "")) | INDEX(.)) as $changed |
                .[] | select(($paths | any(. == "go.mod" or . == "go.sum")) or
                    ([.ImportPath, .Imports[]?, .TestImports[]?, .XTestImports[]?] | any($changed[.]))) | .ImportPath
            ' > "$work_dir/packages"
        mapfile -t packages < "$work_dir/packages"
        if (( ${#packages[@]} == 0 )); then
            echo 'No buildable packages selected; specify packages explicitly.' >&2
            return 1
        fi
    fi
    go vet "${packages[@]}"
    run_tests -race -count=1 "${packages[@]}"
}

check_generation() {
    local python311 file
    python311=$(go run ./internal/protocol/gen --print-python)
    "$python311" --version
    mkdir -p "$work_dir/ethapi" "$work_dir/internal/rpcschema/"{response,typedresponse}
    go run ./internal/rpcschema/gen -out "$work_dir/ethapi/types.gen.go" -audit-out "$work_dir/ethapi/types.audit.json" \
        -response-out "$work_dir/internal/rpcschema/response" -typed-response-out "$work_dir/internal/rpcschema/typedresponse"
    for file in ethapi/types.{gen.go,audit.json} internal/rpcschema/response/{readers,results}.gen.go internal/rpcschema/typedresponse/block.gen.go; do
        if ! cmp -s "$file" "$work_dir/$file"; then
            echo "$file is stale; run go generate ./ethapi" >&2
            diff -u "$file" "$work_dir/$file"
            return 1
        fi
    done
    "$python311" internal/protocol/gen/generate.py --check
    "$python311" -m unittest discover -s internal/protocol/gen -p 'test_*.py'
}

run_check() {
    require_tools git jq sha256sum shellcheck goreleaser
    check_format
    go mod tidy -diff
    echo '==> workflows, shell scripts and release config'
    shellcheck -x scripts/*.sh
    actionlint -shellcheck shellcheck
    goreleaser check
    echo '==> generated models and protocol rules'
    check_generation
    echo '==> build, vet and cross-platform compile'
    go vet ./...
    go build ./...
    GOOS=windows GOARCH=amd64 go build ./...
    GOOS=windows GOARCH=amd64 go vet ./...
    go test -tags anvil -run '^$' ./...
    run_fuzz fuzz-list
}

run_analysis() {
    lint_go
    govulncheck ./...
}

run_stress() {
    # Small controlled cases only: do not multiply the full-scale reorg fixtures.
    local -a tests=(
        TestBalanceReferenceCancellationKeepsAdmittedEvidence
        TestReferenceCancellationAfterRecordedParentRefusal
        TestReferenceCancellationAfterRecordedParentInternal
        TestReferenceCancellationAfterAdmittedTip
        TestReferenceCleanupFreezesVotesAndPaths
        TestReferenceCancellationDuringCleanupKeepsCompletedRound
        TestStrictEarlyMajorityJoinsLateSourceWithoutReopeningDecision
        TestContentCloseJoinsInFlightTransferAndPreservesCauseOnly
        TestHeadRepeatedReconnectWindowsKeepFIFOAndReleaseHistory
        TestLogsRepeatedTimeoutRetryWindowsAndInFlightCloseReleaseHistory
        TestPoolMemberAdmissionIsAtomicAndReturnsCanonicalSource
        TestSyncWriteDependencyCancellationEvidenceOrder
    )
    local -a packages=(
        ./internal/verification/facade ./internal/runtime ./internal/rpccall/read
        ./internal/subscription ./internal/sources/pool ./internal/verification/integration
    )
    local pattern listed test
    pattern=$(IFS='|'; printf '^(%s)$' "${tests[*]}")
    # A successful -run does not imply that every alternative matched.
    listed=$(go test -race -list "$pattern" "${packages[@]}")
    for test in "${tests[@]}"; do
        if ! grep -Fxq "$test" <<< "$listed"; then
            echo "Missing stress test: $test" >&2
            return 1
        fi
    done
    run_tests -cpu=1,2 -race -count="$1" -run "$pattern" "${packages[@]}"
}

run_test() {
    require_tools bash git jq sha256sum
    run_tests -race -count=1 ./...
    run_tests -race -count=2 -run '^TestVerification' ./internal/verification/integration
    run_stress 3
}

run_coverage() {
    require_tools bash git jq sha256sum
    local profile="${RUNNER_TEMP:-$work_dir}/coverage-cross.out"
    run_tests -count=1 -covermode=atomic -coverpkg=./... -coverprofile="$profile" ./...
    go tool cover -func="$profile" | tail -1
}

case $stage in
    dev) run_dev "$@" ;;
    pre-push|full)
        run_check
        run_analysis
        run_test
        if [[ $stage == full ]]; then
            bash scripts/release_build.sh
            run_coverage
        fi
        ;;
    check) run_check ;;
    analysis) run_analysis ;;
    test) run_test ;;
    stress) run_stress 10 ;;
    coverage) run_coverage ;;
    snapshot) bash scripts/release_build.sh ;;
    fuzz-list|fuzz-smoke|fuzz|release-fuzz) run_fuzz "$stage" ;;
    inventory) go list -f '{{if not (or .TestGoFiles .XTestGoFiles)}}{{.ImportPath}}{{end}}' ./... ;;
    deadcode) deadcode -test ./... ;;
esac
