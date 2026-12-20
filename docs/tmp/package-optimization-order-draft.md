# EthGuard 包内优化顺序与验收计划

**状态（2026-12-20）：主控已接受 P00 当前树本地行为与 release gate，允许开始 P01 的单包基线和审查；尚未实施任何 P01 包内改动。** 本文不是 S16 或正式发布许可。跨包执行流、公共签名、方法规则、资源参数和生命周期仍是非目标；下列命令是每个后续步骤的执行入口。

**优先顺序：** 先在单一方法内让正常路径和失败出口读得清楚，再去掉已测得的重复计算或临时分配。先做有确定对照的小范围试点，再看多行对象和完整区块，最后才看共享路径与可选交付。一个编号只审一个包、一个问题；审到不值得改就保留，不以每包都产生提交为目标。实现顺序不改变调用时的执行顺序。

## P00　确认可以开工

以[正式跨包验收记录](../benchmarks/cross-package-2026-12-18/verification.json)与[项目路线图](../design/project-roadmap.md)为权威，确认本项范围、后续组合验收要求及结项基线。Release gate 已验证的源码基线为 `6fb758e3ef`；这只标识已验源码基线，不代表 P01–P11 已实施或后续组合验收已通过。后续组合验收、范围与实际结果均以正式记录为准，不预言新结果。以下列出的本地材料（例如 `cross-package-readiness-audit.md`、`cross-package-optimization-plan.md`、`cross-package-stage-verification-2026-12-18.json`）仅是可选历史线索，不是本计划的必要依赖或权威证据。

- **正式证据与历史缺口。** 正式验收记录的 `historical_evidence.status` 描述 S00–S11 的历史接受结论及其证据限制。历史阶段材料（例如 `cross-package-stage-verification-2026-12-18.json`）不能补齐正式记录未提供的证据，也不能代替最终组合验收。
- **逐项核对同版结果。** 依据正式验收记录、路线图以及本草案对应阶段的验收要求，核对以下三项。缺项回到对应 package owner；不把未运行环境写成通过。

1. **同版证据。** 标明补修基线、待验提交、未提交差异与生成输入、Go/CPython 版本、平台、命令和实际退出结果。确认 CI 与发布检查使用同一质量入口 `scripts/quality_check.sh`；对照最终脚本核实格式、模块、生成资产、协议提取测试、vet、Anvil 编译检查，以及 S15 要求的全仓普通测试和补修实际差异的空白检查。复用同版结果，不重复跑门禁。编译 Anvil 不算启动链，脚本存在不算执行，发布专属项在 `scripts/release_check.sh` 和[发布合同](../design/release-contract.md)单列。
2. **补修后行为。** 检查架构、方法互锁和受影响包及其调用者的定向 race 结果。重点对照 `read`、`adjudication`、`pool`、`runtime`、`subscription`、`ethadapter`：普通单源失败不替代整轮结论；已接收的内部故障不被多数掩盖、不扣来源健康；调用者取消与源超时分离；接收截止后清理不能改变结果或再投递。按 `verification.json` 记录的实际用例复核，包含下面的回归组。受影响的输入变过就重验。
3. **明确结项。** 在正式记录中区分通过、失败、跳过、环境限制及其影响。初始 S15 和后续补修是不同输入，不能拼成一次通过。按 C1–C8 检查当前实现与实际调用者；确认没有未决执行流缺陷，并由主控指定结项基线。真实 provider、长 soak、跨平台实机、生产容量和正式发布各自验收，未做不记通过，也不据此改动相关机制。

`compromise/00-index.md` 是旧版本调查线索，不是待删清单；`post-admission-pipeline-handoff.md` 是可选历史线索，不是实施授权。遇到描述冲突，从[拓扑与 JSON 边界](../design/codebase-topology.md)、[方法合同](../design/method-contracts.md)、[聚合合同](../design/response-aggregation.md)、[返回值](../design/return-value-design.md)、[内存治理](../design/client-memory-budget.md)和[订阅合同](../design/subscription-contract.md)追到当前生产代码、调用者和可观察结果。

