# EthGuard Client 内存与并发治理设计

本文描述当前源码中客户端的并发限流、请求/响应字节上限、解码并发门控以及订阅局部内存预算机制。历史阶段的内存实现与测量记录见 [admission-standards.md](admission-standards.md)、[in-package-memory-implementation-2026-12-09.md](in-package-memory-implementation-2026-12-09.md) 与 [in-package-memory-stage2t-2026-12-09.md](in-package-memory-stage2t-2026-12-09.md)。

## 1. 治理模型概览

客户端通过四层机制约束运行期资源开销，不维护跨调用的全局字节账本：

1. **静态并发信号量车道（`internal/runtime/lanes.go`）**：按操作类别划分 5 条独立车道与 1 个订阅数上限，每条车道配有限等待队列。
2. **重解码并发门控（`internal/runtime/decode_gate.go`）**：通过 `decodeGate` 限制同时执行的重响应解码数量。
3. **静态请求与响应字节上限（`internal/runtime/lanes.go`）**：`defaultReceiveLimits` 按方法工作负载档位施加硬字节上限与结构限制。
4. **单订阅局部内存预算（`internal/subscription/memory.go`）**：每个订阅通过 `AtomicMemoryBudget` 与 `PayloadArena` 独立管控已留存载荷字节数，并通过 `RuntimeHooks` 将变化汇总到运行时观测。

进程级堆内存与 RSS 仍受调用方已接管的对象、Go 运行时/GC 与底层传输库影响。库不会修改宿主的 `GOMEMLIMIT`，也不根据 OS 或 cgroup 内存自动推断上限。

## 2. 运行时并发车道（`internal/runtime/lanes.go`）

`Limiter` 为不同类别的运行时工作维护 5 条隔离的信号量车道和 1 个非阻塞订阅槽池：

| 车道 / 槽池 | 常量 / 字段 | 默认容量 | 典型使用方 |
| --- | --- | --- | --- |
| 轻型调用 | `LaneLight` (`defaultLightSlots`) | 64 | `Anchor`、`WorkloadSmall` 与 `WorkloadDynamic` 读取、异步发送交易 |
| 重型调用 | `LaneHeavy` (`defaultHeavySlots`) | 8 | `WorkloadHeavy` 读取、`Sample` |
| 同步写入 | `LaneSync` (`defaultSyncSlots`) | 32 | 同步提交交易（含等待回执的生命周期） |
| 回执轮询 | `LaneReceiptPoll` (`defaultReceiptPollSlots`) | 8 | 同步交易提交后的单次收据轮询 |
| 订阅拉取 | `LaneSubFetch` (`defaultSubFetchSlots`) | 4 | 订阅恢复与内容（日志/回执）拉取 |
| 活跃订阅数 | `subSem` (`defaultMaxSubscriptions`) | 16 | `AdmitSubscription`（非阻塞） |

### 2.1 `Config.MaxMemoryBytes` 缩放规则

`NewLimiter(maxMemoryBytes uint64)` 根据 `Config.MaxMemoryBytes` 决定 `heavySlots` 和 `maxSubs`：

- `MaxMemoryBytes == 0`：保持默认值 `heavySlots = 8`、`maxSubs = 16`。
- `MaxMemoryBytes > 0`：
  - `heavySlots = clampSlots(maxMemoryBytes / 32MiB, 1, 8)`
  - `maxSubs = clampSlots(maxMemoryBytes / 16MiB, 1, 16)`

`Open` 接受任意正数 `MaxMemoryBytes`，不会因较小正值报错；计算结果低于 1 时钳制为 1，高于默认容量时钳制为默认值。`LaneLight`、`LaneSync`、`LaneReceiptPoll`、`LaneSubFetch` 保持默认容量不变。

### 2.2 等待队列与饱和拒绝

- `Limiter.Acquire(ctx, lane)` 先尝试非阻塞获取槽位；若当前车道已满，则进入该车道的有界等待队列，最大等待数为 `2 * cap(sem)`。
- 等待队列已满时，立即递增 `RejectedCalls` 并返回包装了 `rpc.ErrMemoryBudget` 的饱和错误（`runtime: lane saturated`）。
- 等待过程中若选择 `ctx` 取消或超时作为终止原因，返回保存当时 `ctx.Err()` 类别及 `context.Cause(ctx)` 首因的错误（相同原因不重复包装）；若 `Limiter.Close()` 被调用，所有等待者立即以 `pool.ErrClosed` 唤醒。
- `Limiter.AdmitSubscription()` 为非阻塞准入；当 `subSem` 已满时，递增 `RejectedCalls` 并返回包装了 `rpc.ErrMemoryBudget` 的错误（`runtime: subscription limit reached`）。
- 每次成功获取返回的 `release` 函数通过 `sync.Once` 保证幂等释放。

## 3. 重解码并发门控（`internal/runtime/decode_gate.go`）

`decodeGate` 用于限制高成本响应解码的并发度：

- 槽位数量：`min(max(runtime.GOMAXPROCS(0), 1), 2)`，即在 1 核环境下为 1，2 核及以上为 2。
- `Acquire(ctx)` 阻塞等待可用解码槽或响应 `ctx.Done()`，返回幂等 `release` 函数。
- `Runtime.AcquireDecode(ctx)` 对外暴露该门控，供订阅解码等路径通过 `RuntimeHooks.DecodeGate` 调用。

## 4. 静态请求与响应限制（`internal/runtime/lanes.go`）

`defaultReceiveLimits(plan adjudication.ReadPlan)` 根据 `plan.Workload` 返回静态的 `read.ReceiveLimits`：

