# EthGuard

**English** · [简体中文](README.zh-CN.md)

EthGuard is a Go client for Ethereum execution RPC. Use it to read balances and contract state, broadcast signed transactions, and subscribe to new heads, logs, or receipts. You can use go-ethereum types or get a record of which RPC providers supported each read.

## What happens when providers disagree?

Suppose you ask for the balance at `latest`. Three providers report blocks 103, 102, and 101 on the same chain. EthGuard checks the path and reads the balance at **block 102**, the highest block supported by at least two providers. This avoids comparing balances from different blocks.

For a read that requires a majority, two matching answers out of three are enough even if the third provider times out. One answer is not enough. With two providers, both must agree. Choose independently operated providers: different URLs can lead to the same node.

| Read status | What it tells you |
| --- | --- |
| `Corroborated` | The configured sources met the method’s agreement rule. This does not establish Ethereum consensus or finality. |
| `Selected` | The method picked a value without claiming agreement, such as the lower median of gas price estimates. |
| `Forwarded` | A single configured source answered. The method’s checks still apply, but there is no second source to compare against. |

## Read a balance

Use `github.com/codermaybe/ethguard/ethadapter` if your application uses go-ethereum or `bind/v2`. Replace the example URLs with endpoints on the same network. Calls support HTTP(S), WebSocket, and IPC.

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

`nil` requests `latest`. Pass a block number for a historical balance or use `BalanceAtHash` for a specific block hash. Reuse the client across calls and goroutines. The deadline covers the whole call, including finding a common block.

Try the [complete example](examples/basic/main.go) with your two endpoint URLs:

```sh
go run ./examples/basic -rpc-a "$RPC_A" -rpc-b "$RPC_B"
```

## Configure providers

Use `Open` instead of `Dial` to require a particular chain. For example, `ChainID: 1` selects Ethereum mainnet. A successful `Open` does not mean the providers are reachable: EthGuard checks the chain when it uses a source.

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

For named providers, use `Upstreams` instead of `Endpoints`, or load the [sample YAML](config/sample.yaml) with `ethguard.LoadConfig` and pass the result to `Open`. See [provider and IPC settings](docs/guides/access-plane-ipc-adapter.md).

## See which providers agreed

Use `github.com/codermaybe/ethguard` directly for native `ethapi` types and per-call evidence. Create a client with `ethguard.Dial` or `ethguard.Open`, or use the same connections as the adapter with `client.Core()`:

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

Check `err` even when evidence is available. To keep geth signatures, use a fresh `ethguard.WithResult(ctx)` for each call, as in the [YAML and evidence example](examples/migration/main.go). `ethadapter.New(core)` wraps an existing native client. Closing either client closes their shared connections.

## Subscribe to live updates

Use WebSocket or IPC. For a multi-source subscription, configure at least two subscription-capable sources. This example uses a go-ethereum `types.Header` channel:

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

- **Stopping:** The context passed to `SubscribeNewHead` covers setup only. The loop above stops on cancellation and calls `Unsubscribe`. Your channel stays open.
- **Reorgs:** If `errors.Is(err, ethguard.ErrReorgDetected)`, roll back or rescan affected state before resubscribing. Indexers can use native `Next(ctx)` to receive `Retracted` and `Appended` together and keep following the chain.
- **History:** Subscriptions do not replay past blocks. Backfill with historical RPC calls. `SubscribeTransactionReceipts(ctx, nil, ch)` selects **all live receipts** and can deliver large batches. See the [receipts example](examples/subscription/main.go).

## Diagnose a call or stream

`client.Status()` shows recent source health, subscription progress, and queued work without sending a request. A log subscription can advance without delivering any matching logs. `Status().Memory` shows tracked usage and admission counters, not process memory. `Config.MaxMemoryBytes` adjusts concurrency rather than imposing an RSS limit.

For signed transactions, a successful broadcast does not mean the transaction was mined. A timeout does not prove it was never sent. Check `TransactionReceipt` by hash.

[Configuration and diagnostics](docs/guides/developer-experience.md) · [go-ethereum and bind/v2 compatibility](docs/guides/go-ethereum-compatibility-policy.md)
