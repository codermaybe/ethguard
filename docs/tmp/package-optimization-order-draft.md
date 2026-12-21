# EthGuard 包内优化：执行规则与顺序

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

## 当前起点与授权

**跨包阶段 S15 已完成本地 Linux 组合验收；P00 已接受。下一项是 P01 `eth_feeHistory` 的基线与只读审查。没有授权生产代码改动。** P01 之后的项目也只是候选顺序，不能据此自行扩展范围、改公共行为或启动下一阶段。

正式验收输入版本为 `84584dd7a1`（2026-12-20，Linux amd64）。该结论不覆盖之后的改动，也不等同发布许可。新会话开始时先记录当前 HEAD、Go 版本、平台和工作树状态；以当前实际代码和待审差异重建证据，不重用旧版结果冒充当前通过。历史 S00–S11 证据缺口不补造；未运行的 Windows、Anvil、真实 provider、长期 soak 和生产 RSS 不报告为已验证。

本文自身包含包内优化的范围、固定规则、步骤顺序和 P01 交接要求。按本文可开始 P01 调查与基线，不必先读其他设计文档；列出的 Go 源码、测试和基准是调查目标，不是需要服从的旧实现约束。若实际代码或证据暴露出涉及用户可见政策的未决分歧，停止在该分歧并交回决策，不把临时推断写成规则。

## 固定规则：什么可以改，什么不能顺手改

一个编号只处理一个包内的一个责任。编号是调查顺序，不是调用执行顺序，也不要求每项都产生代码修改或提交。只读调查可以并行；生产改动一次只做一项，前一项验收后才进入下一项。

包内可重排独立检查、合并同一责任内重复计算、改变内部表示、缩短不必要的失败路径。实现中的函数边界、遍历次数和旧有首错顺序不是业务契约。只要消费者能看到的事实保持不变，就不为复现旧检查顺序、错误文案或恰好先执行的循环额外做工作。

以下边界保持不变，除非用户对具体场景另行决策：

- **请求与保证：** 公开签名、方法注册、请求接受域、结果含义和完整性要求。一个输入违反多个独立约束时，可以先报告任一真实发现；只违反一条时，其既有请求/响应错误分类不能改变。不得悄悄扩大接受域、改成部分成功或改变错误的业务责任。
- **来源与裁决：** 本次成员、成员身份、投票分母、支持/停止条件、来源绑定和代表来源规则。失败、未调度、缺失、异议和内部故障是不同事实；不能伪造来源尝试、让多数掩盖已接收的内部错误，或用一个来源的材料为另一个来源补证。
- **执行与副作用：** 请求冻结、参考点和依赖取数前提、网络调用、重试、健康结算、可见事件、取消/截止、资源预算、订阅与关闭生命周期。没有前提不得发依赖请求；错误、失败或不完整的整批对象不得交付部分值。
- **内存与所有权：** 安全解析仍覆盖完整输入；所有新构造的输出满足自身检查；返回、捕获、审计和并发持有的数据保持约定的隔离。不能以绕过验证、减少输入、拉长期限或放宽资源预算取得表面收益。
- **推迟事项：** 不因包内优化恢复 S06 请求模型归属变更或 S12 两类 Strict 排名合并。只有出现具体场景、直接责任证据和可复核收益时，才作为独立决策重新提出。

改动须从“请求/输入 → 当前责任内的工作 → 直接消费者 → 最后使用点”说明。写法改动指出删掉的重复判断、嵌套或中间表示；性能改动指出实测命中的热点。相邻责任、跨包接口、方法政策、调度、资源上限和生命周期不随手并入。若这些因素实际必须变化，先停止并交代场景、保证、取舍及需要的决策。

## P01：FeeHistory 单方法基线与审查

### 授权范围

只调查 `internal/ethobject/feehistory` 对象处理，及其 `eth_feeHistory` 直接消费路径。先取得同版本基线、确认被测分支，再给出具体场景和改/留建议。**本阶段不得改生产代码或用新测试预先偏置结论；审查报告交用户后等待决定。** 若没有重复责任或可复现收益，建议保留现状并结束 P01。不得顺手进入 FeeHistory 方法政策、共享方法接口或其他 P 编号。

### 必须保留的实际保证

