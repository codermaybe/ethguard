#!/usr/bin/env bash
# Run the release gates shared with CI without repeating CI coverage runs.
set -euo pipefail

repo_root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd -- "${repo_root}"

bash ./scripts/ci_check.sh release
