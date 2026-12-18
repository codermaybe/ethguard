# 官方来源与类型生成合同


维护日期：2026-12-07。2026-12-06 的具体响应形态迁移及四资产历史验收见[原验收报告](../benchmarks/response-aggregation-2026-12-06/README.md)；完整 Block 试点新增同 IR 的 typedresponse 第五资产，同次生成、audit、隔离候选及五资产新鲜度已接通并通过定向验收，见[当前验收](../benchmarks/schema-gen-response-pipeline-2026-12-07/README.md)。本文件拥有来源、Manifest、Overlay、通用编译、审计和隔离升级的工程合同；业务语义仍归[官方响应与未知字段](response-aggregation.md)。SDK 用户保证与示例集中在 [ethapi/README.md](../../ethapi/README.md)。

## 来源、契约与单向依赖

`ethapi` 是标准数据、严格构造校验与编解码包，不承载网络调用或 geth 类型。标准接受域来自固定官方定义与显式审定修正；表示政策只处理已通过检查的值。来源响应按有效 schema 严格检查，不通过别名、非规范 hex 修复、optional null 删除或缺失字段推导来放宽接受域。调用者输入的既有构造便利归公开入口及对应 owner，不能混进标准 Overlay。

```mermaid
flowchart LR
  U[固定 execution-apis commit] --> B[原始 methods / requests / inventory / vectors]
  M[唯一 Manifest] --> E[原始提取 builder]
  U --> E
  E --> B
  B --> R[rpcschema.Read 有效定义]
  O[审定 Overlay] --> R
  R --> W[rpcschema/gen 编译器]
  M --> W
  W --> G[ethapi Go + audit]
  W --> S[response readers / results]
  G --> S
  G --> C[运行时消费者与独立行为测试]
  S --> C
```

Manifest 同时驱动提取和编译，是二者共用的构建输入。`rpcschema.ReadOriginal()` 验证原始材料身份；`Read()` 在其上原子应用 Overlay。显式 `ReadOriginalFrom(fs.FS)`／`ReadFrom(fs.FS)` 使用相同装配逻辑处理候选目录，不加载 Manifest，不反读 `types.audit.json`。`LoadManifest` 仅由离线工具和测试消费，没有生产初始化加载路径。

固定 pin `981aa66d79364be8322a9c358aaf0a571cca0873` 的完整库存为 93 个官方方法；当前 Manifest 收录 31 个结果和 51 个 `eth_`／`net_` 请求描述。`net_listening`、`net_peerCount` 和原先遗漏的三个 eth 方法都有该 commit 的官方定义，不存在 supplements／project-contract 例外。`eth_getTransactionByBlockHashAndIndex` 的非 null 子模型复用 `BlockTransaction`，根保留未找到时的 null；不能复制独立 by-hash 查询的 pending 字段修正。

四种状态分开证明：上游存在由完整 inventory 证明；已收录由提取物与 Manifest 证明；已生成由编译产物和 audit 证明；运行时已消费由下游实际方法、对象及 typed 入口行为测试证明。Header 模型和尚未实现的方法可以处于不同状态，不能以强行集合全等掩盖合法差异。

运行期对象与方法消费 `ethapi`、`internal/rpcschema/response`，完整 block 试点还消费生成的 `internal/rpcschema/typedresponse`。ethapi 私有 parser 复用 response 固定槽 reader 与完整 union selector；response 只依赖 jsonsafe、codec 和标准库，不反向依赖 ethapi。typedresponse 单向依赖 ethapi／response，用同一 IR、typed emitter 与表示 policy 从安全 Value 构造局部公开模型，不能手写另一份字段规则。rpcschema/gen 不导入 methods、执行引擎或客户端。生产投影与未知字段提取不加载 schema bundle，生成物不承担投票、来源信任或业务绑定。

## 唯一 Manifest 与忠实编译

[`internal/rpcschema/manifest.json`](../../internal/rpcschema/manifest.json) 是唯一人写的生成选择和命名合同：

| 字段 | 责任 |
| --- | --- |
| `resultMethods` | 原始结果提取与生成范围 |
| `valueValidationResults` | 选择完整结果根的只读 Go 值验证；必须是 `resultMethods` 的无重复子集，当前仅 AccessList |
| `requestInventoryPrefixes` | 原始请求库存范围；不是 runtime 方法注册表 |
| `requestRoots` | 实际生成的 method／parameter／RFC 6901 子节点，子选择绑定紧凑 schema 摘要 |
| `names`／`titleNames` | 精确来源路径名称与通用标题名称 |
| `aliases`／`fieldOrder` | 显式公开别名和已有编码金标的字段序 |
| `scalarPolicies` | 已审定标量表示政策；不另造 pattern 或值域 |
| `defaultExclusionReason` | 完整上游库存中未收录项的边界说明 |

来源引用统一使用 method、`result`／`request`、参数序号与 `schemaPointer`；审计路径保留真实 composition kind、原始 index 和 JSON Pointer 转义。`inventory.json` 记录固定 OpenRPC 的 `/methods/N` 锚点、结果和参数 schema 摘要，以及完整有序参数描述符摘要，不能仅凭方法名称假定来源位置未变。