- 请求参数按方法合同验证：参数个数与形态正确，block count 为正，newest block 合法，reward percentile 是有限、非递减且在 `[0,100]` 的数组；`null` 和空数组都表示零个 percentile，但其线上形态不能被规范化时无故丢失。
- 响应必须包含可解释的 `oldestBlock` 与相符数组。`gasUsedRatio` 长度为请求 block count；`baseFeePerGas` 多一项；可选 blob 数组遵守各自长度关系；reward 行数与区块数相同，各行宽度等于请求 percentile 数。当前保证是完整请求窗口，不是“至少返回一部分也可接受”。
- 当前只认精确的官方字段名；大小写别名或未知字段不能覆盖、删除或替代官方 `reward`。缺失、null、数组、元素、精度、规范编码和未知字段仍受完整 JSON 安全边界约束。
- `eth_feeHistory` 的请求绑定、对象维度、完整 schema、同源参考绑定及最终编码是不同证据。非 pending 范围要绑定选定高度并沿同源父链验证；历史 base fee 与 `gasUsedRatio` 按精确十进制误差 `1e-12` 比较。头部不能证明 reward 或下一块预测值。
- `Normalize` 产生独立比较键，不代表请求绑定；对象 `Encode` 是独立对象入口；`ValidateForRequest` 只负责其公开对象层责任；生产 `processFeeHistory` 仍须满足完整方法与参考保证。不能为了减少步骤把比较键当作业务准入结果。
- 输入字节不被改写。失败不留下部分交付；生成字节与可变输入的所有权隔离。

这些保证不要求保留现有 helper、map、循环、错误首报顺序或重复遍历。只违反单条规则的请求/响应仍需得到相同分类；若同一输入同时违反多条独立规则，可以由任一真实检查先拒绝，不必维持历史优先级。

### 先读的实现和消费者

- 字段形态、对象维度和比较键：`internal/ethobject/feehistory/feehistory.go`、`encode.go`。
- 请求与 reward 绑定、规范结果和参考绑定：`internal/rpccall/methods/fee_history.go` 及 `internal/rpccall/methods/reference_binding.go`。
- 公开对象/方法消费者：对象包、`internal/rpccall/methods`、`internal/verification/facade`、`internal/verification/integration` 和 `internal/verification/memorybench`。

候选写法问题只在 `feeHistoryFields` 的六个精确字段查找、字段形态检查和收集处先提出假设；`PrepareResponseDocumentChecked` 的请求 count、reward width、维度和完整编码分别有不同责任。不能仅凭代码看起来重复就断定它们可合并，也不能仅凭旧测试名判定执行顺序必须不变。

### 必跑基线与命中证明

以下是从仓库根目录执行的 P01 入口。基线阶段只运行并记录，不改代码。环境、HEAD、夹具、完整命令和真实退出状态与结果一同报告；测试中实际覆盖到的测试名要能在输出找到，不能把空匹配、跳过或父级基准当作覆盖。

```sh
env GOMAXPROCS=2 GOGC=100 GOMEMLIMIT=off GOWORK=off go test -buildvcs=false -p=1 -parallel=1 -count=1 ./internal/ethobject/feehistory
env GOMAXPROCS=2 GOGC=100 GOMEMLIMIT=off GOWORK=off go test -buildvcs=false -p=1 -parallel=1 -count=1 -run '^TestFeeHistory' ./internal/rpccall/methods
env GOMAXPROCS=2 GOGC=100 GOMEMLIMIT=off GOWORK=off go test -buildvcs=false -p=1 -parallel=1 -count=1 -run '^TestTypedFeeHistoryTransportFixture$' ./internal/verification/facade
env GOMAXPROCS=2 GOGC=100 GOMEMLIMIT=off GOWORK=off go test -buildvcs=false -p=1 -parallel=1 -count=1 -run '^TestVerificationMethodScenarioFeeHistory$' ./internal/verification/integration
env GOMAXPROCS=2 GOGC=100 GOMEMLIMIT=off GOWORK=off go test -buildvcs=false -p=1 -parallel=1 -run '^$' -bench '^BenchmarkFeeHistoryCanonicalProcessing$/^blocks-(1|64)$' -benchmem -cpu=2 -count=2 -benchtime=250ms ./internal/rpccall/methods
env GOMAXPROCS=2 GOGC=100 GOMEMLIMIT=off GOWORK=off go test -buildvcs=false -p=1 -parallel=1 -run '^$' -bench '^BenchmarkFeeHistory(Admission|Encode)$/^blocks-(1|64)$' -benchmem -cpu=2 -count=2 -benchtime=250ms ./internal/ethobject/feehistory
ETHGUARD_MEMORYBENCH_FILTER='^Native/FeeHistory$' env GOMAXPROCS=2 GOGC=100 GOMEMLIMIT=off GOWORK=off go test -buildvcs=false -p=1 -parallel=1 -run '^$' -bench '^BenchmarkMemoryMethods$/^FeeHistory$' -benchmem -cpu=2 -count=2 -benchtime=250ms ./internal/verification/memorybench
```