## 执行流是验收条件

- 输入只做一次受控序列化。默认参数、工作量检查、方法准备、pending、参考建立与重写、最终 `Wire` 按现有顺序执行。`Decision.Prepared` 和实际发网一致；失败前不预取下一阶段，准备失败不发业务请求。
- 固定成员、顺序、分母、规则和参考用途。完整 JSON 安全先于方法解释；按方法做形态、协议、请求绑定与同源依赖，再提取未知原值。新生成的字节有独立限额和安全边界。每个可处理来源只 `Process` 一次，`Evaluate` 可多次，进入终局才 `Judge` 一次。不要提前终止、延后报错或用事后挑错模拟原顺序。
- 对照 `Exchange / Answer / Interpretation / Relation`、`Decision`、`CallResult.Err`、`errors.Is/As`、`ctx.Err()` 与 `context.Cause`，包括首个错误、停止范围、健康、事件、已形成的证据。扩展仅取最终合格支持者；可选留证耗尽不能影响业务。公开值、快照、回执观察、审计保持修改隔离。
- 不动网络次数与重试、解码许可让出及重取、车道、限额、订阅 FIFO、截止和关闭等待。不把临时对象挂到长寿命切片，不新增缓存、池、并行阶段、可信布尔值或第二条执行链。需要改其他包生产代码、签名、方法规则或所有权时，当前编号停下，回到最早的责任阶段。

## 为什么先做这些方法

- [Step 2T 单源对照](../benchmarks/in-package-memory-stage2t-2026-12-09/RESULTS.md)中，FeeHistory、密集回执及密集日志 `public1` CPU 分别下降 6.4%、5.0%、4.8%，累计分配几乎不变。这是过去消除扫描的结果，不是今天的剩余收益。先选有同方法微基准、错误顺序反例和调用者对照的对象；不恢复[已归档的 FeeHistory 私有免检出口](../design/in-package-memory-step4-archived-2026-12-09.md)。
- [大区块交付对照](../benchmarks/post-convergence-delivery-2026-12-14/README.md)的 5 MiB、64 笔交易、双源三并发样本中，native 约 98.28 MiB/次累计分配，geth 约 106.11 MiB/次；组合场景调换顺序后耗时方向反转。优先看原生对象而非先改 adapter；不把差额定位到某个函数。本地 `package-optimization-delivery-2026-12-15.json` 仅为可选历史线索，不是前后对照或正式验收证据。
- S12 保留两种 Strict 排名，S13 已做支持门槛不可达时的跳过，S14 保留原生与桥接独立预算。它们不是本轮的待办。当前资源模型是静态车道、解码门控和订阅局部预算，不用旧全局账本系数估算收益。

## 唯一实施顺序

每步进入前先在上一步通过的版本上确认调用链，记下“输入 → 当前方法内重复工作 → 直接消费者 → 最后使用点”，跑该步的对照和反例。先选一种目标：**可读性**要求能指出消失的重复判断、嵌套或中间表示，不把代码搬进只转发的 helper；**性能**要求同方法热点及调用者基线支持假设。以下是候选，不预设必改。路径省略 `internal/` 时，`methods`、`read`、`adjudication`、`sourcecapture` 均在 `internal/rpccall/`；`facade`、`integration`、`memorybench` 在 `internal/verification/`。表中 `Test…` 前缀按本节末的方式选取。

### P01–P04　先把同一 RPC 的对象处理读顺

