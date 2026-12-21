#!/usr/bin/env bash
# Read-only prepare may not see drafts. Repeat with write access before tagging.
set -euo pipefail

if ! releases=$(gh api "repos/$GITHUB_REPOSITORY/releases?per_page=100" --paginate --slurp); then
    echo '::error::cannot list releases; check repository access' >&2
    exit 1
fi
jq -ner --arg version "$VERSION" '
    def valid_release:
        type == "object" and (.draft | type == "boolean") and
        (if .draft then .tag_name == null or (.tag_name | type == "string")
         else .tag_name | type == "string" and length > 0 end);
    input | if type != "array" or any(.[]; type != "array") or any(.[][]; valid_release | not) then
        error("invalid releases response")
    elif any(.[][]; .tag_name == $version) then error("release \($version) already exists")
    else first(.[][] | select(.draft == false) | .tag_name) // "" end
' <<< "$releases"
