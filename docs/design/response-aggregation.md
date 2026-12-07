# 官方具体响应形态与原始附加字段

状态：设计合同于2026-12-05冻结，2026-12-06完成实现与本地验收。实现基线为 `9896c8e1`，最初完整设计提交为 `1959b987`。最终冻结树的全仓普通、包内race及跨包race均单次通过，132个独立进程与66组输入/官方输出配对通过。具体收益、回退及边界见[本轮验收报告](../benchmarks/response-aggregation-2026-12-06/README.md)。本地保存，无推送或发布。

本文负责官方响应形态、未知字段归属与交付、处理表示及资源边界。工作集账本由[内存保护合同](client-memory-budget.md)负责；对象签名、承诺、请求绑定与方法门槛由[方法合同](method-contracts.md)负责；生成输入与勘误由[类型生成合同](wire-codegen.md)负责。相关活动文档已同步，历史验收记录保留当时语境。

2026-12-07 完整 Block 准入完成生成规范 writer、安全视图逐笔 typed bridge 与独占正文移交试点；五资产新鲜度和定向消费者／race 检查通过。两类约 5 MiB 官方正文观察到分配与采样工作集改善，但大未知字段及最终 typed 尾部并非一致改善，不扩围、不调预算系数。当前实现范围与测量局限见[Block 流水线验收](../benchmarks/schema-gen-response-pipeline-2026-12-07/README.md)，不以本轮定向门禁替代下文历史全仓验收的范围。

## 0. 实现与验收状态（2026-12-06）

本轮由主控负责规划、静审、文档和串行验收，两名执行者负责互斥范围的实现与测试修复。正式合同与验收证据保存在仓库中，不依赖临时handoff；按用户授权本地保存，不推送。

设计理由已经确定：官方响应具有固定约束，按实际成功形态生成完整规则；外部字段没有统一语义，递归展开为map或逐叶适配会扩大内存和业务复杂度。因此只解释官方形态，对第一个未知key的整个value做原字节交付。用户只消费最终产物，不负责内部投票、存储或释放。完整规则以第1–10节为准，其他合同按文首链接分工。

暂停时的两个实现缺口已补齐，并有独立红例与最终回归证据：

1. 已注册官方结果的Forwarded路线在完整形态与方法检查成功后交付所选来源的原始未知字段，状态仍为Forwarded；选择、早停与候选共享政策保留。未注册形态不建立Extensions。`TestForwardedMemberSlotDeliversItsOwnExtensions`与公开路线回归覆盖该行为。
2. read的`projectPhase`先清空resolver自带的`Decision.Extensions`，再根据实际完成且最终Supported的合格来源样本构建输出。失败、未注册形态、没有合格样本及处理许可失败都不能沿用注入数据；`TestResolverExtensionsCannotBypassFinalSourceQualification`覆盖这些出口。

独立验收另修复成功DATA严格解码误用于revert信封的回归，保留原错误数据接受域与DataRaw。首轮测量发现typed嵌套union重复完整验证和物化大DATA，随后增加仅定位唯一候选的生成Route，严格分支构造仍保留；旧源分配红例、新源绿例、语义及独立所有权检查通过。外圈合成fixture按规范修正，历史provider原文未改。

最终全仓普通与两种coverage的全仓race各12,293个通过事件、7个skip；默认/Anvil lint、vet/build、四资产新鲜度、specsync隔离候选、模块/依赖及Windows交叉检查通过。首轮曾有跨包race订阅包900秒超时并补验；最终新一轮使用1800秒包限时完整通过，原失败和补验仍保留。生成完成后的最终门禁与测量统一使用1858份冻结输入，摘要`039e254b6a28d3e7b6b5c754d141f5a923129b46221ac8a7fa3ea22415c5d468`，期间无漂移；最终文档另有逐文件证明。

## 1. 已采纳的决策

1. 聚合结果只有官方结果与未知字段。L2 常用字段、供应商特有字段均不获得第三种官方身份；不做逐供应商适配。
2. 官方字段由当前响应实际成功匹配的具体 schema 形态决定，包括公共声明和有效分支声明。不能使用所有交易分支字段的并集。
3. 官方字段精确匹配 JSON 解码后的成员名。非规范别名不替代、不覆盖规范字段；缺失规范必需字段时，该来源不能通过官方验证。
4. 只交付正式官方裁决成功后、实际支持被交付官方结果的来源所携带的未知字段。败者、无效来源和未观察来源均不能贡献附加字段。
5. 未知成员以 key 为处理终点，其完整 value 是不透明的原始 JSON。内部对象、数组、数值或供应商含义不参与业务解释。
6. 未知字段不再投票，不要求多数。相同路径和相同原始 value 合并来源；不同原始 value 分别交付。
7. 保留官方裁决的现有早停和观察截止点。保证范围是截止时已经观察且获得交付资格的来源，不保证某个指定来源的字段稳定出现。
8. 声明的接收及结构上限内完整保留可交付未知字段。删除旧 64 条字段、16 KiB 单值、64 KiB 每源的截断合同，不设置隐藏的扩展省略规则。
9. 整份 JSON 的语法、重复键及资源检查仍成立。资源拒绝不缩减冻结来源数 N 和门槛 Q。
10. 生产读取退出全字段投票、叶级冲突裁决及 fullCoreDiagnostics 模式。显式原始审计捕获保持独立，不参与未知字段交付。

