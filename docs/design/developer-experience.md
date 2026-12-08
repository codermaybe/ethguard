# Developer experience contract

Status: December 4, 2026. This document describes the current source interface following beta.4. Validation progress is recorded in the [roadmap](project-roadmap.md); the changed workspace has not been published as a beta. Anvil execution, live providers, and Windows runtime checks are separate environment evidence.

## Construction and ownership

There are two public surfaces. `ethguard.Client` owns native execution using audited generated `ethapi` models, direct `CallResult`, and atomic path subscriptions. `ethadapter.Client` translates geth inputs/outputs and bridges channels through that owner. Native commitment checks use `internal/protocol`. Object admission passes checked `ethapi` values through `internal/protocol/fromrpc`. The native dependency graph excludes geth.

Both surfaces provide `Dial(endpoints...)`, `Open(ethguard.Config)`, and entry-cancellation variants `DialContext` / `OpenContext`. Adapter Open additionally accepts optional `WithAudit`. `LoadConfig(path)` parses exactly one strict static YAML document and returns the shared Config; additional documents, including empty ones, are rejected rather than ignored. Assign runtime observers before Open. `ethadapter.New(core)` reuses an existing owner and inherits its logger. No third EthClient surface, deprecated construction options, root New, or root LoadFile remains.

Config contains `Endpoints` or `Upstreams`, optional `ChainID`, `MaxMemoryBytes`, `Logger`, and `Recorder`. Endpoints and Upstreams are mutually exclusive. YAML contains `chain_id`, `max_memory_bytes`, and `upstreams`. There is no public anchoring preset, polling interval, collect timeout, or stall threshold. User requests supply block semantics and total waiting contexts; execution manages individual attempts. An absent deadline receives an internal finite fallback, not a new per-source resettable budget.

`MaxMemoryBytes=0` observes nominal reservations without enabling total-budget admission. Positive values enable deterministic workset admission derived from the configured sources and library declarations. Construction checks the minimum before copying or normalizing inputs, then checks the normalized topology; an insufficient or invalid value is an `ErrInvalidRequest`. Operation-time resource refusal uses the existing memory-budget error contract. The YAML field accepts an unsigned integer through `uint64`'s maximum; negative, floating-point, quoted, null, and overflowing values are invalid. A bounded `Open` requires IPC paths independent of the working directory; use an absolute path or first freeze it through `LoadConfig` or `config.Normalize`.

The limit controls library reservations. Caller-owned results and inputs, arbitrary user callbacks, Go runtime/GC, and unmeasured transport internals remain outside an exact physical-memory guarantee. The library does not infer a share of host RAM or modify `GOMEMLIMIT`. Default workset amounts remain nominal; see the [memory contract](client-memory-budget.md) and [R9c measurements](../benchmarks/memory-budget-2026-12-04/README.md). Entry limits can reject concurrent bursts even when byte capacity is ample. The successful slow-consumer experiment sends notifications by stream; it does not establish arbitrary burst capacity.

`ChainID=0` disables expected-chain identity verification; callers requiring a specific network must configure its chain ID explicitly.

One configured source means Forwarded; multiple sources preserve a fixed majority. Failed, slow, silent, or rate-limited sources cannot shrink its denominator or authorize single-source success. A reference establishes a comparable state; method-specific content validation still decides the answer. The highest currently supported common reference is chosen within the requested tag or range; no latest-to-finalized substitution is allowed.

Endpoint membership does not prove infrastructure or operator independence; choosing independent sources is the caller's configuration responsibility, and the SDK does not infer or group failure domains.

## Independent observation

Logger, Recorder, and Audit are independent. Each sink has isolated panic handling. Mutable per-call result and attempt carriers are copied before reaching the receiver. There is no per-event goroutine. Sinks must be concurrency safe and return promptly. Explicit synchronous subscription Audit callbacks must not call Close or Unsubscribe. Shared subscription lifecycle logs run on the bounded Status worker; Close does not join a host log handler, so a handler may close its client. Canceling outstanding work because a corroborated decision is already complete is not recorded as a failed source attempt; actual communication failures retain their failure classification.

| Signal | Level |
| --- | --- |
| Normal calls | Debug |
| Creation, first accepted path, stop, recovery | Info |
| Errors, source faults, conflict, observed stall | Warn |

Subscription events are available through the explicit Audit callback. Native lifecycle logging uses a bounded mailbox per subscription and one client worker, so producer locks do not invoke host log handlers. Slow Audit callbacks can delay stream progress and shutdown. Slow log handlers delay only their own delivery; they do not get an unbounded queue. Very fast terminated subscriptions evicted from the recent-history window may no longer have pending diagnostic logs delivered.