Manifest 的未知字段、重复条目、路径丢失／子分支漂移、未命中的命名规则、未用 alias／字段序／表示政策及未声明名称碰撞均使生成失败。公开类型、字段及结果解析入口均检查 Go 标识符碰撞，不以数字后缀解决。schema 去重使用完整约束语义和构造策略；不会将不同 pending／mined 或 request／result 接受域合并。

编译器要求完整、非空的上游 inventory，并用 `requestInventoryPrefixes` 从库存计算期望请求集，与实际 requests 严格互锁；缺失／额外请求、零命中或被其他前缀完全涵盖的冗余前缀均失败。修改 Manifest 范围后必须重新提取，不能让旧库存继续通过生成。

`internal/rpcschema/gen` 是唯一离线编译器，`go generate ./ethapi` 与新鲜度门使用同一入口。它使用有序 schema 模型及 Jennifer 结构化输出，保留 required、nullable、组合、对象开放性、精确数值和所有已支持约束。不支持或无法忠实表达的约束直接报错，不能降级为宽松 Go 类型，也不能标记“由运行时保证”后放行。已删除 methods.list、requestRoots 硬编码切片和编译器内手写命名／别名／字段序表。

`ethapi/types.gen.go`、`types.audit.json`、`internal/rpcschema/response/{readers,results}.gen.go` 与 `internal/rpcschema/typedresponse/block.gen.go` 是同次生成的五份产物，不是手工修正入口。同一次编译先准备全部产物再发布，输出路径不能相互重叠。普通生成离线且确定；来源、Overlay 或 Manifest 变化后必须重生成并执行独立行为验证。显式 `-typed-response-out` 指定第五资产目录；`go generate ./ethapi`、CI、release 与 specsync 使用相同入口。

response readers 提供精确字段槽、标量检查、完整 validator 与分支选择；精确 pattern 的无转义严格标量可在借用字节上检查，合法转义及非匹配模式保持原有解码语义。results 提供 ValidateResult、保留叶值原拼写的 Project、WalkUnknown、路径界，以及规范写出入口 CanonicalResult 和各模型的 Canonical*。CanonicalResult 覆盖已选择方法的全部结果根，包括数组和 nullable 根；模型入口覆盖对象、union 与字典。写出先执行同源完整形态检查，再精确计算输出大小、检查 MaxBodyBytes，最后分配独立缓冲区；表示与同源 typed 编码逐字节等价，不借用输入存储。typedresponse 的 ReadBlockTransaction 直接消费安全子 Value，构造时仍执行同源官方约束及 keepStrings 规则，不重新完整 Parse 同一文档。安全视图不等于已完成官方形态或协议检查。完整 block 先检查全量形态，再逐笔协议消费；公开 constructor 的安全门不变。

## 结果值验证试点

当前只生成公开 `ValidateCreateAccessListResult(v AccessListResult) error`，辅助对象验证函数私有。对可成功编码的值，其接受结果等价于 `NewCreateAccessListResult(v.MarshalJSON())`；实现从与 parser 相同的 IR 生成，共用标量谓词和约束输出，只读遍历值，不执行 JSON 往返，也不补字段或改变表示。

验证针对编码后的语义：外层 nil 指针表示省略，指向 nil 的非 nullable 数组编码为 null 而被拒绝，空数组仍为合法 `[]`；nullable 数组的 nil 指针和指向 nil slice 均表示 null。required 的 Go 字段总会被编码，不能从其零值推断原始 JSON 缺失。自由 Text 中的非法 UTF-8 保留既有编码语义；带约束的 Text 在局部副本中按每个非法字节替换为 U+FFFD 后检查，调用方值不变。const／enum 与原 parser 一样选择保留字符串身份的 Text，不因 Address／HexByte 表示折合改变约束判定。

选择根的完整可达图必须受支持：字符串及严格标量、pattern／const／enum、对象 required／optional／nullable／`not.required`、数组 minItems／maxItems。当前 uniqueItems、多个非 null 分支的 union、非字符串标量、字典及保留额外成员的对象会使生成失败；未选择值验证的根仍保持原有生成能力。未来升级触及这些形态时必须明确扩充能力或调整选择，不能静默跳过约束。

独立 accesslist.Encode 路径先通过完整 JSON 安全检查和生成的官方形态投影，再构造、验证公开值并编码。已注册方法的 canonicalAccessList 路径借用安全 Value，检查同源完整 schema 与显式 accessList 存在性后直接规范写出，不构造中间 typed 值。错误大小写 key 仅作为未知成员，非 nullable null 直接拒绝；生成投影允许 provider 扩展，不改变公开封闭对象构造器拒绝未知 key 的合同。JSON 安全、原始输入身份和业务准入不属于 Go 值验证的证明。现场 schema 变异同时验证 New／Validate 和实际 accesslist 消费者；required 改变 Go 字段类型时，旧消费者的编译失败也是必须处理的升级信号。audit 在该结果根记录 `valueValidator`，不扩成全模型 Validate 接口。

## 请求构造与生成能力

`SimulateV1Request`、`BlockStateCall`、`SimulateCall`、`BlockOverrides`、`AccountOverride`、`StateOverrides`、`AccountStorage` 和 `SimulateBlockReference` 由同一有效 schema 生成。嵌套 withdrawal／access-list 使用请求专用模型，避免与既有结果投影的接受策略错误共享。`SimulateCall` 不强行复用结构与约束并不等价的 CallMsg。