没有向后兼容要求。上述规则是有意的业务合同迁移，不应伪装成仅改变分配方式的等价重构。

## 2. 唯一术语与所有者

| 概念 | 含义 | 所有者 |
| --- | --- | --- |
| 有效 schema | 固定 execution-apis 来源加已审阅的 schema 勘误 | rpcschema 构建与生成 |
| 响应形态 | 某个具体有效分支的完整字段、必需性、可空性、数组元素及值约束 | 同一个生成器的中间模型与产物 |
| 官方结果 / Core | 通过该具体形态和方法验证、用于官方裁决的值 | ethobject 与方法 processor；adjudication 裁决 |
| 未知字段 / Extension | 当前具体形态未声明的成员，其 value 按原始字节保留 | 来源处理阶段提取；read 按最终来源资格交付 |
| 来源资格 | 正式裁决给出的最终支持关系 | resolver 的 Outcome；不由字段集合自行推断 |
| 官方候选 | 官方比较值及其独立来源事实 | 现有 CanonicalResult、CandidateTable、memberSlot |
| 原始审计材料 | 显式启用、独立预算的来源响应记录 | sourcecapture.Capture；不等于 Extensions |
| 工作集 | 库内部处理和交付重叠所需的保守额度 | 现有 Workset 与同一 runtime 账本 |

不再为同一未知字段增加 accepted、residual、conflict 等证据等级。不增加平行的 FieldAggregation 交付容器、来源身份体系、公开租约或 Release 要求。

## 3. 官方具体形态

### 3.1 固定输入与分支

本次固定的 upstream 版本为 981aa66d79364be8322a9c358aaf0a571cca0873，来自 internal/rpcschema/spec/VERSION。既有已审阅勘误继续显式记录；不能把有效 schema 说成未经修订的 upstream 原文。此次不升级官方版本。

生成器必须保留组合语义并编译具体响应形态：

- 普通对象：它自己的 properties、required、nullable 和字段约束。
- 公共对象加 oneOf：公共声明与唯一成功分支共同决定本次形态；零个或多个分支成功仍是校验失败。
- anyOf：保留至少一个分支成功的语义及既有 typed 表示选择规则。生成期必须证明可能同时成功的分支在重叠输入上的官方成员归属一致，否则拒绝生成；不能在运行时任选一个边界或合并全部分支字段。当前结果的此类重叠是 transactions 的 hash 数组和对象数组同时接受空数组，空数组没有成员归属差异。
- allOf：当前生成器不支持，固定结果 schema 也未使用；遇到时明确拒绝生成。未来支持时必须实现完整合取约束，不能以字段名称并集替代。
- 数组：每个元素独立选择其适用形态；方法级一次选择不能替代逐元素验证。
- null：只有 schema 明确允许的 null 才成立；null、字段缺失、空对象和空数组保持不同状态。

当前结果 schema 中不存在必须动态解释的字典或自由对象；请求中的 StateOverrides、AccountStorage 及开放请求对象仍需要原有能力。未来官方 schema 引入新的结果形态时，生成器必须显式支持或拒绝生成，不能自动退化为完整 map 树或静默丢字段。

输入对象的成员顺序不构成形态条件。官方字段、未知字段和用于选择分支的 type 可以任意交错，type 也可以最后出现；不能假设供应商先返回官方字段或先给出分支标识。对相同成员和值，仅重排外层对象成员不得改变官方验证、分支选择、Core 或未知字段归属。未知 value 内部的成员顺序仍属于原始字节身份，按第4节处理；这与外层读取不依赖顺序是两个不同约束。

### 3.2 交易分支迁移示例

对 eth_getTransactionByHash 的 type=0x2 响应：

- hash、from、blockHash、blockNumber、blockTimestamp、transactionIndex 等公共字段，加当前 0x2 分支声明的交易字段，构成官方形态。
- maxFeePerBlobGas 和 blobVersionedHashes 仅在其他交易分支中有定义，在此对象中归入未知字段。
- 不因为这两个 key 在其他官方分支出现过，就把它们补回当前 Core；也不擅自套用其他分支的值约束。
- 对 type=0x3，它们重新属于当前形态，必须通过该形态的必需性和值约束。

例如三个来源的 0x2 官方字段完全相同，额外 maxFeePerBlobGas 分别为缺失、字符串和对象：它们应能形成相同官方候选。只有实际观察且通过最终裁决的来源才交付各自未知值，额外值差异不拆散官方投票。

这有意取代 transaction/encode.go 的全分支白名单回填和 encode_merge_contract_test.go 中保护该行为的旧用例。

### 3.3 严格输入与合法表示

