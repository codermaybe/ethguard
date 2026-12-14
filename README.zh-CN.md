# EthGuard

[English](README.md) · **简体中文**

EthGuard 是面向 Go 应用的 Ethereum 执行层 RPC 客户端。它用你配置的 RPC 端点交叉核对结果。读取指定 `latest` 一类的可变区块标签时，EthGuard 先确定共同参考区块，再按方法规则校验各来源的响应并决定能否返回业务值。

例如，配置三个来源后，两个来源对同一区块上的值给出一致回答，第三个超时，要求多数一致的方法仍可成功。若只有一个来源回答，多数门槛仍是两个。只配置一个来源时，客户端照常执行该方法适用的检查，成功的读取标记为 `Forwarded`。`Corroborated` 记录的是所配置来源之间的一致性，证据范围限于这些 RPC 来源。

## 选择客户端

| 客户端 | 调用 | 订阅 |
| --- | --- | --- |
| `ethadapter.Client`，适用于 go-ethereum 和 `bind/v2` | geth 类型和熟悉的 `(value, error)` 签名 | 通过 geth channel 交付，路径回撤时以 `ErrReorgDetected` 终止 |
| `ethguard.Client`，适用于直接读取证据 | 结构化数据使用 `ethapi` 模型，随业务值和错误返回 `CallResult` | 通过 `Next(ctx)` 一次交付路径变化的 `Retracted` 和 `Appended` |

`CallResult` 记录当次调用实际形成的证据，包括参考区块、支持结果的来源和来源故障。适配器将调用委托给原生客户端，负责转换参数、结果和订阅交付。`ethadapter.New(core)` 可以包装已有的原生客户端，`client.Core()` 可以取回适配器背后的实例。两种入口共享这个实例的连接和 `Close` 生命周期。

## 执行拓扑

```text
ethadapter.Client
  └─ ethguard.Client（公开入口）
      └─ internal/client（生命周期和结果交付）
          ├─ internal/runtime
          │   ├─ 已注册读取 ─▶ internal/rpccall/read
          │   ├─ 建立参考点 ─▶ internal/chainpath
          │   ├─ 发送及原始采样 ─▶ internal/sources/pool
          │   └─ 传播裁决 ─▶ internal/rpccall/broadcast
          └─ internal/subscription
              ├─ 路径选择 ─▶ internal/chainpath
              └─ 由 internal/runtime 提供来源能力

internal/sources/pool ─▶ internal/sources/transport ─▶ HTTP(S) / WS(S) / IPC 来源
```

根包提供构造入口、RPC 和订阅方法以及结果类型。`internal/client` 负责客户端生命周期、入参处理和结果捕获。`internal/runtime` 持有来源池、读取计划和交易提交执行，并从 `internal/rpccall/methods` 装配方法计划。`internal/rpccall/read` 收集逐源观察，由 `adjudication` 裁决读取结果。写入时，`broadcast` 用本地交易哈希核对发送响应并裁决传播结果。同步发送随后通过已注册的读取计划轮询回执。订阅跟踪持续变化的区块路径，并按需交付该路径上的日志或回执。读取和订阅共用 `internal/chainpath` 的路径选择算法。订阅使用 WebSocket 或 IPC 来源能力。`internal/protocol/fromrpc` 将已检查的 RPC 模型转换为承诺计算输入，`internal/client/values` 为调用方解码 RPC 值。见 [12 个内部目录的职责地图](docs/design/codebase-topology.md)。

## 使用

示例对应当前源码 API；Go 版本要求见 [go.mod](go.mod)。

### 连接与调用

```go
client, err := ethadapter.Dial("wss://rpc-a.example", "wss://rpc-b.example")
if err != nil { return err }
defer client.Close()

balance, err := client.BalanceAt(ctx, common.HexToAddress("0x000000000000000000000000000000000000dead"), nil)
```

使用 `github.com/codermaybe/ethguard/ethadapter`，配合 geth 的 `common`、`core/types` 包。多个调用和 goroutine 复用同一个客户端；每次调用通过 context 设置总等待期限。[完整示例](examples/basic/main.go)。

对 `BalanceAt` 来说，`nil` 表示 `latest`。如果三个来源在同一条已验证路径上分别报出 103、102、101，得到两个来源支持的最高区块是 102，客户端会在该区块读取余额。显式高度、哈希以及 `safe`、`finalized` 按各方法的定义处理。详见[参考点契约](docs/design/reference-freshness-policy.md)。

### 集中配置

```go
client, err := ethadapter.Open(ethguard.Config{
    Endpoints: []string{"wss://rpc-a.example", "wss://rpc-b.example"},
    ChainID:   1,
    Logger:    slog.Default(),
})
if err != nil { return err }
defer client.Close()
```

