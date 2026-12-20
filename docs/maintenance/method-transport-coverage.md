# 方法、传输与平台覆盖

这里查两件事：**调用哪个入口**，以及**有什么证据表明它在目标环境能工作**。入口存在、传输能送达、方法按约裁决、真实节点支持，是四个不同结论。业务规则见[方法合同](../design/method-contracts.md)，参考点见[引用矩阵](../reference/moving-tag-matrix.md)，值、错误和证据的交付见[聚合与交付](../design/response-aggregation.md)。

## 选择入口

- 原生 `ethguard.Client` 用 `ethapi` 表达结构化数据，随调用交付 `CallResult`。`Call` 是注册读方法的通用入口，JSON 结果见 `Decision.Value`，不额外做 typed 投影。写入、订阅、显式不支持的 `eth_getProof` 和未知方法不能通过它透传。
- `ethadapter.Client` 复用原生客户端及 `Close` 生命周期，向 go-ethereum / `bind/v2` 交付 geth 类型。需要当次证据可用 `ethguard.WithResult`，原生接口可通过 `Core()` 取得。签名一致不意味着转换无损、错误完全相同或调用了相同的上游 RPC，见[兼容政策](../guides/go-ethereum-compatibility-policy.md)。
- 对照 [go.mod](../../go.mod) 的 go-ethereum v1.17.10，`ethclient.Client` 有 48 个导出 receiver 方法。排除底层 `Client()` 访问器后，适配器目标是 **47 个**：40 个读取、3 个发送、3 个订阅及 `Close`。包级函数、额外的 `gethclient` 能力及项目扩展不计入。

## 注册读 RPC 到公开调用

[生成索引](../reference/method-rules.md)列出 **27 个**注册读 RPC。下表按逻辑请求列出 typed 方法；未注明时原生与适配器同名。不同入口可以共享一个 RPC，一次调用也可能为参考点、包含关系或区块内容发出额外请求。表中名称不代表逐字相同的线上报文。

| 注册 RPC | 公开调用 |
| --- | --- |
| `eth_chainId` | `ChainID` |
| `net_version` | `NetworkID` |
| `net_peerCount` | `PeerCount` |
| `net_listening` | 仅原生 `Call`，无 typed 入口 |
| `eth_syncing` | `SyncProgress` |
| `eth_blockNumber` | `BlockNumber`，读取已建立的参考高度 |
| `eth_getBlockByHash` | `BlockByHash`、`HeaderByHash` |
| `eth_getBlockByNumber` | `BlockByNumber`、`HeaderByNumber` |
| `eth_getBalance` | `BalanceAt`、`BalanceAtHash`、`PendingBalanceAt` |
| `eth_getTransactionCount` | `NonceAt`、`NonceAtHash`、`PendingNonceAt` |
| `eth_getStorageAt` | `StorageAt`、`StorageAtHash`、`PendingStorageAt` |
| `eth_getCode` | `CodeAt`、`CodeAtHash`、`PendingCodeAt` |
| `eth_getTransactionByHash` | `TransactionByHash` |
| `eth_getTransactionByBlockHashAndIndex` | `TransactionInBlock`、`TransactionSender` |
| `eth_getBlockTransactionCountByHash` | `TransactionCount` |
| `eth_getBlockTransactionCountByNumber` | `PendingTransactionCount` |
| `eth_getTransactionReceipt` | `TransactionReceipt` |
| `eth_getBlockReceipts` | `BlockReceipts` |
| `eth_getLogs` | `FilterLogs`，不是日志订阅的数据源 |
| `eth_call` | `CallContract`、`CallContractAtHash`、`PendingCallContract` |
| `eth_estimateGas` | `EstimateGas`、`EstimateGasAtBlock`、`EstimateGasAtBlockHash` |
| `eth_simulateV1` | `SimulateV1` |
| `eth_createAccessList` | 仅原生 `CreateAccessList` 与 `Call` |
| `eth_feeHistory` | `FeeHistory` |
| `eth_gasPrice` | `SuggestGasPrice` |
| `eth_maxPriorityFeePerGas` | `SuggestGasTipCap` |
| `eth_blobBaseFee` | `BlobBaseFee` |

选择入口时尤其注意：

- `HeaderBy*` 检查并交付头，不代表已验证完整区块体。`TransactionSender` 按区块和索引重新查询，交付来源声明的 `from`，不承诺本地恢复签名者。独立查询参考点用原生 `AnchorBlockHash`、`AnchorBlockHashForTag`、`AnchorBlockHeight`，它们不冻结后续调用。
- `pending` 参数与按 hash 查询发现一笔未上链交易是不同场景。状态、调用、待处理交易数等可读节点本地视图；typed Block / Header、`BlockReceipts` 和 `FilterLogs` 不接受 pending 范围。`AtHash` 也不表示节点一定支持该历史状态或 EIP-1898 形态。
- `SimulateV1` 的内层失败是模拟结果，不等于外层 RPC 失败或真实上链。原生 `RevertError` 可用 `errors.As` 读取；适配器另有 `ethadapter.RevertErrorData`。不要假定上游同名包级 helper 能识别项目错误。