已选择的所有请求根（CallMsg、BlockReference、FilterQuery、收据订阅子模型及Simulate的payload／base）统一采用 `strictRequests` 构造策略，模式参与模型去重；开放结果使用声明字段投影，封闭结果同样拒绝未知成员。所有对象按精确 JSON key 取值，不借用 Go struct 解码的大小写宽容匹配。选择清单只决定生成覆盖，不包含RPC业务语义。这里的strict表示忠实检查请求schema，不表示所有对象均封闭：

- 官方 `additionalProperties:false` 的固定对象拒绝未知 key；封闭同型 `patternProperties` 字典要求每个 key 匹配规则并检查对应值。地址／storage-key 字典的 key 保留原始大小写，不合并不同拼写。
- 官方开放的固定对象通过生成的 `AdditionalProperties map[string]json.RawMessage` 保留未声明输入。编码时不得覆盖任何已声明 key，即使该 typed 字段缺失；未知字段不经 float64，也不因字段名仅大小写相似而同时填入另一个 typed 字段。这是请求保真，不改变响应 Value／Extensions 的职责。
- 公开请求构造器在根执行 JSON 安全检查，随后调用生成的私有子 parser，不为每个子字段重复整树准入。独立调用子模型的公开构造器同样有根检查；extras 编码拒绝不安全原文和声明字段碰撞。

通用生成能力包括 string／bool／精确 number 的标量 enum、对象 `not:{required:[...]}`、封闭同型 pattern 字典，以及数组 minItems／maxItems／递归精确 uniqueItems。唯一性上下文递归保留字符串的原始语义值，避免把大小写不同的合法地址或其他不同字符串规范化后误判重复；数字仍按精确 JSON 数值比较。结果投影遇到可能丢未知成员、从而破坏唯一性的开放对象组合时明确生成失败，不改写既有结果投影政策。其他 not 形态、对象／数组 enum、异型或开放 pattern 字典、尚未实现的组合附加约束均在生成期报错，不能静默丢失约束。能力来自通用建模和 Jennifer 输出，不按 RPC 修改 schema AST，也不引入运行时 schema 解释器。

固定来源的 base 有五个 anyOf 分支：quantity、tag、裸 hash、仅含 quantity blockNumber 的封闭对象、含 blockHash 与 optional requireCanonical 的封闭对象。对象 blockNumber 不接受 moving tag；省略／nil 默认 latest 是方法行为，不把 null 加入官方 union。保留官方分支顺序，前导零及全零 32-byte hash 必须往返不变，不能被当作数量缩短。

95 个官方 payload 与 base 均有独立往返验证；其中 31 个顶层 RPC 错误的请求也合法，不能当作 schema 拒绝样例。unknown-account／block-override-key 官方请求仍按开放 schema 保留输入，后续方法／上游错误语义不由生成层改写。

## 显式标准勘误与外部审计

| 层 | 修改对象与时机 | 归属 |
| --- | --- | --- |
| 标准勘误（Spec Errata） | 构建／初始化固定参考数据时，对特定请求或结果 schema 应用审核过的 JSON Patch | `internal/rpcschema/spec/errata/*.json` 与 `internal/rpcschema` |
| 调用者输入便利 | 对调用者提交的已知请求字段或 Transaction 输入应用有限构造规则 | 公开入口及对应输入 owner；不用于来源响应 |
| 通用生成器 | 忠实翻译有效 schema，支持标准关键字 | Jennifer generator，不包含方法语义修正 |
| 未知字段及原始审计材料 | 正式支持来源的未知原值交付；独立的离线比较及显式原文捕获 | Extensions／diagnostics／sourcecapture，各自保持所有权 |

Overlay 分两类。`kind: "patch"` 保留三份定向 RFC 6902 结构修正，声明目标 method／part／parameter、局部 `before` 与 `after` 守卫；`kind: "data-pattern"` 用一条有限规则声明 `fromPattern`／`toPattern`、精确目标及各节点的非 pattern 身份。每份规则都有 ID、理由、HTTPS 依据和退出条件，依赖由 `dependsOn` 明示；文件名仅用于定位。

DATA 规则当前包含 23 个根的 69 个节点，继承结构修正之后的明确位置。该数量是当前来源的测量结果，不是固定框架常量。目标为空、重复或身份变化均失败；新增字段不会因为看起来像 DATA 就被自动修改。`ValidateSelectedData` 另遍历全部已选有效 schema：未审阅的旧 `^0x[0-9a-f]*$` 节点必须失败。确有非 DATA 语义时，只能在同份规则的 `exceptions` 中登记精确路径、完整节点身份、理由和退出条件；过时或未用例外失败。

`json-patch/v5` 禁用负索引、隐式创建祖先和忽略缺失 remove。一个审定 patch 内的有序父子操作按 RFC 6902 执行；跨 Overlay 写入同路径或祖先路径必须有显式依赖。依赖缺失／循环、重复 ID／目标／应用及不完整元数据均失败。整根 replacement 被拒绝，修正必须声明实际受影响子路径。