**P01 · `internal/ethobject/feehistory` — `eth_feeHistory`。** 从 `feehistory.go:feeHistoryFields` 开始。六个已知键的循环匹配、类型判断、reward 行形态和字段收集嵌在一起。先评估用同一方法内的精确分支和失败即返回写清楚，仍忽略未知键。`encode.go:PrepareResponseDocumentChecked` 的请求数量、reward 宽度与 `validateDimensions` 的对象维度是不同责任；重复出现的长度计算只计量，不为省遍历挪动校验、增加状态或把 `Normalize` 并入生产处理。

- 调用者：`methods/fee_history.go:processFeeHistory`、独立 `Encode`、`Normalize`、`ValidateForRequest`。对照 `methods.BenchmarkFeeHistoryCanonicalProcessing` 的 `blocks-1/64`、对象包 `BenchmarkFeeHistoryEncode` 与 `memorybench` 的 `FeeHistory`。看 ns/op、B/op、allocs/op，另核对精确小数和规范字节。
- 必验：对象 `TestPreparedFeeHistory`、`TestBorrowedFeeHistory`；`methods.TestFeeHistoryAdmission`、`TestFeeHistoryExact`、`TestFeeHistoryUnknownAlias`；`facade.TestTypedFeeHistoryTransportFixture`。覆盖缺失、null、同名大小写别名、非法行与错误块数并存；不能把先发生的形态错误改成请求错误。

**P02 · `internal/ethobject/receipt` — `eth_getBlockReceipts` 的逐行绑定。** 先看 `binding.go:PrepareBlockDocumentChecked`。同一请求的 `hash.Hex()` 或 `height.Text(16)` 在每行匹配时重复生成。测量是否可在方法内只形成一次所需文本，不在空数组、错误或未绑定分支增加无用工作。绝不把整批语义预检移到首行绑定之前。

- 调用者：`methods/get_block_receipts.go`、`client/block_reads.go`、通用 `Call`。以 `read.BenchmarkBlockReceiptsCanonicalMicro` 和 `BenchmarkBlockReceiptsCanonicalAggregate` 的 `Receipts1/16` 对比分配随行数变化；另测 `memorybench` 的 `BlockReceipts`。分别确认 hash、高度命中路径；基准未触达的分支不得宣称收益。
- 必验：对象 `TestBlockReceiptAdmissionOrder`、`TestPrepareBlockRetainsBytesOrderAndOwnership`；`read.TestBlockReceiptsCanonicalRoute`；`facade.TestTypedBlockReceipts`。全数组安全检查仍先于行错误，保留 null、非 nil 空数组、EIP-1898、超宽高度、首行绑定失败与后行错误的先后，不截为 `uint64`。

**P03 · `internal/ethobject/receipt` — 单条与批量共用的 `view.go:validateView`。** 分开看日志完整性、status/root、逐行交易和区块哈希、`bloomFromLogs`、数值宽度。逐阶段读取 `ReadLog` 有不同失败顺序；只评估同一阶段内重复的字段解码、条件和错误构造。禁止为合成一个循环而提前计算 Bloom、缓存整批字段或读出 `log.data`。P02 的数据不得再次记为收益。

- 调用者：`PrepareTransactionDocumentChecked`、`PrepareBlockDocumentChecked`、`receipt.go` 的 raw 与批量入口，间接影响单次查询、同步写回执轮询与内容订阅。看 `read.BenchmarkReceiptCanonicalMicro`、P02 批量基准和 `facade.BenchmarkTransactionReceiptProductionPath`（三源、1/64 条日志）；`BenchmarkCanonicalBloom` 只诊断局部。看每条日志增量、首错位置及处理次数。
- 必验：对象 `TestReceiptJSONGateAndDirectPreparationKeepErrorOrder`、`TestPrepareTransaction`、`TestCanonicalBloomMatchesGethTree`、`TestEncodeTreatsZeroLogHashAsOmission`；`read.TestReceiptCanonicalRoute` 和 P02；`client/values.TestAdmittedReceipt`、`integration.TestSyncWritePollsNotFoundThenConflictThenReceipt`、`subscription.TestLogsContentRequiresCompleteCommittedReceipts`。增加边界反例仅在缺失时：早行哈希冲突、晚行缺字段、错误状态并存，观察原先哪个先失败。

