#!/usr/bin/env bash
# Upload only the files validated by release_build.sh --verify-artifacts.
set -euo pipefail

cd dist/assets
checksum=$(sha256sum checksums.sha256)
expected=$(jq -Rn --arg checksum "$checksum" '
    [inputs, $checksum] | map(split("  ") | {key: .[1], value: ("sha256:" + .[0])}) | from_entries
' checksums.sha256)
filenames=$(jq -er 'keys[]' <<< "$expected")
mapfile -t files <<< "$filenames"
gh release upload "$VERSION" "${files[@]}"

# Verify every uploaded asset against GitHub's native REST digest field.
repo="repos/$GITHUB_REPOSITORY"
release_id=$(gh release view "$VERSION" --json databaseId --jq .databaseId)
gh api "$repo/releases/$release_id" | jq -e --arg version "$VERSION" --argjson expected "$expected" '
    if .draft != true or .tag_name != $version then error("not the expected draft release")
    elif ([.assets[].name] | sort) != ($expected | keys) then error("draft asset names differ from the candidate")
    else all(.assets[];
        if .state != "uploaded" then error("\(.name): not uploaded")
        elif .digest != $expected[.name] then error("\(.name): SHA-256 digest mismatch")
        else true end
    ) end
' >/dev/null