`EvaluateOverlays` 用于升级诊断，逐目标给出 `applicable`（局部前置仍成立）、`already-satisfied`（可退休候选）或 `review-required`（路径／身份／结构冲突）。一条 DATA 规则可以部分待应用、部分已满足；不能自动退休整条规则或推断不同正则语义等价。正常 `Read()` 和生成拒绝未清理的退休候选与任何冲突；失败不返回部分有效 Bundle。

统一 SOURCE 固定版本与原始字节身份，Overlay 不再重复手写每个 commit 和整根输出 hash。应用账本记录规则定义摘要、原始根、前序修正后的实际输入根、输出根、目标节点前后摘要和具体修改路径。局部语义守卫允许无关格式变化，原始字节变化仍进入升级 diff 和来源记录；摘要不能冒充独立语义正确性证据。原始向量和 `ReadOriginal` 从不偷偷应用修正。

独立 query 勘误仅给 blockHash／blockNumber／blockTimestamp／transactionIndex 的值增加 null 分支，四项仍 required，原非 null 约束保留；前三项和额外 timestamp 的依据分别记录在勘误中。不修改完整块内嵌交易合同，不自动派生缺失字段；pending 上下文一致性由方法拥有；缺失 blockTimestamp 不再从包含块推导。旧生成器内 pending 特判已退出。

## 官方形态与项目规范字节

有效 schema 定义字段、可选分支和输入接受域；representation policy 定义已通过检查的值如何表示，两者不得混为一谈。Go 名称与表示政策的映射可人工维护，但数值模型的增减和值域必须由 schema 的 type/pattern/minimum/maximum/const 驱动，不能由映射表另造约束。

- 字符串只解码一次，先按有效 schema 检查原始字符串，再应用显式表示政策。Quantity、Hash、DATA、Bloom、BlockNonce、StorageKey、DecimalString 已有严格拼写，直接保留合法值；不再调用宽容 codec 后检查规范输出。DATA 保留空值、字节长度及前导零，完整字节限制来自显式 DATA 勘误。
- Hash、Bloom、BlockNonce 的 native parser 对精确模式 `^0x[0-9a-f]{64}$`、`^0x[0-9a-f]{512}$`、`^0x[0-9a-f]{16}$` 使用共享固定宽 ASCII 检查。Quantity／Quantity64／Quantity256、Data、Address、HexByte、StorageKey、DecimalString 也仅在 pattern 精确匹配时绑定 `rpcschema/codec` 严格 ASCII 原语；其它模式保留正则。该优化不改变 JSON 解码、null、错误包装或合法值表示，近似／未来模式不能借 Go 类型名称套用检查。const／enum、递归 uniqueItems 与 `keepStrings` 继续由原生成约束执行；性能分阶段与验收见 [性能验证](performance-verification.md)。
- Address 的官方 pattern 允许混合大小写 hex digits、要求小写 `0x` 前缀；通过后可输出小写。HexByte 仅接受 `0x` 后 1–2 个小写 hex 字符，通过后折合一个冗余前导零：`0x04` → `0x4`、`0x00` → `0x0`；`0x4A`、`0X4a`、符号及三个 hex 字符均拒绝。
- string const／enum 以及递归 uniqueItems 上下文保留原字符串语义值；即使 pattern 对应 Address，也不先改大小写而破坏字面常量、枚举或唯一性。普通字符串的 JSON 转义不属于语义值，编码可采用统一形式。
- 分支选择始终比较原始解码字符串。响应 union 只有在生成期证明 kind 或必需的单值 discriminator 不受表示变化影响时，才允许选中分支继续执行合法的 Address／HexByte 规范化；其余组合递归传递 `keepStrings`。请求组合维持原有字符串身份策略，单个 nullable 包装只传递已有上下文。独立子模型构造器从无组合上下文开始，其合法表示可能与经组合根构造不同，两者都须满足相应 schema。
- 官方 Number 只接受完整 JSON number，精确保留任意十进制值，不经 float64；minimum/maximum 来自各 schema 的真实边界，由精确比较执行。`0.30000000000000001` 不因 float64 精度损失被拒绝。负零规范为 `0`，科学计数法与 fixed 输出的选择只影响拼写，不限制数值域；不会展开巨大指数。
- 数字 const 按精确 JSON 数值比较。即使其 Go 表示为 int，`3`、`3.0`、`3e0` 也都匹配常量 3，再赋值为 3；字符串 `"3"` 和精确不等的十进制数不匹配。
- FeeHistory 与官方 Number 统一使用精确十进制及 schema 的精确 [0,1] 边界；删除历史 CanonicalRatio 的 float64 往返限制。规范拼写由 CanonicalNumber 决定，显式合法空 reward/blobGasUsedRatio 数组保留；方法层仅增加维度与请求关系检查。详见 [准入标准](admission-standards.md)。
- Quantity256 上限为 64 个 hex digits，即 32 bytes；Bloom 为 512 个 hex digits，即 256 bytes。
- 固定字符串 pattern 约束输入；当前 net_version 的官方模式允许十进制 `"0"`，拒绝 `"000"`、`"+1"` 和负数；对象／方法层的接受政策另列，不能称为官方限制。
- 字段顺序采用确定的文档顺序，已有受保护编码器金标的对象族保留显式顺序表。紧凑 JSON、无 HTML 转义。
- 封闭结果拒绝未声明字段；开放结果只投影声明字段。运行时消费者需接收 provider 扩展时，由明确的前置 owner 提取官方字段，原始扩展继续留在来源证据中，不以标准构造通过代表扩展已验证。