## 写入和订阅不在读登记内

| 场景 | 入口和交付 |
| --- | --- |
| 传播签名交易 | 两端均有 `SendTransaction`；原生另有 `SendRawTransaction`。`eth_sendRawTransaction` 的接受证据不等于已出块；超时也不证明未提交 |
| 同步等待回执 | 两端均有 `SendTransactionSync`、`SendRawTransactionSync`。一次广播后在客户端查询回执，不依赖节点支持同名同步 RPC，也不承诺最终性 |
| 连续路径 | `SubscribeNewHead`、`SubscribeFilterLogs`、`SubscribeTransactionReceipts`。日志与回执依赖头路径及按块验证的内容，不要求 provider 直接推送对应内容流，也不从出生前回放历史 |

原生流用 `Next` 接收原子撤回与追加；适配器以 channel 交付，遇路径撤回以 `ErrReorgDetected` 终止，即使受影响区块没有匹配日志。建立用的 context 不替代已建立订阅的 `Close` / `Unsubscribe`；调用方的 channel 保持打开。详见[订阅合同](../design/subscription-contract.md)。

## 哪些来源可以参与

| 来源 | 请求 / 响应与广播 | 订阅 | 需要区分的证据 |
| --- | --- | --- | --- |
| HTTP(S) | 支持 | 不支持 | HTTP 状态、空响应、JSON-RPC 错误和业务结果分开；普通 HTTP golden 只反映归档请求 |
| WS(S) | 支持 | 支持 | 同一连接的并发应答、通知、取消、关闭与队列上限；[历史 WSS 帧观察](../archive/wss-provider-evidence.md)不能替代当前逐方法测试 |
| Unix IPC | 支持 | 支持 | Unix socket 的真实读写和消息边界；单源及与 WebSocket 混合的路径分别核对 |
| Windows IPC | 支持 | 支持 | Windows runner 上的真实 named pipe I/O；交叉编译不证明连通、取消或释放 |

`Dial` / `Open` 构造不保证连接已建立。单源读取按 `Forwarded` 解释，多源掉线不缩小分母。订阅只计入声明支持有界订阅的来源；多源客户端只有一个可订阅来源时拒绝创建，不用 HTTP 补票或退成单源。例如 HTTP + IPC 可做多源读取，但不能只靠这一条 IPC 建多源订阅。能力、资源与关闭边界见[接入](../guides/access-plane-ipc-adapter.md)和[传输](../design/transport-contract.md)。

## 证据从哪里查

以下是仓库根目录的验证入口，而非目标提交已通过的声明。

| 问题 | 入口与范围 |
| --- | --- |
| geth 签名和真实消费者 | `go test ./ethadapter -run '^TestIndependent(LockedGeth|Bind|HTTP|Bridge|IPC)'`：反射对照、bind、HTTP 转换、channel 撤回与关闭、适用平台的 IPC |
| 同一业务经 HTTP / WebSocket | [typed 矩阵](../../internal/verification/facade/typed_transport_matrix_test.go)含身份、头、回执、交易、sender、FeeHistory 和 call；[模拟用例](../../internal/verification/facade/simulate_transport_test.go)另查输入、内层错误、分歧、pending 与取消。混合来源测试不等于每个方法在每种单独传输都已验证 |
| Unix 与 Windows 本机 | Unix：`go test -race ./internal/verification/facade ./ethadapter -run 'IPC'`；Windows：`go test -race ./internal/sources/transport/ipc -run '^TestWindowsNamedPipe' -count=1 -v`。平台结果查对应 [CI job](../../.github/workflows/ci.yml) |
| 归档中的真实样本 | [批次清单测试](../../internal/diagnostics/rpcsample/batch_expect_test.go)区分出现过的方法与未采集项。现有清单中 `eth_simulateV1`、两个区块交易计数查询及按块 hash / index 查交易无对应批次；本地用例或采集计划不补足外部观察 |

要认定具体场景已覆盖，需给出对应入口、来源组合、请求与故障条件，以及值、错误、来源归属和生命周期的实际证据。尤其不要从 `eth_syncing=false` 推出对象形态可用，也不要用本地 `error.data=null` 代替真实 WSS 观察。验证层次见[验证与采集](method-verification-pipeline.md)，发布范围见[发布门禁](release-contract.md)。
