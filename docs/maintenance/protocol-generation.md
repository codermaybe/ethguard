# 从执行规范到协议字节

同一笔交易有不同的表示：RPC 对象带 `from` 和包含位置，签名只覆盖规定的前像，交易哈希和交易根使用已签名的共识字节，广播还可能携带 blob sidecar。验证声明的哈希不能把 JSON 重新排序后求散列，也不能把整个网络封装当成交易身份。

[RPC 生成](wire-codegen.md)回答「这个方法有哪些字段、值是否合法」。本文说明哪些字段形成协议字节、怎样计算和独立验证。计算结果与请求、来源声明、参考区块之间应满足的关系见[方法合同](../design/method-contracts.md)。

## 哪些事实来自哪里

| 依据 | 能确定的事 | 不能据此推断 |
| --- | --- | --- |
| [固定来源](../../internal/protocol/spec/README.md)中的 EELS、EIP/ERC、ethereum-rlp、ethereum-types | 所选 fork 的字段和顺序、引用类型、交易派发、签名表达式、网络封装布局与常量 | 所有网络的激活高度、所有历史区块的合法性 |
| [选择清单](../../internal/protocol/spec/manifest.json) | 选哪些协议根，Go 命名和私有表示，历史字段存在性、二进制宽度等项目选择 | 上游新增的约束，或所有 RPC 方法共同的接受域 |
| [审定摘要](../../internal/protocol/spec/reviewed.json)和[生成审计](../../internal/protocol/protocol.audit.json) | 审阅的是哪份提取结果，源文件、编译器、清单、向量和输出之间的对应关系 | Python 全程序等价性、每个消费者都实际做了检查 |

编译器只解释选定的语法。新增字段、类型引用、装饰器、导入绑定、分派或签名表达式改变时，必须能说明它如何影响输出；无法忠实表达就拒绝生成。例如把一层 RLP 结果作为外层字节串编码，与把它作为列表子项嵌入并不等价。`astuple`／`fields` 顺序、整数和定长字节构造、frozen 与 typing 的语义依靠人工审阅和独立参考执行；源码指纹只负责发现漂移。

## 接入真实对象

[协议包](../../internal/protocol/)消费生成的私有类型和编解码规则，不解释供应商 JSON。[fromrpc](../../internal/protocol/fromrpc/)将已经检查的 `ethapi` 值映射到计算输入；[对象层](../../internal/ethobject/)还要保留不进入编码、但用于查验身份和位置的事实。协议输出只为本次输入作证，不能把另一来源、另一请求或别的分支的字段拼进计算。原生生产依赖图不含 geth；`ethadapter` 的交付转换和测试差分不决定原生接受范围。

| 用途 | 计算所需的区别 |
| --- | --- |
| 交易 | legacy 与各 typed 类型按各自签名域取值，typed 共识字节保留类型前缀。签名数值在范围内、可恢复发送者、恢复值等于声明的 `from` 是三个不同结论。 |
| 广播 | 原始 EIP-4844 与 EIP-7594 v1 封装可保留网络原字节；身份只取其中的共识交易。能解析布局和元素宽度不代表核对了各列表数目、KZG 证明或 versioned hash 对应关系。 |
| 区块头 | 历史布局使用不同长度的前缀。尾部缺失项省略；后面仍有值的空位用空 RLP 字节串表示。不能把缺失全填零，也不能凭布局判定 fork 已激活。 |
| 收据和日志 | 历史 post-state 和 status 占同一个共识位置；非空 post-state 优先。收据类型关系、RPC 位置和日志元数据另验，不拼入日志的地址、topics、data 编码。逐行自洽不证明 `receiptsRoot`。 |
| 有序内容根 | 交易、收据、提款按原索引提交相应共识字节。只拿到交易哈希列表不能重建完整交易根。 |

### 宽度属于具体消费者

转换不得截断、环绕或将溢出视为缺失。当前计算范围列在清单与映射中，不是给 `QUANTITY` 增加全局上限：

- RPC 交易的 nonce、gas、授权 nonce 取 `uint64`，金额、费用、chain ID、签名整数等 word 最多 256 位，parity 另有值域。EELS 的某个 `U64` 标注不直接决定 RPC chain ID 范围。
- 二进制解码中，legacy、2930、1559 的大整数不另设位宽；blob、set-code 和授权的大整数上限为 256 位。可解码不等于查询或广播可接受。
- 头的 gasLimit、gasUsed、timestamp、blobGasUsed、excessBlobGas、slotNumber，提款的 index、validatorIndex、amount，以及收据的 cumulativeGasUsed 取 `uint64`。头的 number、difficulty、baseFee 使用任意精度整数。[收据元数据的准入限制](../design/response-aggregation.md)不来自 RLP。

## 生成规则使用的计算原语

RLP、有序根和 Bloom 是本地 Go 实现，不是自动翻译的 Python 算法。Keccak 使用 `golang.org/x/crypto/sha3`（BSD-3-Clause），签名恢复使用 Decred `secp256k1/v4` 及 `ecdsa`（ISC）。升级时核对 [go.mod](../../go.mod)、[go.sum](../../go.sum)、许可、实际依赖和调用处的表示转换。

