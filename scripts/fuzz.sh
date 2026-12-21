#!/usr/bin/env bash
# Sourced by ci_check.sh. Each target is relative to internal/.
release_targets=(jsonsafe/FuzzValidateClassifies rpcschema/codec/FuzzNormalize)
weekly_targets=(
    "${release_targets[@]}"
    sources/transport/jsonrpc/rpcwire/FuzzDecodeResponse
    sources/transport/wss/adapters/native/FuzzFrameStream
    sources/transport/wss/adapters/native/FuzzWriteFrameRoundTrip
    sources/transport/ipc/FuzzIPCMessageScanner
    ethobject/accesslist/FuzzEncodeIdempotent
    ethobject/block/FuzzEncodeIdempotent
    ethobject/feehistory/FuzzEncodeIdempotentAndNormalizeAgrees
    ethobject/log/FuzzEncodeIdempotent
    ethobject/receipt/FuzzEncodeKeyStableAndIdempotent
    ethobject/transaction/FuzzPrepareIdempotent
)

run_fuzz() {
    local mode=$1 target pkg name listed budget=1000000x
    local -a flags=() targets=("${weekly_targets[@]}")
    case $mode in
        release-fuzz) flags=(-race); targets=("${release_targets[@]}") ;;
        fuzz-smoke) budget=100x ;;
    esac
    for target in "${targets[@]}"; do
        pkg=./internal/${target%/*}
        name=${target##*/}
        # Go treats a missing -fuzz match as a successful command with a warning.
        listed=$(go test "${flags[@]}" -list "^${name}$" "$pkg")
        if ! grep -Fxq "$name" <<< "$listed"; then
            echo "Missing fuzz target $pkg: $name" >&2
            return 1
        fi
        echo "==> $pkg: $name"
        if [[ $mode != fuzz-list ]]; then
            go test "${flags[@]}" -run='^$' -fuzz="^${name}$" -fuzztime="$budget" -parallel=2 -timeout=10m "$pkg"
        fi
    done
}
