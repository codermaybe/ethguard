# Choosing a client and diagnosing a call

## Construction and ownership

Use `ethguard.Client` for native `ethapi` values, per-call evidence and atomic path changes. Use [`ethadapter.Client`](go-ethereum-compatibility-policy.md) for go-ethereum types, `bind/v2` and channel subscriptions. Both support `Dial(endpoints...)` for addresses alone and `Open(cfg)` for named sources, an expected chain, resource settings and observers.

```go
cfg, err := ethguard.LoadConfig("config.yaml")
if err != nil { return err }
cfg.Logger = slog.Default()
core, err := ethguard.Open(cfg)
if err != nil { return err }
defer core.Close()
client := ethadapter.New(core)
```

`client.Core()` is that same `core`. Reuse it across goroutines. Calling `Close` through either surface shuts down both. Opening the same configuration twice instead creates two independent clients. See [configuration and IPC](access-plane-ipc-adapter.md), [sample YAML](../../config/sample.yaml) and the [complete example](../../examples/migration/main.go).

- Construction is lazy: success does not prove reachability or chain identity. Set `ChainID` if a specific network matters. `DialContext` and `OpenContext` check cancellation at entry; their context does not own the returned client.
- Set a deadline on each business call for the **whole operation**, including any reference lookup or receipt wait. Without a caller deadline the library supplies a finite fallback. A timeout does not prove a transaction was never sent.
- `Subscribe*` returns a handle, not a readiness guarantee. Its context covers setup only. Close native streams explicitly; canceling a waiting `Next(ctx)` stops the stream, not just that wait. For a geth channel, monitor `sub.Err()` and call `Unsubscribe`; the library never closes your data channel. See [subscriptions](../design/subscription-contract.md).
- `Client.Close` is concurrent and idempotent. It stops new network work, cancels owned operations with a recognizable `ErrPoolClosed` cause, closes the pool and waits for attached channel delivery to exit. It does not wait for every caller to finish projecting or processing results, or undo previous deliveries. Use the native stream's own `Close` to wait for all its work.

## Which observation answers the question?

| Question | Use |
| --- | --- |
| Why did this call succeed or fail? | Its error and native `CallResult`. Even failures may have evidence. Inspect the actual decision, not `Mode()` or a later health snapshot. |
| How can geth code inspect that decision? | A fresh `callCtx, capture := ethguard.WithResult(ctx)` for **one** call. Afterward read `result, published, captureErr := capture.Result()`. A capture error is not a business error. Reuse invalidates the capture. |
| What did a source return? | Opt in with `WithSourceEvidence` and a byte budget on that call. Inspect retention and presence, not just empty fields. For a separate active diagnostic, `core.Sample` sends real requests and affects health; it does not validate a business result or vote. |
| How do we monitor operations? | `Config.Recorder` receives aggregate decisions and source attempts. A reference and a business read may form distinct decisions. `Config.Logger` adds structured summaries. Neither is a durable event log. |
| What changed in translation? | Pass `ethadapter.WithAudit` to `ethadapter.Open` or `New`. Check `CoreErr`, `AdapterErr`, `ConversionReport` and `EvidenceScope` separately. Subscription events use `Subscription`, not a unary decision. |

Logger, Recorder and Audit can coexist. A sink panic must not change a business conclusion or turn a successful broadcast into a retry. Make observers concurrency-safe and prompt. Synchronous subscription audit callbacks must not call `Close` or `Unsubscribe`: cleanup can be waiting on that callback. Setup audit uses the setup context; event and terminal audit retain its values without its deadline or cancellation. Retaining events costs application memory. Treat endpoints, error text and captured payloads as potentially sensitive.

Normal decisions log at Debug; conflicts, faults and failures at Warn. Subscription lifecycle and recovery log at Info, stalls and failures at Warn. Lifecycle logging is bounded and asynchronous: a slow handler may miss diagnostics after history eviction. Client shutdown does not wait on that handler. See [result ownership](../design/response-aggregation.md) and the [observer interface](../../observe/observe.go).

## Status and diagnostic interpretation

`client.Status()` reads memory only. It never probes, reconnects or consumes an event. The returned slices belong to you. The snapshot covers mode, closed state, source health, active streams and up to 32 recent terminal summaries. It retains bounded error text, not payloads, audit histories or original error chains.

`SourceStatus.Activity` is history: `idle` means no recorded outcome, `observed` means there is data, `degraded` means a failure is more recent than success. None proves that a socket is open now. Read `LastError` for text. A valid dissenting answer, canceled surplus work after a decision, or local refusal is not by itself a failed source. An aggregate success can coexist with genuine source failures.

A native stream and its optional adapter share one status ID. `starting` precedes the first accepted path, `active` starts with that path, `stopped` means intentional termination, and `failed` carries `CoreErr` or `AdapterErr` summaries. A failed producer can still have native events waiting to drain.

| Symptom | What to inspect |
| --- | --- |
| No first event or path stopped advancing | `LastSourceAt` records a valid head. `LastPathAt`, `LastBlockNumber`, `LastBlockHash` and `PathVersion` describe an accepted path. Compare `Support`, `Required` and `Basis`; receiving a head is not enough. |
| Paths advance but logs or receipts lag | Compare `ContentVersion` and `LastContentAt` with path progress. A block with no matches still completes. Heads have no separate content stage. |
| Content completes but nothing is received | `PendingNative` counts complete unread events; `LastNativeDeliveredAt` marks handoff. `PendingDelivery` counts channel values, including a blocked send. `LastDeliveredAt` marks native or channel handoff, not persistence. Zero matching logs can mean no channel sends at all. |
| A stall is reported | `Stall.Stage` distinguishes channel delivery, native consumption, content, startup and path progress. Path warnings need observed block cadence. A warning is a symptom, not proof of disconnection or lost quorum. |
| Calls wait or get rejected | `Memory` reports `LimitBytes`, `InFlightLight`, `InFlightHeavy`, `WaitingCalls`, `ActiveSyncWrites`, `ActiveSubscriptions`, `SubscriptionBytes` and cumulative `RejectedCalls`. The last counts saturated queues or subscription slots, not cancellations or every decode failure. These are [admission counters](../design/client-memory-budget.md), not heap or RSS measurements. |

For complete terminal audit, consume the [native stream](../design/subscription-contract.md) rather than polling `Status()`.
