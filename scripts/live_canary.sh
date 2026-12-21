#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "usage: bash scripts/live_canary.sh enforce" >&2
  exit 2
}

[[ $# == 1 && $1 == enforce ]] || usage

case "${OBSERVED_STATE:-}:${CANARY_EXIT_CODE:-}" in
  passed:0)
    exit 0
    ;;
  failed:1)
    echo "::error::live canary reported a failed observation; see Summary and artifact" >&2
    exit 1
    ;;
  inconclusive:2)
    if [[ ${EVENT_NAME:-} == schedule ]]; then
      echo "::notice::Scheduled observation is inconclusive; see Summary and artifact. No audit or release approval."
      exit 0
    fi
    if [[ ${REF_TYPE:-} == tag && ${REF_NAME:-} == *-* ]]; then
      echo "::notice::Prerelease canary was inconclusive; artifact delivered without audit or release approval."
      exit 0
    fi
    ;;
  *)
    echo "::error::Canary exit code does not match a verified observation" >&2
    exit 1
    ;;
esac

echo "::error::live canary did not pass; state and failure classification are in the uploaded artifact" >&2
exit 1