对象包全测覆盖独立 Encode、Normalize、维度、安全及所有权用例。方法包 `^TestFeeHistory` 覆盖请求、准入、归一化、别名、精确小数、参考绑定和路径证据；门面和集成命令确认直接消费者。基准分别测完整方法 canonical processing、对象 admission/encoding 和真实三来源公开 FeeHistory 调用。它们工作范围不同，不能拿局部对象基准代替调用者，也不能把方法基准说成完整参考网络路径。

审查组合反例要分开描述：非法字段/行、count 错、reward 宽度错、别名、数组维度和 exact ratio 单项失败；再选取同时违反多项的输入，检查拒绝仍完整、错误类与责任正确、未发不该发的依赖请求。对旧测试 `TestPreparedFeeHistoryPreservesAdmissionOrder` 逐例判断：孤立约束仍须拒绝；只锁定多错误首报顺序的断言可随实现变化更新，不得借此删除安全、请求绑定、错误分类或无部分输出的断言。需要填补真实消费者缺口时才加最小确定性用例；不测试 helper 次数、源文本或单纯“不 panic”。

若未来用户批准生产改动：先保留当前版本 A 的完整命令输出，再只实施一个局部假设形成 B；同工具链、CPU、环境、请求/响应字节和调用次数下重跑上述相关测试与基准。最少按 `A → B → B → A` 顺序取得各版四份短基准，报告全部样本、中位数、范围、B/op、allocs/op 和 ns/op。独立拒绝输入单独计量。命中分支、工作量或运行顺序不同，或变化落入波动范围，不报告收益；不得累加不同项的百分比。该后续授权不包含跨包 API 或行为政策变化。

### P01 交付格式与停点

向用户提交：具体调用场景与需要的保证；当前每个调用者实际经过的步骤；候选重复工作是否在计时/分配数据中命中；孤立和组合反例；可读性、失败路径和性能取舍；保持现状或建议的一项最小改动；风险、未测范围与可回退点。**报告后停下等待决定，不实施候选改动、不开始 P02。**

## 候选后续顺序

下面各项尚未授权。只有当前阶段结论已交付且用户允许继续时才开始；每个阶段重新确认源码、直接消费者、命中分支和成本，允许无改动保留。