| 项目 | 字段 | 数值 |
| --- | --- | --- |
| `WorkloadSmall` 响应上限 | `ResponseLimit` | 64 KiB |
| `WorkloadDynamic` / 默认响应上限 | `ResponseLimit` | 1 MiB |
| `WorkloadHeavy` 响应上限 | `ResponseLimit` | 8 MiB |
| 冻结后的读取参数或原始签名交易的字节上限 | `Request.MaxBytes` (`MaxRequestBytes`) | 2 MiB |
| 最大请求项数 | `Request.MaxItems` | 16384 |
| 最大 JSON 嵌套深度 | `Request.MaxDepth` | 32 |
| 最大同源依赖次数 | `Request.MaxDependencies` | 1024 |
| 链身份验证响应上限 | `IdentityResponseLimit` | 512 B |
| 参考区块响应上限 | `ReferenceResponseLimit` | 64 KiB |
| 同源依赖响应上限 | `DependencyResponseLimit` | 8 MiB |
| 最大留存响应字节数 | `MaxRetainedResponseBytes` | 32 MiB |

这些上限通过有界接口传入 `read.ReferenceStage.Establish(ctx, invocation, request, limits)`、`runtime.ReferenceService.Establish(ctx, tag, limits)`、`read.Aggregator.ExecutePlan(ctx, req, plan, requireCorroboration, limits)`。

每个冻结成员的 `Read`、`Process`、`Bind` 共享一次调用内的同源依赖计数，来源之间独立；显式声明的零依赖额度禁止发网。该计数是逻辑依赖申领，不是物理发网次数：pool 内部重试不重复申领，最终调用结果只记录一次依赖证据；组合读取先申领再检查剩余留存，后者拒绝可能消耗一次申领但不发网、不制造依赖证据。取消或次数拒绝先于解码许可 D 的让出；依赖网络等待让出原持有的 D，记录调用事实后重取，重取失败不得消费成功原文。调用失败与重取失败并存时保留原调用错误。

`MaxRetainedResponseBytes` 分别限制每源组合读取的累计成功 result 字节与最终组合结果，不是实时存活量；已消费的头仍累计。单次 HTTP 上限包含信封，取依赖响应上限与正的剩余额度之小者，剩余为零直接拒绝而不使用 pool 的零值默认。可选来源留证预算不参与此累计，也不改变业务依赖额度。

## 5. 运行时观测快照（`internal/runtime/memory_status.go`）

`Status().Memory` 返回 `client.MemoryStatus`（`runtime.MemorySnapshot` 的类型别名），包含 8 个实时字段：

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `LimitBytes` | `uint64` | 配置的 `MaxMemoryBytes` 值（默认 0） |
| `InFlightLight` | `int` | 当前在途的 `LaneLight` 调用数 |
| `InFlightHeavy` | `int` | 当前在途的 `LaneHeavy` 调用数 |
| `WaitingCalls` | `int` | 当前在所有车道等待队列中排队的总调用数 |
| `ActiveSyncWrites` | `int` | 当前在途的 `LaneSync` 同步写入数 |
| `ActiveSubscriptions` | `int` | 当前已准入且未释放的活跃订阅数 |
| `SubscriptionBytes` | `uint64` | 所有活跃订阅通过 `TrackSubscriptionBytes` 汇总的当前追踪字节数（负值钳制为 0） |
| `RejectedCalls` | `uint64` | 累计因车道等待队列饱和或订阅槽池满而被拒绝的次数 |

`Status()` 为纯内存只读快照，不触发网络 I/O。`MemorySnapshot` 反映运行时并发计数与订阅追踪字节，不代表 Go 运行时实测堆内存或进程 RSS。

## 6. 单订阅局部内存控制（`internal/subscription/memory.go`）

订阅包不反向依赖 `internal/runtime`，而是以单订阅局部预算配合 `RuntimeHooks` 工作：

- **`AtomicMemoryBudget`**：每个订阅以 `Policy.MemoryBytes` 为上限创建局部 `AtomicMemoryBudget`（上限为 0 时不限制总额，仍保留已用字节统计）。`TryReserve` / `Reserve` 提供非阻塞原子预留并返回幂等 `release` 函数；超出上限时返回 `ErrMemoryBudget`。
- **`PayloadArena` 与 `PayloadLease`**：`PayloadArena.Store(value, bytes)` 先向局部 `MemoryBudget` 预留字节，再封装为 `PayloadLease`。调用方可通过 `Take()` 一次性移交不可变载荷，或通过 `Release()` 丢弃并归还预留。
- **字节估算与留存**：`estimateTransferBytes`、`estimateLogsBytes`、`estimateReceiptsBytes`、`estimateAuditRangeBytes` 为订阅 DTO 提供无反射的字节估算，用于事件入队、跨队列移交与 `RetainedNodes` 留存 accounting。
- **`RuntimeHooks` 联动（`internal/subscription/source.go`、`internal/client/subscription.go`）**：客户端创建订阅时先通过 `Runtime.AdmitSubscription()` 占用订阅槽，再注入 `RuntimeHooks`：
  - `FetchGate` → `Runtime.AcquireSubFetch`（受 `LaneSubFetch` 约束）
  - `DecodeGate` → `Runtime.AcquireDecode`（受 `decodeGate` 约束）
  - `OnBytesChanged` → `Runtime.TrackSubscriptionBytes`（局部预算预留/释放时同步增减 `MemorySnapshot.SubscriptionBytes`）
  - `OnClose` → 释放 `AdmitSubscription` 占用的订阅槽