| 计算 | 独立复核时要区分的语义 |
| --- | --- |
| [RLP](../../internal/protocol/rlp/rlp.go) | 只接受一个完整的规范值，嵌套子项也要核对长度和短／长形式。已编码子项直接嵌入列表。单字节串 `0x00` 合法，但无符号整数要求最短大端表示，零编码为 `0x80`。外部负数、前导零和越界不能靠编码器修正。深度 64 是本地保护，不替代入口字节和项数限制。 |
| [Keccak](../../internal/protocol/crypto.go) | 对按顺序拼接的字节计算 Ethereum Keccak-256，不是 NIST SHA3-256。空树根散列 RLP 空字节串，空叔块列表散列 RLP 空列表。 |
| [有序根](../../internal/protocol/trie.go) | MPT 键为未散列的 `RLP(index)`，值为协议字节；空值删除该项而不重排索引。按 nibble 路径和 hex-prefix 编码，子节点编码短于 32 字节时直接嵌入，否则引用其 Keccak。根始终取散列。提款根不是信标链 SSZ 根。 |
| [日志 Bloom](../../internal/protocol/bloom.go) | 地址和各 topic 分别取 Keccak，前三个大端 16 位字各取低 11 位映射到 2048 位；data 不参与。阳性不能证明日志存在或完整。 |
| [签名与地址](../../internal/protocol/crypto.go) | parity 为 0/1，`1 ≤ r,s < N`，Homestead 规则另要求 `s ≤ N/2`。不得取模或改写 S。恢复地址取未压缩公钥 `X ‖ Y` 的 Keccak 低 20 字节。历史 `v`、签名域和声明绑定由具体交易规则决定。 |

[内部标量](../../internal/protocol/scalars.go)的 Hash、Address 分别为 32、20 字节，JSON 用小写 `0x` DATA，地址显示用 ERC-55。可补齐或截取低位的转换工具只用于已核实的值，不替代 RPC 检查。

## 离线再生成

普通 Go 构建直接使用 `types.gen.go`、`codec.gen.go`。维护时在仓库根目录准备 [go.mod](../../go.mod) 对应的 Go、`gofmt` 与 CPython 3.11.x。Go 入口优先使用 `ETHGUARD_PYTHON311`，显式配置无效会失败；未指定时查找 `python3.11`、`python3`、`python`。

普通生成和 `--check` 都先核对来源及 EELS 的 `uv.lock.txt`。所选 ethereum-rlp、ethereum-types 归档、参考 wheel 和 PyCryptodome 运行时的包名、版本、分发类型、URL 与 SHA-256 必须对应同一条分发记录。另一份同版本文件的摘要不能替代；不一致时先核对所选文件和锁来源，不要直接更新审计。此检查离线进行，不安装或执行参考环境。

```sh
# 只读核对已提交产物；不下载参考环境
go run ./internal/protocol/gen --check
# 修改并审定输入后，重建两份 Go 文件及 protocol.audit.json
go generate ./internal/protocol
# 验证提取、漂移拒绝和 Go 消费
PY311=$(go run ./internal/protocol/gen --print-python)
"$PY311" -m unittest discover -s internal/protocol/gen -p 'test_*.py'
go test ./internal/protocol/... ./internal/ethobject/...
```

## 升级或发现差异

1. 在候选快照固定完整 commit、文件、依赖归档、许可和摘要。比较受影响的 fork、协议根、引用和表达式；将表示选择与上游事实分开审阅。不能手改生成的 Go 来消除差异。
2. 来源字节有变化时核对 [SOURCE.json](../../internal/protocol/spec/SOURCE.json)；提取语义有变化时复核完整中间表示和可信依赖，显式更新 `reviewed.json`。普通再生成不更新批准记录。不能仅重签摘要来消除未解释的变化。
3. 参考输入改变时，在[对应参考环境](../../internal/protocol/spec/README.md)重新执行 `python internal/protocol/gen/oracle_vectors.py`，生成 `spec/vectors/official-python.json`，核对协议字段、签名组合与字节。计算原语另有独立向量，两套证据不能互换。
4. 再生成并复核 `--check`，对照独立字节、前像、哈希和根。检查实际查询、广播、订阅与适配器受影响的入口，包括历史字段、畸形封装、声明与计算不符、数值越界及错误归属。[架构检查](../../internal/verification/architecture_interlock_test.go)另验依赖边界。

参考执行使用结构样本，不验证状态转换、共识或最终性。若引用第三方填充的 fixtures，保留填充工具身份；同一实现产生的预期与结果不能独立证明正确性。

## 重建原语的独立证据

普通测试直接读取固定材料。RLP 正反例和固定 trie 根见 [ethereum/tests 快照](../../internal/protocol/spec/vectors/ethereum-tests/)；签名和地址另对照 EIP-155 前像与摘要、[libsecp256k1 恢复用例](../../internal/protocol/testdata/libsecp256k1/SOURCE.json)、[spec256k1 后端](../../internal/protocol/testdata/spec256k1-source.json)和 ERC-55 示例。

[参考构造器](../../internal/protocol/testdata/generate_reference_vectors.py)执行固定 EELS，覆盖未散列键与字节值的 trie、空输入、typed 前缀、31/32/33 字节子节点、127/128 和 255/256 索引、多日志 Bloom 与散列分块边界。需要重建 [reference-vectors.json](../../internal/protocol/testdata/reference-vectors.json) 时，在仓库根目录使用隔离环境：

```sh
python -m pip install -r internal/protocol/testdata/requirements.txt
python internal/protocol/testdata/generate_reference_vectors.py
go test ./internal/protocol/rlp ./internal/protocol
```

核对[来源清单](../../internal/protocol/spec/SOURCE.json)、脚本、依赖和实际执行后端。记录的 spec256k1 0.2.3 是 CPython 3.11 Windows amd64 wheel，仅供测试；换平台或后端不能沿用原执行身份。
