# 官方协议来源、生成与原生计算

更新：2026-12-01。本文拥有内部协议定义、生成、基础原语和 geth 隔离的工程合同。公开 RPC 模型继续遵循 [wire-codegen.md](wire-codegen.md)；方法和订阅的证明范围分别遵循现有合同。实现与验收状态见本文末尾，不把目录存在视为迁移完成。

## 目录与依赖

| 目录 | 责任 |
| --- | --- |
| `internal/rpcschema/spec`、`internal/rpcschema`、`internal/rpcschema/gen`、`ethapi` | 既有 execution-apis 原始来源、审定 Overlay、RPC 生成规则与公开业务模型 |
| `internal/protocol/spec` | 固定执行协议参考原文、来源与依赖身份、许可证、选择清单及显式表示／兼容规则；原始材料不修改 |
| `internal/protocol/gen` | 离线提取官方结构、类型和表达式，检查覆盖及来源漂移，输出确定性的 Go 和审计产物 |
| `internal/protocol` | 生成的私有协议表示、编码／解析和必要的原生计算；不依赖 ethapi、RPC、geth 或客户端业务类型 |
| `internal/protocol/rlp` | 仓库内 Go RLP 字节／列表编解码与项目接受政策；不拥有交易字段、fork 或 RPC 政策 |
| `internal/protocol/fromrpc` | 将已检查的 ethapi 值映射为协议交易、头、回执或提款，检查计算所需数值范围 |
| `internal/ethobject` | 入口兼容、来源对象内容自洽和请求绑定；不重复解码为客户端方言 |
| `ethadapter` | 公开 geth 类型与原生业务值转换、兼容错误交付；不决定原生接受域 |
| `internal/verification/testkit/protocoloracle` | 测试用客户端字节转换；只服务差分 fixture，不进入生产依赖图 |

依赖方向是 `rpccall/methods、client/values、subscription → ethobject → protocol/fromrpc → ethapi、protocol`，协议层内再使用独立 RLP／密码学原语。生成器和官方原文只参与开发与审计，不作为请求期解释器。保留一套公开业务模型；私有协议表示服务字节编码、hash、root 和签名检查。

## 官方来源与兼容规则

“同源”意味着每个协议事实和产物可回溯到固定官方来源。RPC 的 JSON schema 与执行协议的 dataclass／表达式各负其责，不能从 JSON 属性顺序推导 RLP 字段顺序，不能把 EELS 的一个 fork 当作所有历史的接受规则。

协议来源固定到完整 commit、文件和 SHA-256，并闭合类型／RLP 依赖。选择清单可以决定范围、Go 名称、私有表示和显式兼容策略；交易字段顺序、envelope 类型和签名域来自原始源码的提取。人写映射与提取事实分别进入审计，不把手写协议表标成自动生成。

标准修正、provider 输入兼容、geth 类型交付保持各自 owner。协议参考的类型约束与本项目检查范围不同之处需显式说明：例如研究 EELS 的 typed chain ID 为 U64，项目 RPC 计算原有 256 位范围；nonce、gas 与完整执行检查也有不同。保留现有接受域的表示政策不能冒充官方原文；后续来源升级必须重新审定，不能让 Go 类型或第三方构造器默默裁决。

Header 可选尾字段是历史表示合同；已支持的新字段应有对应官方 fork／EIP 来源。来源 fork 用于确定布局，未提供网络激活上下文时不自动加执行有效性检查。Receipt 的 root/status 由协议表示保留；type presence 与身份／位置上下文由对象层的同一个已检查 ethapi 值保管。协议 Log 不含 metadata，Receipt 不保留仅为 geth 外形而存在的字段。广播保留网络 envelope 原始字节，交易 identity 与 root 只使用共识 payload；结构可解析不证明 KZG、commitment 与 versioned hash 一致。

## 生成规则的审计责任

审计集中在固定来源选择、兼容层和生成规则；生成物通过再生成、新鲜度和独立向量检查。该收束依赖以下条件：

- 选中根的字段、类型引用、编码派发与签名表达式进入覆盖账本；编译器所支持子集中的新增、未知或未消费规则必须失败。底层 Python 库与装饰器语义另列为人工审定的依赖，不宣称已翻译为 Go。
- 支持的 AST 语法和操作有明确语义，不支持的表达式、类型或派发结构不得跳过。失败不交付可使用的部分产物。
- 来源摘要证明字节身份，覆盖／漂移测试证明提取规则能识别变化，两者不能互相替代。
- 同一固定输入生成一致的 Go、IR 和审计身份；产物不接受手工修改。
- 生成结构被生产消费者实际使用；删除旧 geth decoder／计算桥，不保留隐藏 fallback 或第二份手写模型。
- 运行时基础原语独立审计，保留固定独立 bytes/hash/root 正反例。基础原语的手写实现明确标记为经审计实现，不冒充规范自动生成。