来源响应的官方字段只由实际成功匹配的具体形态决定。公共字段与当前交易分支共同构成 Core；例如 0x2 对象中的 maxFeePerBlobGas 仍是未知字段，不能按其他分支约束检查或补回 Core。`not.required` 依据完整原对象的精确解码 key 判断，即使该 key 未列入 properties，也必须在未知成员剥离前检查。

`internal/ethobject/hexcompat` 只处理调用者构造的 Transaction 输入，唯一生产消费者为 `internal/client/transaction_input.go`。它依据选中交易分支的生成类型处理已知字段与嵌套列表，保留自由文本和未知值；BlockBody、SimulateResult 及来源响应不再使用这条便利路径。请求 Filter 的既有字段拼写便利保持独立。

交易的 `Prepare` 使用生成形态投影后构造所选 typed 分支，Candidate 在单源阶段复用该模型完成协议转换、签名和包含关系检查。合法 Address、typed V／YParity 及 7702 授权项 YParity 的表示变化由同一生成 parser 完成；legacy V 仍是 QUANTITY。跨分支成员交给未知字段交付，不再回填官方规范值。

Block 的 header/body 形态与协议检查由 `internal/ethobject/block` 维护。完整 block 试点先按同一生成规则检查并写出规范 JSON，协议阶段由生成 typed bridge 从安全子视图逐笔构造模型，保留必要 signed 编码而不持有整批公开交易模型；错误阶段顺序保持。`transaction/inclusion.go` 只把非 null 包含字段映射为 query 模型的 nullable 表示，五分支字段回归防止漏项。候选表继续只保留规范正文，最终交付仍重新构造 typed 值；其他 owner 与独立 Encode 不自动切换。

注册 block 方法的 generic `Call` 无论 fullTx=false 或 true 都要求完整官方 Block 形态；false 路线不因此获得 fullTx=true 的交易内容承诺保证。reference-only／header-only 编码仅供内部参考与专用 Header 路线，不能替代注册完整结果。消费审计另行区分直接 raw 解码与已准入 canonical 的信任前提，不把 Header 自洽或完整 schema 通过写成所有 Block 内容承诺均已证明。

公开Filter入口保留其已承诺的大小写兼容，按固定字段及数组层级处理冻结快照；调用方额外成员保持。CallMsg、Simulate原始请求及直接标准构造器遵守有效schema，不因旧构造器曾隐含接受大写或非规范十进制而扩张前置规则。直接Go赋值后Marshal仍不等于通过构造检查。

### 缺失与 null

required 与 nullable 是两个独立维度。非 nullable 值拒绝 JSON null；nullable 值保留 null；optional nullable 字段区分缺失与显式 null，不以省略制造相等。

nullable root 的 null 表示 nil。数组空值 `[]` 与 nullable root 的 `null` 保持不同。receipt 的 `to:null` / `contractAddress:null` 在官方类型和受保护 encoder 中均保留；缺失、null 与地址值参与不同的比较，见决策 0068。

### Composition 与分支

模型保留真实的 oneOf/anyOf 及原始分支身份；每个分支必须执行其全部支持的类型和值约束。分支不能仅因映射到同一 Go 类型而被合并。

oneOf 要求恰好一个分支匹配，包括全部 null 匹配；anyOf 要求至少一个匹配，并按声明顺序选择规范表示。含显式 null 分支的 anyOf 将 JSON null 统一表示为空选择，即使更早的嵌套分支也接受 null；编码仍为 null，其余输入按首个成功分支表示。生成层与离线 conformance 都保留 oneOf／anyOf 的接受域区别。`BlockTransactions` 为 anyOf，空数组可合法匹配多个分支。

结果投影可能删除未知字段，从而让另一 oneOf 分支开始匹配，或让 anyOf 改选更早分支。`internal/rpcschema/gen/projection.go` 在生成期检查这种变化：oneOf 的可投影分支须对全部竞争分支证明稳定，anyOf 须对更早分支证明稳定。证明只采用互斥 JSON 类型、双方必填且保留的不同精确标量 const／已支持的单值 hex pattern，或数组元素类型互斥；空数组投影不变。无法证明时以双方来源路径和分支序号报 unsupported，不生成隐含失真的模型。请求模式保留开放对象的额外成员，无需该投影证明；其他约束仍由普通 walker 检查。

`response.go` 另要求 anyOf 的重叠接受域具有一致的官方成员边界；无法证明时拒绝生成。数组逐元素匹配形态，不能用根分支或所有交易字段的并集替代。完整 selector 校验全部约束；互斥 kind 和 discriminator 只加速可证明安全的分支选择，未知提取在已验证的同一输入上可复用选择。