| 输入情况 | 目标行为 |
| --- | --- |
| 正确 key 与大小写错误 key 同时存在 | 正确 key 决定官方值；错误 key 是未知字段，不能覆盖正确值 |
| 只有错误大小写 key，缺失必需的正确 key | 官方字段缺失，拒绝来源 |
| Address 的合法混合大小写十六进制字符 | 按 schema 接受；验证后可统一为小写表示 |
| 不被字段 pattern 允许的 0X、大写 hex 字符、QUANTITY 前导零 | 拒绝，不在验证前修复 |
| HexByte 的 0x00、0x01 | 当前 schema 合法；验证后采用既有短表示 |
| DATA 的合法前导零 | 保留内容，不按 QUANTITY 处理 |
| 合法 JSON 字符串转义 | 解码后按该字段约束检查；不是需要拒绝的兼容输入 |
| 非 nullable 字段收到 null | 拒绝，不改成遗漏、false、零值或其他默认值 |
| schema 允许显式 null | 按原有 nullable 语义处理 |
| 缺失必需字段 | 拒绝，不根据其他字段推导或补齐 |

严格化涵盖对象入口、标量方法、直接 raw typed 解码和相关订阅消费者，防止查询路径严格而旁路入口仍修复非规范响应。调用方输入的合法构造便利、协议数学验证和签名/trie/bloom/请求绑定不是供应商响应修复，不一并删除。

具体删除行为包括大小写字段别名、校验前 hex Fold、peer quantity 前导零修复、legacy decimal 修复、optional null 删除及缺失 blockTimestamp 推导。保留有效 schema 允许的 Address 和 HexByte 规范表示变化。不得通过修改官方 schema 来迎合旧测试样本。

分支匹配始终使用原始解码字符串；只有选中并完整验证具体形态后才能进行该形态允许的规范化。不能用 Address/HexByte 的规范化制造新的 oneOf 匹配；生成器原有 keepStrings 语义应以这一不变量验收。

## 4. 未知字段的交付合同

### 4.1 边界与字节身份

沿当前官方形态访问对象/数组，在第一个未知成员处记录其整个 value，不再为它的子成员建立扩展路径。

例如官方交易对象中的 vendor={"a":1,"b":2} 只产生一条 /vendor 记录；它不产生 /vendor/a 和 /vendor/b。官方数组中的未知成员可以使用 /transactions/0/vendor 这样的 JSON Pointer，数组位置只用于归属定位。

Path 按解码后的成员名生成并遵守 JSON Pointer 转义；同名 key 的不同 JSON 转义拼写不构成新的 key。Value 保存原 value token：保留容器内部空白、成员顺序、字符串转义和数字拼写，不包含冒号与 token 之间、token 与逗号之间的外围空白。

去重身份为 Path 加完整原始 Value。实现可按 Path、长度、摘要选桶，必须用完整字节确认身份；hash 碰撞不能合并不同值。不使用 string(raw) 创建与值等大的比较副本。

因此 1 与 1.0、不同对象成员顺序、不同内部空白、不同字符串转义均可能形成不同版本。此结果不影响官方投票。库保证交付的原始字节；调用方再序列化外层结果后的文本布局不属于原文导出保证。

