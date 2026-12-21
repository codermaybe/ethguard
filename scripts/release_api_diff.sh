#!/usr/bin/env bash
# API changes are report-only. Download, package loading and export errors fail.
set -euo pipefail

if [[ $# -ne 1 ]] || [[ ! ${1-} =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$ ]]; then
    echo 'usage: bash scripts/release_api_diff.sh PREVIOUS_TAG' >&2
    exit 2
fi

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
source scripts/ci_tools.sh
require_tools jq
select_go >&2
module=$(go list -m)
previous=$1
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT

# Export both versions with the current compiler. Download outside the checkout
# so resolving the baseline cannot change the candidate's module checksums.
if ! (cd "$work" && go mod download -json "$module@$previous") > "$work/module.json"; then
    jq -r '.Error // empty' "$work/module.json" >&2
    exit 1
fi
old_dir=$(jq -er --arg module "$module" --arg tag "$previous" '
    select(.Path == $module and .Version == $tag and .Error == null)
    | .Dir | select(type == "string" and length > 0)
' "$work/module.json")
(cd "$old_dir" && apidiff -m -w "$work/old.api" "$module")
apidiff -m -w "$work/new.api" "$module"
# Module mode reports removed packages too.
printf '### Public API: %s@%s to candidate\n\n```text\n' "$module" "$previous"
apidiff -m "$work/old.api" "$work/new.api"
printf '```\n'
