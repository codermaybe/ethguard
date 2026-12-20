#!/usr/bin/env bash
# Run the repository's quality gates before preparing a release candidate.
# govulncheck requires network access. Live canary is a separate observation.

set -euo pipefail

repo_root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd -- "${repo_root}"

bash ./scripts/quality_check.sh

echo "==> running lint"
bash ./scripts/lint.sh

echo "==> building all packages"
go build ./...

echo "==> running race-enabled test suite"
echo "==> checking the complete locked-version business method set"
ETHGUARD_REQUIRE_COMPLETE=1 go test -race ./...

echo "==> scanning reachable vulnerabilities"
bash ./scripts/govulncheck.sh

echo "release checks passed"