组合读取也受此约束：范围日志按冻结路径验证各区块回答后，只拼接完整行的借用 token，不通过 `RawMessage` encoder 重编码行。组合结果重新检查整文档字节和结构上限，空区块不改变其余行顺序；未知 value 的内部空白版本仍分别交付。请求冻结、响应安全、raw／admitted 与失败归属的完整顺序见[JSON 执行合同](codebase-topology.md#json-阶段与信任边界)。

### 4.2 单一公开表示

沿用 ExtensionSet.Fields，每条 ExtensionField 只承载：

    Path    string
    Value   json.RawMessage
    Sources []SourceRef

同 Path 允许多条不同原字节版本。完全相同版本只保存一次 Value，并汇总实际提供它的合格来源。字段和来源列表具有稳定交付顺序；排序不改写 Value。稳定性只针对相同的已观察来源集合，不承诺早停得到的集合与网络到达顺序无关。

移除 ExtensionKind、逐字段 CoreObjectFingerprint，以及扩展专属 Accepted、Residuals、Conflicts 分类。完整交付模式不需要 Truncated 或另一张 SourceCoverage 表。未观察、失败和支持关系继续由 Decision.Sources、Support 等正式来源事实表达。

没有适用或可交付的官方结果时 Extensions 为 nil；成功的适用对象没有未知字段时，允许非 nil 的空集合。用户无需重建来源投票或管理存储生命周期。

### 4.3 来源资格与时间点

来源的官方解析、协议验证和请求/参考绑定均成功后，才能暂存未知样本。暂存不等于最终交付资格。

最终资格由正式 Core 裁决及其支持来源确定。不能只排除 Unusable/Excluded 而保留 Dissent，不能把网络成功当作投票成功，也不能从一个 candidate 指针反推全部方法的资格。合法 Selected 或 Forwarded 路线不能仅因没有 Corroborated 状态被排除。已注册官方对象的单源仍须通过完整形态与方法检查，仅其实际所选支持源交付未知字段，状态保持 Forwarded；未注册形态不建立未知分类。

主裁决失败时，即使诊断里保留某些候选支持者，也不交付未知字段。后续业务错误与主裁决是否形成需要分别表达，不用最终 error 是否为 nil 取代官方来源资格。

`Decision.Extensions` 的唯一组装者是 read 最终交付阶段，resolver 只决定官方结果与来源支持关系。任何 resolver 预填的 Extensions 都不能成为信任依据，必须在统一出口拒绝或清空后重新构造；处理许可失败、主裁决失败、未注册形态、无合格样本也遵守这一规则。

本合同不把 RPC 错误 envelope 自动改成未知字段集合。eth_call 的 execution/data 维度、RevertContext 和原始审计材料保持其既有方法职责。

### 4.4 早停与后续计划

沿用现有多数裁决、代表来源稳定条件及观察截止点。截止后到达的响应只参与真实 I/O 清理和健康收尾，不能追加字段或改变已经冻结的来源事实。

用户若需要某个来源的特殊字段，可以采用单源等具有明确等待范围的调用方式。等待全体来源或指定来源的收集策略列为后续计划，本次不增加配置，不改变 N/Q，不在扩展聚合中隐式延迟交付。

## 5. 安全、完整交付与资源边界

### 5.1 先检查整份输入

完整 JSON 必须通过语法、重复键、正文大小及结构限制。即使非法内容位于未知子树，或官方字段出现在非法后缀之前，也不能得到部分成功结果。未知 value 不做业务解码不等于跳过语法与安全检查。

沿用现有全局正文上限 32 MiB、嵌套深度 32、每对象 4096 个 key；方法和传输可以声明更小接收上限。新增统一的整文档 MaxValues=1<<20，根值及每个容器/标量各计一次，官方与未知内容使用同一规则。该数值是本轮结构上限；恰好上限、超限、容器及未知子树计数、非法后缀优先级已通过边界回归，代表性负载证据见第10节。它不是生产容量或性能保证，生产标定仍单列。

整份输入的结构统计不建立完整 token 索引或 map[string]any 树。语法错误与安全错误的既有优先级需要明确测试，不能让未检查的后缀逃逸。

同一来源原文的完整安全检查由处理槽集中完成；方法处理、reference 绑定与扩展 walker 共用借用视图，完成后只保留各自拥有的产物。Strict／Median／Local／eth_call 的后续评估及裁决读取保存结果，不重开原文。公开 raw 构造器、独立解码及新生成的投影／组合文档仍保留必要安全门；该约束不意味着子树定位、官方形态检查或整条链物理单遍。

结构或接收超限时按既有来源结构错误/本地资源拒绝规则归属，冻结 N/Q 不变；本地配置额度拒绝保持健康中性。不能先对该来源发布 Core 支持，再通过截断未知字段补救本轮容量不足。

### 5.2 先计量，再分配

单源提取先用借用视图和有限深度栈统计：未知成员数 E、最终转义路径总字节 P、原始 token 总字节 V。遇到未知成员后不继续计其内部扩展；所有计数和金额计算使用溢出检查。

统计与官方验证完成后，按实际数量分配待保留记录及独立原值。来源身份在每源样本中保存一次，不为每条暂存字段创建单元素 Sources 切片。最终只处理赢家样本，计数去重版本和来源引用后再分配交付数组。

借用 span 仅在原始响应存活期间有效；跨阶段保存的 token 必须拥有字节。不可因保存一个小字段而长久引用整份大响应，也不要求用户参与释放。

### 5.3 同一账本覆盖全部同时存活数据

设接收上限为 R、来源数为 N。未知子树互不重叠，因此单源 V 不超过 R；这不包含路径、条目、桶及来源列表。

生成的具体形态须能提供保守的官方路径前缀界 A，数组索引宽度由统一结构上限限定。单源 E 不超过整文档值数或 R/4：每个未知成员至少消耗两个 key 引号、冒号和一个 value 字节。可用 P <= 3R + E*(A+1) 作为保守路径界，再由精确计量核对。不同未知成员的 key 原始拼写互不重叠；正常 UTF-8 的 Pointer 转义最多翻倍，非法 UTF-8 解码为 U+FFFD 最多三倍，JSON 转义解码不会超过这个界。这些边界必须有针对性测试，不能把路径字节界当作完整物理内存上界。

现有 Workset 必须覆盖：所有 N 个来源的候选暂存，原始响应与处理模型重叠，不同官方候选的规范正文，未知字段的值及元数据，去重分组和最终交付，以及实际需要的 capture/audit 隔离副本。不能只按去重后的最终结果预留，也不能让先到的败者占用共享输出额度而永久挤掉后来的赢家。

扩展处理不增加第二套账本。删除旧 full field diagnostics 的生产开关和专项公式后，新的受控形状与临时量仍归同一次调用的完整工作集。未知字段完整交付没有正常截断或省略分支。

adjudication.ExtensionWorksetBytes(T uint64, members int) 是扩展存储的唯一 checked 声明入口，T 为 max(接收上限, 同源组合保留上限)。工作档位没有 method，因此 A 使用生成的 MaxResultPrefixBytes(indexDigits) 返回全方法上界，不以空 method 作为隐式哨兵。令 E=min(MaxValues,T/4)、P=3T+E*(A+1)，则声明基数为：

```text
perSource = 2P + 3T
          + E*(sizeof(extensionValue) + sizeof(extensionRef)
               + 2*sizeof(ExtensionField) + 2*sizeof(SourceRef))
          + sizeof(ExtensionSample)
total = N*perSource + 2*sizeof(ExtensionSet)
        + 2*MaxNestingDepth*sizeof(string)
```

暂存记录只含 Path/Value；排序引用只含来源索引、字段索引与摘要。平坦引用排序后先计数再精确分配输出及来源 backing，避免 map 桶和逐组切片。2P 覆盖保留路径及临时/快照路径；3T 覆盖原值、输出和首次隔离快照；两份字段/来源数组覆盖交付与快照。来源文本借用不可变配置。这是可审核的存储基数，native 仍应用既有外层 allowance，其他显式工作档位同样将基数纳入整次准入；原始响应/typed 模型等现有金额保持独立，不从中扣减。所有 sizeof 来自实际 owner 类型，不手填假想 Go 壳大小。

工作集额度仍是保守准入声明，不是精确 heap/RSS 上界。不得因累计分配下降就降低名义系数。多个来源提供不同大值时，输出本身的字节成本不可消除；官方大型 input、logs、交易数组也必须独立验收。

## 6. 生成器和处理表示

### 6.1 一个生成模型提供具体规则

固定 schema 在生成期解析、组合、校验并编译为具体形态。产物同时服务 typed 读取和官方/未知成员分类，禁止继续维护运行时的全分支白名单或供应商特例表。

固定结构来自同一份有效 schema 的生成规则，不另建手写官方响应结构体作为第二套规范。这样新增字段或交易分支只沿明确的生成与验证链路演进；不能为了减少 map 分配而引入另一套需要人工同步的官方定义。未知字段继续按不透明原值处理，不因某个 L2 或供应商的使用频率而升级成专属类型。

每个形态明确记录精确字段名、required、nullable、标量约束、嵌套对象/数组及组合条件。公共字段可以在生成期复用，但最终行为必须等价于完整具体形态；不能只记录一个没有类型条件的 key 集合。

当前 schema 可以证明的互斥 kind、required singleton/type discriminator 可用于提前排除分支。匹配候选仍必须经过完整校验；一般 oneOf 匹配数量和 anyOf 合法分支语义不得被 type 猜测取代。生成期无法证明安全的投影/选择组合应显式报错或保留完整校验路径，不得静默使用第一分支。

底层生成产物位于 internal/rpcschema/response，仅依赖 jsonsafe/codec，不依赖 ethapi。唯一生成中间模型提供精确字段固定槽 reader、标量约束 reader、完整 validator、union selector、规范写出及字段遍历。ethapi 私有 parser 复用这些规则构造公开类型，不向公开接口泄漏 internal 类型。完整 block 试点另生成 internal/rpcschema/typedresponse/block.gen.go：单向依赖 ethapi 与 response，从已安全的借用 Value 直接构造单笔 BlockTransaction，避免中间交易 JSON 和公开 raw 构造器重做完整安全检查；它仍检查官方字段，不把安全 Value 当作形态或协议凭证。

生成的 `RouteX` 仅凭可证明互斥的 JSON kind、必需单值 discriminator 或非空数组首元素 kind 返回唯一可能分支，不证明输入有效。typed parser 仍须完整构造并检查该分支；无法证明唯一候选时使用完整 `SelectX`，保留 oneOf/anyOf 匹配与顺序语义。空数组不能用元素 kind 路由；首元素选择不能免除后续元素及数组约束检查。成功路径避免为外层 union、内层 union 和最终构造重复完整验证与物化大标量，失败路径可重做选择以保持原错误契约。

对象 reader 区分公开 strict constructor 与供应商未知成员分离模式。后者只放宽未知成员处理，不放宽 required、null、标量、not 或分支约束；closed schema 的未知成员不写入官方投影。not.required 必须按完整原对象中精确解码 key 的出现情况检查，即使该 key 未列入 properties 也不能先删除再验证；大小写别名不会命中该 key。typed 输出、Core 投影和未知提取必须通过同一组形态一致性测试。

fieldprojection 消费以下内部接口，不再自行加载 bundle 或判断分支：

```go
HasResult(method string) bool
ValidateResult(method string, value jsonsafe.Value) error
WalkUnknown(method string, value jsonsafe.Value,
    visit func(pathSegments []string, value jsonsafe.Value) error) error
MaxOfficialPrefixBytes(method string, maxIndexDigits int) (int, error)
MaxResultPrefixBytes(maxIndexDigits int) (int, error)
```

WalkUnknown 的路径包含最后未知 key，每段均已完成 JSON 字符串解码但尚未做 JSON Pointer 转义；路径栈与 value 仅在回调期间借用。调用者已经验证官方值，walker 可复用 selector 再确认形态，不宣称完全无重复读取。数组逐元素选择；方法根按 schema 处理 nullable。未知 method 返回错误。

MaxOfficialPrefixBytes 返回未知成员父对象的已转义官方路径上界 A，包含每段前导斜线，不含最后未知 key 及其斜线，因此计量式使用 A+1。maxIndexDigits 为统一结构上限所允许的数组索引位数。

对象 owner 直接消费同包生成的官方投影，避免 ethobject 反向依赖 rpccall：

```go
ProjectResult(method string, value jsonsafe.Value) (json.RawMessage, error)
ProjectHeader(value jsonsafe.Value) (json.RawMessage, error)
// 同样自动生成 ProjectLog、ProjectReceipt、ProjectBlock、
// ProjectTransaction、ProjectBlockTransaction 等已有非请求命名模型入口。
```

投影使用同 reader/selector 完整验证当前官方形态，输出独立拥有的 JSON，仅保留该形态声明的字段，叶值保持原拼写，不做 hex Fold、不填缺失、不改变 null。Project 的职责不因规范 writer 引入而改变；仍消费它的对象 owner 保持原入口。完整 block 试点改由 CanonicalBlock 生成同表示策略的规范正文，协议阶段逐笔构造局部模型；Header 子模型仍可用于先行检查，完整 block 的未知字段必须从真实方法根识别，不能把 transactions 误列为 Header 未知字段。

生成新鲜度覆盖五份配套产物：`ethapi/types.gen.go`、`ethapi/types.audit.json`、`internal/rpcschema/response/readers.gen.go`、`internal/rpcschema/response/results.gen.go`、`internal/rpcschema/typedresponse/block.gen.go`。CI、发布检查及 specsync 候选快照必须一起生成、复制并比较；audit 关联四份生成 Go 文件。候选生成不得改活动工作区。固定结果若出现无法证明有界官方前缀的字典形态，生成期明确拒绝，不能静默降级。

### 6.2 先优化私有递归读取

公开 NewX(raw) 保留安全入口及现有 primitive 大小约束，内部对象和数组 reader 接收已验证的 jsonsafe.Value。固定对象使用字段槽位及存在标记，零 Value 表示缺失，Kind 为 n 表示显式 null，避免每个对象重复建立浅层 map、每层重新 Parse/Validate、每个 union 分支完整重建字段表。

数组元素验证成功后才增长最终 typed 切片，不能先按敌对元素数量预分配大 typed 数组。请求字典及开放请求模型仍由生成器完整支持。

Value 定位子树仍可能重扫，不宣称整条链物理单遍。公开 closed-schema constructor 保留自身完整 JSON 安全门；内部同一不可变输入优先消费已安全 Value，按需要保留独立的 schema／协议检查。完整 block 试点通过生成 typed bridge 避免逐笔重开 raw 入口；其他 owner 尚有独立投影或新文档安全门，不能因试点接通而一并删除。

### 6.3 单源模型复用与候选生命周期

receipt、transaction 先消除同一对象内部的编码/再解析，再接入 block、header、logs、批量 receipt。一次已验证的 typed 值可以在单源处理期间服务协议转换、绑定检查及规范编码，完成后释放。

交易协议转换只移交本次新建且不再访问的 payload backing；普通交易构造仍防御复制，公开模型及编码返回值的修改隔离不变。完整区块中的声明 hash 校验与交易 trie root 共用源内一次生成的 signed 共识编码；逐笔完成 payload 与包含上下文检查后只收集编码，不为计算 root 留存整批协议交易对象。此复用不改变校验覆盖或失败归因顺序，也不构成跨调用缓存。

完整 block 试点在保持 header、全量形态、body／scalar、绑定、交易、withdrawals 和叔块检查顺序的前提下，退出准入期间的整块公开模型：先完整检查并写出规范正文，原阶段逐笔从安全视图构造交易算法输入，只保留共识编码供 trie 使用。FullBlock 的 consuming 移交与 CanonicalResult owned 入口删除冗余正文复制；owned 不等于已验证，裸字节构造继续检查 JSON。最终 typed／geth 交付、Extensions 来源资格和修改隔离保持。试点实现与当轮验收状态见阶段设计，不将它写成其他对象已迁移或峰值收益已证明。

不默认跨来源保存所有完整 typed 模型。CandidateTable 继续只负责官方规范正文的摘要分桶、字节确认及不可变共享；来源和未知字段状态保留在 read 的现有来源状态中。

获胜官方结果的一次最终 typed 构造先保留。交付复制只在所有权隔离确有需要时发生；当前 publishOwned 和 direct delivery 已经避免的复制不能作为新增优化收益。

### 6.4 准入后规则化流水线（预估设计，未实施）

后续评估方向是把响应含义的解释集中在单源准入前半段：完整输入安全检查、具体官方形态、允许的规范化、必要协议检查及请求／参考绑定完成后，后半段主要消费冻结的规范产物与裁决事实，不反复构造完整 JSON 树或完整业务模型。这里的“准入完成”不只是 JSON 兼容；不能过早丢弃后续校验仍需的材料。本节不是已完成实现或已证实的内存收益，也不覆盖或放宽现行合同。

桶存储、字节确认、来源支持统计和最终裁决可尽量与具体 Ethereum 对象类型解耦。方法仍有各自的裁决单位与规则：整体一致不能退化为逐字段拼票；Median 等方法仍需最小已验证操作数和相应计算；不同调用的成员、reference、请求绑定与观察事实不能混用。目标是复用规则而不为每个响应实例复制完整模型和规则对象，不是抹去方法语义、调用快照或协议验证。

最终组装是选择和结构化装配已验证产物，不是任意字符串拼接。公开 typed／geth 交付需要的最终实体化与修改隔离仍保留，已有的候选不可变共享和直接交付不能重复计算为新收益。External／未知字段沿用第 4、5 节：按当前具体形态分类，完整原值不透明保存，仅合格支持来源可贡献，不投票、不解释未知子树，也不因其不可枚举而取消资源计量。

“类似 CPU 流水线”仅描述有界阶段间的工作集和所有权交接目标，不代表新增 worker、队列、公共配置或已实现的调度能力。应优先复用 Client 现有准入与 A/R/D；限制高膨胀前置处理的同时活动量，并约束传输在途、冻结候选、后段处理、订阅常驻、交付和显式证据的存量。仅把处理串行化或把载荷推入无界队列不能获得稳定性；阶段交接期间的新旧 backing 重叠和小切片挂住整份原文都必须计入。

预期收益是减少前置之后的重复物化，以及多请求／多来源／多订阅重叠时的高膨胀工作集；不承诺零分配、与来源数无关或仅剩前置内存。不同大候选、完整未知原值、订阅路径／FIFO、最终输出和审计副本仍有不可省成本。现有实现是否冗余必须逐条检查职责、消费者、所有权与退出路径，再以等价性、存活重叠峰值和并发／取消证据决定；不得仅凭累计分配下降降低预算系数。

## 7. 旧机制退出及职责迁移

| 当前入口 | 目标职责 |
| --- | --- |
| rpc/evidence.go、rpc/decision.go | 单一原始未知字段集合与来源事实；保留 Clone 的独立所有权 |
| rpcschema/gen、ethapi 生成物 | 具体响应形态、严格 typed 读取、生成新鲜度和可审计规则 |
| rpccall/fieldprojection | 消费生成形态，退出全分支叶路径并集及 accepted 字段投影 |
| adjudication/extensions.go | 原值计量、提取和精确去重，退出字段投票 |
| read/member_slot.go、invocation.go、stream_read.go | 来源处理、最终资格过滤、清理和既有早停 |
| ethobject 各对象 owner | 原始规范输入验证、协议正确性、绑定及单源模型复用 |
| client/values | 最终 typed 交付及直接 raw 入口；去掉批量 RawMessage 中间复制 |
| runtime/memory_policy.go、read/native_workset.go | 同一工作集声明覆盖新形状，退出旧 full diagnostics 公式 |
| diagnostics/shapeprobe、diagnostics/rpcsample | 离线逐源字段 inventory/比较报告，不重新引入生产字段投票 |
| sourcecapture | 显式、有界的原始审计材料，与 Extensions 分离 |

移除 WithFullCoreDiagnostics、相关 read/runtime 装配开关、保留完整来源正文的专属分支、禁止早停的专属分支、Evaluation/ObservationProjector 的字段投票投影接口及其生产预算连线。两个离线消费者要同步迁移，不能删除引擎后留下失效报表。

显式审计捕获可以按自己的合同保存败者原文；“败者字段不交付”限定于官方聚合产物，不能被解释为禁止诊断为什么该源被淘汰。未知字段始终不进入官方保护值。

## 8. 实施顺序与验收职责

1. 完成本文与两名执行者的交叉审核，明确生成形态接口、资源计量和文件所有权；记录基线及用户已有未跟踪文件的身份。
2. 生成器执行者实现具体形态与私有读取优化；扩展执行者实现单一交付模型、schema 分类、来源过滤及旧机制退出；主控负责严格化对象/标量入口、工作集连线、文档整合和最终验收。
3. 先打通一条 transaction/receipt 的完整官方与未知字段交付链，再扩展 block、logs、其他官方结果。每个阶段保留必要独立回归，不为通过旧测试而恢复已撤销兼容。
4. 逐文件审查实际职责、命名、所有权和退出路径。不得以目录移动或新接口数量代替概念收敛。
5. 主控统一执行 Go 构建、测试和测量，避免并发运行污染内存证据。执行者不得在未经协调时启动独立 Go 测试进程。
6. 通过最终门禁后再把目标状态更新为已实现，并同步导航、方法/返回值/生成/预算合同及生成索引；不以局部通过代表全链完成。

## 9. 必须验证的行为

| 场景 | 通过标准 |
| --- | --- |
| 合法单源 Forwarded 官方对象 | 所选源未知字段完整交付，状态不升级；失败、未注册及 RPC error 不贡献 |
| resolver 注入 Extensions | 所有出口拒绝或清空注入内容，仅按最终合格样本构造 |
| 单个赢家独有未知字段 | 原值和该来源正常交付，无额外 quorum |
| 同 key 多个不同原值 | 所有实际赢家版本保留，不递归拼接 |
| 同 key 完全相同原字节 | 一份 value，来源完整且无重复 |
| 强制摘要碰撞 | 仍由完整字节区分不同版本 |
| 官方失败、败者、未观察来源 | 均不能贡献扩展值或来源引用 |
| 主裁决失败与后续业务错误 | 分别验证资格，不以单一最终 error 粗略推断 |
| 0x2 携带 blob 分支字段 | 归未知，不拆散同一 0x2 官方候选 |
| 0x3 的 blob 字段错误或缺失 | 官方校验失败，不能降格为未知绕过 |
| 正确 key 与错误大小写 key 共存 | 错误 key 不覆盖 Core；只错拼且缺 required 时拒绝 |
| Address、HexByte、DATA、JSON escapes | 所有 schema 合法表示继续通过 |
| 非规范 hex/decimal、非法 null、缺失必需字段 | 不再修复，通过真实方法及直接解码入口验证拒绝 |
| unknown 内非法后缀、重复 key、超深 | 整份来源不形成可用结果 |
| MaxValues 边界及密集小节点 | 在完整物化前执行限制，计数无溢出 |
| 超旧扩展限额但在新声明范围内 | 完整交付，不沿用 16 KiB/64 KiB/64 条截断 |
| 数组元素不同形态、嵌套未知成员 | 逐元素选择正确，路径不指向其他元素 |
| 官方与未知成员交错、type 最后出现、外层成员重排 | 形态、Core 与未知归属不变；未知 value 内部原字节差异仍分别交付 |
| 早停、取消、清理、晚到响应 | 截止后不追加字段，来源事实与健康收尾一致 |
| 原响应释放及结果修改 | 输出仍有效；小字段不钉住大原文；快照彼此隔离 |
| 无未知字段与不适用方法 | 不生成无用指纹，不混入 RPC 错误信封 |
| 离线报告与显式审计捕获 | 仍能运行，但不改变生产 Core 和字段交付 |

生成器测试需覆盖 oneOf 零/一/多分支、anyOf 重叠、required/null、闭合对象、请求字典和形态覆盖；差分测试只在未改变的合同范围内要求旧行为等价。被有意替换的规则使用独立的新合同断言。

最终检查包括全仓普通测试、相关及全仓 race、默认/anvil lint、生成新鲜度、依赖/架构检查和 git diff --check。原始失败、修复及补跑须如实记录，不把包级补跑描述成重新完成全仓。

## 10. 性能证据及后续边界

以 9896c8e1 为实现基线，沿用已有公开调用的 5 MiB 完整区块、单源与三源测量。新增大未知字符串/对象、密集未知成员、同 Core 多种未知原文、多个不同官方候选、批量 receipt 及多调用重叠场景。分别测量单源处理、最终 typed 交付和完整公开调用。

CPU、累计分配、存活堆峰值、HeapInuse、RSS、延迟与拒绝率分别报告。fixture 准备和 warmup 与调用测量分开；额外 profile 包含 setup 时必须标明。不得从 B/op 推导峰值，也不预先承诺固定倍数、生产 L2 吞吐或物理 RSS 上界。

2026-12-06已完成22组场景/层/来源数组合、两版本各三次独立进程测量，66对输入与成功官方输出一致。5 MiB区块三源公开调用CPU中位数降低65.00%、累计分配降低34.87%、返回耗时降低66.52%；typed区块累计分配降低23.02%。原typed分配回升已由生成器修复，修复前测量完整保留。公开调用维持早停，实际观察支持源数允许不同，百分比不能当作严格等量来源工作的每源效率。

大opaque公开场景累计分配仍有增加，overlap堆与GC live、RSS观测值也未统一降低。本轮HeapAlloc/HeapInuse及RSS为端点与定时采样最大值，GC live为最近完成GC的存活估计；短typed窗口采样不足，均不证明精确瞬时存活峰值改善。MaxMemoryBytes=0仅用于观测，未标定启用预算时的容量。完整CPU、分配、GC、heap/RSS、返回/总窗口耗时、结果及采样数见[性能与方法记录](../benchmarks/response-aggregation-2026-12-06/README.md)。

验收先确认结构性目标：未知 value 不做业务解码或重编码；官方嵌套 parser 不逐层重复完整验证；可证明互斥的交易分支不再逐个完整解析；同 owner 的重复编码/解析往返被消除；必要所有权隔离和安全检查仍成立。量化收益以实际完整链路证据确认。

等待全体/指定来源、端到端网络流式解析、磁盘暂存、公开流式结果、供应商适配、官方版本升级及生产系数标定均不在本轮。若剩余 profile 显示子树定位重扫仍是主要成本，再独立评估扫描器演进。
