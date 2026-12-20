# Mainnet capture plans

These `ethguard.rpc-sample-plan/v1` fixtures declare chain ID 1 and an unspecified fork. They describe requests, not observations.

| Plan | Requests |
| --- | --- |
| [read-local](read-local.plan.json) | Chain ID, network ID, block number, peer count and listening status. None takes a block selector. |
| [read-volatile](read-volatile.plan.json) | Gas price, priority fee, blob base fee and two `eth_syncing` observations. `syncing` and `syncing-active` send the same request; only the responses can establish whether `false` or a progress object was observed. |

From the repository root, validate the plans **offline**:

```sh
go test ./internal/diagnostics/rpcsample -run '^TestPrepared' -count=1
```

For a **live HTTP capture**, configure all three sources using the environment variable names in the selected plan's `endpoint_env` and `header_env` fields. Keep credentials out of the plan. Each request is attempted for each source. Use a fresh output directory outside the repository:

```sh
out=$(mktemp -d)
go run ./cmd/rpcsample -plan internal/diagnostics/rpcsample/testdata/plans/read-volatile.plan.json -out "$out"
```

Inspect `index.json` and `records/` for configuration errors, failed or truncated responses and sensitive material before sharing. A successful collection does not establish compatibility or generate a golden. For a different network, use a separate plan and record its provenance. Neither fixture establishes a common reference for moving-tag logs or fee history.

See the [collector guide](../../../../../cmd/rpcsample/README.md) and [capture and replay requirements](../../../../../docs/maintenance/method-verification-pipeline.md).