**P04 · `internal/ethobject/log` — `eth_getLogs` 的单行请求匹配。** 看 `binding.go:logBinding.checkFields` 的 hash 与范围两个分支。只在已有分支内简化重复判定或临时转换；核对 `ValidateResponseChecked` 的无约束出口及 `checkValue` 的独立入口，不强行合并。保留 `log.go:validateLogsChecked` 的整批形态、完整性先于过滤器绑定。

- 调用者：`prepare.go:PrepareResponseDocumentChecked` → `methods/get_logs.go`；`methods/reference_binding.go` 还直接检查同源子结果。`methods.BenchmarkLogsCanonicalProcessing` 只测范围查询 1/64 行，不代表 hash 分支；加 `memorybench` 的 `FilterLogs` 和实际 hash 对照。核对每行成本、组合字节、原始 token、依赖申领数与真实请求数。
- 必验：对象 `TestBorrowedLogBinding`、`TestLogArraySafety`、`TestCaseAliases`；`methods.TestLogsAdmissionPreservesArrayAndBindingErrorOrder`、`TestFrozenLogsRange`；`read.TestFrozenLogsRange`；`facade.TestTypedFilterLogs`。hash 分支不得额外收紧高度宽度；保留合法转义、非法 timestamp、空与 null、组合限制和原顺序。查询不替代订阅内容证明。

### P05–P07　再看大对象、借用与持有

**P05 · `internal/ethobject/transaction` — `inclusion.go:AdmitBlockConsensusBytes`。** 先量完整块逐交易的时间戳、索引文本构造；在同一方法内比较直接的有基数整数格式化与现有格式化，保持十六进制时间戳、十进制索引和错误顺序。不改变 `candidate.go:validateValue`、签名载荷、链 ID、分支选择、`head.Hash()` 的验证责任或 `Candidate.Canonical()` 防御副本。

- 直接调用者 `block/block.go:admitBlockCheckedCore`。以 `block.BenchmarkBlockObject` 的 `transactions-1` 和 `transactions-100` 下 `AdmitBlock`、`BenchmarkBlockCanonicalHandoff`（200 笔，已在计时外过 JSON 门）核对按笔增长的分配和 CPU；完整路径看 `memorybench` 的 `BlockByHash`。`methods.BenchmarkTransactionByHashProcess` 是另一条查询路径，不能为本项作证。
- 必验：交易 `TestAdmitBlockConsensusBytes`、`TestQueryFromBlockPreservesEveryDeclaredField`；区块 `TestFullBlockCanonicalPipelineMatchesRetainedOracleForEveryTransactionBranch`、`TestFullBlockBindingPrecedesTransactionProtocolFailure`；`integration.TestFullBlockAndReceiptsAgainstIndependentEELSCommitments`。同时验证交易序号跨十进制边界、含前导零的数据、错误块上下文与相同共识字节。

**P06 · `internal/ethobject/block` — `block.go:admitBlockCheckedCore`。** 按头、完整形态、请求绑定、交易、提款、叔块顺序检查局部生命周期。先量 `ArrayLen` 与 `Elements` 的遍历和 `consensus` 的容量，再决定是否存在更直观且不增峰值的局部写法。精确预分配、只保留签名编码可能优于一次遍历扩容；没有证据就保留。不改变完整形态先于交易协议计算，也不把 `FullBlock.Transactions()` 提前到只消费证据的路径。