生成器是有限协议编译器：dataclass 字段顺序来自原始声明，实际列表编码和类型解码遵循人工审定的 ethereum-rlp `astuple`／`fields` 合同；`FixedBytes`／整数基类、frozen 装饰器及 Python typing 属于可信依赖。其来源变化必须重新审阅并执行独立向量，不能把来源 SHA 一致性说成全程序语义证明。审计产物明确记录这些人工责任。

“无损”限定于所选规范、支持的语法、人工审定依赖和项目表示合同。它不表示所有 JSON 字段都受内容承诺保护，也不把内容自洽升级为执行有效性、共识或 finality。

## 验证与维护

生成工具链固定 Python 3.11 和 go.mod 声明的 Go 工具链语义。CI／发布工作流显式安装 Python 3.11；普通编译和运行不需要 Python。`go generate ./internal/protocol` 通过 Go 入口按 `ETHGUARD_PYTHON311`、`python3.11`、`python3`、`python` 顺序选择 CPython 3.11；明确指定的无效解释器直接失败，不回退。Go 入口从仓库根目录以相对脚本路径调用生成器，兼容本机容器包装器。`python internal/protocol/gen/generate.py --check` 校验新鲜度，`python -m unittest discover -s internal/protocol/gen -p "test_*.py"` 验证提取边界；检查路径只读，不写生成产物。

生成验证应包括来源身份、未知语法／字段／表达式漂移失败、确定性、产物新鲜度和生成后的编译。算法验证使用 EIP 明示向量、原语原项目材料和固定官方参考执行；geth 可以作为差分 oracle，不能作为唯一预期来源。官方 tests 仓库中由 geth t8n 填充的样例必须保留其生成元数据。

消费者回归覆盖原始声明 hash、选中交易分支、签名数值与恢复的区别、请求绑定、Header optional presence、receipt root/status、sidecar identity、查询／广播错误阶段和订阅预算持有期。架构测试禁止核心直接导入任何 geth 包，完整原生编译图同样禁止所有 geth 包，无 RLP 三包例外。adapter 和测试 oracle 保留各自 geth 使用范围，根 go.mod 的 geth 依赖保留。

来源升级使用候选固定快照，先检查漂移与差异，再审定兼容规则、重新生成并运行独立向量及消费者合同。禁止自动追踪上游默认分支。具体基础原语的来源、实现政策与向量说明见 [protocol-primitives.md](protocol-primitives.md)。

## 本轮收敛政策与产物门禁

2026-12-01 本次变更恢复原生生产编译图零 geth：RLP 替换与现有 OrderedRoot 一起验收；Trie 性能优化单独提交，以同一组独立向量和固定基准区分收益。MPT/Bloom 保留有限自有实现，不新增源码收纳器或通用 Python 翻译系统。生成器只承诺能保持语义的有限子集，来源摘要、人工审定与向量均不能冒充全程序证明。

交易 encoder 的装饰器、完整签名、导入绑定与派发结构均需检查，其完整身份进入审定 IR。签名 lowering 区分原始值、字节和 hash 上下文；嵌套 RLP 必须保留外层字节串编码，无法支持的上下文明确拒绝。变异验收包括重新审定后的正确翻译或拒绝，不能只证明摘要改变。

正常生成离线、确定性，不下载或修复参考环境。检查顺序为来源字节、语义审定、参考向量身份、生成物新鲜度，分别报告 `source bytes drift`、`unreviewed official AST drift`、`stale official Python reference vectors`、`stale generated output`。向量身份绑定完整 SOURCE、实际源码、固定参考依赖、builder/helper 和产物摘要；更新 SOURCE 与 reviewed 不能让旧向量自动成为新来源证据。显式参考维护入口为 `python internal/protocol/gen/oracle_vectors.py`；仅恢复缺少的固定 runtime 时使用 `--download-runtime`。

修改官方来源的唯一入口是 `internal/protocol/spec/SOURCE.json`；修改表示兼容政策是 manifest 与 ethobject；修改生成规则是 `internal/protocol/gen`；升级运行原语是 go.mod/go.sum、原语适配与闭包门禁。不得手工编辑生成 Go。

