# 方法合同

状态：2026-12-05 按具体官方形态与原始未知字段合同更新，本轮全链验收状态见路线图。本文维护跨方法保证、门槛和接受域，历史实测保持其原日期。

## 1. 权威来源与职责

方法声明位于 `internal/rpccall/methods` 各自文件；`spec_inventory.go` 的工厂直接产生新鲜 `ReadPlan`，Specs／Catalog 从同一清单投影；Runtime 装配时验证名称唯一、声明组合、引擎与工作量。PlanFor 只实例化按名命中的工厂，不建立第二张计划表。独立 ExecutePlan 仍在发网前验证外来计划、方法匹配、动态限额与能力。[method-rules.md](method-rules.md)是自动生成的装配索引，不手改。模块与执行流程由 [拓扑](codebase-topology.md)拥有；字段来源与生成由 [生成合同](wire-codegen.md)拥有；Value 和材料交付由 [返回值合同](return-value-design.md)拥有。

每个方法说明它返回什么事实、参考什么状态、比较和保护什么、失败如何表达，以及成本和未证明范围。schema requiredness、方法绑定、算法承诺和多源信任是不同职责；不能用其中一项通过推导其他项完成。

### 具体响应形态与官方语义检查

固定 execution-apis 与审核后的勘误是唯一规则源。生成器为每种具体 JSON 形态保留完整 required、nullable、值约束和分支条件；官方字段只包含公共声明与当前成功分支。数组中的每个元素独立选形态，不以全分支字段名并集代替。

处理顺序是保真接收与全 JSON 安全检查、原始官方形态校验、方法绑定和协议检查、规范编码、正式裁决、分通道交付。合法 Address/HexByte 表示只在分支选择和校验成功后规范化。错误大小写 key 不覆盖官方 key，非法 hex/QUANTITY 不修复，非 nullable null 不删除，必需字段不推导。

公开生成构造器对封闭对象保持严格。provider 投影允许未知成员存在，但不放宽任何官方约束；未知 value 内部只做统一 JSON 安全检查。最终 Extensions 只接收成功官方支持源的未知 key 和完整原字节，不作叶级解释或额外投票。SourceEvidence 独立按需保留原始材料。完整规则见 [响应聚合合同](response-aggregation.md)。

## 2. 固定成员与裁定门槛

SDK 构造时固定成员与 Corroboration 值配置；每次 invocation 在请求前将成员身份与规则副本冻结到 Basis。业务 Strict 与 CanonicalStrict 使用 `Q = max(H, floor(N/2)+1)`；默认 H=2。N 是完整冻结 Basis，每个失败、gated、不可准入或未尝试成员仍占一个槽位。N<=0 的历史阈值为 1，实际以无有效响应失败；单一支持者最高 Selected，Corroborated 至少需要两个支持源。Unanimity 在同一 Q 上另要求所有 admissible 答案一致。

直接引擎／reference 消费的 raw Strict 保留其构造合同：未指定 quorum 时要求所有有效回答一致，显式选项按对应规则执行；CallRevert 的直接构造语义也保留。生产读取编排器（`rpccall/read`） 不再提供无配置执行分支，canonical 只接收明确 Corroboration 规则。Forwarded 的 H=0，仍执行适用方法检查；有正式官方形态且通过校验的所选来源可交付未知字段，不进行跨源裁决，不提升状态或保证。Median／Local 不套 Strict 成功公式，保持 Selected；eth_call revert 不因字段观察获得额外 agreement。此次固定配置取代旧共享可变容器，见决策 0074。

reference 建立有自己的候选与确认算法，见 [reference 合同](reference-freshness-policy.md)；公式相似不授权合并。健康、freshness 和来源超时不能换成员、改票权、降门槛或自动退回 Forwarded。代表源是捕获成员顺序的第一个支持者，不能靠代表源原文补回未保护内容。