| 顺序 / 单一责任 | 可调查的具体问题 | 不得改变的边界 / 必需消费者证据 |
| --- | --- | --- |
| **P02** `internal/ethobject/receipt/binding.go:PrepareBlockDocumentChecked` | 每个回执行匹配请求时重复形成 hash 或 height 文本是否值得只做一次。 | 错行拒绝整批、不交付前缀；检查 `internal/rpccall/read`、client typed API 和通用 Call。必须命中 hash 与 height 分支才可分别报告收益。 |
| **P03** `internal/ethobject/receipt/view.go:validateView` | 单笔/批量路径的日志读取、字段检查、Bloom 计算和持有量是否有可读或可测重复。 | 保持交易/区块承诺、字段语义、完整准入和失败原子性；检查 receipt 查询、同步回执、content subscription，不重复认领 P02 收益。 |
| **P04** `internal/ethobject/log/binding.go` | `logBinding.checkFields` 的 hash 与范围分支能否减少重复判断/临时转换。 | 不改变整数组安全、过滤器绑定、原始 token、逐行要求和订阅证明；分别证明两分支及真实日志调用者。 |
| **P05** `internal/ethobject/transaction/inclusion.go:AdmitBlockConsensusBytes` | 完整块逐交易的 timestamp/index 格式化是否是命中且重复的工作。 | 保持十六进制 timestamp、十进制交易序号、拒绝原因、签名/链 ID/哈希校验和防御性副本；比较 1/100 笔对象路径及完整块消费者。 |
| **P06** `internal/ethobject/block/block.go:admitBlockCheckedCore` | 头、交易、叔块、提款的遍历、预分配与峰值持有是否有证据支持更清楚/更省的写法。 | 不跳过只消费证据的必要检查，不交付不完整块；检查 fullTx 与 header-only 分支、取消、叔块限制、订阅内容和真实公开路径。 |
| **P07** `internal/rpcschema/response/extensions.go:collectExtensions` | 排序、分组、写出是否有热点证据支持少做转换或复制。 | 保留完整字节比较、来源排序、路径和值语义、预算和返回所有权；区分零扩展、同值/异值、多来源和不合格来源。 |
| **P08** `internal/rpccall/adjudication/frozen_request.go:FrozenRequest.setParam` | 默认参数追加的 Clone/append 容量工作是否可减少。 | 不共享可变槽、不改变冻结、预算或回调次数；必须命中真实省略默认值的调用，不用显式参数基准证明追加分支。 |
| **P09** `internal/rpccall/read/round_seam.go:recordSlots` | 少量尝试或静默 recorder 是否避免了全成员 `Attempts` 预分配/事件构造。 | 保持尝试事实、截止和事件语义；分离安静/零尝试、少量尝试与真实整轮消费者。 |
| **P10** `internal/rpccall/sourcecapture/capture.go:Capture.Record` | 上限耗尽后的临时工作或重复计量是否实际存在。 | 保持并发快照、UTF-8、Raw/Fields 分开计费、拒绝/截断计数和捕获调用隔离；单测记录与快照以及真实交付消费者。 |
| **P11** `ethadapter/convert_objects.go:ToGethBlock` | 按笔转换与 `ConversionReport.merge` 的哪一项实际占用时间/分配。 | 单次只审一个热点；不加全局表/缓存，不绕过签名、根或内容验证，不改核心结果与遗漏项责任；对比直接转换及公开 adapter 完整路径。 |

## 每项的验收、保留与回退

1. **进入前：** 记录编号、当前 HEAD/差异、方法与调用者、唯一假设、代表成功路径、每条失败路径的真实消费者、适用预算和停止点。把源码、现有用例、基准与目标分支对应起来。先确认同版工作量，不用历史百分比推导当前收益。
2. **改动最小化：** 一次只实现一个假设。可在责任内重排检查；若必须改公开签名、请求接受域、跨包契约、资源/生命周期政策或来源规则，停止并交用户决策。失败路径不能吞错、兜底成功、扩大超时、换夹具或改预期来过测。
3. **行为验收：** 运行覆盖被改代码和每个直接消费者的窄测试；检查独立反例、组合反例、实际请求/调用次数、结果/错误分类、证据、截止、取消、释放和可变值所有权。只锁旧首错顺序或内部 helper 的断言可更新；消费者真实保证不可删除。只有出现未覆盖的真实风险边界才加新测试。
4. **性能验收：** A/B 使用同一输入和运行环境。成功、拒绝、小输入和大输入分开。确认计时确实经过候选分支且同等工作完成。局部基准只支持局部结论；调用者路径不能有可重复退化。波动、不等量输入、未命中分支或收益不足时保留原实现。
5. **结论：** 通过只写可复核的局部收益与实际覆盖；不值得改则明确记录责任分离、未命中或噪声依据并保留，无空提交。阻塞时停在最早失败阶段，只撤回本项自己的改动，保留他人/用户差异；有必要时对该项单独反向回退。不得改动 P00 输入来伪装基线。
6. **接续：** 把实际命令、版本、退出码、命中测试/分支、原始测量、失败和未覆盖范围交给用户。每个获准的生产项单独形成可回退边界后，下一项从实际通过版本重建基线；只有所有实际改动完成且用户要求组合验收时，才做一次组合检查。P00 的全仓结果不替代新代码的窄验证，包内验收也不等于发布放行。
