# Adapter 测试迁移说明与最终验收

以下原迁移清单记录 2026-12-04 的实施及冻结状态。最终 R9c 验收完成于 2026-12-05：17 项 root 公共测试已随全仓普通、全仓 race 和跨包覆盖率 race 通过；定向与最终独立进程实测见正式报告及 acceptance-summary.json。

原文中的“仍待主控验收”属于当时状态。最终成功订阅负载按流推送三源（serial-by-stream-three-sources）；原六流同步 burst 的入口拒绝原始证据仍保留。生产名额和测试名义容量均未为成功结果放宽。

---

# R9c A 实际迁移与冻结清单

2026-12-04。执行者 A 按主控授权实施；本文是源码静审映射，不是 Go 验收结论。A 未运行任何 Go 编译、test、race、bench 或测量。唯一 Go 令牌仍归主控。

## 17 项 root 测试

原 `testdata/adaptermemory/root_integration_test.go` 的 9 个 `TestAdapterMemory` 测试迁入根 `adapter_memory_test.go`；原 `root_subscription_integration_test.go` 的 8 个 `TestAdapterSubscriptionMemory` 测试迁入根 `adapter_subscription_memory_test.go`。17 个顶层测试名称全部保留。下表省略这两个固定前缀。

所有 Client 均由公开 `ethguard.Open(Config{MaxMemoryBytes: ...})` 创建；金额与生命周期从 `Status().Memory` 读取。默认测试容量 64GiB 是名义额度，不是物理分配或产品目标。exact 测试在同一 endpoint 的独立 probe 中，读取 B/Edeclared/connection R、native ChainID 的 Small/fast reserve、以及公开 adapter admission 后的完整 A/R。probe 真实 Close 后再比较网络调用差；normal exact 是 `B+Edeclared+connectionR+FastBytes+completeA(+extraR)`。