`Corroborated` 只表示 provider-backed cross-source evidence，不是 Ethereum consensus、canonical chain 或 cryptographic finality。合法 dissent、null、弃权、畸形回答与传输失败分别记录。

响应模型迁移采用结构化`Adjudication`记录固定Basis、Required、候选组及Reason。没有候选、仅一组候选但支持不足、确有多个候选且未被接受，分别为NoCandidate、InsufficientSupport和ConflictingCandidates；接受的多数仍可伴随少数异值。typed保证未达成另记GuaranteeNotMet，不把全部未成功路径统称Conflict。协议合法的null与错误回答仍是实际回答，其方法含义由方法owner判断；缺失或非法信封不能成为方法候选。

写入先保留各来源报告的hash或协议拒绝，再按冻结成员与传播门槛裁定，并校验报告hash是否绑定本地提交交易。SubmittedHash记录本地事实，Hash记录领先报告值，HashMismatch不冒充候选之间的冲突。Forwarded写入明确Required=1；未访问成员留在Sources中，不伪造连接失败。本段为已接受的迁移合同，最终实现验收状态见路线图。

## 3. 方法族与保证范围

| 方法族 | 保护与比较依据 | 明确未证明／例外 |
| --- | --- | --- |
| `eth_chainId`、`net_version` | 无块参考的身份事实，分别使用 hex quantity 与非负 decimal；net ID 不与 chain ID 互换 | 身份预检与单次裁决独立；`net_version` 允许零，直接执行严格生成结果根，拒绝加号、负值与冗余前导零 |
| balance／nonce／code／storage | 调用内共同参考上的数量或 DATA；storage word 为 32 字节 | 一致响应不等于验证 state trie proof；tag 与 pending 按专属矩阵 |
| 完整 block（`fullTx=true`） | Header 自哈希、请求身份、完整有序交易 trie root、适用的 withdrawals root、完整 uncle 头承诺；完整官方规范对象字节作为比较键，保留并比较size与内嵌交易上下文／from声明 | 不重执行 EVM，不证明 canonical chain／finality；头中的根值受承诺不等于加载并验证其全部对应内容 |
| header-only／`fullTx=false` block | 内部 reference 采用独立 Header 合同；注册 fullTx=false block 要求完整 Block 形态；完整 Header 核对原声明hash与自算hash，typed查询另绑定请求hash／高度 | 不外推完整body trie／withdrawals／uncle载荷承诺；纯Header不强制EmptyUncleHash，历史PoW非空uncle root合法 |
| 独立 transaction | 原始响应直接执行当前具体 query 形态的 required／nullable／分支约束及 payload hash、签名／声明一致性；by-block/index 另绑定上下文并拒绝 pending 对象；官方字段和 presence 完整比较 | 不恢复 sender，不证明 inclusion 或 blockHash／height 关系；pending 的必需时间戳不再派生；见下文具体形态合同 |
| transaction receipt／block receipts | 官方 receipt 形态的 required／nullable／byte 校验，来源提供的字段经规范编码比较；请求 tx／block 绑定，日志非零 hash 的父子一致性，logsBloom 与日志内容一致 | 不证明收据集合完整、receipt trie inclusion、from 的 sender recovery 或链上执行正确；完整日志要求与零 hash 容忍仍是项目接受政策，不能误写为完整官方输入域；见决策 0068 |
| `eth_getLogs` | 非 null 日志数组，要求完整日志字段，绑定请求 blockHash 或高度范围 | 不是 logs inclusion proof；当前并未核对全部 address/topics filter；只支持 logs 分支而非 pinned schema 的 hash-array 分支 |
| `eth_feeHistory` | 规范数量与 ratio，数组之间的长度关系，响应长度等于请求 count，reward 行宽等于请求 percentile 数（请求感知准入绑定，2026-11-15 起） | 官方允许返回 supported 子区间；高精度 ratio gate 也是项目限制。两项问题均待调整，不在本文认可为更强安全保证 |
| `eth_createAccessList` | accessList 元素的地址／storageKeys 与规范对象比较 | 强制 accessList 比官方顶层 required 更窄；不执行或证明建议集合正确 |
| `eth_simulateV1` | 生成 payload／selector 在 reference 前检查并固定；开放输入保留，封闭对象／字典拒绝非法成员；规范模拟结果按同一参考比较。比较与受保护值都经官方生成模型往返：pinned bundle 未声明的内层 `error.data`（如 revert reason 字节）不参与比较，也不进受保护值——内层失败的佐证只覆盖官方声明的 code/message | 模拟块与日志是合成结果，不证明链上执行或真实 inclusion；合法请求仍可能返回顶层错误，类型生成不能替代完整模拟语义及 provider 证据；未声明的内层错误扩展成员只经 Extensions／raw 通道交付（`TestSimulateV1InnerCallFailureRemainsAResult` 钉住），两个内层 revert 字节不同的源仍可聚成一簇 |
| `eth_call` | 共同执行参考，execution／data 两维裁决，未佐证 data 只删不补 | provider code/message 只是 `Decision.Revert` 上下文，不进受保护 Value；详见返回值合同 |
| gas price／priority fee／estimate | 既有 lower-median 选择及 spread 证据 | 上限 Selected；同值不升级 Corroborated |
| peer count／syncing／listening | 来源本地观测；适用顶层形状准入与 typed projection；SyncProgress 使用官方生成的三个 optional 字段，geth 额外计数由附属及原始来源证据交付 | 上限 Selected；syncing 规范结果执行生成 schema 检查，保留 optional presence；缺失计数不成为同步已完成的独立证明 |
| 写入 | 冻结原始字节，先本地解码与签名恢复检查，再广播并按relative-trust响应分类；非法签名在业务网络前拒绝 | 不签名、替换、自动重试或管理交易生命周期；不是读取 quorum |
| 未注册／显式 unsupported | 按 catalog 和公开入口规则处理 | “未知方法曾可 Forward”不代表当前已注册只读 `Call` 会绕过 allow-list；不能以未知转发补齐兼容缺口 |

