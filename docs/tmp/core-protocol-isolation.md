# 核心协议隔离：前置规划与外援交接

更新：2026-12-01。本文记录本专题的范围、已完成工作和待决策事项，供接续与外部援助使用；不替代正式业务合同，不表示协议替换已获实施授权。用户明确要求保留此文件到 Git；同目录其他临时材料继续忽略。

## 1. 五项前置规划：保持原编号

| 项 | 决定与状态 |
| --- | --- |
| 1. 默认链身份 | `ChainID=0` 不验证预期链身份；需要限定网络时由调用方显式配置 chain ID。已在正式 DX 合同补一句说明，不改默认值、不自动选网。 |
| 2. 来源独立性 | endpoint 是投票成员，不证明基础设施或运营者独立；选源是调用方配置责任，不增加 failure-domain 推断或分组。已在正式 DX 合同补一句说明。 |
| 3. Client 总资源准入 | 暂缓。不增加共享预算、全局内存管理或并发 admission；现有每流预算不等于进程 RSS 硬上限。 |
| 4. 同步 Audit | 暂缓。保持同步回调，不增加异步队列、超时、丢弃或持久化策略；慢回调可能延迟调用、流处理或关闭。 |
| 5. 核心与 geth 隔离 | 当前主线。普通工具和原生错误隔离已完成；协议表示、编码与计算依赖尚未替换，预期引入额外援助后决策。 |

内部 utils 是否继续优化单独待定，不借第 5 项扩大性能重构范围。第 3、4 项的潜在问题没有因此被证明不存在或得到修复。

## 2. 第 5 项的目标与已确定原则

- 公开与核心业务模型由项目拥有，以官方定义为语义依据；不依赖 geth／reth 等完整客户端的内部名义类型定义来决定接受域。
- `ethapi` 继续由固定 execution-apis 来源、显式审定勘误与唯一 Manifest 生成，不能另立一套公开业务类型。
- 协议编码、内容承诺和必要的内部计算表示应有独立责任边界；adapter 仅负责 geth 兼容输入／输出及错误交付，不承接核心验证责任。
- 用户观察 Alloy 有独立 RLP 仓库及独立类型体系，将其作为架构参考。尚未完成 Alloy 具体版本、源码、许可证和适用性的独立选型审查；不据此决定复制、移植或引入依赖。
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

## 4. 尚存依赖与验证责任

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
- EELS 使用 [ethereum-rlp](https://github.com/ethereum/ethereum-rlp)，其 dataclass 编码按字段顺序执行。该库版本及类型依赖也需要独立 pin，不能只固定 EELS 文件。
- 当前 `internal/wiregen` 只编译 JSON schema；[现有生成合同](../design/wire-codegen.md)明确将方法绑定、内容承诺留给独立 owner。协议生成是缺失的新能力，不是现有生成开关。

### 尚未证明／选定

- 未运行受限 Python AST 提取、生成或跨语言编译验证；从官方结构／表达式提取协议描述并生成 Go，目前只是待验证方案。
- 上述 EELS 快照仅为研究身份，不是生产来源选择；须确定支持的历史／正式 fork、新增 Header 字段与 sidecar 格式，不能自动使用默认分支最新规则。
- 未选定 RLP／MPT／密码学基础实现，也未承诺自写、引入库、移植或全部生成。
- 不能手写一份协议字段／签名域表后将其标成“官方自动生成”。人工命名／映射与规范事实必须分别审计；未知语法、未知字段、表达式漂移不能默默跳过。

## 6. 外援任务与交付合同

预期引入额外援助；本文不表示外援已开始或已完成评审。先形成可审阅选项，不直接做生产协议替换。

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

未运行本批全仓测试、race、真实 provider、实际 Anvil、完整发布检查或协议生成实验。本文及责任说明的增加不构成新的运行时验证证据。

## 8. 接续入口

当前可执行任务是组织第 5 项外援评估与明确实施合同，而不是重新做已完成的 NotFound／hexutil 隔离。正式入口：[标准生成](../design/wire-codegen.md)、[方法合同](../design/method-contracts.md)、[订阅合同](../design/subscription-contract.md)、[拓扑](../design/codebase-topology.md)。

保存使用本机既有 Git 身份；不复制另一台电脑的身份／签名／凭据，不推送、不发布。旧临时交接文件中的历史提交和完整验收不自动成为当前基线。