| 原/新同名后缀 | 新公开入口实际断言 | 原内部可注入边界的既有直接证据 |
| --- | --- | --- |
| HTTPCompleteAmountAndPreConversionRejection | complete A+Fast reserve exact 到达 From；exact-1 为 MemoryBudget，From/capture/网络均未进入；exact 后真实调用成功 | `internal/runtime/adapter_memory_test.go`: `TestAdapterMemoryExactCapacityFastClassAndCheckedOverflow` |
| HTTPShapeAndErrorOwnership | 按默认输入限额构造超界 shape，保 shape/from/native/to/success 归属与 capture 顺序 | `internal/client/adapter_execution_test.go`: `TestAdapterOperationOrdinaryAndPreNativeErrorsDoNotBindCapture`、`TestAdapterOperationToErrorFinalCancellationAndIndependentAudit` |
| HTTPEvidenceFourthGenerationAndAuditCopies | off、funded=1024、unfunded=64MiB 请求额；按唯一 E4 公式确认 unfunded 超过公开固定 Edeclared；截断不改业务，audit/capture/geth 图隔离 | runtime `TestAdapterMemoryEvidenceFourthGenerationExactAndShort` 只证明 E4 exact/short；`internal/runtime/call_evidence_test.go`: `TestMemoryEvidenceExhaustionKeepsZeroCollectorAndExactGrant` 证明 zero/full；`internal/client/memory_evidence_internal_test.go`: `TestMemoryEvidenceRealTransportsKeepMandatoryAdmissionAndBusiness` 保真实传输 off/funded/zero/full |
| HTTPFinalCancellationAndAuditClose | native 最终阶段取消归属；audit 同步 Close 不改已提交结果，保 A 到回调退出，日志状态一致 | client `TestAdapterOperationObserverCloseAfterPublicationOutsideD` 保 D=1 排除证明 |
| HTTPSyncTypedAndRawOneBroadcast | typed/raw 各一次广播、三个 receipt 轮、R 保至 audit，返回值/audit/capture 两 receipt 位置独立 | runtime `TestAdapterMemorySyncUsesOneExpandedMaximumAndResident`、client `TestSyncMemoryHTTPMaxCallsOnePollsAndOwnsCopies` 保 MaxCalls=1 |
| HTTPSyncPreflightAndFinalCancellation | 完整 A/R 加 Fast reserve 的不足在编码/网络前拒绝；最终取消保 accepted broadcast 与 ReceiptWait | `internal/client/memory_write_sync_internal_test.go`: `TestSyncMemoryPreflightRejectsBeforeEncodingOrNetwork`、`TestSyncMemoryCancellationDuringRootDeliveryKeepsFactsAndCharges` |
| DuplexSharedOwnerCapsAndAuditClose | WS/IPC 单连接复用；正文超过默认 64KiB reference response cap 的 native 错误；同步 audit Close 后真实 connection R 退休 | `internal/runtime/memory_duplex_test.go`: `TestMemoryDuplexValidatesExplicitLimitsAndStructuralFloor`、`TestMemoryDuplexFleetFailureRollsBackAllAcquiredResidents` 保自定义小 cap/零 dial 构造失败 |
| HTTPNotFoundKeepsNativeCapture | geth NotFound 不抹去 native rpc.ErrNotFound、capture 与 audit CoreErr | 同名迁移测试保原全部断言 |
| HTTPRootRejectsNilWorkBeforeCapture | nil work 一次 audit、零网络、capture 未绑定、AdapterErr=InvalidRequest | client `TestAdapterOperationOrdinaryAndPreNativeErrorsDoNotBindCapture` |
| ThreePathsTwoRoundsAndSetupCut | WS/IPC × Head/Logs/Receipts，两轮真实内容与承诺；取消 setup caller 后流仍存活；setup A 退，connection/native/bridge 三 R；Done 后只余 connection R | `internal/runtime/memory_subscription_test.go`: `TestMemorySubscriptionSetupEntryTransfersBeforeSingleEntryProducer`；`internal/runtime/memory_content_subscription_test.go`: `TestMemoryContentSetupUsesSameEntryAndLargestDeclaredRound`；client `TestAdapterSubscriptionCommitDetachesCallerCancellationAndRefundsBeforeDone` 保单 entry handoff |
| ResidentShortageBeforeNetwork | N1 默认 N+16 slots：先成功 8 流共 17 owners；第 9 流 RejectedResident、零新增网络；全部 Done 后只余 connection R | client `TestAdapterSubscriptionOrdinaryAndPreflightFailures` 的 `whole resident` 用 MaxResidents=1 并断言 From 未运行/退款；runtime `TestMemorySubscriptionFailedResidentKeepsSetupEntryUntilCleanup` 与 `TestMemoryDuplexFleetFailureRollsBackAllAcquiredResidents` 分别保 setup/native 与连接构造失败边界 |
| PreflightAndFailureObserverClose | nil channel、40000 地址/hash 默认 shape 超界、From 错误、取消；失败 audit 可同步 Close | client `TestAdapterSubscriptionOrdinaryAndPreflightFailures`、`TestAdapterSubscriptionExactViewRejectsBypassAndPolicy` |
| ObserverOutsideDAndCloseKeepsR | 默认 D=2 下，audit 被握手阻塞时另一调用前进；Close 等真实 audit，R 不早退；不将该公开案例称为 D=1 证明 | `ethadapter/subscription_memory_test.go`: `TestSubscriptionMemoryControlledPipelineJoinsConversionAndAudit` 直接断言 fake stream processing 在 To 中=1、event/terminal observer 中=0，并 gate 验 R/Done 真退；client `TestAdapterOperationObserverCloseAfterPublicationOutsideD` 补 unary D=1 |
| QuerySnapshotAndRetraction | 调用返回前 snapshot；连续父子、分叉 retraction；caller channel 不由 adapter 关闭 | 同名迁移测试保原全部断言 |
| CompleteSetupExactAndOneByteShort | 从公共 probe 取得 setup A/bridge R，加 Fast reserve；exact 到 From/channel 检查，exact-1 在之前拒绝；零新增网络 | `internal/runtime/adapter_subscription_test.go`: `TestAdapterSubscriptionSetupAmountAndNativeHandoff`、`TestAdapterSubscriptionShapeAndAmountFailuresDoNotGrowLedger` |
| LargeDeclaredInputKeepsOnlyActualShape | 默认 Heavy 声明含 1MiB 与 items 的最大 From 金额已超过 256MiB bridge R；实际小 query 仍完成真实内容投影 | runtime `TestAdapterSubscriptionRetainsOnlyActualInputBeforeFrom` 保精确 token |
| CloseDuringSourceSubscriptionSetupJoins | native producer 的异步 source registration 被 gate 阻塞；公开 setup 已 commit；Close/Done、流/连接 R 真退，caller channel 仍开放 | 同名迁移测试保原全部生命周期断言；并非把异步注册阻塞写成同步 setup rollback |