- 调用者：`methods/block.go:processBlockResponse` 的 `fullTx=true` 和 `subscription/block_content.go`；`fullTx=false` 是单独对照。重取 P05 基线，加 `BenchmarkHashOnlyBlockEncode`、`memorybench` 的 `BlockByNumber` 与下文交付场景。记录每笔分配、同时存活的 backing、叔块取数、证据长度、失败后请求与 Close 计数。
- 必验：区块 `TestFullBlock`、`TestUncle`、`TestBlockBenchmarkFixturePassesFullAdmission`；`methods.TestFullBlockOwnedRouteKeepsSourceAndEvidenceIsolation`、`TestBlockAdmission`；`facade.TestTypedBlockByHash`、`TestTypedBlockByNumber`；`subscription.TestReceiptsStreamProvesCompleteBirthAndSkippedBlocks`、`TestLogsBlockPayloadTemplatePreservesCommitmentsAndOwnership`。晚行形态错误仍先于早行协议错误；取消、叔块超限不再发下一次请求。

**P07 · `internal/rpcschema/response` — 只看手写 `extensions.go:collectExtensions`。** 将排序、计组、写出三段对照，检查相邻相等关系中的重复取值和字节比较是否真为热点。保持精确容量、完整字节确认、来源稳定排序和切片容量隔离；不改 `extractExtensions` 先计量再复制，不增加索引，不把原文借到返回后。

- `read/member_slot.go` 在绑定后提取，`read/invocation.go:projectPhase` 只把最终支持来源交给 `CollectExtensions`。`block.BenchmarkMemoryBudgetCompleteExtensions`、`BenchmarkMemoryBudgetCollectExtensions` 看 B/op、`retained-value-bytes/op`（有报告的行）、ns/op；另核对零扩展、同路径同值/异值、长相同前缀、多来源和不合格来源。提取加合并的总数不能冒充纯合并成本。
- 必验：`response.TestExtension`，尤其 `TestExtensionsDistinctBytesSurviveHashCollisions`、`TestExtensionsPreserveWholeOriginalTokens`；`read.TestMemberSlotsExcludeFinal`、`TestResolverExtensionsCannotBypassFinalSourceQualification`、`TestMajorityFreezeIgnoresLateMaterialAndJoinsCleanup`。只要影响未知字段内部空白、路径转义、版本来源或支持资格就撤回。

### P08–P11　共享和可选路径须有单独证据

