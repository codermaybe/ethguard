#!/usr/bin/env bash
# Compatibility entry point for the shared quality gate.
set -euo pipefail

repo_root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd -- "${repo_root}"
exec bash ./scripts/ci_check.sh quality