`WithResult` is a single-use context capture. `WithSourceEvidence` retains bounded raw responses in `CallResult.SourceEvidence` only for the requested call. The retained material uses `rpc.SourceEvidence`, `CapturedField`, and `CapturedResponse`; it does not classify the business result as uncertain. Neither capture is a global configuration switch. Audit retains full events at the observer's own memory cost. Status never retains raw events, audit graphs, payloads, or original error chains.

## Status and diagnostic interpretation

`Status()` takes no context and returns a snapshot without error or network I/O. Slices belong to the caller. It reports the configured mode, closed state, source health, all active streams, and up to 32 recently terminated summaries. `SourceStatus.Activity` is diagnostic activity: `idle` means no observations yet; `observed` means there are observations, not proof of current reachability; `degraded` means failure is the latest recorded outcome. It is not a physical connection state.

`StatusReport.Memory` is a fixed scalar snapshot of the shared native/adapter ledger. `TotalBytes` combines baseline B, accounted evidence E, active work A, and resident work R. `EvidenceBytes` is the greater of the declared and active evidence amounts; do not add `EvidenceActiveBytes` again. Peaks measure reservations, not heap or RSS. `Nominal` and `Incomplete` identify the estimate and its uncovered physical costs; overflow flags preserve lost precision.

`ObservedRoots` counts ordinary observation roots; `Entries` counts admitted bounded entries. They are different lifecycle measures. Ordinary observation does not introduce byte waits or resource refusals. `WaitCount` counts byte-queue entries; wait nanoseconds include only waits that have ended. Refusal counters distinguish capacity, entry, queue, wait timeout, resident, and shape causes. Canceling or closing is not a resource refusal. `Close` leaves fixed B/E visible and keeps active ownership charged until its actual work exits; a returned `Close` alone does not prove every ordinary root has finished.

Each logical subscription has one ID across the native owner and optional adapter. Starting is handle creation; Active means a first path has been accepted. Stopped is intentional completion; Failed includes bounded CoreErr and AdapterErr summaries. Native producer failure can leave PendingNative events available to Next; the count decreases during FIFO drain or becomes zero when Close discards them.

| Field | Observed fact |
| --- | --- |
| LastSourceAt | A valid source head was received |
| LastPathAt, LastBlockNumber/Hash, PathVersion | A new accepted path was published |
| LastContentAt, ContentVersion | Logs/receipts for a path completed, even with no matching logs |
| LastNativeDeliveredAt, PendingNative | Native complete-event handoff and unread events |
| LastDeliveredAt, PendingDelivery | Native caller or adapter channel handoff; pending includes a blocked sender's values |
| Support, Required, Basis | Latest accepted path witnesses and fixed subscription membership |
| CoreErr, AdapterErr | Separate stable terminal cause summaries |

A channel send transfers ownership. It cannot confirm processing, persistence, or business acknowledgement. Native head events have no separate content stage. An adapter with zero matched logs can be active indefinitely without a channel delivery timestamp.

Stall classification prioritizes outstanding channel delivery, unread native events, outstanding content work, initial readiness, then accepted-path progress. Work stalls have a conservative internal floor. Path warnings require several observed consecutive one-block intervals and scale with observed cadence; sparse or unknown cadence remains unknown. A stall is not proof of a dead WSS session or a failed quorum. Entering and leaving a stall are edge events, not periodic log spam. Status/logging add no probe; actual execution may recover as needed.

## Subscription lifecycle and policy

The setup context bounds setup only. Successful setup may precede provider connection and quorum readiness. Established subscriptions end through Close/Unsubscribe or the client owner. The native default policy can be omitted; an explicitly supplied policy is validated and an all-zero policy remains invalid.

This release uses WSS/IPC for native subscription membership. HTTP polling is not an implicit substitute. A multi-source configuration needs at least two subscription-capable sources; original subscription membership stays fixed. Adapter retractions terminate with ErrReorgDetected even if the affected log block contained no matches. Native streams expose atomic Retracted and Appended and retain the existing recovery contract. Neither surface replays history. A nil transaction-receipt query selects all live receipts.

## Acceptance checklist

Run constructor/YAML parity, observer coexistence and panic/mutation isolation, memory-only Status and bounded history, starting/active/terminal lifecycle, zero-match content, blocked sender accounting, adapter reorg cause, concurrent Status/Close, architecture gates, the full ordinary/race suite, and executable examples. Old release evidence is not evidence for this changed API. The new beta is published only after the entire change is validated.