## 六个 opt-in 测量 case

`memory_measurement_fixtures_test.go` 提供：

- `block-native-n1-k1-observe-same`
- `block-adapter-n3-k1-enforce-same`
- `block-native-n3-k2-enforce-distinct`
- `block-adapter-n5-k2-observe-distinct`

每份正文精确 5MiB、64 条合法签名交易及正确 tx trie/header/mined context；主要体积在签名 input，extension 仅填精确长度。构造阶段逐份 AdmitBlock/Transactions/Encode 验证并记录 raw/Core sha256。distinct 仅改变官方 size 声明，保同 header/hash/signed payload，参数明确 `official-size-declaration`；不是不同物理区块或完整 Ethereum 执行真值。same 要求正确块/64 tx/多数支持，允许多数早停。distinct 要求 ErrConflict、无业务 tx、每个 source 都 ExchangeCompleted+AnswerResult+InterpretationValidated、每源确实处理全部次数的完整正文。每 worker 两轮，闭环 K；真实请求计数落原始日志。Finish 关闭 Core 与全部 server，join handlers。

`memory_measurement_subscriptions_test.go` 提供 `subscriptions-n3-observe`、`subscriptions-n3-enforce`。同一 Core 的三个真实 WS peer，同时开启 native+adapter 的 Head/Logs/Receipts 六流；两个合法连续块，每块 16 tx/16 logs。先用 Sample 确认三连接，精确验证 connection R + 六 native whole R + 三 bridge R 共 12 owners。每轮通过公开 Status 的三个 PendingNative/三个 PendingDelivery 握手确认慢消费持有，再受控暂停 100ms 用于采样。逐流校验 hash/数量、LogsBlockCommitment；49 个记录操作的全部预期是 success。Finish 等 adapter Done、native Close、Core Close、peer 真退出；动态账本退休由 B wrapper 再独立检查。

fixture 总 hash 按有长度边界的确定顺序覆盖完整 raw 及静态 chainId/unsubscribe 回复。公共 64GiB 正值仍待主控实际验收确认。Heap/RSS 包含同进程 peer/fixture/消费者/采样器，名义账本不等于物理硬界；不择优重跑或更改负载隐藏失败。

## 源码冻结范围

新增 4 文件：`adapter_memory_test.go`、`adapter_subscription_memory_test.go`、`memory_measurement_fixtures_test.go`、`memory_measurement_subscriptions_test.go`。

窄生产清理 2 文件：`internal/client/execution.go` 删除全仓只有定义的 `operationContext` wrapper；`internal/client/write.go` 删除只有定义的 `sendTransactionSyncExec`/`sendRawTransactionSyncExec` wrappers，说明注释移动到唯一 Observed body。没有扩大生产行为。

删除 5 文件：`testdata/adaptermemory/root_integration_test.go`、`testdata/adaptermemory/root_subscription_integration_test.go`、`testdata/adaptermemory/root_export_test.go`、`testdata/adaptermemory/client_testexport.go`、`scripts/adapter-memory-overlay.py`。旧可注入构造和 export bridge 不再保留。

验收前限制：A 已 gofmt 并做静态映射；未运行 Go。重点待主控确认 exact 公共金额、默认 shape/cap、六流同时建立与 pending 握手、所有真实尾端退出。A freeze 后不再写以上源码，除非主控重新派发失败修复；可只读交叉审 B 的公共 HTTP/WS case。B 的 `memory_measurement_test.go`、runner、历史脚本及 runtime 清理不属于 A manifest。`docs/tmp` 不纳入源码 manifest。