## 实施状态

RLP 替换与 Trie 优化通过本轮验收。独立复验发现，新增锚定测试错误要求三个来源全部收到请求，基准脚本也漏检了目录外官方向量和模块文件的未提交变更。锚定测试改用两个必需来源，`-race -cpu=1 -count=100` 通过。脚本补齐输入检查并拒绝非空有效 `GOFLAGS`，16 项门禁合同通过。两项修正通过定向复验、Standards／Spec 交叉审查和最终全仓 race。完整记录见 [RLP 替换与 Trie 测量](../benchmarks/rlp-2026-12-01/README.md)。

初轮 RLP 替换与 Trie 独立优化检查使用 Linux amd64、Go 1.26.11、Python 3.11.9：原生编译图 geth 包为零，适配器合同保留；审计实际重新生成且新鲜度通过，78 项 Python 测试、最终 100 万次 RLP fuzz、实际 386 测试、build/vet/anvil 编译均通过。全仓 race 初轮末次复查通过；首次运行的一项取消证据断言失败在起始提交 `48e57d6` 独立复现（CPU=1，12/100 次），保留为既有问题，不宣称已修复。全仓 lint 仍有旧文件中的 40 项，变更范围 lint 为 0 issues。三阶段同机同 Go 各五次的原始基准、重新采样决策、完整命令及验收限制见 [RLP 替换与 Trie 测量](../benchmarks/rlp-2026-12-01/README.md)。

前一阶段（绝对零导入政策下）的验收记录：生产迁移已实现，根入口／runtime／ethapi 的 geth 传递依赖由 32 包降到 0 包，核心直接导入与协议层反向依赖门禁均通过。生成器覆盖 11 个协议根、6 个签名表达式、2 个 sidecar 布局；34 项 Python 提取／漂移／工具链测试通过。官方 Python 参考执行提供 29 项结构／字节／hash／签名前像向量，基础原语另有独立 MPT、bloom、Keccak 和恢复向量。

该历史阶段的本地验收使用 Windows amd64、Go 1.27.3（`GOTOOLCHAIN=local`）、Python 3.11.9：build、tidy、vet、公共 wire／协议生成新鲜度、architecture／test-inventory interlock、anvil 全仓纯编译、actionlint 通过；协议、对象和 typed 包普通／race 回归通过，adapter 整包 race 通过，subscription 整包 race 单独复验通过（441.728s），验证集成模块 `TestVerification` 的 race 两轮随机顺序通过。RLP 短 fuzz 97,376 次执行通过。最后的已准入区块投影变更另执行普通／race 定向回归。

该历史阶段的本地全仓门禁不是全绿：

- `go test ./...` 在 coder 实验适配器 `TestCoderMessageConnFailedSubscribeRetiresEvenAssociatedID/unanswered` 超时，并触发 facade `TestTransactionOneFaultingSourceKeepsDynamicQuorum` 的来源故障归属失败。两项均在未修改的 HEAD `25b0687e8995a5ed916260054b66d8a65a56bc6c` 独立归档副本上重现；后者 30 次重复可重现。没有删除、禁用或放宽原有测试。facade 其余整包回归通过。
- 固定 golangci-lint 2.15.0 的全仓扫描剩余 40 项，均位于与 HEAD 字节一致的旧文件；新增和修改文件没有 lint 发现。
- 固定 govulncheck v1.9.0 报告当前本机 Go 标准库 `GO-2026-6859`（扫描输出：Go 1.27.3 存在，1.27.4 修复）。本次没有修改全局 Go 安装或项目工具链版本。

以上阻止该历史阶段宣称完整发布门禁通过，不改变当时协议隔离的生产依赖结果。未启动真实 Anvil 链或 provider 验收，也未发布。首次并行全包 race 曾用尽订阅包 10 分钟总时限，代表性大块 adapter 用例亦受并行负载影响；单独复跑 subscription 整包与 adapter 整包均通过，未扩大产品超时或预算。

此前窄 geth 复用阶段的验收：78 项 Python 语义/来源测试、原语与对象/typed race、公开查询/广播定向测试、受影响订阅/adapter race、依赖门禁通过；定向 vet 成功、lint 0 issues、全仓纯编译成功。完整命令、测量与既有发布阻塞的区分见阶段记录第 15 节。以上历史记录不代替本次替换验收；当前依赖政策以本文“验证与维护”为准。