| 顺序、位置和限界 | 直接调用者、测量 | 必验反例和测试入口 |
| --- | --- | --- |
| **P08 `adjudication/frozen_request.go:FrozenRequest.setParam`**。只检查追加默认槽时先 Clone 再 append 的容量与复制；替换、追加和多槽试写不能共享可改存储。 | `read/phases.go` 的默认值、`PrepareMethod`、`PrepareWithReference`。`read.BenchmarkPlannedReadPreparation` 观察 marshaler、逐源处理次数和分配；必须另用确实省略默认参数的请求对照显式传值，不命中追加分支则不实施。 | `adjudication.TestFrozenRequest`、`TestBoundedFreeze`、`TestReferenceDefault`、`TestResolveObservationsFreezesRequestOnce`；`read.TestPreparedRequestFreezesCustomMarshalers`、`TestFreezeFailurePrecedesReferenceAndFanOut`、`TestSimulatePreparationFreezesUserInputBeforeReference`。失败多槽改写原子回退，nil/[]、大数、字节预算和回调次数不变。 |
| **P09 `read/round_seam.go:recordSlots`**。只量 `Attempts` 追加成本。静默、零尝试与少数尝试不应为全体成员预分配；不改 `attemptSucceeded`、事件顺序、来源判定或采集截止。 | `read/invocation.go` 直接调用；`runtime/strict_head.go` 经 `RecordRound` 调用。`read.BenchmarkDecisionEventAssembly` 与 `BenchmarkDecisionEventAssemblySilent` 是脚本化事件，不是整轮；再看 `runtime.BenchmarkStrictHeadReferenceEstablishment` 和失败对照。核对每轮事件数、尝试顺序、状态及分配。 | `read.TestNopRecorderSkipsEventAssembly`、`TestDecisionEvent`、`TestCanonicalInternalFaultStaysInDecisionAndEvent`、`TestProcessingHTTPRecorderOutsideDAndValidatedHealthSurvivesCancel`；`facade.TestRecorderWiringKeepsDeliveryIdentical` 和参考 race 组。 |
| **P10 `sourcecapture/capture.go:Capture.Record`**。只看元数据计量、记录上限和预算耗尽后的无用临时工作；保留锁范围、UTF-8 边界、Raw/Fields 分开计费、拒绝与截断计数。 | `read/evidence.go:recordEvidence`，`client/execution.go` 取 `Snapshot`。`BenchmarkRetentionRecordObjectResponse`、`BenchmarkRetentionRecordAndSnapshot` 分开测；`facade.BenchmarkBalanceAtDeliveryConfigurations` 的 native/adapter × capture/evidence 开关对照，记录 `upstream-requests/op`、Bytes、Dropped、Truncated 和留存量。 | `sourcecapture.TestCapture`、`read.TestMaterialFollowsTheInstalledCapture`、`client.TestResultCapture`、`integration.TestResultCaptureMaterialIsInvocationScopedAndDefensive`、`TestResultCaptureEarlyStopIsInvocationScopedAndDefensive`。原文、快照改写互不影响，预算极小也不改变裁决。 |
| **P11 `ethadapter/convert_objects.go:ToGethBlock`**。最后区分逐笔转换与 `conversion.go:ConversionReport.merge` 的成本。只选一个方法；若合并非热点，不引入按字段缓存、全局表或绕开签名/根验证的捷径。 | `blockResult`、公开 `ToGethBlock` 和 adapter 完整块查询。`ethadapter.BenchmarkToGethTransaction`、`BenchmarkToGethBlock`，`memorybench.BenchmarkMemoryAdapter` 的 `BlockByHash` 与交付场景。分别报转换增量、首个 `ConversionError`、遗漏项顺序/去重、最终对象和审计值。 | `ethadapter.TestDirectTransaction`、`TestDirectBlockTransactionUnionAndMandatoryContext`、`TestIndependentBlockConversionVerifiesAllContentCommitments`、`TestIndependentClientRestoresAdmittedUnclesWithoutSourceEvidence`、`TestIndependentAudit`。若触及共享报告合并，加 `TestSubscriptionMemoryFixedReportsDoNotGrowWithRows` 和桥接 race 组；转换失败不改核心结果。 |

## 怎么跑、怎样判定

以下从仓库根目录执行。只选当前编号的包、用例和实际调用者；组合命令中的前缀要在 `-v` 输出逐一看见目标，空匹配、`SKIP`、只有父基准或未触发候选分支不算覆盖。缺少区分行为的反例时先补最小消费端用例；缺少目标负载时先在两版提供相同夹具，不改生产接口来方便计时。

```sh
export GOMAXPROCS=2 GOGC=100 GOMEMLIMIT=off GOWORK=off
# P01 示例；其他编号按上述包名和测试前缀替换。
check() { go test -buildvcs=false -p=1 -parallel=1 -count=1 -v "$@"; }
check ./internal/ethobject/feehistory -run '^Test(PreparedFeeHistory|BorrowedFeeHistory)'
check ./internal/rpccall/methods -run '^TestFeeHistory(Admission|Exact|UnknownAlias)'
check ./internal/verification/facade -run '^TestTypedFeeHistoryTransportFixture$'
check ./internal/verification/integration -run '^TestVerificationMethodScenarioFeeHistory$'
bench() { go test -buildvcs=false -p=1 -parallel=1 -run '^$' -benchmem -cpu=2 -count=2 -benchtime=250ms "$@"; }
bench ./internal/rpccall/methods -bench '^BenchmarkFeeHistoryCanonicalProcessing$/^blocks-(1|64)$'
ETHGUARD_MEMORYBENCH_FILTER='^Native/FeeHistory$' bench ./internal/verification/memorybench -bench '^BenchmarkMemoryMethods$/^FeeHistory$'
# Recommended full CI check after the focused step checks.
bash scripts/ci_check.sh
```

