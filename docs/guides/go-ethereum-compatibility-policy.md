# go-ethereum 兼容范围

`ethadapter.Client` 让使用 geth 类型的查询、交易发送与合约代码复用 EthGuard 的执行结果。它不是另一个节点客户端。需要原生证据或连续回滚时使用 `Core()`；[构造、生命周期和观察者](developer-experience.md)与原生客户端共享。

## 哪些代码能直接接入

[go.mod](../../go.mod) 锁定 go-ethereum `v1.17.10`。对照 `*ethclient.Client`，除返回底层 `*rpc.Client` 的 `Client()` 外覆盖 47 个导出方法签名（含 `Close` 和三种订阅）。构造函数和包级辅助函数不计入。没有可绕过方法规则的 geth RPC 句柄。

- `bind/v2` 消费面包括 `ContractBackend`、`ContractFilterer`、`DeployBackend`，可用于合约调用、发送和事件监听。
- `ethereum` 消费面包括 `ChainReader`、`ChainStateReader`、`TransactionReader`、`LogFilterer`、`ContractCaller`、`PendingContractCaller`、`PendingStateReader`、`TransactionSender`、`GasEstimator`、`GasPricer`、`GasPricer1559`、`FeeHistoryReader`、`ChainIDReader`、`ChainSyncReader`。不由此推导 `PendingStateEventer` 等其他能力。

**签名相同不代表行为等价。** 多源要求不足、冲突或方法不接受的参数（例如 pending 区块或日志）会明确失败。能表达某个 block tag 不代表每个方法都能使用它；见[方法业务](../design/method-contracts.md)与[引用语义](../reference/moving-tag-matrix.md)。geth 类型不决定原生 RPC 的合法输入、内容承诺或重试政策。

## 转换能保证什么

| 场景 | 接受与损失边界 |
| --- | --- |
| 调用与过滤 | `FromGethCallMsg` 将非空 `Data` 映射为 `input`，`Gas == 0` 按未设置处理，显式空数据的省略有报告。`FromGethFilterQuery` 不混用 hash 与范围；默认范围为创世至 latest，订阅仍不回放历史。`EarliestBlockNumber` 映射到 `0x0`，未知负标签拒绝。 |
| 数量与标识 | 拒绝非法定长字节、负的无符号量、目标类型或协议位宽溢出。合法 `*big.Int` 不按 `uint64` 截断。输入规模也受[本地资源保护](../design/client-memory-budget.md)，大小拒绝与来源错误分开。 |
| Header 与交易 | `ToGethHeader` 保留可选承诺的缺席，包括 `BlockAccessListHash`、`SlotNumber`，复核头哈希。`ToGethTransaction` 支持 Legacy、2930、1559、4844、7702，检查签名值与交易哈希。不从 blob hashes 虚构 sidecar，不用猜测的激活高度排除历史签名。 |
| 完整区块 | `BlockByHash` / `BlockByNumber` 使用本次 `Decision.Provenance` 的同源叔块头材料，不依赖 `WithSourceEvidence`。逐项核对叔块身份，并检查叔块列表、交易与 withdrawals 的头部承诺。独立 `ToGethBlock` 也需要匹配的叔块头，不能凭自洽的头哈希拼出缺项区块。 |
| 目标类型表达不了的信息 | `types.Transaction` 不承载全部 RPC 定位和发送方上下文；原生 `SyncProgress` 没有观察到 geth 额外计数器；`FeeHistory` 的 blob 字段、部分模拟块字段及供应商扩展不能直接移入目标对象。零值不能当成观察证据。 |

非法转换通过 `*ethadapter.ConversionError` 识别。合法但有省略时，纯转换（包括 `ToGethReceipt`、`ToGethLog`）直接返回 `ConversionReport`；Client 调用可通过 `WithAudit` 取得报告。`EvidenceScope` 只说明实际看到哪些载体，尤其单源没有 `Extensions` 不证明没有扩展损失。

## 调用失败后读哪一层

- 输入转换失败时没有核心调用。若核心成功而输出转换失败，方法返回适配错误，外层 `WithResult` 仍记录核心成功；不要按转换或审计失败重发交易。完整证据见[结果交付](../design/response-aggregation.md)。
- 对象不存在时，适配器将 `ethguard.ErrNotFound` 映射为 `ethereum.NotFound`。核心 `CallResult.Err` 和审计 `CoreErr` 仍是原生错误，这不属于 `AdapterErr`。
- 合约 revert 用 `errors.As` 取得 `*ethguard.RevertError`，或调用 `ethadapter.RevertErrorData(err)`。该函数复制已解码的非 nil `Data`，空字节也返回 true；只有 `DataRaw` 时返回 `nil, false`。不重解原文，不伪造 code 3，不能假定 geth 的同名函数可用。

## Channel 与原生流的差异

三类 `Subscribe*` 使用原生默认策略，要求非 nil 的调用方 channel。`SubscribeNewHead` 按追加顺序发送头，`SubscribeFilterLogs` 逐条发送命中日志（零匹配不发送），`SubscribeTransactionReceipts` 每个追加块发送一组收据（包括空组）。`SubscriptionAudit` 在 setup、event、terminal 阶段提供可见的路径证据；channel 本身不携带证明或原子版本。

**任何原生撤回都不能用单向 channel 无损表达。** 当运行中的桥收到带 `Retracted` 的事件，即使撤回的是零匹配日志块，也以 `errors.Is(err, ethguard.ErrReorgDetected)` 可识别的错误停止，不按用户是否读过 channel 猜测，也不发送伪造的 `removed` 记录。应用需自行回滚或回扫；需要在一次提交内处理完整撤回和追加的索引器应使用[原生订阅](../design/subscription-contract.md)。

桥的交接有界（当前两个待交接批次、64 MiB 独立记账），涵盖接收的原生事件、转换工作区和未交付对象。超额或积压不能静默跳项。即使用户不读 channel，原生终止、退订或客户端关闭仍能打断发送；与停止并发的发送可能已完成。桥不保证在原生失败后排空所有未交付事件，已确定的停止原因不被迟来的错误覆盖。观察 `sub.Err()` 获取终态；主动退订可无错误关闭。`Unsubscribe`、适配器或核心 `Close` 等待原生清理和交付退出、关闭 `Err()`，之后不再发送，也不关闭用户数据 channel。

升级时除方法签名外，还需比较应用实际收到的值、错误、证据和副作用。参考版本变化不自动改变[官方模型](../maintenance/wire-codegen.md)或[原生协议](../maintenance/protocol-generation.md)；[方法覆盖](../maintenance/method-transport-coverage.md)列出各入口的验证范围。
