# EthGuard 包内优化顺序与验收计划

> **2026-12-21 交接：P01–P37 已结案，最后一批代码为 `9b6ef30328f3`。** 32 项有改动，5 项决定保留。没有排定 P38。文末的 P01 起点、授权和候选顺序是历史计划，不是下一轮待办。

## 下轮先看这里

EthGuard 从固定成员收集回答，在满足方法要求的参考点上验证、绑定和裁决。**官方结果与额外字段分开交付**：前者按该方法的规则比较；后者只保留符合资格的实际支持来源提供的原始值和出处，不能拿另一个来源的材料补证。失败、异议、弃权、未参与和内部错误不可混为一类。包内优化只删同一责任内的重复工作，不改变分母、停止条件、取数前提、健康归责、资源和所有权。行为依据见[执行流程](../design/README.md)和[响应聚合](../design/response-aggregation.md)。

| 范围 | 保存点 | 结论 |
| --- | --- | --- |
| P01–P11 | `238f654228d2`（首批代码验收版本） | 8 项改动。保留 P01 FeeHistory 字段收集、P04 逐行日志绑定、P09 观测事件组装。理由和逐项提交见[首批记录](../benchmarks/in-package-optimization-2026-12-21/README.md)。 |
| P12–P22 | `dd340ab8da30` → `f86fae330f30` | 11 项改动，涵盖 RLP、生成依赖与来源核对、路径计票、数量转换、回执及订阅。RLP 只主张边界更清楚，1024 项有序根只主张少分配。见[第二批结论](../benchmarks/in-package-optimization-2026-12-21/README.md#第二批包内优化)和[原始测量](../benchmarks/in-package-optimization-2026-12-21/batch2-measurements.json)。 |
| 根目录中英文 README | `72531e580e3d` | 只展示项目、用户接入、证据、订阅和诊断。开发计划与验收不放回首页。 |
| P23–P37 | `9b6ef30328f3` | 13 项改动（含 `rpctest`），2 项保留。第二、三批按批保存，不存在每个编号各自的提交。 |

## 第三批逐项决定

| 编号 | 位置 | 已做的事或保留原因 |
| --- | --- | --- |
| P23 | `streamrpc` | 删除无消费者的跨订阅 ID 顺序索引。单 ID FIFO、交错通知逆序绑定、积压上限和失败清理仍要成立。 |
| P24 | `rpccall/methods` | 遍历参考路径、验证历史包含和缺席时复用 `Prepare` 已核验的头及哈希，不跨请求缓存、不少取同源证明。 |
| P25 | `sources/pool` | `DispositionFacts` 对同一不可变 `AnswerSummary` 校验一次；投票、重试、健康和本地排除仍分别判断。不能推广成跳过完整响应校验。 |
| P26 | `ethobject/log` | 直接调整冻结后独占的参数表；保留精确数字、空与 null、hash 与范围互斥及扩展字段。 |
| P27 | `jsonsafe` | 私有规范写入器直接写内存缓冲区，保留排序、标准库转义和数值错误。 |
| P28、P33 | `observe`、`ethadapter` | 按日志级别决定是否构造属性；关闭日志不关闭审计，审计仍先独立交付。 |
| P29 | `ethobject/receipt` | 保留 `CanonicalReceipt` 字节和通过 `NewReceipt` 的模型，不再重复编码。逐字节对照独立的投影、构造、编码路径；仍核验整批和根。 |
| P30 | `runtime` | 统一参考轮内部错误分类，删除互斥判断；截止、内部错误与普通失败的优先级、已收证据和健康归属不变。 |
| P31 | `internal/client` | 区块内交易和发送者查询共用私有读取路径。发送者先校验本地输入；两次公开调用仍各自取数、各自捕获。 |
| P32 | `config` | 字段存在性检查复用 YAML 节点；严格字段、单文档、别名与合并优先级、显式空 ID 和原链 ID 规则不变。 |
| P34 | `rpctest` | 处理器、历史记录及各次 `Calls()` 的嵌套参数字节相互隔离。 |
| P35 | `rpccall/adjudication` | `Evaluate` 不构造仅交付需要的逐来源判词和跳过表；`Judge` 仍输出完整判词。执行结果和 revert data 的支持关系分开判断。 |
| P36 | `internal/client/values` | **保留。** 单对象相同的只有少量错误包装与判空；批量、联合类型和同步状态的空值语义不同，不加通用投影层。 |
| P37 | `rpc` | **保留。** 自定义 `As` 连续投影错误码 3、4 时，摘要只判断能否提取，完整响应还比较错误码。复用第一次结果会反转完整响应的接受判断。P25 依赖已发布错误事实不可变，不保证有状态 `As` 的调用次数。 |

### 第三批验收范围

Linux amd64、Go 1.26.12。三线按目录实施，编译和验证串行。改动文件 `gofmt -l` 无输出。完成定向测试后，最终组合 `go test -count=1 -parallel=1 -run …` 含子测试共 206 项通过、无失败或跳过：来源与观测 86、投票与依赖 49、字段与承诺 57、`rpctest` 与 `streamrpc` 定向 `-race` 14。未与前面的分组回归累加。

- 复查投票与归属：`integration.TestVerificationWinnerUnknownConservation` 是 **一个** FeeHistory 用例，四成员一员不可用，另三员支持同一官方结果，不同 `/vendor` 值只标记实际来源。`facade.TestCallRevertRule4eMatrix` 检查缺失、null、空字节、异议和数据支持不足。
- 复查整批交付：`integration.TestFullBlockAndReceiptsAgainstIndependentEELSCommitments`、`subscription.TestReceiptsValidateWholeBatchBeforeFiltering`、`subscription.TestReceiptsFailureInLaterBlockDoesNotPublishPartialDelta`。不能只验选中的行或在后续块失败时交付前缀。
- 局部对照：4 笔回执各 1 条日志的证明为 1495 → 1299 次分配，三来源禁用决定日志为 23 → 0 次。P35 多数和一致模式共 20 组 `Evaluate`、`Judge`、`Resolve` 及错误序列化结果逐字节相同；`Evaluate` 每轮少 1–5 次分配，`Judge` 不变。第三批临时对照夹具未留存，不据此推断端到端耗时或 RSS。

## 仍需独立决定或验证

1. **优先调查候选，不是已确认缺陷：** 通用 `Call` 的 `eth_feeHistory` 请求如何分类 `newestBlock`、何时建立参考点、实际发出的参数与结果绑定是否一致。与类型化入口分开核对。P01 保留的是对象字段收集，P24 复用的是已核验的头；都没有解决这个独立问题。是否接受部分窗口属于[方法政策](../design/method-contracts.md)，现行完整窗口要求不变。
2. **明确暂不合并：** S06 请求模型归属、S12 两类 Strict 排名；拨号地址与来源身份；普通读取与同源依赖重试；交易广播与严格读取；原生订阅与 channel 关闭屏障；扩展预算计量与实际复制；同步状态官方投影与比较键；捕获发布与读取的独立副本。`ethapi` 生成物从生成规则维护，不手改。只有出现新的具体消费者问题或等量证据才重开。
3. **验证缺口：** 本批未做全仓、全量 race、Windows、Anvil、真实提供方、长期负载、生产 RSS 或发布验收。S15 的 `84584dd7a1` 不能替后续提交背书。按[项目状态](../project-roadmap.md)和[发布门禁](../maintenance/release-contract.md)另立范围。

下轮先核对实际 HEAD、工作区与用户新目标。若继续包内收敛，先列出真实输入、重复工作、直接消费者和反例；按目录划分独立写入范围，由主控分派与接续、执行者落实并验证。没有收益或会混合责任时允许保留，不为凑编号启动开发。

---

## 历史附录：第一批执行前计划（以下不是现行授权）

**P00 已接受；下一步仅为 P01 FeeHistory 单方法基线与审查，尚未实施。** 本文安排工作，不定义程序行为，也不授权 S16 或正式发布。P01–P11 是评估顺序，不是程序的运行顺序。每项只审一个包的一个问题；没有可见收益就保留。

## P00　已验范围

[跨包验收记录](../benchmarks/cross-package-2026-12-18/verification.json)的 `S15 final combination` 对应 `84584dd7a1`（2026-12-20，Linux amd64）。`6fb758e3ef` 的 race fuzz 等结果只属于早期版本。S00–S11 的历史缺口、未运行环境及 API 差异不能用本地结项代替。当前安排见[项目状态](../project-roadmap.md)，发布另走[发布门禁](../maintenance/release-contract.md)。每项在实际待改版本重建基线，不用上一次通过记录代替新验证。

## 怎样判断改动是否越界

从[执行流程](../design/README.md)和[方法语义](../design/method-contracts.md)推导必要事实，再对照[结果与证据](../design/response-aggregation.md)、[资源治理](../design/client-memory-budget.md)和[订阅](../design/subscription-contract.md)检查实际消费者。

- **保持前提。** 一次取得受控输入快照，准备结果与实际发网一致。所需参考或绑定没有成立时，不发依赖它的请求。固定成员、分母、支持规则与来源身份。整份输入满足安全要求才可据此接受、计票或发起依赖操作。新产生的字节也有自己的安全边界。
- **保持结论与副作用。** 分开看逐源通信、回答、解释、支持关系、整轮裁决和最终交付。拒绝非法输入，不用局部失败取代其他来源的结论，也不用多数掩盖已接收的内部故障。保持公开错误分类、原因归属、健康结算、已成立的证据、截止与取消、资源释放和可变数据的所有权。
- **放开内部实现。** 可以移动独立检查、合并扫描、改变表示和局部退出点。多个独立问题同时存在时，不要求同一条先报，也不为了复刻旧顺序额外遍历。单项反例检验各条规则，组合反例检验拒绝、影响范围与不该发生的副作用。旧测试名称仅用于定位；只断言旧首错、文案或循环顺序的部分可替换，真实依赖、结果和错误分类仍要验证。
- **区分范围。** 影响其他包的生产接口、方法接受域、网络与重试政策、资源限额或生命周期时单独决策。S06 请求模型归属和 S12 两种 Strict 排名暂不调整，发现实际问题或可测收益再评估。

## 为什么先做这些方法

- [Step 2T 单源对照](../benchmarks/in-package-memory-stage2t-2026-12-09/RESULTS.md)中，FeeHistory、密集回执及密集日志 `public1` CPU 分别下降 6.4%、5.0%、4.8%，累计分配几乎不变。这是过去消除扫描的结果，不是今天的剩余收益。先选有同方法微基准、混合错误反例和调用者对照的对象，不把历史原型的免检路径当作已有保证。
- [大区块交付对照](../benchmarks/post-convergence-delivery-2026-12-14/README.md)的 5 MiB、64 笔交易、双源三并发样本中，native 约 98.28 MiB/次累计分配，geth 约 106.11 MiB/次；组合场景调换顺序后耗时方向反转。优先看原生对象而非先改 adapter；不把差额定位到某个函数。本地 `package-optimization-delivery-2026-12-15.json` 仅为可选历史线索，不是前后对照或正式验收证据。
- S12 保留两种 Strict 排名，S13 已做支持门槛不可达时的跳过，S14 保留原生与桥接独立预算。它们不是本轮的待办。当前资源模型是静态车道、解码门控和订阅局部预算，不用旧全局账本系数估算收益。

## 候选顺序与验证入口

每步进入前先在上一步通过的版本上确认调用链，记下“输入 → 当前方法内重复工作 → 直接消费者 → 最后使用点”，跑该步的对照和反例。先选一种目标：**可读性**要求能指出消失的重复判断、嵌套或中间表示，不把代码搬进只转发的 helper；**性能**要求同方法热点及调用者基线支持假设。以下是候选，不预设必改。路径省略 `internal/` 时，`methods`、`read`、`adjudication`、`sourcecapture` 均在 `internal/rpccall/`；`facade`、`integration`、`memorybench` 在 `internal/verification/`。表中 `Test…` 前缀按本节末的方式选取。

### P01–P04　先把同一 RPC 的对象处理读顺

**P01 · `internal/ethobject/feehistory` — `eth_feeHistory`。** 从 `feehistory.go:feeHistoryFields` 开始。六个已知键的循环匹配、类型判断、reward 行形态和字段收集嵌在一起。先评估用同一方法内的精确分支和失败即返回写清楚，仍忽略未知键。`encode.go:PrepareResponseDocumentChecked` 的请求数量、reward 宽度与 `validateDimensions` 的对象维度是不同责任；可合并重复工作或提前排除不可能合法的输入，但不能用 `Normalize` 的独立比较键代替请求绑定。

- 调用者：`methods/fee_history.go:processFeeHistory`、独立 `Encode`、`Normalize`、`ValidateForRequest`。对照 `methods.BenchmarkFeeHistoryCanonicalProcessing` 的 `blocks-1/64`、对象包 `BenchmarkFeeHistoryEncode` 与 `memorybench` 的 `FeeHistory`。看 ns/op、B/op、allocs/op，另核对精确小数和规范字节。
- 必验：对象 `TestPreparedFeeHistory`、`TestBorrowedFeeHistory`；`methods.TestFeeHistoryAdmission`、`TestFeeHistoryExact`、`TestFeeHistoryUnknownAlias`；`facade.TestTypedFeeHistoryTransportFixture`。覆盖缺失、null、同名大小写别名。非法行和错误块数分别验证，再组合验证不生成候选；允许先发现任一真实问题，不改变来源归属。是否接受合法的部分窗口另议。

**P02 · `internal/ethobject/receipt` — `eth_getBlockReceipts` 的逐行绑定。** 先看 `binding.go:PrepareBlockDocumentChecked`。同一请求的 `hash.Hex()` 或 `height.Text(16)` 在每行匹配时重复生成。测量是否可在方法内只形成一次所需文本，不在空数组、错误或未绑定分支增加无用工作。比较逐行与整批检查的拒绝成本，任何一行失败都不能交付部分回执。

- 调用者：`methods/get_block_receipts.go`、`client/block_reads.go`、通用 `Call`。以 `read.BenchmarkBlockReceiptsCanonicalMicro` 和 `BenchmarkBlockReceiptsCanonicalAggregate` 的 `Receipts1/16` 对比分配随行数变化；另测 `memorybench` 的 `BlockReceipts`。分别确认 hash、高度命中路径；基准未触达的分支不得宣称收益。
- 必验：对象 `TestBlockReceiptAdmissionOrder`、`TestPrepareBlockRetainsBytesOrderAndOwnership`；`read.TestBlockReceiptsCanonicalRoute`；`facade.TestTypedBlockReceipts`。核对整数组安全、null 与非 nil 空数组、EIP-1898、超宽高度不能截为 `uint64`；首行绑定失败与后行错误并存时拒绝整批。

**P03 · `internal/ethobject/receipt` — 单条与批量共用的 `view.go:validateView`。** 分开看日志完整性、status/root、逐行交易和区块哈希、`bloomFromLogs`、数值宽度。评估多次 `ReadLog` 能否共享解码或合并检查；对照失败输入的无用 Bloom 计算、`log.data` 读取及整批字段驻留成本。P02 的数据不得再次记为收益。

- 调用者：`PrepareTransactionDocumentChecked`、`PrepareBlockDocumentChecked`、`receipt.go` 的 raw 与批量入口，间接影响单次查询、同步写回执轮询与内容订阅。看 `read.BenchmarkReceiptCanonicalMicro`、P02 批量基准和 `facade.BenchmarkTransactionReceiptProductionPath`（三源、1/64 条日志）；`BenchmarkCanonicalBloom` 只诊断局部。看每条日志增量、拒绝成本及处理次数。
- 必验：对象 `TestReceiptJSONGateAndDirectPreparationKeepErrorOrder`、`TestPrepareTransaction`、`TestCanonicalBloomMatchesGethTree`、`TestEncodeTreatsZeroLogHashAsOmission`；`read.TestReceiptCanonicalRoute` 和 P02；`client/values.TestAdmittedReceipt`、`integration.TestSyncWritePollsNotFoundThenConflictThenReceipt`、`subscription.TestLogsContentRequiresCompleteCommittedReceipts`。增加边界反例仅在缺失时：早行哈希冲突、晚行缺字段、错误状态分别及组合出现时，检查拒绝归属和后续取数。

**P04 · `internal/ethobject/log` — `eth_getLogs` 的单行请求匹配。** 看 `binding.go:logBinding.checkFields` 的 hash 与范围两个分支。简化重复判定或临时转换；核对 `ValidateResponseChecked` 的无约束出口及 `checkValue` 的独立入口。整批形态、完整性和过滤器绑定都要成立，不能用过滤掩盖非法行。

- 调用者：`prepare.go:PrepareResponseDocumentChecked` → `methods/get_logs.go`；`methods/reference_binding.go` 还直接检查同源子结果。`methods.BenchmarkLogsCanonicalProcessing` 只测范围查询 1/64 行，不代表 hash 分支；加 `memorybench` 的 `FilterLogs` 和实际 hash 对照。核对每行成本、组合字节、原始 token、依赖申领数与真实请求数。
- 必验：对象 `TestBorrowedLogBinding`、`TestLogArraySafety`、`TestCaseAliases`；`methods.TestLogsAdmissionPreservesArrayAndBindingErrorOrder`、`TestFrozenLogsRange`；`read.TestFrozenLogsRange`；`facade.TestTypedFilterLogs`。hash 分支不得额外收紧高度宽度；保留合法转义、非法 timestamp、空与 null、组合限制和日志交付顺序。查询不替代订阅内容证明。

### P05–P07　再看大对象、借用与持有

**P05 · `internal/ethobject/transaction` — `inclusion.go:AdmitBlockConsensusBytes`。** 先量完整块逐交易的时间戳、索引文本构造；在同一方法内比较直接的有基数整数格式化与现有格式化，保持十六进制时间戳、十进制索引和可定位的拒绝原因。不改变 `candidate.go:validateValue`、签名载荷、链 ID、分支选择、`head.Hash()` 的验证责任或 `Candidate.Canonical()` 防御副本。

- 直接调用者 `block/block.go:admitBlockCheckedCore`。以 `block.BenchmarkBlockObject` 的 `transactions-1` 和 `transactions-100` 下 `AdmitBlock`、`BenchmarkBlockCanonicalHandoff`（200 笔，已在计时外过 JSON 门）核对按笔增长的分配和 CPU；完整路径看 `memorybench` 的 `BlockByHash`。`methods.BenchmarkTransactionByHashProcess` 是另一条查询路径，不能为本项作证。
- 必验：交易 `TestAdmitBlockConsensusBytes`、`TestQueryFromBlockPreservesEveryDeclaredField`；区块 `TestFullBlockCanonicalPipelineMatchesRetainedOracleForEveryTransactionBranch`、`TestFullBlockBindingPrecedesTransactionProtocolFailure`；`integration.TestFullBlockAndReceiptsAgainstIndependentEELSCommitments`。同时验证交易序号跨十进制边界、含前导零的数据、错误块上下文与相同共识字节。

**P06 · `internal/ethobject/block` — `block.go:admitBlockCheckedCore`。** 梳理头、对象形态、请求绑定、交易、提款与叔块之间的数据依赖和持有时间。先量 `ArrayLen` 与 `Elements` 的遍历和 `consensus` 的容量，再决定是否存在更直观且不增峰值的局部写法。精确预分配、只保留签名编码可能优于一次遍历扩容；没有证据就保留。比较形态检查与交易计算的组合成本，只消费证据的路径不应无故展开整批交易。

- 调用者：`methods/block.go:processBlockResponse` 的 `fullTx=true` 和 `subscription/block_content.go`；`fullTx=false` 是单独对照。重取 P05 基线，加 `BenchmarkHashOnlyBlockEncode`、`memorybench` 的 `BlockByNumber` 与下文交付场景。记录每笔分配、同时存活的 backing、叔块取数、证据长度、失败后请求与 Close 计数。
- 必验：区块 `TestFullBlock`、`TestUncle`、`TestBlockBenchmarkFixturePassesFullAdmission`；`methods.TestFullBlockOwnedRouteKeepsSourceAndEvidenceIsolation`、`TestBlockAdmission`；`facade.TestTypedBlockByHash`、`TestTypedBlockByNumber`；`subscription.TestReceiptsStreamProvesCompleteBirthAndSkippedBlocks`、`TestLogsBlockPayloadTemplatePreservesCommitmentsAndOwnership`。晚行形态错误和早行协议错误并存时不能接受整块或触发不满足前提的取数；取消、叔块超限不再发下一次请求。

**P07 · `internal/rpcschema/response` — 只看手写 `extensions.go:collectExtensions`。** 将排序、计组、写出三段对照，检查相邻相等关系中的重复取值和字节比较是否真为热点。保持完整字节确认、来源稳定排序、预算和可变切片隔离。比较不同遍历、容量与复制方式的峰值，不把原文借到返回后。

- `read/member_slot.go` 在绑定后提取，`read/invocation.go:projectPhase` 只把最终支持来源交给 `CollectExtensions`。`block.BenchmarkMemoryBudgetCompleteExtensions`、`BenchmarkMemoryBudgetCollectExtensions` 看 B/op、`retained-value-bytes/op`（有报告的行）、ns/op；另核对零扩展、同路径同值/异值、长相同前缀、多来源和不合格来源。提取加合并的总数不能冒充纯合并成本。
- 必验：`response.TestExtension`，尤其 `TestExtensionsDistinctBytesSurviveHashCollisions`、`TestExtensionsPreserveWholeOriginalTokens`；`read.TestMemberSlotsExcludeFinal`、`TestResolverExtensionsCannotBypassFinalSourceQualification`、`TestMajorityFreezeIgnoresLateMaterialAndJoinsCleanup`。只要影响未知字段内部空白、路径转义、版本来源或支持资格就撤回。

### P08–P11　共享和可选路径须有单独证据

| 顺序、位置和限界 | 直接调用者、测量 | 必验反例和测试入口 |
| --- | --- | --- |
| **P08 `adjudication/frozen_request.go:FrozenRequest.setParam`**。只检查追加默认槽时先 Clone 再 append 的容量与复制；替换、追加和多槽试写不能共享可改存储。 | `read/phases.go` 的默认值、`PrepareMethod`、`PrepareWithReference`。`read.BenchmarkPlannedReadPreparation` 观察 marshaler、逐源处理次数和分配；必须另用确实省略默认参数的请求对照显式传值，不命中追加分支则不实施。 | `adjudication.TestFrozenRequest`、`TestBoundedFreeze`、`TestReferenceDefault`、`TestResolveObservationsFreezesRequestOnce`；`read.TestPreparedRequestFreezesCustomMarshalers`、`TestFreezeFailurePrecedesReferenceAndFanOut`、`TestSimulatePreparationFreezesUserInputBeforeReference`。失败多槽改写原子回退，nil/[]、大数、字节预算和回调次数不变。 |
| **P09 `read/round_seam.go:recordSlots`**。只量 `Attempts` 追加成本。静默、零尝试与少数尝试不应为全体成员预分配；保持尝试事实、对外事件语义、来源判定与采集截止。 | `read/invocation.go` 直接调用；`runtime/strict_head.go` 经 `RecordRound` 调用。`read.BenchmarkDecisionEventAssembly` 与 `BenchmarkDecisionEventAssemblySilent` 是脚本化事件，不是整轮；再看 `runtime.BenchmarkStrictHeadReferenceEstablishment` 和失败对照。核对每轮事件数、尝试顺序、状态及分配。 | `read.TestNopRecorderSkipsEventAssembly`、`TestDecisionEvent`、`TestCanonicalInternalFaultStaysInDecisionAndEvent`、`TestProcessingHTTPRecorderOutsideDAndValidatedHealthSurvivesCancel`；`facade.TestRecorderWiringKeepsDeliveryIdentical` 和参考 race 组。 |
| **P10 `sourcecapture/capture.go:Capture.Record`**。只看元数据计量、记录上限和预算耗尽后的无用临时工作；保持并发快照一致性、UTF-8 边界、Raw/Fields 分开计费、拒绝与截断计数。 | `read/evidence.go:recordEvidence`，`client/execution.go` 取 `Snapshot`。`BenchmarkRetentionRecordObjectResponse`、`BenchmarkRetentionRecordAndSnapshot` 分开测；`facade.BenchmarkBalanceAtDeliveryConfigurations` 的 native/adapter × capture/evidence 开关对照，记录 `upstream-requests/op`、Bytes、Dropped、Truncated 和留存量。 | `sourcecapture.TestCapture`、`read.TestMaterialFollowsTheInstalledCapture`、`client.TestResultCapture`、`integration.TestResultCaptureMaterialIsInvocationScopedAndDefensive`、`TestResultCaptureEarlyStopIsInvocationScopedAndDefensive`。原文、快照改写互不影响，预算极小也不改变裁决。 |
| **P11 `ethadapter/convert_objects.go:ToGethBlock`**。最后区分逐笔转换与 `conversion.go:ConversionReport.merge` 的成本。只选一个方法；若合并非热点，不引入按字段缓存、全局表或绕开签名/根验证的捷径。 | `blockResult`、公开 `ToGethBlock` 和 adapter 完整块查询。`ethadapter.BenchmarkToGethTransaction`、`BenchmarkToGethBlock`，`memorybench.BenchmarkMemoryAdapter` 的 `BlockByHash` 与交付场景。分别报转换增量、`ConversionError` 归属、遗漏项去重与交付、最终对象和审计值。 | `ethadapter.TestDirectTransaction`、`TestDirectBlockTransactionUnionAndMandatoryContext`、`TestIndependentBlockConversionVerifiesAllContentCommitments`、`TestIndependentClientRestoresAdmittedUnclesWithoutSourceEvidence`、`TestIndependentAudit`。若触及共享报告合并，加 `TestSubscriptionMemoryFixedReportsDoNotGrowWithRows` 和桥接 race 组；转换失败不改核心结果。 |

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

每项交付写明：编号、输入/输出提交、方法与调用者、删掉的具体工作、保留理由、失败范围和释放点、实际命令及命中用例、等量工作证据、前后指标、失败/未覆盖项、结论和回退点。由执行者交付、主控独立验收；只读调查可并行，生产改动串行。

- **通过：** 反例和调用者均通过，业务前提、可交付结果、可见副作用和资源所有权符合上述边界。写法项能直接展示减少了什么阅读负担，且无可重复回退；性能项的主指标在两种运行次序下均可复现改善，其他关键指标和实际调用者无可重复恶化。局部收益只报局部。每个通过的实施步骤单独保存 Git 提交，下一步以该提交重建基线。
- **保留：** 有独立责任、热点未命中或收益不足，记录依据，撤去纯性能复杂度后进入下一编号。不做空提交。不因顺手发现相邻问题而扩大本次改动。
- **阻塞：** 反例失败、输入不等量、证据缺失或需要跨包改约定，停止依赖项。只撤回本编号引入的改动，保留已有工作；若已提交则单独反向提交。回到最早受影响阶段修复并重验，不降低输入、延长超时、放宽限额或改期望换通过。

最后用一个固定版本复核所有实际改动的调用链、互锁和受影响的 race 组，按现行 CI 入口完成组合验收。累计对照用 P00 与最终版本直接比较，不相加各步百分比。按[临时材料规则](../README.md)，本草案作为明确例外留存在 Git；除已版本化的协议隔离历史记录外，其余临时材料默认忽略，均不作为必要依赖。正式行为合同及必要回归资产仍由原包维护。