也可以先加载 YAML，再设置运行时观察者：

```go
cfg, err := ethguard.LoadConfig("config.yaml")
if err != nil { return err }
cfg.Logger = slog.Default()
client, err := ethadapter.Open(cfg)
if err != nil { return err }
defer client.Close()
```

可以用 `Endpoints` 传入 URL 或 IPC 地址，也可以用 `Upstreams` 给来源命名。YAML 可参考[配置样例](config/sample.yaml)。在 Go 中设置 `Logger` 和 `Recorder`，适配器的审计回调通过 `ethadapter.WithAudit` 添加。详见[配置与观测](docs/design/developer-experience.md#construction-and-ownership)。

### 订阅

多源订阅至少配置两个支持 WebSocket 或 IPC 的来源，上面的配置即可使用。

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
            // 回滚／重扫受影响的业务状态，再重新订阅。
        }
        return err
    }
}
```

`Subscribe*` 创建订阅句柄，通过 `Status()` 查看实际推进。传入的 context 只约束建立阶段；`Unsubscribe` 或客户端 `Close` 停止已建立的流，调用方的 channel 保持打开。Adapter 遇到路径回撤会以 `ErrReorgDetected` 终止。需要连续处理原子重组事件的索引器可使用 `client.Core().Subscribe*` 与 `Next(ctx)`。

**`SubscribeTransactionReceipts(ctx, nil, ch)` 订阅所有实时回执，数据量可能很大。** 订阅不回放历史，历史数据通过 RPC 补齐。参见[订阅示例](examples/subscription/main.go)与[订阅契约](docs/design/subscription-contract.md)。

### 查看状态

```go
status := client.Status()
fmt.Printf("sources: %+v\n", status.Sources)
fmt.Printf("subscriptions: %+v\n", status.Subscriptions)
fmt.Printf("memory status: %+v\n", status.Memory)
```

`Status()` 只读内存，包含来源健康、订阅进度、待交付数量及独立的 Core/Adapter 终止原因。没有匹配日志时，订阅仍可能正常推进。参见[诊断说明](docs/design/developer-experience.md#status-and-diagnostic-interpretation)。

`Config.MaxMemoryBytes` 默认为零，使用默认静态并发车道与订阅上限（`LaneLight=64`、`LaneHeavy=8`、`LaneSync=32`、`LaneReceiptPoll=8`、`LaneSubFetch=4`、`maxSubs=16`）。设为正值时按 `maxMemoryBytes / 32MiB`（下限 1，上限 8）缩放 `LaneHeavy`，按 `maxMemoryBytes / 16MiB`（下限 1，上限 16）缩放 `maxSubs`；`Open` 接受任意正值，不会因数值较小而报错。`Status().Memory`（`MemorySnapshot`）实时报告 `LimitBytes`、`InFlightLight`、`InFlightHeavy`、`WaitingCalls`、`ActiveSyncWrites`、`ActiveSubscriptions`、`SubscriptionBytes` 和 `RejectedCalls`。这些字段反映运行时并发槽位与订阅追踪字节数，不代表实测 Go 堆占用或 RSS 上限，参见[内存与并发治理设计](docs/design/client-memory-budget.md)。

### 查看单次证据

```go
callCtx, capture := ethguard.WithResult(ctx)
balance, err := client.BalanceAt(callCtx, common.HexToAddress("0x000000000000000000000000000000000000dead"), nil)
result, published, captureErr := capture.Result()
```

`err` 表示业务结论，`captureErr` 表示捕获过程中的错误。每次调用使用新的捕获器。需要原始来源响应时，可以在调用前给 context 加上 `WithSourceEvidence` 并指定字节预算。参见[证据示例](examples/migration/main.go)。

原生调用直接返回结果：

```go
core, err := ethguard.Dial("wss://rpc-a.example", "wss://rpc-b.example")
if err != nil { return err }
defer core.Close()

balance, result, err := core.BalanceAt(ctx, ethapi.Address("0x000000000000000000000000000000000000dead"), nil)
```

也可以用 `ethguard.Open(cfg)` 从同一份配置创建原生客户端。

## 延伸阅读

- [配置与诊断](docs/design/developer-experience.md) · [YAML 与证据示例](examples/migration/main.go)
- [兼容性与 bind/v2](docs/design/go-ethereum-compatibility-policy.md) · [方法覆盖](docs/design/method-transport-coverage.md)
- [参考点语义](docs/design/reference-freshness-policy.md) · [文档索引](docs/design/README.md)
