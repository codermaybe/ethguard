# EthGuard

[English](README.md) · **简体中文**

EthGuard 是面向 Go 应用的以太坊执行层 RPC 客户端。你可以用它查询余额和合约状态、广播已签名交易，或订阅新区块头、日志和回执。既可以沿用 go-ethereum 的类型，也可以查看每次查询有哪些 RPC 来源支持结果。

## 多个来源的回答不一致时会怎样？

假设你要查询 `latest` 的账户余额，三个来源在同一条链上分别报出区块高度 103、102 和 101。EthGuard 核对区块之间的关系后，会在**区块 102** 上查询余额。这是至少两个来源支持的最高区块，避免了把不同区块上的余额拿来比较。

对于要求多数一致的查询，三个来源中有两个回答一致，即使第三个超时也能成功；只有一个回答就不够。配置两个来源时，两者都需要同意。建议选择由不同运营方提供的端点，两个网址可能指向同一个节点。

| 查询状态 | 对用户的含义 |
| --- | --- |
| `Corroborated` | 配置的来源满足了该方法的一致性要求。这不代表以太坊共识或区块最终性。 |
| `Selected` | 方法按规则选出一个值，不要求来源给出相同答案。例如，建议 Gas 价格取较低的中位数。 |
| `Forwarded` | 只配置了一个来源。客户端仍会执行该方法的检查，但没有其他来源可供交叉核对。 |

## 查询余额

已使用 go-ethereum 或 `bind/v2` 的应用可以直接接入 `github.com/codermaybe/ethguard/ethadapter`。将示例网址换成同一网络的 RPC 端点。普通调用支持 HTTP(S)、WebSocket 和 IPC。

```go
client, err := ethadapter.Dial("https://rpc-a.example", "https://rpc-b.example")
if err != nil {
    return err
}
defer client.Close()

ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
defer cancel()

account := common.HexToAddress("0x000000000000000000000000000000000000dead")
balance, err := client.BalanceAt(ctx, account, nil)
if err != nil {
    return err
}
fmt.Println("balance (wei):", balance)
```

`nil` 表示 `latest`。查询历史余额可以传入区块高度，或用 `BalanceAtHash` 指定区块哈希。多个请求和 goroutine 可以复用一个客户端。超时时间覆盖整次调用，包括确定共同参考区块的时间。

把两个端点的地址分别填入环境变量 `RPC_A` 和 `RPC_B`，即可运行[完整示例](examples/basic/main.go)：

```sh
go run ./examples/basic -rpc-a "$RPC_A" -rpc-b "$RPC_B"
```

## 配置来源

需要指定网络时，用 `Open` 代替 `Dial`。例如，`ChainID: 1` 表示以太坊主网。`Open` 成功不代表端点已经连通，客户端会在实际使用来源时核对链 ID。

```go
client, err := ethadapter.Open(ethguard.Config{
    ChainID:   1,
    Endpoints: []string{"wss://rpc-a.example", "wss://rpc-b.example"},
    Logger:    slog.Default(),
})
if err != nil {
    return err
}
defer client.Close()
```

要给来源命名，可以用 `Upstreams` 代替 `Endpoints`，也可以用 `ethguard.LoadConfig` 读取 [YAML 配置](config/sample.yaml)，再将结果传给 `Open`。详见[端点配置与 IPC](docs/guides/access-plane-ipc-adapter.md)。

## 查看哪些来源支持本次结果

直接使用 `github.com/codermaybe/ethguard` 可获得原生 `ethapi` 类型和每次调用的证据。可以用 `ethguard.Dial` 或 `ethguard.Open` 创建原生客户端，也可以用 `client.Core()` 复用适配器的连接：

```go
core := client.Core()
account := ethapi.Address("0x000000000000000000000000000000000000dead")
balance, result, err := core.BalanceAt(ctx, account, nil)
if d := result.Decision; d != nil {
    fmt.Printf("status=%s support=%d/%d\n", d.Status, len(d.Support), d.Adjudication.Basis)
    for _, source := range d.Support {
        fmt.Println("supported by:", source.Name)
    }
}
if err != nil {
    return err
}
fmt.Println("balance (wei):", balance)
```

失败的调用也可能留下证据，仍需检查 `err`。如果想保留 geth 方法签名，可以像 [YAML 与证据示例](examples/migration/main.go) 那样，每次调用前使用新的 `ethguard.WithResult(ctx)`。反过来，`ethadapter.New(core)` 可以包装已有的原生客户端。关闭任一方都会关闭双方共享的连接。

## 订阅实时更新

订阅需要 WebSocket 或 IPC。多源订阅至少要配置两个支持订阅的来源。下面用 go-ethereum 的 `types.Header` 接收新区块头：

```go
headers := make(chan *types.Header, 16)
sub, err := client.SubscribeNewHead(ctx, headers)
if err != nil {
    return err
}
defer sub.Unsubscribe()

for {
    select {
    case <-ctx.Done():
        return ctx.Err()
    case head := <-headers:
        fmt.Println(head.Number, head.Hash())
    case err := <-sub.Err():
        return err
    }
}
```

- **停止订阅：** 传给 `SubscribeNewHead` 的 context 只约束建立阶段。上面的循环在 context 取消后退出并调用 `Unsubscribe`，客户端不会关闭你传入的 channel。
- **处理链重组：** 如果 `errors.Is(err, ethguard.ErrReorgDetected)` 成立，请先回滚或重扫受影响的业务状态，再重新订阅。索引器可以使用原生 `Next(ctx)`，一次接收 `Retracted` 和 `Appended`，持续跟踪链的变化。
- **补齐历史：** 订阅不回放历史区块，请通过历史 RPC 查询补齐。`SubscribeTransactionReceipts(ctx, nil, ch)` 会订阅**全部实时回执**，单批数据量可能很大。参见[回执订阅示例](examples/subscription/main.go)。

## 排查调用和订阅问题

`client.Status()` 不发送网络请求，可用来查看近期来源健康、订阅进度和排队情况。没有收到匹配的日志时，订阅仍可能在正常推进。`Status().Memory` 显示客户端跟踪的用量和并发计数，不是进程内存占用。`Config.MaxMemoryBytes` 调整并发限制，不是 RSS 上限。

广播已签名交易成功不代表交易已被打包，超时也不代表交易没有发出。可以用交易哈希调用 `TransactionReceipt` 查询回执。

[配置与诊断](docs/guides/developer-experience.md) · [go-ethereum 与 bind/v2 兼容范围](docs/guides/go-ethereum-compatibility-policy.md)
