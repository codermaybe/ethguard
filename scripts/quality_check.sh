#!/usr/bin/env bash
# Shared source, generation, and compile gate used by CI and release checks.
set -euo pipefail

repo_root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd -- "${repo_root}"

python311="${ETHGUARD_PYTHON311:-}"
if [[ -z "${python311}" ]]; then
    for candidate in python3.11 python3 python; do
        candidate_path="$(command -v "${candidate}" || true)"
        if [[ -n "${candidate_path}" ]] && "${candidate_path}" -c 'import sys; raise SystemExit(0 if sys.implementation.name == "cpython" and sys.version_info[:2] == (3, 11) else 1)' 2>/dev/null; then
            python311="${candidate_path}"
            break
        fi
    done
fi
if [[ -n "${python311}" ]] && ! "${python311}" -c 'import sys; raise SystemExit(0 if sys.implementation.name == "cpython" and sys.version_info[:2] == (3, 11) else 1)' 2>/dev/null; then
    echo "quality_check: ETHGUARD_PYTHON311 must point to CPython 3.11.x: ${python311}" >&2
    exit 1
fi
if [[ -z "${python311}" ]]; then
    echo 'quality_check: Python 3.11.x is required for protocol generation checks; install it or set ETHGUARD_PYTHON311 to its executable' >&2
    exit 1
fi

printf '==> checking Go toolchain\n'
go version
printf '==> checking Python protocol toolchain\n'
"${python311}" --version

printf '==> checking formatting\n'
unformatted="$(gofmt -l .)"
if [[ -n "${unformatted}" ]]; then
    echo 'files not formatted with gofmt:' >&2
    echo "${unformatted}" >&2
    exit 1
fi

printf '==> checking module consistency\n'
go mod tidy -diff

printf '==> checking generated public types\n'
generated_types="$(mktemp)"
generated_audit="$(mktemp)"
generated_response="$(mktemp -d)"
generated_typed_response="$(mktemp -d)"
trap 'rm -f "${generated_types}" "${generated_audit}"; rm -rf "${generated_response}" "${generated_typed_response}"' EXIT
go run ./internal/rpcschema/gen -out "${generated_types}" -audit-out "${generated_audit}" -response-out "${generated_response}" -typed-response-out "${generated_typed_response}"
if ! cmp -s "${generated_types}" ethapi/types.gen.go; then
    echo 'ethapi/types.gen.go is stale; run go generate ./ethapi' >&2
    diff -u ethapi/types.gen.go "${generated_types}"
    exit 1
fi
if ! cmp -s "${generated_audit}" ethapi/types.audit.json; then
    echo 'ethapi/types.audit.json is stale; run go generate ./ethapi' >&2
    diff -u ethapi/types.audit.json "${generated_audit}"
    exit 1
fi
for response_file in readers.gen.go results.gen.go; do
    if ! cmp -s "${generated_response}/${response_file}" "internal/rpcschema/response/${response_file}"; then
        echo "internal/rpcschema/response/${response_file} is stale; run go generate ./ethapi" >&2
        diff -u "internal/rpcschema/response/${response_file}" "${generated_response}/${response_file}"
        exit 1
    fi
done
if ! cmp -s "${generated_typed_response}/block.gen.go" internal/rpcschema/typedresponse/block.gen.go; then
    echo 'internal/rpcschema/typedresponse/block.gen.go is stale; run go generate ./ethapi' >&2
    diff -u internal/rpcschema/typedresponse/block.gen.go "${generated_typed_response}/block.gen.go"
    exit 1
fi

printf '==> checking generated protocol and extraction rules\n'
"${python311}" internal/protocol/gen/generate.py --check
"${python311}" -m unittest discover -s internal/protocol/gen -p 'test_*.py'

printf '==> running static analysis\n'
go vet ./...

printf '==> compiling the opt-in anvil tests without starting a chain\n'
go test -tags anvil -run '^$' ./...
