# 核心协议隔离：阶段记录与实施验收

更新：2026-12-01。本文保留协议隔离的研究与前一阶段验收历史；**现行取舍和本轮验收以第 15 节为准**。用户已明确允许必要的工程减法：成熟原语可窄依赖 geth，模型和接受政策继续自主，不再追求绝对零导入或全算法生成。正式合同见 docs/design/protocol-generation.md 和 protocol-primitives.md。此阶段文件继续纳入 Git，其余临时资料保持忽略。

## 1. 五项前置规划：保持原编号

| 项 | 决定与状态 |
| --- | --- |
| 1. 默认链身份 | `ChainID=0` 不验证预期链身份；需要限定网络时由调用方显式配置 chain ID。已在正式 DX 合同补一句说明，不改默认值、不自动选网。 |
| 2. 来源独立性 | endpoint 是投票成员，不证明基础设施或运营者独立；选源是调用方配置责任，不增加 failure-domain 推断或分组。已在正式 DX 合同补一句说明。 |
| 3. Client 总资源准入 | 暂缓。不增加共享预算、全局内存管理或并发 admission；现有每流预算不等于进程 RSS 硬上限。 |
| 4. 同步 Audit | 暂缓。保持同步回调，不增加异步队列、超时、丢弃或持久化策略；慢回调可能延迟调用、流处理或关闭。 |
| 5. 核心与 geth 隔离 | 当前主线。协议与接受规则自主；现行明确许可 RLP 的 3 个 geth 原语包闭包。零导入为历史阶段，不再是完成指标。收敛实现与验收见第 15 节，既有发布阻塞见第 14 节。 |

内部 utils 是否继续优化单独待定，不借第 5 项扩大性能重构范围。第 3、4 项的潜在问题没有因此被证明不存在或得到修复。

## 2. 第 5 项的目标与已确定原则

- 公开与核心业务模型由项目拥有，以官方定义为语义依据；不依赖 geth／reth 等完整客户端的内部名义类型定义来决定接受域。
- `ethapi` 继续由固定 execution-apis 来源、显式审定勘误与唯一 Manifest 生成，不能另立一套公开业务类型。
- 用户进一步确认：内部协议定义／解析沿用 `execution-apis → ethapi` 的设计原则，以固定官方来源、显式兼容规则和可审计生成器履行规范；日常审计集中于兼容层与生成规则，生成物用确定性再生成和独立向量核对。协议规则来自 EELS／EIP 等相应官方来源，不能声称 RPC schema 已含全部编码事实。
- 协议编码、内容承诺和必要的内部计算表示应有独立责任边界；adapter 仅负责 geth 兼容输入／输出及错误交付，不承接核心验证责任。
- 用户观察 Alloy 有独立 RLP 仓库及独立类型体系，将其作为架构参考。本轮已核对研究快照、源码角色和声明许可证（§12）；它是独立 Rust 实现，不是 Ethereum 官方来源或可直接 Go import 的库。未决定复制、移植或引入依赖。
- “官方定义为基准”不等于所有运行时代码都能从 JSON schema 生成。生成范围、自有实现范围、可复用基础库及维护成本需要明确评估，不能预先锁定全自动翻译或手写全套算法。
- 固定成员／分母、reference、请求绑定、原始材料、错误阶段、查询与广播的接受域保持；内容自洽不升级成共识、执行有效性或 finality 证明。

## 3. 已完成的第一批隔离

### 原生错误与 adapter 交付

- `rpc.ErrNotFound = errors.New("not found")`；根入口导出 `ethguard.ErrNotFound`，原生查询、回执等待、诊断及测试消费者使用原生 sentinel。
- adapter 业务返回映射为 `ethereum.NotFound`；capture、`CallResult.Err` 与 Audit `CoreErr` 保留原生错误，兼容映射不设置 `AdapterErr`。
- 已有公开消费者测试覆盖 sentinel 分离、capture／audit 结论一致及合法 null 的 Decision 保留。

### 普通标量工具与门禁

- client／typed 普通 DATA、QUANTITY 及请求编码移除 geth hexutil，复用生成模型、ethcodec 与标准库；保留位宽、hex 既有兼容、nil／空字节和负标签合同。
- runtime 移除直接 geth 错误／hex 工具依赖；交易索引不再携带 geth 标量类型；receipt bloom 的 hex 输出改用标准库，bloom 算法未替换。
- `internal/verification/architecture_interlock_test.go` 禁止核心直接导入 geth 根包和 `common/hexutil`；client／runtime 禁止直接导入任何 geth 包。
- 正式边界已同步到 [拓扑](../design/codebase-topology.md)、[兼容政策](../design/go-ethereum-compatibility-policy.md)及[返回值合同](../design/return-value-design.md)。

这些改动不等于原生生产依赖图已脱离 geth。

## 4. 迁移前依赖与验证责任（历史基线）

| 责任 | 当前主要位置 | 核验范围与替换注意 |
| --- | --- | --- |
| Header 编码／hash | `internal/ethobject/calculation/header.go`、`header/header.go` | 字段与声明 hash 自洽；历史及新增 fork 字段不能遗漏，不重算状态或执行结果。 |
| RPC 交易 payload | `calculation/transaction.go`、`transaction/candidate.go` | Legacy／2930／1559／4844／7702 构造、hash、签名数值与请求绑定；不恢复证明 RPC from。 |
| typed 交易桥 | `internal/typed/decoder.go` | 部分路径仍使用 geth Transaction JSON decoder；不能将其接受规则默认为官方标准。 |
| 广播交易字节 | `transaction/signed.go` | 二进制 envelope、签名可恢复性、本地 hash；与 RPC admission 不同，不自动增加 txpool／执行检查。 |
| Blob sidecar | `transaction/signed.go` 及其 geth decoder | payload identity 与原始网络 envelope 分开；现有成功解析不证明 KZG 或 commitment/versioned-hash 一致性。替换须覆盖实际支持的 sidecar 版本。 |
| Bloom 构建／查询 | `receipt/receipt.go`、`subscription/logs_filter.go` | address/topics 的 bloom；阴性用于排除，阳性不是完整内容证明。 |
| Receipts root | `receipt/block_commitment.go`、`calculation/receipt.go` | 完整有序批次的共识编码与根；普通 receipt 查询不因此具有完整 root proof，非共识字段另按方法合同。 |
| Body commitments | `block/block.go` | transaction／withdrawal MPT 根、uncle-list hash；withdrawals 此处不是 beacon SSZ root，uncle hash 不是 trie。 |
| 内部计算载体 | ethobject、typed、subscription 的 `common`／`core/types` 使用 | 除算法外仍有 hash/address 转换与私有内容视图；不把换名、alias 或隐藏 import 当作依赖消除。 |

