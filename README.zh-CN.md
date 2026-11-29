# EthGuard

[English](README.md) · **简体中文**

EthGuard 是 Go 的多源 Ethereum RPC 客户端。它校验上游响应，将读取锚定到共同区块，再按固定来源集合评估答案。应用提供端点和请求，EthGuard 负责参考点选择、来源延迟处理与有界恢复。

## 拓扑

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

| 接口 | 调用 | 订阅 |
| --- | --- | --- |
| `ethadapter.Client` | geth 类型，`(value, error)` | geth channel |
| `ethguard.Client` | 经过审计补全的生成 `ethapi` 类型，`(value, CallResult, error)` | 原子 `Retracted` + `Appended` 事件 |

两个面共享一个执行所有者。锚定层独立于具体方法，同时服务 RPC 读取与订阅。实现分工见[模块拓扑](docs/design/codebase-topology.md)。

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

`nil` 表示 `latest`：EthGuard 从已验证路径中选择固定多数支持的最高区块，再读取该区块的值。显式高度、哈希及 `safe` / `finalized` 保留原意。单个来源使用 `Forwarded`；多源不会因运行时故障静默退化为单源成功。`Corroborated` 表示来源间互证，不代表 Ethereum 共识或密码学终局性。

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

字段、默认行为、来源命名、日志、指标与审计回调统一见 **[配置总览](config/README.zh-CN.md)**。YAML 可从 [sample.yaml](config/sample.yaml) 开始。

### 订阅

多源订阅至少配置两个 WSS/IPC 来源，上面的配置即可使用。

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
```

`Status()` 只读内存，包含来源健康、订阅进度、待交付数量及独立的 Core/Adapter 终止原因。没有匹配日志时，订阅仍可能正常推进。参见[诊断说明](docs/design/developer-experience.md#status-and-diagnostic-interpretation)。

### 查看单次证据

```go
callCtx, capture := ethguard.WithResult(ctx)
balance, err := client.BalanceAt(callCtx, common.HexToAddress("0x000000000000000000000000000000000000dead"), nil)
result, published, captureErr := capture.Result()
```

`err` 是业务结论，`captureErr` 描述捕获本身；每次调用使用新的捕获器。可选 `WithSourceEvidence` 为该次调用保留有界原始响应，详见[配置总览](config/README.zh-CN.md#单次调用取证)。

原生调用直接返回结果：

```go
core, err := ethguard.Dial("wss://rpc-a.example", "wss://rpc-b.example")
if err != nil { return err }
defer core.Close()

balance, result, err := core.BalanceAt(ctx, ethapi.Address("0x000000000000000000000000000000000000dead"), nil)
```

`ethguard.Open(cfg)` 使用相同配置。`ethadapter.New(core)` 复用已有 Core；`client.Core()` 返回同一执行所有者。

## 延伸阅读

- [配置总览](config/README.zh-CN.md) · [YAML 与证据示例](examples/migration/main.go)
- [兼容性与 bind/v2](docs/design/go-ethereum-compatibility-policy.md) · [方法覆盖](docs/design/method-transport-coverage.md)
- [参考点语义](docs/design/reference-freshness-policy.md) · [文档索引](docs/design/README.md)
