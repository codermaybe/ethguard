#!/usr/bin/env bash
# whitebox_inventory.sh — audit which unexported package symbols each
# white-box test file depends on.
#
# Usage: scripts/whitebox_inventory.sh [package...]
# With no arguments it audits the packages listed below.
#
# Review candidates by hand. The scan matches names from top-level declarations
# in *.go, including tests. Comments can match, and methods, fields or grouped
# declarations can be missed. Zero matches do not establish that a test can move
# to a different package. See docs/maintenance/method-verification-pipeline.md.

set -euo pipefail

packages=("$@")
if [ ${#packages[@]} -eq 0 ]; then
    packages=(rpc internal/rpccall/adjudication internal/rpccall/broadcast internal/rpccall/methods internal/sources/pool internal/rpccall/read internal/runtime)
fi

for pkg in "${packages[@]}"; do
    echo "== $pkg"
    # Unexported top-level symbols from production sources.
    symbols=$(grep -hE '^(func|type|var|const) [a-z][A-Za-z0-9_]*' "$pkg"/*.go 2>/dev/null \
        | sed -E 's/^(func|type|var|const) ([a-z][A-Za-z0-9_]*).*/\2/' | sort -u)
    if [ -z "$symbols" ]; then
        echo "  (no unexported top-level symbols)"
        continue
    fi
    # Package name check: only in-package (white-box) files.
    pkgname=$(go list -f '{{.Name}}' "./$pkg")
    for test in "$pkg"/*_test.go; do
        [ -e "$test" ] || continue
        if ! head -1 "$test" | grep -q "^package $pkgname\$"; then
            echo "  $test: black-box"
            continue
        fi
        hits=""
        while IFS= read -r sym; do
            if grep -qE "\b$sym\b" "$test"; then
                hits="$hits $sym"
            fi
        done <<< "$symbols"
        if [ -n "$hits" ]; then
            count=$(echo "$hits" | wc -w)
            echo "  $test: $count unexported refs:$hits"
        else
            echo "  $test: 0 unexported refs (movable)"
        fi
    done
done