生成的 `RouteX` 与完整 `SelectX` 职责不同：前者仅根据互斥kind、必需单值discriminator或非空数组首元素kind给出唯一可能候选，typed构造随后仍完整验证该分支及所有数组元素。没有唯一性证明时回到完整选择，空数组不按元素kind选分支。Route结果不是已验证凭证，不用于绕过公开构造器或传播unchecked/checked信任状态；错误路径保留原selector诊断。

固定来源中的交易 type、Simulate status／error code，以及 object／null、object／boolean 和 hash-array／object-array 组合满足上述证明。该检查不进入库的运行时，也不是通用 schema 求解器。新增组合若不能可靠表达，须扩展有独立反例的生成能力或明确拒绝，不能丢失约束后选择首个成功分支。

`eth_getLogs` 的原始 schema 使用 hashes/logs 两个数组分支的 oneOf，`[]` 会同时匹配两者。`getlogs-empty-array-overlap.json` 只将该方法 result 的 oneOf 改为 anyOf，保留当前公开双分支模型和非空分支约束，使空结果合法；不修改原始 bundle 或通用 oneOf 规则。生成层能解析 hash 数组，不代表受保护方法接受该分支；生产方法仍只接受 logs。非法混合数组、null 和非数组不因该修正成为合法结果。

## 命名、版本与新鲜度

path override、title override 和稳定回退仅决定 Go 名称，不得改变标准语义。路径保留 composition kind 与原始 index；不保留旧合成路径兼容别名。语义 fingerprint 排除 title/description，但包含约束、nullable、composition 与子值语义。

公开模型及其可达分支须固定语义名称，不能把遍历顺序触发的 `2` 等碰撞后缀作为长期接口命名政策。独立交易查询与区块内嵌交易因有效 nullable 合同不同，应分别命名、保持各自约束；去重不能抹掉这一区别。当前查询union及五分支已固定为 `Transaction`、`SetCodeTransaction`／`BlobTransaction`／`EIP1559Transaction`／`AccessListTransaction`／`LegacyTransaction`；内嵌区块使用 `BlockTransaction` 及 `Block` 前缀五分支。显式名称按完整语义fingerprint预登记，冲突直接失败，不以自动后缀掩盖。旧数字后缀名已替换，属于公开生成类型名变更。`SimulateBlockReference`保留为同源`BlockReference`的生成别名及构造器shim。

扩充请求生成覆盖时，根选择必须明确 method、参数序号及必要的 schema 子路径，保留完整来源定位和所选节点摘要；只生成所需子模型，不把有重叠分支的整个订阅参数 union 当作某一业务查询。当前requestRoot已支持RFC 6901 JSON Pointer；收据订阅选择`eth_subscribe.params[1]/oneOf/2`，固定所选紧凑schema摘要，路径／分支漂移失败。源路径、节点摘要、稳定名称与别名进入生成审计，并有独立验证；调用方不手工裁剪schema。

返回模型接入前还须核对该方法实际提交的 Value 能否满足目标有效 schema。生成模型已存在不代表当前受保护投影字段齐全；不得从代表源 Raw 补必填字段、制造零值或放宽生成校验来接通迁移。模型的结构检查、对象内部完整性、方法请求绑定与裁决信任分别由现有 owner 承担；共享对象检查须覆盖查询与订阅事件，不能仅凭查询 admission 已接通便删除订阅 decoder 的校验。订阅事件仍须独立执行其事件形态与对象检查；不再存在同源 Pull 路径可供复用。

生成时要求两个bundle的版本与 `spec.Version()` 一致；生成文件在包初始化时检查版本。这是生成期检查和运行时init guard，不是编译期校验，也不可能由测试函数抢先于init执行。

`ethapi/types.audit.json` 由同一次编译产生，记录来源与完整库存、Manifest 摘要、Overlay 定义和逐目标应用、有效根摘要、结果入口、公开模型／别名及全部来源路径、标量严格校验与表示政策、节点完整约束和对象构造政策。模型去重不能使其他 method/path 消失；数组、required、null、组合、const／enum、数值范围和对象开放性也可追溯。

覆盖记录只陈述编译器可证明的上游存在／收录／生成事实，不导入 runtime 生成 `consumed: true`。真实消费由下游合同互锁测试、对象测试和 typed 入口测试补证；字段级消费与完整根消费不能混写。方法绑定、32 字节 storage 要求、内容承诺及 protected 编码政策是额外业务约束，不是生成器缺失的 schema 约束。

审计不写时钟、临时绝对路径或机器差异。生成 Go 摘要证明身份，重新生成证明新鲜度，执行正反例证明被测行为；三者不能相互代替。未选择请求根、顶层 RPC 错误及缺少官方向量的方法如实保留覆盖边界。

CI 和 release 将五份产物写入临时目录逐份比较；specsync 同时生成、复制并在隔离候选中验收 typedresponse。audit 包含 types、两份 response Go 文件及 `typedresponse/block.gen.go` 的摘要。新鲜度不能单独证明语义正确，版本字面量、源码片段或函数数量测试不能替代独立行为验证。

## 独立验证