实现入口为 `internal/ethobject/{block,transaction,receipt,log,feehistory,accesslist}` 与 `internal/rpccall/methods`。表中的“未证明”不是待实现承诺；需要增加保证须独立评审。

### TransactionSender 的派生保证（2026-11-23，已验收）

root/view复用同一个私有执行：先校验调用方生成Transaction及签名payload hash，再校验blockHash；每次按block/index发起新读取，返回交易须绑定该位置及输入payload hash。返回的是该次读取保护的官方`from`声明，不从输入对象的from或隐藏缓存取值，也不执行sender recovery或inclusion证明。输入对象保持不变。

官方from与其余交易字段共同比较：相同签名payload仅from不同仍构成合法异值，不能合并为一致或作为畸形来源处罚；多数来源共同声明的合法from即使不同于本地可恢复signer，仍按现行provider-backed合同交付。前者不返回sender，主聚合失败清Value并保留候选/来源；读取成功后输入hash不匹配则返回Malformed并保留该读取已形成的Decision。root直接结果和view capture保持同一完成事实。

生产实现保留。`TestTransactionSenderFromOnlyConflictAcrossTransports`与`TestTransactionSenderDeliversReportedSenderAcrossTransports`补齐混合HTTP/raw WSS及root/view反例；既有输入、canonical副本、hash/missing-from、null和错误证据一起通过11个定向顶层测试及主控独立race。真实provider及更强身份证明不在本次验收范围。

### Header 查询的独立验收（2026-11-23）

`HeaderByHash`／`HeaderByNumber`的root/view共享执行，使用block读取计划及`fullTx=false`，完整Header经共享内核核对原声明hash、自算hash及官方生成约束，再绑定显式请求hash或高度。Header不承诺完整body、交易/收据集合或链上finality；reference使用的窄number/hash不能替代完整Header。

