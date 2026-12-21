#!/usr/bin/env bash
# Source for CI commands; run explicitly to provision CLI tools when absent.
set -euo pipefail

readonly GORELEASER_VERSION=2.20.0
readonly JQ_VERSION=1.8.1
readonly SHELLCHECK_VERSION=0.11.0
readonly CI_CACHE="${XDG_CACHE_HOME:-$HOME/.cache}/ethguard"
export PATH="$CI_CACHE/bin:$PATH"

require_tools() {
    local tool installed expected path
    for tool in "$@"; do
        if ! path=$(type -P "$tool"); then
            echo "Missing executable: $tool. See docs/maintenance/release-contract.md" >&2
            return 1
        fi
        case $tool in
            shellcheck)
                expected=$SHELLCHECK_VERSION
                installed=$("$path" --version | awk '$1 == "version:" {print $2}') ;;
            goreleaser)
                expected=$GORELEASER_VERSION
                installed=$("$path" --version | awk '$1 == "GitVersion:" {sub(/^v/, "", $2); print $2}') ;;
            *) continue ;;
        esac
        if [[ $installed != "$expected" ]]; then
            echo "$tool $expected required, got '$installed'. Run bash scripts/ci_tools.sh $tool" >&2
            return 1
        fi
    done
}

# Use the actual module compiler even for subprocesses that set GOTOOLCHAIN=local.
select_go() {
    local root version
    require_tools go
    version=$(awk '$1 == "go" {print $2}' go.mod)
    export GOWORK=off GOFLAGS=-mod=readonly GOTOOLCHAIN="go$version"
    root=$(go env GOROOT)
    export PATH="$root/bin:$PATH"
    export GOTOOLCHAIN=local
    go version
}

# Keep tools outside the SDK dependency graph. go install only runs on cache miss.
go_tool() {
    local spec=$1 name dir platform
    shift
    name=${spec##*/}
    platform=$(go env GOHOSTOS GOHOSTARCH)
    dir="$CI_CACHE/$(go env GOVERSION)/${platform//$'\n'/_}/${name/@/-}"
    if [[ ! -x "$dir/${name%@*}" ]]; then
        GOBIN="$dir" go install "$spec"
    fi
    "$dir/${name%@*}" "$@"
}

actionlint() { go_tool github.com/rhysd/actionlint/cmd/actionlint@v1.7.12 "$@"; }
govulncheck() { go_tool golang.org/x/vuln/cmd/govulncheck@v1.9.0 "$@"; }
deadcode() { go_tool golang.org/x/tools/cmd/deadcode@v0.41.0 "$@"; }
apidiff() { go_tool golang.org/x/exp/cmd/apidiff@v0.0.0-20261014143641-f0251eb4aa3e "$@"; }

lint_go() {
    local version=2.15.0
    local -a cmd=(go_tool "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v$version")
    if type -P golangci-lint >/dev/null && [[ $(golangci-lint version --short) == "$version" ]]; then
        cmd=(golangci-lint)
    fi
    "${cmd[@]}" version
    "${cmd[@]}" run --config .golangci.yml ./...
    "${cmd[@]}" run --config .golangci.yml --build-tags anvil ./...
}

# These are vendor download checks, not additional project artifact manifests.
install_cli() {
    local name=$1 url=$2 digest=$3 member=${4:-}
    local dest="$CI_CACHE/bin/$name"
    if require_tools "$name" 2>/dev/null; then return; fi
    if [[ $(uname -sm) != 'Linux x86_64' ]]; then
        echo "No compatible $name found in PATH; automatic download requires Linux x86_64." >&2
        return 1
    fi
    if [[ -z $tmp ]]; then
        mkdir -p "$CI_CACHE/bin"
        tmp=$(mktemp -d "$CI_CACHE/setup.XXXXXXXX")
        trap 'rm -rf -- "$tmp"' EXIT
    fi
    curl --fail --silent --show-error --location --retry 3 --retry-all-errors "$url" -o "$tmp/download"
    printf '%s  %s\n' "$digest" "$tmp/download" | sha256sum -c -
    if [[ -n $member ]]; then
        tar -xOf "$tmp/download" "$member" > "$tmp/$name"
    else
        mv "$tmp/download" "$tmp/$name"
    fi
    chmod 755 "$tmp/$name"
    mv "$tmp/$name" "$dest"
    hash -r
    require_tools "$name"
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
    tmp=
    if (( $# == 0 )); then set -- jq shellcheck goreleaser; fi
    for tool in "$@"; do
        case $tool in
            jq) install_cli jq "https://github.com/jqlang/jq/releases/download/jq-$JQ_VERSION/jq-linux-amd64" \
                020468de7539ce70ef1bceaf7cde2e8c4f2ca6c3afb84642aabc5c97d9fc2a0d ;;
            shellcheck) install_cli shellcheck "https://github.com/koalaman/shellcheck/releases/download/v$SHELLCHECK_VERSION/shellcheck-v$SHELLCHECK_VERSION.linux.x86_64.tar.xz" \
                8c3be12b05d5c177a04c29e3c78ce89ac86f1595681cab149b65b97c4e227198 "shellcheck-v$SHELLCHECK_VERSION/shellcheck" ;;
            goreleaser) install_cli goreleaser "https://github.com/goreleaser/goreleaser/releases/download/v$GORELEASER_VERSION/goreleaser_Linux_x86_64.tar.gz" \
                d2483159e6007f814132cb56635ad30a70013dbeb813d6033a7e01adf6ae108c goreleaser ;;
            *) echo "Unknown tool: $tool" >&2; exit 2 ;;
        esac
    done
    if [[ -n ${GITHUB_PATH:-} && -d $CI_CACHE/bin ]]; then
        printf '%s\n' "$CI_CACHE/bin" >> "$GITHUB_PATH"
    fi
fi