**回归组。** 方法相关项在 `integration` 补相应 `^TestVerificationMethodScenario(GetBlockByHash|GetBlockByNumber|GetTransactionByHash|GetTransactionReceipt|GetBlockReceipts|GetLogs|FeeHistory)$` 子集。所有权、并发、取消或资源寿命相关项另用 `check -race` 跑受影响的本包和直接调用者；按涉及的边界追加下列组，不用 sleep 猜事件顺序。

```sh
check ./internal/verification -run '^Test(ArchitectureDependencyInterlock|DefaultBuildExcludesGeth|RootGoFilesAreFacadeFiles|SubscriptionOwnerSurface)$'
check ./internal/rpccall/methods -run '^Test(CatalogFamilyCoverageInterlock|CatalogMatrixInterlock|ResultShapesCoverCatalog)$'
check -race ./internal/rpccall/read -run '^Test(CanonicalRouteProcessesOncePerSource|BindingInternalFailureCannotHideBehindMajority|StrictMinorityFailureWaitsForWholeRound|StrictEarlyMajorityJoinsLateSourceWithoutReopeningDecision)$'
check -race ./internal/runtime -run '^TestReference(InternalMinority|InternalFailure|Cleanup|Cancellation|SourceDeadline)'
check -race ./internal/subscription -run '^Test(HeadLateInternalParentRespectsReceiveCutoff|ContentTerminalBudgetRejectsWithoutConsumingLogsOrReceipts|LogsStreamSlowMinorityDoesNotDelayDeliveryButCloseJoins|ReceiptsFailureInLaterBlockDoesNotPublishPartialDelta)$'
check -race ./ethadapter -run '^Test(IndependentSubscriptionStopOrder|IndependentBridgeLogicalUnreadDelivery|IndependentBridgeAudit)'
```

**计量。** A 是上一通过提交，B 仅含本编号；同工具链、编译参数、CPU、GC、fixture 摘要、来源与到达顺序、持有窗口。先验值和工作量，再按 A→B→B→A 串行跑上面的短基准，每版四份样本；保留原始输出，列中位数、范围和异常。小输入与高行数分列，成功与拒绝分列。CPU、分配 profile 在单包单基准另采，不混入计时。若前后顺序改变结论、差异落在噪声内或实际处理来源不同，不能报告提速。`BenchmarkStrictResolveReceipt` 含历史编码与 Normalize，`BenchmarkDeliveryCallResultClone` 只量快照隔离；不能代替生产调用。

**持有与释放。** P05–P07、P10–P11 涉及大对象时，先用 Linux `internal/verification/memorybench/delivery_measurement_test.go:TestDeliveryMemory` 的小输入对照，再按[同场景复现说明](../benchmarks/post-convergence-delivery-2026-12-14/README.md)选择对应模式。示例：

```sh
ETHGUARD_ADMISSION_SHAPE=fullblock-delivery-smoke ETHGUARD_ADMISSION_MODE=geth-head-evidence \
  check -race ./internal/verification/memorybench -run '^TestDeliveryMemory$'
```

256 KiB race 只验并发，不替代 5 MiB 同输入性能对照。核对三次成功读取、双源共六次业务请求、零参考与身份请求、官方摘要、未读 Head 模式前后两条待取、证据模式原文前缀和截断量、关闭后计数归零。分别报告每次累计分配、整批 CPU/Wall、采样 HeapAlloc/RSS、持有及释放后 GC 检查点。仅全链路同量对照可陈述调用者收益；进程采样不是内存上界，native 完成后再调 `ToGethBlock` 不是 adapter 直调。

## 暂不改的包与重新进入条件