默认preset下，nil/latest/safe/finalized先建立本调用相应reference，再按所得hash读取；显式hash/高度不额外建立移动reference，earliest为0，pending本地拒绝。finalized preset的default/latest例外由reference合同单列，不将默认preset的tag反例推广为所有配置同义。

reference建立失败不发送业务请求，保留失败Reference；业务读取失败保留先前成功Reference，reference支持者不进入业务支持表。root直接结果、view capture与最终错误一致。生产实现保留；`TestTypedHeaderMovingTagsPinHashAndCaptureReference`与`TestTypedHeaderFailuresKeepReferenceAndCapture`补齐8个标签/切面及4个失败阶段/切面反例，连同既有header-only/pending及混合传输检查共5项定向普通/race通过；共享Header内核/typed另6项普通检查通过。

### Anchor 三入口的独立验收（2026-11-23）

`AnchorBlockHash`／`AnchorBlockHashForTag`／`AnchorBlockHeight` 已完成专项验收，运行实现保留。它们仅在 Client 提供独立 reference 查询，成功值来自本次建立，来源与支持证据只归 `Decision.Reference`，顶层不伪造业务 Value；部分失败证据和最终错误仍交付。2026-11-23 的验收覆盖 26 项普通测试和 25 项 race 测试。当前独立 Anchor 的来源支持门槛和 tag 语义见 [reference 合同](reference-freshness-policy.md#request-semantics)。

### 广播后的同步收据观察

2026-11-21方法级验收完成：四入口的输入、传播接受、请求绑定、收据观察、终止、capture及预算逐项核对；复用已有实现并通过26个定向顶层测试。没有新增生产行为，框架验收与此次方法完成判断分别记录。

`SendRawTransactionSync`／`SendTransactionSync` 的 root/view 共用一次广播和后续 receipt read。只有 `WriteAccepted`、非空获胜 hash 且与本地签名交易 hash 一致时才查询 receipt。未接受的广播由 `WriteUnconfirmed` 和 `Adjudication.Reason` 表达；协议拒绝、支持不足、实际分歧、foreign hash 或广播错误均不进入轮询。typed 交易编码一次，receipt 查询绑定已接受的 hash，等待过程不重放广播。

NotFound、Conflict、InsufficientSupport 和 GuaranteeNotMet 均允许继续观察，其他 receipt 执行错误立即返回。显式正 timeout 只约束广播后的等待；nil／zero 使用当前 20 秒默认，父 context 可更早结束。入口先拒绝已生效的调用取消或关闭，再检查无需用户回调的静态输入；负 timeout、nil／typed-nil 交易在编码、广播和轮询前拒绝。timeout 在用户编码前固定为本次调用的标量；typed 交易取得相应车道许可后仅编码一次、检查长度并取得唯一快照，编码期间关闭不等待该 unary 调用持有的许可。成功交付请求绑定的 provider-backed receipt，不证明 inclusion、finality 或 reorg safety。

`CallResult.WriteDecision` 保留原广播，`ReceiptWait.LastAttempt` 和 `LastObservation` 分别保留最后尝试与最近形成的方法观察，各有自己的序号、Decision 和错误。最后尝试被中断时，不能覆盖此前的有效观察或沿用其票数；最终 timeout 只表达等待终止，不包装历史 NotFound 或 Conflict。默认保留量相对轮询次数有界，不能据两个位置推断连续缺失、持续冲突或完整历史。字段、观察形成条件及 capture 所有权见 [返回值合同](return-value-design.md#同步写入的结果与诊断)。

## 4. 请求参考、pending 与错误

- latest／safe／finalized在调用内按原请求语义建立共同reference，不隐式改换标签；见[reference合同](reference-freshness-policy.md)。不跨调用缓存，建立失败不切换level。显式hash／高度不换块，EIP-1898的presence与逐方法规则见[引用矩阵](moving-tag-matrix.md)。
- 参考推导只读取一次受控快照后的 JSON 语义，不依赖调用方的 Go 动态类型。`eth_createAccessList`／`eth_estimateGas` 的可选参考缺失或为 null 时物化 latest；显式 pending、hash／高度和 EIP-1898 不降格为默认值。请求与响应的完整阶段及 raw／admitted 边界见[JSON 执行合同](codebase-topology.md#json-阶段与信任边界)。
- 请求错误在 reference 和业务 fan-out 前拒绝。reference 失败保留已形成的诊断，不发业务请求。
- 日志 filter 必须在冻结后为 JSON 对象；数值范围的工作量与范围校验共用数量语法，保留 `0X` 和前导零，并检查包含端点的跨度及依赖乘法溢出。已有非空 tag 的接受域不在这一步收紧。FeeHistory 的 count 使用精确 uint64 解析，hex prefix 仍只接受 `0x`，`0x+1` 是调用输入错误；percentiles 的 null／空数组均表示零列，但 wire 表示保持不同。独立 FeeHistory processor 仍完整检查请求参数，并在同一次校验中取得 reward 列数。
- pending-local 不建立 moving reference。它可以收集多个成员，但选取第一个可用本地观察，Selected 封顶；Support 恰为所选来源，Participants 仍表达实际冻结成员。
- typed pending block/header、pending logs 和 block receipts 的拒绝与普通 pending 状态读取分别维护，不概括成全支持或全拒绝。
- pending-local 与显式 Forwarded `eth_call` 的 raw Value 可保留 provider revert 信封；Corroborated mined 路线只交付受保护 data。typed 边界按同一错误语义投影为 `RevertError`，保留所属 Decision 的状态；差异不能被写成所有 raw 路线完全相同。
- 单源响应的 malformed／请求绑定失败／无法规范编码不贡献支持，保留故障及分母；标准方法能力错误、合法异见和调用者取消不能一律归为 provider 不规范。
- 库内响应交接违反约定，不等同于上游返回非法正文。即使主请求通信成功、错误直到同源绑定时才暴露，该来源也不增加成功或失败计数。已观察到的内部故障不能被其余来源的多数掩盖；同一次交接还包含调用方取消时，保留内部故障和调用截止各自的原因，不将两者合并归咎于来源。
- 聚合读取在没有可用回答时，由 resolver 统一返回 `ErrNoValidResponse`，不因 Strict／Median／Local／pending／Forwarded 或 checked／canonical 执行路径改变。malformed、协议错误、通信失败及来源能力错误只保留在逐源原始事实、`Faults` 和 `SourceFaults` 中；它们不能被提升为 collection failure，也不能让单个来源改写多源终局。调用取消、collection 失败、内部错误及本地资源拒绝仍遵循各自的终止优先级。固定分母和来源观察始终保留。聚合完成后的 typed 投影范围错误，以及独立直接解码器的 malformed 错误，继续按各自的 `ErrMalformedResponse` 合同返回，不改写已经形成的选择事实。
- 公开 Call 本地拒绝未知、写入与显式不支持的方法；已注册方法在单上游模式仍按自身引擎处理并交付 Forwarded，不扩张公开 allow-list。主聚合失败由读取裁决清空公开 Decision.Value；后置 GuaranteeNotMet 保留已经形成的 Status／Value，typed／派生绑定失败同样保留已经形成的聚合事实，业务返回值和最终错误仍表达失败。corroborated null／revert 的业务映射按返回值合同区分。

## 5. 独立交易的具体形态与对象合同

适用 `eth_getTransactionByHash` 与 `eth_getTransactionByBlockHashAndIndex`。按原始字段选择唯一成功 type 分支，公共字段和该分支字段共同进入官方比较值。type=0x2 携带 maxFeePerBlobGas 时，该 key 属于未知成员；type=0x3 中它是官方字段，必须完整校验。不能把开放分支未约束的其他分支字段回填进官方结果。

query 模型与 BlockTransaction 各有自己的 inclusion 合同。by-hash 的 pending 响应仍须提供必需的 blockTimestamp（允许的 null 与缺失不同），不从其他字段合成。by-block/index 保持 mined-only。内嵌交易采用已经验证的类型值与显式 inclusion 上下文转换，不通过逐交易 JSON 编码／再解析实现转换。

`Candidate` 在单源处理期间复用已检查的类型值；payload hash、签名形态、protected legacy chainId、from 语法、包含上下文和请求绑定继续检查。不做 sender recovery 或 inclusion proof，不按 hash 跨调用缓存。未知 typed payload 无法验证时拒绝，不能因 raw 相同获得已验证交易保证。

by-hash 的所有成功路径（包括 pending 和 Forwarded）均由方法准入绑定请求 hash；by-block/index 的非 null 成功值由方法准入保证 mined、签名载荷自洽及请求 blockHash/index 绑定。typed 交付只构造交易对象，不复制请求上下文或重复绑定；ByHash 在消费处读取 pending，Sender 才读取远端 hash/from，并保留远端 hash 与调用方本地已校验签名 payload hash 的比较。这不证明 transaction trie inclusion、sender recovery 或 blockNumber 对应所请求 blockHash。

官方 type 0–4 向量、跨分支未知字段、required／nullable、原始字节、绑定、来源资格和类型转换字段完整性分别验证。历史 Anvil 生命周期证据保持原日期，不等于本轮运行真实 provider 或链。

## 6. 逐对象实现与独立限制

| 对象 | 当前实现与边界 |
| --- | --- |
| FeeHistory | `PrepareResponse` 保留一次已检查模型完成 request count/reward 绑定与规范编码；严格精确 key，不删除 optional null。ratio 精度 gate 与要求完整请求 count 仍是独立的项目限制。 |
| AccessList | 生成结果根检查完整形态，方法额外要求 accessList；不折合 error/gasUsed null，不解释未知成员。 |
| Log | 完整原始官方形态先于请求绑定；合法 typed 值服务绑定和编码。精确 blockTimestamp 受 schema 约束，错误大小写 key 为未知成员。 |
| Receipt | 单项与批量共享检查过的类型值，批量 typed 消费不再先重编码整数组再反序列化。bloom、日志父子关系与请求绑定保留。 |
| net_version | 只接收规范非负十进制并允许零；typed 范围与身份语义单独负责，不与 ChainID 混同。 |
| Syncing | schema 校验之外，方法只接受 false 或完整进度对象；true 不表示有效进度。 |

性能结果须同时说明累计分配、峰值和端到端延迟，不以生成类型替代性能验收。公网 provider、真实 Windows pipe、长 fuzz 和生产系数标定仍按各自计划执行。

## 7. 验证入口

`eth_call` 的 execution／data 边界由 [`TestNormalizeCallOutcomeSeparatesRevertDataStates`](../../internal/rpccall/methods/eth_call_revert_test.go) 等回归验证：revert data 的缺失、null、空 DATA 与具体字节不得在没有规则依据时折合，provider 错误 message 不进入受保护 data。

完整 block 的合法空 uncle 集合与外块绑定拒绝由 [`TestEmptyBlockUnclesAreLegalAndForeignBlockIsRejected`](../../internal/rpccall/methods/content_compat_test.go) 验证。reference 的失败不触发业务 fan-out、每次调用重新建立及失败证据交付，分别由 [`TestReferenceAnchorFailureKeepsPrepareErrorAndSkipsBusinessFanout`](../../internal/verification/integration/reference_freshness_test.go)、[`TestReferenceEstablishedFreshPerCall`](../../internal/verification/integration/reference_freshness_test.go) 和 [`TestReferenceFailureEvidenceIsUnknownWithObservedAt`](../../internal/verification/integration/reference_freshness_test.go) 验证；这些测试引用说明合同落点，不表示本次文档更新重跑了对应运行场景。