1. 原始官方 schema conformance 使用未修改来源与原始 .io，和应用勘误后的有效合同分开报告。
2. 所有方法共用向量枚举；原始成功 result 经生成入口往返，核对声明内容、输出有效性、幂等及 presence。顶层错误不进 result parser，未覆盖错误 schema 明确列出。
3. 受保护 parity 与生成往返分开；每侧必须独立成功，双方拒绝不能算 parity 通过。Block／Transaction／Receipt 等的对象保护与规范 schema 分别验证。
4. 独立负例覆盖 const／pattern／bounds、optional 出现值、非 nullable null、精确数、分支重叠和不支持形态。现场生成／编译／执行 parser，不用另一套共享实现产生全部预期。

CallMsg 与 Simulate 请求根执行 JSON 安全检查后使用私有子 parser；直接调用子模型公开构造器也有根检查。直接构造 Go 值的使用者仍须满足不变量；入口按合同重新验证，Marshal 不重复整树解析来冒充准入。union 额外验证选中分支数量和 nullable 状态，开放请求 extras 编码验证原文安全及 key 碰撞。

生成的对象、union 和方法结果根构造器统一在根调用 `jsonsafe.Parse`，检查完整 JSON 的大小、深度、重复 key、每对象成员数和整文档 `MaxValues=1<<20`；私有递归 parser 借用 `jsonsafe.Value`，不为每层子对象重建 map 或重新完整 Parse。独立 native 标量构造器保留自身严格模式与长度检查。数组在元素验证成功后才增长 typed 切片，失败结果不为所有敌对元素预分配槽位。安全检查与 schema 忠实性分别验收，借用子树定位仍可能重扫，不宣称整链物理单遍。

## 固定来源与向量