| 保留范围 | 何时另行评估 |
| --- | --- |
| 根门面、`rpc`、`internal/client`（含 `values`）、`observe` 及其导出器 | 先保留公开值、错误、快照、审计和发送后两处回执观察的隔离。`DecodeReceiptAdmitted` 还被 `client/write.go` 使用；最终规范字节仍须过生成构造器。只有证明同一所有权内重复复制，且 `BenchmarkReceiptProjectionBoundary`、`BenchmarkReceiptsProjectionBoundary`、`BenchmarkDeliveryResultCapturePublishReads` 与实际调用者共同定位后才排新项。 |
| `methods` 其余 RPC、`ethobject/{header,accesslist,syncing,hexcompat,wiremask}` 以及交易查询、调用/revert、标量、Simulate | 本轮以调用者和对照为主。只有同一方法的真实热点才重新排入，例如 `BenchmarkTransactionByHashProcess` + `facade.BenchmarkTransactionByHashProductionPath`、`BenchmarkAccessListCostDecomposition` + `read.BenchmarkAccessListRoute`。Normalize、raw、admitted、回放目的不同，不凭名字合并。 |
| `jsonsafe`、`rpcschema` 的 codec、生成器与生成产物、`ethapi`、`protocol` 及其子包 | 接受域与生成影响面大。须有共享热点归因、合法与非法输入差分、独立向量及生成新鲜度方案才另立题；不手改生成文件，不改协议算法。 |
| `runtime`、`chainpath`、`sources/pool`、各 transport、`rpccall/broadcast`、读取与裁决状态机、`subscription` 和 `bridge` | 多数、调度、重试、截止、生命周期不是写法优化。仅在 `BenchmarkReadStreamHealthyBasis`、`BenchmarkCallRoundTrip`、`BenchmarkHeadTrackerAdvance`、`BenchmarkReceiptsContentRoundTrip` 等和真实调用者都显示具体问题后另审；并发缺陷直接回原责任阶段，不等性能排期。 |
| `config`、`sources/endpoint`、`diagnostics`、`cmd`、`examples`、`rpctest`、`verification`、构建与发布工具 | 不为核心微基准改配置身份、离线语义、夹具或门禁。独立的启动、工具或测试耗时问题须有对应工作负载；验证包本轮只提供行为证明和测量。 |

## 验收、回退与接续

每项交付写明：编号、输入/输出提交、方法与调用者、删掉的具体工作、保留理由、最早失败和释放点、实际命令及命中用例、等量工作证据、前后指标、失败/未覆盖项、结论和回退点。由执行者交付、主控独立验收；只读调查可并行，生产改动串行。

- **通过：** 反例和调用者均通过，执行流、返回值和资源所有权等价。写法项能直接展示减少了什么阅读负担，且无可重复回退；性能项的主指标在两种运行次序下均可复现改善，其他关键指标和实际调用者无可重复恶化。局部收益只报局部。每个通过的实施步骤单独保存 Git 提交，下一步以该提交重建基线。
- **保留：** 有独立责任、热点未命中或收益不足，记录依据，撤去纯性能复杂度后进入下一编号。不做空提交。不因顺手发现相邻问题而扩大本次改动。
- **阻塞：** 反例失败、输入不等量、证据缺失或需要跨包改约定，停止依赖项。只撤回本编号引入的改动，保留已有工作；若已提交则单独反向提交。回到最早受影响阶段修复并重验，不降低输入、延长超时、放宽限额或改期望换通过。

最后用一个固定版本复核所有实际改动的调用链、互锁和受影响的 race 组，按现行 CI 入口完成组合验收。累计对照用 P00 与最终版本直接比较，不相加各步百分比。按[临时材料规则](../design/README.md)，本草案作为明确例外留存在 Git；`docs/tmp/` 中其他材料仍忽略，不作为必要依赖。正式行为合同及必要回归资产仍由原包维护。