主要剩余 geth 包为 `common`、`core/types`、`crypto`、`trie`，并通过这些包传递依赖 RLP 等实现。根包不需要 ethadapter／ethclient 与根包不链接 geth 是两个不同结论。

## 5. 官方来源研究：已确认与未证明

### 已确认

- [execution-apis](https://github.com/ethereum/execution-apis) 定义 RPC；项目当前 pin 为 `981aa66d79364be8322a9c358aaf0a571cca0873`。该版本 [Engine API payload](https://github.com/ethereum/execution-apis/blob/981aa66d79364be8322a9c358aaf0a571cca0873/src/engine/paris.md#executionpayloadv1) 将交易字节内部格式引用到 EIP-2718，不提供完整的通用协议编码 schema。
- [EIP-2718](https://eips.ethereum.org/EIPS/eip-2718) 明确 typed envelope 与有序交易／收据 trie；payload 是 opaque bytes，未来不保证都使用 RLP。
- [EIP-1559](https://eips.ethereum.org/EIPS/eip-1559#specification) 分别规定 signed payload、签名摘要与 receipt 的序列；不能按 JSON 属性顺序推导。
- [EIP-4844](https://eips.ethereum.org/EIPS/eip-4844) 分开定义交易 payload 与带 sidecar 的网络表示；[EIP-4895](https://eips.ethereum.org/EIPS/eip-4895) 定义 withdrawal RLP 与执行层 trie commitment。
- EELS 是官方可执行 Python 参考规范。本次读取快照为 `b4520550591e1fdac0d18424f10c7d34e9cb3887`：其中 [blocks.py](https://github.com/ethereum/execution-specs/blob/b4520550591e1fdac0d18424f10c7d34e9cb3887/src/ethereum/forks/prague/blocks.py)、[transactions.py](https://github.com/ethereum/execution-specs/blob/b4520550591e1fdac0d18424f10c7d34e9cb3887/src/ethereum/forks/prague/transactions.py) 有有序 dataclass、envelope 分派和显式签名摘要函数；[MPT](https://github.com/ethereum/execution-specs/blob/b4520550591e1fdac0d18424f10c7d34e9cb3887/src/ethereum/merkle_patricia_trie.py) 有可执行定义。
- EELS 使用 [ethereum-rlp](https://github.com/ethereum/ethereum-rlp)，其 dataclass 编码按字段顺序执行。本轮研究按 EELS 锁文件固定 `ethereum-rlp 0.1.6`／`ethereum-types 0.4.1` 及字节身份（§11）；生产 pin 仍需覆盖审定，不能只固定 EELS 文件。
- 当前 `internal/wiregen` 只编译 JSON schema；[现有生成合同](../design/wire-codegen.md)明确将方法绑定、内容承诺留给独立 owner。协议生成是缺失的新能力，不是现有生成开关。

### 尚未证明／选定

- 已运行并由主控复验有限 Python AST → IR 探针（§11）；尚未生成或编译 Go，完整控制流与跨语言语义保留仍待证明。
- 上述 EELS 快照仅为研究身份，不是生产来源选择；须确定支持的历史／正式 fork、新增 Header 字段与 sidecar 格式，不能自动使用默认分支最新规则。
- 未选定 RLP／MPT／密码学基础实现，也未承诺自写、引入库、移植或全部生成。
- 不能手写一份协议字段／签名域表后将其标成“官方自动生成”。人工命名／映射与规范事实必须分别审计；未知语法、未知字段、表达式漂移不能默默跳过。

## 6. 外援任务与交付合同

本轮两个子 agent 已分别完成有限来源提取实验和基础库候选调查，主控完成消费者盘点、探针复验及整合（§9–§13）。以下仍是完整生产迁移的交付合同；有限探针与库调查不代表所有条目已完成，也没有直接替换生产协议。

1. **来源与覆盖清单。** 将当前所有 hash／编码／验签／bloom／root 调用映射到固定官方文件、符号、fork 和外部向量；覆盖 query、typed、broadcast、subscription，不只看 calculation 目录。
2. **独立类型与编码方案。** 对照 Alloy 等独立库的实际架构，评估项目自有计算类型、现有 ethapi 映射、可生成结构及可复用原语；列明 Go 适用性、许可证、维护者、依赖和升级成本，不预设使用 reth/geth 内部定义。
3. **生成可行性证据。** 如推荐 EELS 提取，给出受支持 AST／类型／表达式集合、确定性产物、来源审计及上游漂移失败示例；一个对象的试验只证明该子集，不冒称全协议完成。
4. **行为差异清单。** 分开结构解析、签名数值检查、恢复、请求绑定及完整执行有效性；标明当前对历史 high-S、chain ID、整数范围、receipt root/status、Header presence 与 blob envelope 的实际接受域，差异交由主控／用户裁决。
5. **独立验收方案。** 固定官方 raw bytes／hash／root 正反例，并说明预期由谁生成；geth 可作差分 oracle，不能作唯一事实源。官方向量的完整有效性结论也不能机械套入本项目较窄的检查合同。
6. **完整迁移计划。** 一次列全生产消费者、需要删除的 geth 桥与过渡表示、直接调用者测试及最终 native 依赖门禁。不得靠 alias、移动到 helper、放宽输入或删掉验证宣布完成。

选型达成前保留现有协议计算，不将隔离门禁误写为 native graph 已无 geth。内部 utils 优化及第 3、4 项保持独立。

## 7. 已有验证证据与限制

第一批代码最后修改后的验收环境为 Windows、Go 1.27.3、`GOTOOLCHAIN=local`；`go.mod` 仍声明 Go 1.26.11，没有改工具链合同。

定向检查覆盖 typed、transaction／receipt 对象、methods、facade、integration 与 architecture；client、livecanary、soak 在所用 selector 下没有匹配测试，只完成该命令的编译／测试初始化。使用的原始命令为：

```sh
GOTOOLCHAIN=local go test ./internal/client ./internal/typed ./ethadapter ./internal/ethobject/transaction ./internal/ethobject/receipt ./internal/methods ./internal/verification/facade ./internal/verification/integration ./internal/verification ./internal/diag/livecanary ./cmd/soak -run '(NotFound|Scalar|DecodeGasEstimate|AdmittedReceiptNull|CandidateBindings|CandidateBindingError|CandidateInBlock|CanonicalBloom|TransactionProcessorBinding|TransactionInBlock|PendingTransactionCount|TypedStateHashWire|StateRef|FeeHistory|TypedCallContract|T082Call|CallRevert|TypedBalanceAt|TypedSuggestGasPrice|TypedLocalObservations|SyncWritePolls|IndependentBindDeployBackend|ArchitectureDependencyInterlock|DefaultBuildExcludesEthclient)' -count=1
```

该命令首次整体失败：新增 adapter NotFound 测试漏装参考头，业务查询前就在 anchor 阶段失败；其他所列包通过。补齐 `contractInstallBlock` 夹具后，仅复验受影响的 adapter 合同：

```sh
GOTOOLCHAIN=local go test ./ethadapter -run '^TestIndependent(NotFoundCompatibilityPreservesNativeConclusion|BindDeployBackendConsumesHTTPAdapter)$' -count=1
# 通过；包输出 2.517s。
GOTOOLCHAIN=local go test -tags anvil ./internal/verification/anvil -run '^$'
# 编译通过；没有启动链或执行 Anvil 测试。
```

第一批未运行全仓测试、race、真实 provider、实际 Anvil、完整发布检查或协议生成实验。后续本轮的依赖盘点、定向合同回归和有限源码提取实验分别记录于 §10、§11，不扩大第一批证据范围。

## 8. 接续入口

当前路线已收束到“兼容层＋固定官方来源＋受审计生成规则”。第 5 项的双 agent 评估及主控整合见 §9 起；后续接续应先闭合协议来源覆盖、接受域差异和 Go 生成／原语验证，再按完整消费者清单实施迁移，不重新做已完成的 NotFound／hexutil 隔离。正式入口：[标准生成](../design/wire-codegen.md)、[方法合同](../design/method-contracts.md)、[订阅合同](../design/subscription-contract.md)、[拓扑](../design/codebase-topology.md)。

保存使用本机既有 Git 身份；不复制另一台电脑的身份／签名／凭据，不推送、不发布。旧临时交接文件中的历史提交和完整验收不自动成为当前基线。


## 9. 本轮确认：同源生成与审计收束

用户已确认以下方向；具体生产 pin、基础库组合与生成能力仍按证据选定。

### 来源与生成链

```text
固定 execution-apis ＋审定 Overlay → 既有生成规则 → ethapi
固定协议参考来源（EELS／EIP 及其类型／RLP 依赖）
  ＋显式来源修正／兼容映射 → 有来源身份的协议 IR → 内部计算表示、编码／解析
入口的 provider 兼容处理 → 经检查的 ethapi 值 → 同源内部协议投影 → 对象检查
广播原始字节 → 同源协议解析 → 当前合同要求的签名检查与 payload identity
ethadapter ↔ 原生公开表面；geth 名义类型和兼容交付留在外围
```

“同源”指协议事实可回溯到固定官方来源、所有产物共享同一事实链。RPC schema 与执行协议参考属于各自职责的官方来源，不要求它们是同一个文件。字段名、JSON 表示与协议表示的对应关系属于显式审计输入；字段顺序、位宽、envelope 和签名域不能在多个生成器／消费者中重新手写定义。

标准勘误、provider 输入兼容和 geth 类型转换继续分别留在既有 owner；不能把 provider 习惯加入官方原始材料，也不能让 geth decoder 成为原生解析的第二套接受规则。内部协议表示为计算所需的私有生成物，不增加第二套公开业务类型。原生 `BinaryTransaction` 仍只消费 `MarshalBinary` 冻结字节合同，不依据调用对象的 geth 身份解释协议。

### “审计规则覆盖生成物”的成立条件

1. **来源固定且闭合。** 固定文件、符号、fork、依赖版本和原始摘要；选定协议根的可达字段、类型、编码分支和表达式都纳入覆盖账本。缺失或新增分支不得被默认忽略。
2. **兼容与表示映射显式。** 记录原因、适用域、来源依据和退出／漂移条件；名称转换与协议事实分开。超出既有项目合同的执行检查不自动迁入。
3. **提取与生成保留语义。** 生成规则对明确支持的语法和操作给出确定含义；未知类型、表达式、可选字段策略或派发形式使生成失败。生成失败不输出可使用的部分产物。
4. **产物确定且实际使用。** 相同输入字节生成相同 IR、Go 和 audit；消费者导入生成物，禁止回落到手写影子模型或 geth JSON 桥。编译、来源覆盖门和新鲜度门共同约束接入。
5. **独立行为证据。** 固定官方／独立来源的 bytes、hash、root 正反例验证生成规则及基础原语；另以公开消费者回归证明错误阶段、绑定、presence 和原始材料身份。geth 只作差分参考。

上述条件允许把人工审计集中在来源选择、兼容规则、生成器及基础原语依赖，减少逐份审读生成物；不是仅以“自动生成”替代覆盖、正确性和真实消费证明。“无损”限定于声明支持的规范与表示合同，不表示所有 RPC 字段都受到内容承诺保护，也不升级为执行有效性或共识证明。

## 10. 本轮原生消费者基线与迁移范围

在 Windows／Go 1.27.3、`GOTOOLCHAIN=local` 下，`go list -deps -f '{{.ImportPath}}' .` 实际列出 **32 个** `github.com/ethereum/go-ethereum` 包。核心生产源码（排除测试、testkit 和 diag）有 **8 个包、21 个文件**直接导入 geth。这是迁移前基线；没有宣称原生已独立。

| 生产消费者 | 文件数／入口 | 迁移与删除要求 |
| --- | --- | --- |
| calculation | 4：`header.go`、`transaction.go`、`receipt.go`、`scalars.go` | 由同源内部表示接替 geth Header／TxData／Receipt／Withdrawal 和 common 标量；字段映射可审计，不复制协议事实 |
| transaction | 3：`transaction.go`、`candidate.go`、`signed.go` | RPC 选中分支、请求绑定、二进制 envelope 和签名检查共享协议定义；删除 geth payload／signer 依赖 |
| header | 1：`header.go` | 保留原始声明 hash、兼容投影、optional presence 和 hash 对照；替换私有 Header 返回表示 |
| receipt／log | 4：receipt 的 `receipt.go`、`block_commitment.go`、`binding.go`；log 的 `binding.go` | 更换 bloom／receipt 共识编码／有序 MPT 根及 hash 标量；保留元数据、root/status 与请求绑定的不同证明范围 |
| block | 2：`block.go`、`decode.go` | 更换交易／withdrawal trie、uncle-list hash、空根常量和临时 body 载体；不能把 withdrawal trie 换成 SSZ |
| typed | 1：`decoder.go` | 删除 `transactionWire` 的 geth JSON decoder；调用已选中官方分支的同源协议投影。调用方构造值仍须再校验，输入与响应错误分类保持 |
| subscription | 6：`content_subscription.go`、`logs_subscription.go`、`logs_filter.go`、`logs_content.go`、`receipts_subscription.go`、`receipts_content.go` | 更换私有 Header／Transactions／Bloom；连同持有期、预算预留与释放检查迁移，保留完整内容证明后过滤和 bloom 阴性排除规则 |

直接 import 清单之外，必须同步迁移经返回值推断而消费 geth 表示的调用者：`internal/client/transaction_reads.go` 的输入 payload hash 绑定；`internal/methods/reference_binding.go`、`block.go` 的 Header／父链与请求绑定；`internal/runtime/common_head.go` 的参考头解释；以及 `internal/runtime/write.go` 的广播预检。`methods/transaction_by_hash.go`、`transaction_in_block.go` 和 `ethobject/block/encode.go` 仍须通过原生合同回归。它们当前无需直接 import geth，故仅扫 import 不能代替完整消费者迁移。

后续实施的依赖门禁同时检查所有核心包的直接导入以及原生根入口的传递依赖。测试／差分 oracle 与 ethadapter 可按明确例外继续使用 geth；对包含 adapter 的整个 `./...` 依赖集合要求没有 geth 不符合兼容表面的目标。

### 必须保持或显式裁决的行为

- RPC 交易按已选中 `ethapi` 分支检查；例如 Legacy 的开放扩展字段不能被 DynamicFee 的字段语法再次校验。原生 typed 桥当前仍有 geth 解码，统一路径时需记录这一差异。
- 查询的签名数值检查与广播的恢复检查分开；当前计算桥调用 `ValidateSignatureValues(..., false)`，不能无条件套用现代执行规则的 low-S／chain ID 限制。历史 high-S 的全路径行为仍需独立向量补齐，不能仅凭这一调用宣布全部通过。
- 广播接受自身 chain ID 的可恢复签名（已有 typed chain ID 为零及异于 provider 的用例）；完整原始 envelope 继续作为发送字节，payload hash 不代表 sidecar 或 KZG 已验证。
- 类型宽度来自所选官方定义与本项目检查范围；不得用 Go 定宽类型或依赖库构造限制悄悄缩窄。Legacy 大 chain ID、各种交易字段的现有范围须逐项对照。
- Receipt 同时出现 root/status 时，当前 root 承诺只使用 root，额外 status 留在官方 JSON；省略 type 可仅在私有 root 计算中由对应交易补足。不能在迁移中悄悄丢字段或扩大证明。
- Header optional null→缺失是显式兼容规则；新 fork 的字段顺序／presence 必须有相应官方来源，不能仅从当前 geth 可选字段列表推导。

### 本轮实际检查

```sh
GOTOOLCHAIN=local go list -deps -f '{{.ImportPath}}' .
GOTOOLCHAIN=local go test ./internal/ethobject/transaction ./internal/ethobject/header ./internal/ethobject/receipt ./internal/verification/facade ./ethadapter -run '^(TestCalculationUsesSelectedEthapiVariantGrammar|TestNormalizeOptionalNullPolicyDoesNotHideMalformedValues|TestVerifyBlockCommitmentKeepsExtraStatusOutsideRootProof|TestVerifyBlockCommitmentPreservesPresenceAndInputOwnership|TestWriteSignatureRejectsEncodableUnsignedBeforeBusinessNetwork|TestWriteSignatureAcceptsSignedLegacyAndTypedPayloads|TestIndependentLegacyTransactionAcceptsArbitraryPrecisionChainID)$' -count=1
```

依赖盘点已完成；上列命令退出码为 0，五个包通过，共匹配七个顶层测试及其子例。该结果只证明当前实现的这些既有合同，不证明协议替换完成。本轮没有修改生产代码；未运行全仓测试、race、真实链或发布检查。


## 11. 有限协议提取实验：已复验的证据

任务 A 在本地临时目录实现并运行了 `protocol-source-probe/probe.py`；主控另行运行同一命令成功。没有修改 `internal/wiregen` 或生产协议计算。

- **固定来源。** EELS `b4520550591e1fdac0d18424f10c7d34e9cb3887` 的 Prague `transactions.py`；依据同一快照的 `uv.lock` 固定 `ethereum-rlp 0.1.6` 与 `ethereum-types 0.4.1` 的发行归档及 SHA-256，另锁定运行该 Python 子集所需的 typing 依赖。探针核对 45 个来源制品的字节身份。此组合是研究 pin，不是生产选型。
- **实际提取。** 从 AST 读取 `FeeMarketTransaction` 和 `Access` 两个 dataclass（合计 14 个字段，其中交易 12 个）、可达类型／别名、typed envelope 的选中编码与解码分支，以及 `signing_hash_1559` 的 9 字段前像表达式。IR 包含来源行号、AST 摘要和明确排除的类／函数，不靠手写交易字段表输出。
- **确定性。** 重复提取及不同 Python hash seed 的两个独立进程产出一致；本轮 IR SHA-256 为 `b460ed76a1e3450b076fb1f311c7dbc3e630ea838256cfbeff29cc83c4ff169e`。格式变化不改变审定语义身份。
- **同源行为比对。** 两个合成输入分别比较 signed payload 编码、官方 Python typed 解码回环与签名前像，共 6 个成功检查。输入覆盖空目标／空列表和固定地址／非空 access list／较长 data。
- **5 个解码拒绝。** 缺字段、多字段、整数前导零、所选官方定宽整数溢出、目标 union 无匹配宽度均被官方 decoder 拒绝。
- **7 个来源漂移拒绝。** 未支持类成员、增加已知类型字段、未知类型、未知表达式操作、引用未知字段、已知类型语义变化、已知表达式重排均失败；这些变异在内存中绕过原始文件摘要核验，实际验证 AST／IR 守卫，不能仅靠固定文件 hash 拒绝冒充生成覆盖。

```sh
python docs/tmp/protocol-source-probe/probe.py
# exit 0; source_artifacts_verified: 45
# semantic successes: 6
# expected decode failures: 5
# expected source drift failures: 7
```

**证明范围。** 这是“官方源码 → 有限 IR → 同源 Python 行为对照”的证据。底层类型和 RLP 实际执行固定官方 Python 实现，尚未翻译为 Go。签名函数的 Keccak 调用在探针中仅捕获输入前像，未验证 Keccak digest；未验证签名有效性、执行有效性或真实链。合成输入不是已发布的独立官方向量。解码控制流只提取选中派发边并锁定完整 AST，尚未完整编译。其他交易类型、Header、receipt、MPT、bloom、sidecar 和 Go 生成／编译都未被本探针证明。

**已发现的来源／接受域差异。** 此 EELS 快照的 FeeMarketTransaction 用 `U64` 表示 chain_id、`U256` 表示 nonce、`Uint` 表示 gas 和 fee；当前项目对 1559 chainId／fee 做至多 256 位检查，对 nonce／gas 做 64 位检查。直接照搬类型注解会同时缩窄和放宽现有域。下一步须结合对应 EIP、执行检查与项目查询／广播职责审定，将需要的修正写在来源／兼容规则中，再由同一生成链消费；不预先判定其中哪一方错误，也不直接把完整执行规则套入项目。类型提取完成不等于接受域提取完成。

同样，Prague 子集不能覆盖当前 Header 中的 `blockAccessListHash`／`slotNumber` 或全部 sidecar 表示；生产来源必须建立逐 fork 的支持清单后再选定。主控目前保留所有现行生产计算和接受域。


## 12. 官方库可用性与候选组合

任务 B 已核查固定来源、选定实现、依赖与声明许可证，并保存详细矩阵。这里区分 Ethereum 官方参考、其他项目的原语实现，以及可直接 Go import 的模块；“官方”身份不自动证明适用于本项目或某组向量独立。

| 责任 | 已核查来源／候选 | 本轮结论 |
| --- | --- | --- |
| RLP 与类型 | Ethereum 官方 `ethereum-rlp`／`ethereum-types`，Python，声明 CC0-1.0 | 可直接用于离线来源／参考执行；生产 Go 编解码仍需同源生成或经审计实现。在本轮检查集合中未核实到独立于 geth 的官方纯 Go 直接库 |
| MPT、bloom | 固定 EELS 的 `merkle_patricia_trie.py` 和 Prague `bloom.py`，声明 CC0-1.0 | 有可执行官方定义；Go 实现与向量仍是缺口。MPT 仅承接当前有序集合 root 责任，不扩大为完整状态数据库 |
| Keccak | Go 项目官方扩展库 `golang.org/x/crypto v0.57.0` 的 `sha3.NewLegacyKeccak256`，声明 BSD-3-Clause | 可直接 Go import，是候选组合中的低层原语；它不是 Ethereum 自有库。必须保持 legacy Keccak 语义，不能换成 SHA3-256 |
| secp256k1 恢复 | 独立非 Ethereum 官方 Go 模块 `github.com/decred/dcrd/dcrec/secp256k1/v4 v4.0.1`，声明 ISC | 可直接 Go import，优先作为最小 Go 候选验证；Ethereum 的签名长度、parity、r/s、历史 low-S 策略、摘要与地址转换仍属于项目受审计规则。当前两原语版本已存在于根 go.mod 的间接依赖，本轮未改依赖 |
| 官方恢复参考与原项目 | Ethereum `spec256k1` 研究快照提供 Rust／Python 接口，所读范围未确认许可证身份；bitcoin-core/secp256k1 `v0.7.0` 为 C，声明 MIT | 都不是本轮已核实可直接 Go import 的接口；引入绑定会增加构建职责，未选择生产使用 |
| KZG | Ethereum `c-kzg-4844 v2.1.8` 有 Go binding，声明 Apache-2.0，依赖 cgo/C 与 blst | 记录官方可用能力；当前广播责任不执行 KZG 证明验证，故不因隔离迁移增加这项职责 |

**研究版本对齐。** 库调查还读取了 `ethereum-rlp` 源码版本 `0.1.7`、commit `8c0a5af58259b3457952cdfa6a58f61fcface6df`。§11 的实际提取实验严格使用 EELS `uv.lock` 中的 `0.1.6`，并核对对应 tag commit `9067c50e696a6dbd604a5db6fd1b1aa144792806` 的关键源码字节。两者不能混称同一实验依赖，后续不能未经升级差异审计自动把 `0.1.7` 塞进该来源链。生产 pin 尚未选定。

Alloy 研究快照为 `494fa9418688f876845f0f05edbaf0e29c17f61a`，workspace 版本 `0.3.17`，声明 `MIT OR Apache-2.0`；仅作独立模块与 derive 设计参考。`go-ethereum/rlp` 即使只作为编码原语使用，仍会留下 geth 生产包依赖，不满足本阶段的原生依赖图目标。旧 `ethereum/py-trie`／`ethereum/pyrlp` 仓库入口在本轮查询重定向至 ApeWorX，不能仅凭旧路径称为当前 Ethereum 官方独立库。未核实到可用库是本轮搜索范围内的结论，不是全网不存在的证明。

### 可追溯的候选身份

- [RLP 0.1.6 编码实现](https://github.com/ethereum/ethereum-rlp/blob/9067c50e696a6dbd604a5db6fd1b1aa144792806/src/ethereum_rlp/rlp.py)、[ethereum-types 0.4.1](https://github.com/ethereum/ethereum-types/blob/611140497c635262ac949b3ba0b080818d9404ac/src/ethereum_types/numeric.py)。
- [EELS MPT](https://github.com/ethereum/execution-specs/blob/b4520550591e1fdac0d18424f10c7d34e9cb3887/src/ethereum/merkle_patricia_trie.py)、[EELS bloom](https://github.com/ethereum/execution-specs/blob/b4520550591e1fdac0d18424f10c7d34e9cb3887/src/ethereum/forks/prague/bloom.py)。
- [Go legacy Keccak](https://github.com/golang/crypto/blob/3f62bf119e84c6e35e8518a2958089ade622d1a3/sha3/legacy_hash.go)、[Decred 恢复实现](https://github.com/decred/dcrd/blob/1eff7272fddf441a1c722617337a8c44f9cec634/dcrec/secp256k1/ecdsa/signature.go)。
- [Alloy manifest](https://github.com/alloy-rs/rlp/blob/494fa9418688f876845f0f05edbaf0e29c17f61a/Cargo.toml)、[c-kzg Go binding](https://github.com/ethereum/c-kzg-4844/blob/e125905e5e01186e6ccb7a0ced4845bf7eddbcfe/bindings/go/main.go)。

### 独立向量与本轮验证范围

已保存 `ethereum/tests@c67e485ff8b5be9abc8ad15345ec21aa22e290d9` 的 RLP／Trie 样例、固定 EIP-155 的 signing bytes／hash 样例，以及 bitcoin-core/secp256k1 `v0.7.0` 的 recovery 边界样例。官方测试仓库的归属不能代替生成来源审计：所读 README 指定 geth evm t8ntool 作为生成参考，所读 `TransactionTests/ttSignature/libsecp256k1test.json` 的生成元数据也指向 evm。此类向量可以作回归参考，但独立证明还要结合 EIP 明示预期、原语原项目向量或固定官方参考执行。完整交易／块的 invalid 标签仍需分解到本项目实际负责的检查。

临时 Go 模块固定 x/crypto `v0.57.0`、Decred `v4.0.1` 及解析出的 x/sys `v0.48.0`；在 `GOTOOLCHAIN=local`、`GOWORK=off`、`CGO_ENABLED=0` 下，库任务和主控的 `go list -mod=readonly -deps` 均成功。主控数得 **131 个依赖包，geth 包集合为空**；这是候选模块的图，不是当前原生项目的图。

Go 向量探针未成功执行：第一次启动临时 test.exe 时提示文件不存在，固定 GOTMPDIR 后一次重试提示 `Access is denied`。两次都不能记为 hash／恢复向量通过；本轮按范围收束停止排查，保留日志。所读 Go 上游压缩 KAT 的内容也未包含 legacy Keccak-256 组，不把 SHA3 测试当作该算法证据。后续需在可执行环境实际跑独立向量并完成 Go RLP／MPT／bloom 的验证。

候选组合的含义是：官方来源驱动协议定义／解析生成，能直接复用的独立 Go 原语由固定库承担；尚无直接 Go 实现的官方参考需要明确生成／实现和维护责任。这不是已批准、已实现或已运行通过的完整生产替代组合。

## 13. 前置评估时的实施顺序与完成条件（历史记录）

1. **先闭合来源与差异。** 将所有生产消费者对应的协议根、fork、符号、类型依赖、外部向量列入同一来源账本；先处理 §11 的类型范围差异、Header 新字段及 sidecar 版本。fork 标识用于明确规则来源，不在缺乏链激活上下文时自动推断网络或升级为执行有效性检查。兼容修正与命名映射是显式输入，不能写在生成物里补丁式维护。
2. **完成一个 Go 生成切片。** 以已提取的 1559 子集为起点，生成私有协议表示、规范编码及受支持的解析／投影；建立从 `ethapi` 选中分支到协议字段的审计映射。用独立 expected bytes／hash 证明 Go 后端，并保留本轮未知语法、来源漂移和确定性检查。此步骤仍不得宣称完整迁移。
3. **扩展到完整现有协议责任。** 覆盖 Legacy／2930／1559／4844／7702、Header 历史与新增字段、receipt 共识编码、transaction／receipt／withdrawal 根、uncle-list hash、bloom 和实际广播 sidecar。签名恢复只放到需要它的广播路径，RPC from 的证明范围保持原合同。
4. **逐消费者接入并删除旧桥。** 按 §10 更新 calculation、对象、typed、methods／runtime／client、subscription 及 adapter 转换。每个协议责任完成后直接替换旧路径；不留隐藏的 geth fallback，不以改名／alias 或移动导入宣布独立。对订阅同时验证持有期、预算预留与释放。
5. **最终验收。** 官方来源身份、兼容修正、生成覆盖／新鲜度、独立正反向量、查询／广播／订阅与 adapter 消费者合同都通过；核心直接导入和原生入口传递依赖均无 geth。正常全仓、race 与项目要求的发布检查在生产变更完成后执行，不能借本次七项回归代替。

生产协议来源选择、原语依赖组合和完整 Go 生成尚未落地。本轮交付为已确认的设计路线、消费者／行为清单、有限源码提取证据及基础库评估；本地探针、下载材料和详细报告按原有规则留在被忽略的 `docs/tmp`，可持久保留的主要结论与来源身份集中记录在本文件。


## 14. 生产迁移实施（2026-12-01）

实施按“固定官方来源＋显式兼容政策＋离线生成”组织：

- `internal/protocolspec`：EELS、EIP、ethereum-rlp 0.1.6、ethereum-types 0.4.1 的来源身份、必要原文及许可证，Manifest 和审核 IR。
- `internal/protocolgen`：解析真实 Python AST 与 EIP wrapper 表达式，提取结构、类型、envelope、签名前像和历史布局；离线生成和规则漂移测试。
- `internal/ethprotocol`：生成私有结构与编解码，封装交易、Header、receipt、withdrawal；独立 RLP、MPT、bloom，Go Keccak／Decred 恢复。手工原语明确区别于生成物。
- `internal/ethobject`：消费已选中 ethapi 分支，投影到原生协议值并继续履行内容自洽、请求绑定与错误阶段。`typed` 不再以 geth JSON 二次限定原生接受域。
- `internal/testkit/protocoloracle`：以 geth 的独立字节编码转换测试夹具，保留差分比较；测试材料不进入原生生产依赖。

直接依赖门禁已扩大到全部 geth 包；根入口／runtime／ethapi 的实际 `go list -deps` 不再出现 geth 或 ethadapter。模块保留 geth 依赖，供公开 adapter、测试与显式诊断使用。

生成规则与 freshness 已接入 CI／release_check；原始 public wire 生成门禁保留。实现与独立审查已完成：

- 34 项 Python 生成规则测试、两个生成流水线的新鲜度、build、tidy、vet、架构／依赖／测试库存门禁、anvil 全仓纯编译、actionlint 通过。
- 协议／对象／typed 普通与 race 测试通过，adapter 整包 race 通过，subscription 整包 race 单独复验通过（441.728s），`TestVerification` race 两轮随机顺序通过。Legacy 开放扩展字段公开入口回归通过，1559 同名非法费用字段继续拒绝。
- 正式原语文档记录独立向量与来源；生成器完整校验解码派发结构。RLP／基础类型完整模块指纹进入审定 IR，不能仅更新 SOURCE 跳过可信依赖复审。Python 固定 3.11 minor。
- 全仓普通测试的 coder 取消用例超时和 facade 来源故障归属失败均已在未修改 HEAD `25b0687e8995a5ed916260054b66d8a65a56bc6c` 独立副本重现；facade 除该既有失败用例的整包回归通过。全仓 lint 的 40 项发现均位于与 HEAD 字节一致的旧文件；本次新增／修改文件为 0 项。
- govulncheck 报本机 Go 1.27.3 标准库 `GO-2026-6859`，扫描给出的修复版为 1.27.4。未擅自升级全局工具链。

完整发布门禁尚未通过；没有禁用既有测试、绕过门禁、启动真实链或发布。具体证据及证明范围见正式 [协议生成合同](../design/protocol-generation.md)。首次并行 race 用尽订阅包 10 分钟总时限，并出现大块 adapter 交付超时；单独复跑 subscription 整包和 adapter 整包均通过。保留首次失败事实，未提高产品的超时或内存预算。


## 15. 必要减法与窄原语复用（现行，2026-12-01）

### 已明确调整的政策

用户确认：生态没有现成独立 Go 原语时，不为“纯粹干净”承担过量实现。允许窄 geth 算法依赖，维护公开模型、协议选择与接受域隔离；零 geth 导入、零 geth 源码、无客户端业务依赖分别记录。当前只保证第三项，前两项明确不成立。未扩展资源预算、Audit 或通用 utils。

固定 geth v1.17.10 的实测生产包闭包（Windows amd64 / Go1.27.3 / CGO_ENABLED=0）：RLP 为 rlp、rlp/internal/rlpstruct、common/math 三个 geth 包与 uint256 v1.3.2；trie 为 31 个 geth 包、73 个全部非标准库包，包含 core/types、数据库与 KZG。直接取 StackTrie 不属于已批准的窄依赖；共享 hasher/节点编码/内存池也意味着不能直接复制单文件。具体接口、owner、版本、许可证与升级入口见基础原语合同。

本轮选择 RLP 直接复用；MPT 保留现有有限手写不可变 root，Bloom 保留短实现并共用索引定义。**没有完成也不声称完成 StackTrie 源码抽取，没有新建抽取器或 EELS 通用翻译器。**这是本轮明确的成本取舍，原计划“替换所有手写原语”不再作为当前完成条件；不留第二生产后端或 fallback。

### 实际变化

- 手写 RLP prefix/长度解析/基本整数编解码删除，改用固定 geth EncoderBuffer、AppendUint64、Split*、CountValues。项目只保留整数宽度、完整树检查、MaxDepth=64、输入所有权和错误分类的适配政策。
- encoder 完整身份进入审定 IR；检查装饰器、签名、导入绑定和派发结构。Signing lowering 区分值与字节上下文，正确保留嵌套 RLP，不支持的组合在重新审定后仍拒绝。新增实际运行生成 Go 的嵌套 RLP 回归，固定 nonce=1 的前像为 82c101。
- 官方向量身份绑定完整 SOURCE、源码字节、固定依赖、实际运行来源、builder/helper 和 payload。普通生成离线、只读核验；来源、语义、向量与生成物四种失败分别报告。固定参考环境恢复仅使用显式维护入口。
- 删除 Receipt/Log 共 16 个协议 metadata 字段。请求绑定直接消费对象层保留的同一个已检查 ethapi 值，必要 uint64 宽度检查仍在。Receipt 仅保留共识字段、type 与历史 post-state；Log 仅保留地址、topic、data。移除 receipt type presence 的重复 JSON 解析。
- EELS/EIP/ERC、Python RLP/types 和 ethereum/tests 原文/fixtures 统一由 protocolspec/SOURCE 管理（65 artifacts）。原语 testdata 保留固定向量、参考适配与独立 backend 身份，不把重复副本当作独立证据。两组参考 builder 均实际执行，协议固定字节／签名向量保持原结果。
- 架构门禁显式变更：只有 ethprotocol/rlp 可直接导入 geth RLP；原生完整图只允许上述三个 geth 包。网络客户端、JSON decoder、core/types、数据库和 adapter 不能回流。

### 本轮验收记录

测试通过：

- `python -B -m unittest discover -s internal/protocolgen -p 'test_*.py' -q`：78 项通过（93.925 秒）；含提取／lowering 变异、重新审定后的生成表达式执行、参考依赖与来源陈旧回归。
- RLP 正反例、官方协议编码／签名向量、MPT 边界、Bloom、Keccak、恢复及对象/typed 回归通过；原语、全部 ethobject 与 typed 的 race 通过。最终 metadata 再生成后又定向通过原语、receipt、typed race。
- facade 定向覆盖公开区块／交易／回执查询、日志过滤、广播签名及 receipt 兼容合同，通过（5.970 秒）；未运行已确认既有失败的完整 facade 套件。
- subscription 定向覆盖 receipt 完整性、声明、presence、过滤前校验和空承诺，以及日志位置构造/拒绝；race 通过（4.145 秒）。adapter 的五种签名交易、header、正常三类流推进、冻结 receipt 查询 race 通过（8.934 秒）。未重跑完整慢订阅套件。
- 架构、完整原生依赖图和测试 inventory 门禁通过（9.663 秒）。最终图确认仅含获准三个 geth 包。

命令成功但不称为全套测试：

- `go test ./... -run '^$'` 全仓编译成功，仅编译与测试二进制启动，无业务测试匹配。
- `go run ./internal/protocolgen --check` 新鲜度成功；参考向量维护命令成功且官方向量内容不变。
- 定向 `go vet` 成功；`golangci-lint run ./internal/ethprotocol/... ./internal/ethobject/... ./internal/typed ./internal/protocolgen` 为 0 issues；维护文件的暂存 diff 空白检查成功。
- 未重新运行已核实的完整发布／漏洞／全仓 lint 阻塞。

固定原文格式检查：全量 `git diff --cached --check` 报告 6 处固定 EIP 原文的尾空格／许可证文件末尾空行，命令非零；这些原始字节必须保持 SOURCE 摘要，未作清洗。排除 protocolspec 固定来源后的维护文件检查通过；暂存的全部 65 个官方制品逐一核对 SHA-256 一致。

环境清理：本轮最终验收未出现清理失败；临时生成 Go 的回归正常退出并清理。前期探索中出现过路径或终端编码错误，修正后相应命令成功；不把那些失败命令列为通过。

既有发布阻塞：继续沿用第 14 节已经独立基线确认的 coder 取消用例、facade fault-attribution、全仓旧 lint 与本地 Go 标准库漏洞记录。本轮不复跑这些旧失败，不宣称全仓／发布门禁全绿。

独立窄审查未发现需要修正的缺陷：复核了上游 RLP 缓冲所有权、全树 canonicality／深度、receipt 元数据删除后的接受域与错误阶段、请求／commitment 绑定及精确依赖许可；定向复验通过。最终格式检查因 Windows 命令长度限制改为分批，888 个维护中的 Go 文件全部符合 gofmt。

### 有界测量与剩余责任

`BenchmarkProtocolPrimitives` 只用 32/256 字节 RLP、1/16/128 项 root、单次/重复 Keccak，benchtime=50ms，各一次。该短测不是统计性能结论：RLP 32 字节 117.0→198.0 ns/op，256 字节 221.5→378.8 ns/op，均仍为 3 allocs/op；root 16 项 20.4→21.8 µs、128 项 220.8→167.1 µs，短测波动不解释为优化收益。单/双 hash 约呈倍数成本；本轮没有新增 hash 缓存。接受 RLP 适配的有限开销以减少算法维护，不继续优化手写原语。

剩余自有责任是有限 MPT root、Bloom 索引、原语适配接受政策、有限生成语法与 ethobject 业务规则。生成和参考向量减少重复审计，但不构成完整语义等价证明。仅保存本地检查点，不推送、不发布。
