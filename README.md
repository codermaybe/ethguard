# EthGuard

**English** · [简体中文](README.zh-CN.md)

EthGuard is a multi-source Ethereum RPC client for Go. It validates provider responses, aligns reads to a common block, and evaluates answers across a fixed set of sources. Applications supply endpoints and requests; EthGuard handles reference selection, source delays, and bounded recovery.

## Topology

```text
go-ethereum / bind/v2                  Native applications
          │                                    │
   ethadapter.Client                           │
   types + channels                            │
          └─────────────────┬──────────────────┘
                      ethguard.Client
             ethapi · CallResult · atomic reorgs
                            │
          common reference · validation · adjudication
                            │
                   HTTP(S) · WS(S) · IPC
```

| Surface | Calls | Subscriptions |
| --- | --- | --- |
| `ethadapter.Client` | geth types, `(value, error)` | geth channels |
| `ethguard.Client` | audited generated `ethapi` types, `(value, CallResult, error)` | atomic `Retracted` + `Appended` events |

Both surfaces share one execution owner. The reference layer is independent of individual methods and serves both RPC reads and subscriptions. See the [module topology](docs/design/codebase-topology.md) for implementation details.

## Usage

Examples follow the current source API. The required Go version is in [go.mod](go.mod).

### Dial and call

```go
client, err := ethadapter.Dial("wss://rpc-a.example", "wss://rpc-b.example")
if err != nil { return err }
defer client.Close()

balance, err := client.BalanceAt(ctx, common.HexToAddress("0x000000000000000000000000000000000000dead"), nil)
```

Use `github.com/codermaybe/ethguard/ethadapter` with geth's `common` and `core/types` packages. Reuse the client across calls and goroutines; each call's context sets its total waiting deadline. [Runnable example](examples/basic/main.go).

`nil` requests `latest`: EthGuard chooses the highest block supported by the fixed majority's verified paths, then reads at that block. Explicit heights, hashes, and `safe` / `finalized` retain their meaning. One configured source uses `Forwarded`; multiple sources never silently fall back to single-source success. `Corroborated` is provider agreement, not Ethereum consensus or cryptographic finality.

### Configure once

```go
client, err := ethadapter.Open(ethguard.Config{
    Endpoints: []string{"wss://rpc-a.example", "wss://rpc-b.example"},
    ChainID:   1,
    Logger:    slog.Default(),
})
if err != nil { return err }
defer client.Close()
```

Or load YAML, then attach runtime observers:

```go
cfg, err := ethguard.LoadConfig("config.yaml")
if err != nil { return err }
cfg.Logger = slog.Default()
client, err := ethadapter.Open(cfg)
if err != nil { return err }
defer client.Close()
```

Fields, defaults, named sources, logging, metrics, and audit callbacks are covered in the **[configuration guide](config/README.md)**. Start a YAML file from [sample.yaml](config/sample.yaml).

### Subscribe

For multi-source subscriptions, configure at least two WSS/IPC sources, as above.

```go
headers := make(chan *types.Header, 16)
sub, err := client.SubscribeNewHead(ctx, headers)
if err != nil { return err }
defer sub.Unsubscribe()

for {
    select {
    case <-ctx.Done():
        return ctx.Err()
    case head := <-headers:
        fmt.Println(head.Number, head.Hash())
    case err := <-sub.Err():
        if errors.Is(err, ethguard.ErrReorgDetected) {
            // Roll back/rescan affected application state before resubscribing.
        }
        return err
    }
}
```

`Subscribe*` creates a handle; use `Status()` to check progress. Its context bounds setup only; `Unsubscribe` or client `Close` stops an established stream. Caller-owned channels stay open. Adapter subscriptions terminate with `ErrReorgDetected` on a path retraction. Indexers that need continuous atomic reorg events can use `client.Core().Subscribe*` and `Next(ctx)`.

**`SubscribeTransactionReceipts(ctx, nil, ch)` selects all live receipts and can carry substantial data.** Subscriptions do not replay history; backfill through historical RPC. See the [subscription example](examples/subscription/main.go) and [subscription contract](docs/design/subscription-contract.md).

### Check status

```go
status := client.Status()
fmt.Printf("sources: %+v\n", status.Sources)
fmt.Printf("subscriptions: %+v\n", status.Subscriptions)
```

`Status()` reads memory only. It reports source health, subscription progress, pending delivery, and separate core/adapter terminal causes. An empty log filter result can still have a progressing subscription. See [diagnostics](docs/design/developer-experience.md#status-and-diagnostic-interpretation).

### Inspect a call

```go
callCtx, capture := ethguard.WithResult(ctx)
balance, err := client.BalanceAt(callCtx, common.HexToAddress("0x000000000000000000000000000000000000dead"), nil)
result, published, captureErr := capture.Result()
```

`err` is the business outcome; `captureErr` concerns capture. Use a fresh capture for each call. Optional `WithSourceEvidence` adds bounded raw responses for that call; see the [configuration guide](config/README.md#per-call-evidence).

Native callers receive the result directly:

```go
core, err := ethguard.Dial("wss://rpc-a.example", "wss://rpc-b.example")
if err != nil { return err }
defer core.Close()

balance, result, err := core.BalanceAt(ctx, ethapi.Address("0x000000000000000000000000000000000000dead"), nil)
```

Use `ethguard.Open(cfg)` for the same configuration. `ethadapter.New(core)` wraps an existing core; `client.Core()` returns the shared owner.

## Further reading

- [Configuration](config/README.md) · [YAML + evidence example](examples/migration/main.go)
- [Compatibility and bind/v2](docs/design/go-ethereum-compatibility-policy.md) · [Method coverage](docs/design/method-transport-coverage.md)
- [Reference semantics](docs/design/reference-freshness-policy.md) · [Documentation index](docs/design/README.md)