固定来源 [`981aa66d79364be8322a9c358aaf0a571cca0873`](https://github.com/ethereum/execution-apis/tree/981aa66d79364be8322a9c358aaf0a571cca0873) 已包含 blobVersionedHashes 数组、prevRandao bytes32、balance-only overrides、VM 消息和 Payload 对象类型的官方修复。仍存在的来源缺口独立处理：

- `transaction-query-pending-context.json`：仅为独立 transaction query 的四个 inclusion 字段保留 required-but-nullable；不影响完整区块内嵌交易。
- `simulate-block-state-calls-items.json`：将 array 上原有 block execution properties 原样移入 object items；不添加客户端数量限制、默认值或时间规则。生成的强类型请求消费修正后的结构，方法语义检查保持独立。
- `getlogs-empty-array-overlap.json`：只解除该方法空数组的 oneOf 重叠，不改变方法的 logs-only 保护政策。
- `data-whole-bytes.json`：依据 EIP-1474 的完整字节定义，将 DATA 的 `^0x[0-9a-f]*$` 显式修正为 `^0x([0-9a-f]{2})*$`。一份规则覆盖当前 14 个结果根、9 个请求参数根、69 个节点，应用于上述结构勘误之后；保留空 DATA 和前导零，不影响 StorageKey、HexByte 或 QUANTITY。原始 schema 仍保留其允许半字节的缺口，独立 conformance 不偷偷套用该修正。

该来源新增官方 block/Simulate slotNumber，byte pattern 与 net_version 十进制范围也有变化。业务保护域与生成接受域分别审阅；完整区块仍按既有 header 哈希及内容承诺检查。HexByte 先检查原始 lowercase/non-empty 约束，再在分支安全时折合合法前导零；来源响应的大写 hex 前缀或字符不再预先修复。`net_version` 的实际方法根与生成结果共享严格十进制校验，允许零，拒绝 `+`、冗余前导零、负零及负非零值。时间默认和递增关系留在方法语义，不塞入 schema 勘误。

## 可复现同步与候选验收

`specsync` 统一调度来源获取、按 Manifest 提取、原始向量核验、Overlay 诊断、双向 diff、候选生成和隔离验证。三种输入互斥；失败不切换模式或回退联网：

```sh
go run ./cmd/specsync -commit <full-commit> -out /tmp/candidate
go run ./cmd/specsync -upstream-dir <clean-official-checkout> -out /tmp/candidate
go run ./cmd/specsync -openrpc <file> -vectors-dir <dir> -source <material-source.json> -out /tmp/candidate
```

联网模式只获取显式完整 commit 并运行其官方 specgen。离线 checkout 模式核对完整 HEAD、官方 origin 和无改动输入，使用本地已有工具链与依赖。离线材料模式验证 OpenRPC 摘要、向量库存和每个文件的原始摘要，不运行上游构建。其 metadata 为 `MaterialSource{source,vectors}`；成功准备候选后输出的 `material-source.json` 和 `openrpc.json` 可直接用于再次离线复现。

来源可信度与 SHA 一致性分开。官方材料模式只接受当前工作区已审定的来源／构建／向量身份；新官方 commit 通过联网固定来源或核验本地 checkout 进入。任意本地文件附自报 SHA 不能提升为官方来源。`category: fixture` 可演练抽取、诊断、真实生成和编译，永不具有生产发布资格；无参生产 `Read()` 拒绝把 fixture 当内嵌官方来源。

工具链可通过 `-go-tool <installed-go-executable>` 显式指定；默认依次检查可用的本地 GOROOT 与 PATH，验证安装目录和实际 Go 版本，再使用具体编译器路径。发布使用 `-trimpath`，运行时 GOROOT 为空也能发现已安装的 Go，不能依赖构建机器路径。报告记录实际工具链，联网官方构建的 SOURCE 同样记录实际编译器版本。所有 Go 子进程固定 `GOTOOLCHAIN=local`；离线进程另设 `GOPROXY=off`、`GOSUMDB=off`、`GOVCS=*:off`。缺失工具链或依赖明确失败；不自动下载工具链。普通 `go run` 启动器仍须由执行环境预先准备，已发布的 specsync 二进制直接执行不依赖该启动器。

`-out` 必须是全新仓外目录。活动 VERSION、原件与生成物从不临时替换；候选写入 staging 后整体移入输出目录，失败保留 `report.json` 并标未就绪。`-prepare-only` 只形成来源和诊断，`ready` 必须为 false，不能冒称已编译／测试。

默认验证复制当前实际工作区（含未提交文件，排除 Git 内部状态），检测复制期间源文件变化，再在同一快照替换候选 spec／Manifest／ethapi／response／typedresponse／audit。生成 Go 的 init 版本互锁与候选 VERSION 保持同一快照。生成成功后执行全仓 `go test -p 2 ./...`、`go vet ./...` 和 `go build ./...`。固定版本来源断言与历史 oracle 随升级审阅更新；工具不保证任意新 commit 无人审阅即可通过。fixture 仅执行真实生成和隔离候选编译，消费测试明确标为不适用并说明非官方身份。

输出目录包含 `spec/`、`generated/`、`workspace/`、`snapshot.json`、`logs/`、原始输入材料和 `report.json`。报告绑定前后来源、Manifest、完整源码快照和产物摘要，附真实命令、状态、日志文件及摘要。`ready=true` 表示适用的本地候选验证成功；`publishable` 仍为 false，代码审阅与外部 replay 另行提供，不自动提交、推送或虚报 replay。

```sh
go run ./cmd/specdiff -before-dir internal/rpcschema/spec -after-dir /tmp/candidate/spec -json
go run ./internal/rpcschema/gen -source-dir /tmp/candidate/spec -manifest internal/rpcschema/manifest.json -out /tmp/types.gen.go -audit-out /tmp/types.audit.json -response-out /tmp/response -typed-response-out /tmp/typedresponse
```

`specdiff` 同时比较 result 和 request：方法增删、参数数量／顺序／名称／required、完整 schema 关键词和对象字段顺序。原始字节摘要另行保留，不能用 canonical 排序吞掉输出顺序变化。`-check` 是无差异门，出现来源字节变化即失败；历史 `conformancePassed`／`replayPassed` 布尔迁移记录仅为历史证据，不作为新升级验证入口。

`specsync` 汇总原始定义差异、逐目标 Overlay 状态、有效定义差异，以及生成公开类型／签名和 ethapi／response／typedresponse／audit 产物差异。原始 conformance 按原始 schema 报告；有官方缺陷时如实列出，不能借有效修正伪造原始通过率。当前 226 个 `.io` 文件包含 227 次 RPC 交换，其中 185 个成功结果和 42 个顶层错误；文件数与交互数不混用。

## 维护与实际消费验证

来源、Manifest 或编译能力改变时，按上述工具准备候选，再执行该层独立测试和已有 CI／release 门禁。单元测试覆盖 Overlay 局部漂移／退休／失败原子性、目标外旧 DATA 逃逸、请求参数变化、离线模式互斥、错误摘要、缺失向量和 fixture 来源隔离；真实 fixture 用实际 `-trimpath` 发布形态的 specsync、不同 VERSION 和完整快照执行生成与编译，同时验证空 GOROOT 下的工具链发现与活动版本隔离。

运行时方法先检查原始 JSON 与具体官方形态，再执行对象、请求和协议规则。比较键、typed uint64 范围、storage 固定字节宽度及内容承诺保留各自责任。`rpcschema/codec` 不反向调用 ethapi；生成模型和实际消费者共享严格原语，来源响应不再通过宽松转换取得官方身份。

实际消费由 [`standard_consumption_test.go`](../../internal/rpccall/methods/standard_consumption_test.go) 枚举实际注册读方法并执行方法引擎的正反例，再用独立有效 schema 检查成功输出；typed 范围与对象内容关系由各入口合同测试补证。每个 source 的错误大小写 key、非规范数量或 decimal、非法 null、缺失必需 timestamp 均按严格合同拒绝或归入未知成员，不修复后参与官方裁决。

AccessList、FeeHistory 和 Logs 使用完整生成结果根；Log 的 `Validate` 与 `EncodeOne` 共享官方字段检查，optional blockTimestamp 的非法值在方法绑定前即被拒绝。交易、区块、收据及 nullable/数组外层按实际入口核对；reference/header 范围不等同完整 Block。`Syncing` 的 schema 布尔分支没有 const false，因此对象 owner 继续明确拒绝 true，不能从通用生成类型反推更宽的方法保证。

更多方法限制和发布行为说明仍归 [方法合同](method-contracts.md)、[返回值合同](return-value-design.md) 和 [路线图](project-roadmap.md)。新增收紧必须在消费审计与发布说明显式列出。

本轮响应形态、私有解析复用和未知字段交付的最终验收状态以 [官方响应与未知字段](response-aggregation.md) 及实际测试记录为准，历史性能证据不自动证明新路径的成本或正确性。
