# 原生协议基础原语

更新：2026-12-01。原生生产编译图禁止所有 geth 包。RLP 使用仓库内 Go 实现；ethadapter 的 geth 兼容接口、测试参考实现和根 go.mod 的 geth 依赖保留。客户端业务类型、JSON decoder、网络客户端、数据库和第三方交易接受规则仍由边界门禁隔离。

## 责任、选型与来源

协议生成层拥有字段顺序、类型标签和签名前像组合；对象层拥有 JSON 兼容、历史 presence、签名政策与请求绑定。基础原语只处理字节、整数和 root。每个原语仅有一套生产实现。

| 原语接口与项目 owner | 运行实现、固定版本与非标准库依赖闭包 | 许可证 |
| --- | --- | --- |
| RLP `EncodeBytes/Uint64/Big/List`、`Parse`；`internal/protocol/rlp` | 仓库内 Go 字节／列表实现，仅依赖标准库；固定 ethereum-rlp 0.1.6 与 ethereum/tests 提供语义参考和独立向量 | 本项目实现按仓库许可证；参考来源许可证见 SOURCE |
| 有序 MPT `OrderedRoot`；`internal/protocol/trie.go` | 保留现有有限手写 root 实现，参考 EELS `b4520550591e1fdac0d18424f10c7d34e9cb3887`；通过本地 RLP 与 Keccak 接口依赖上、下两项 | 官方参考 CC0-1.0；本项目实现按仓库许可证 |
| Bloom `Add/Lookup`；`internal/protocol/bloom.go` | 保留显式短实现，Add/Lookup 共用 `bloomPositions`；参考同一 EELS 的 prague/bloom.py，依赖 Keccak | 官方参考 CC0-1.0；不是自动翻译产物 |
| Keccak `Keccak(parts...)`；`internal/protocol/crypto.go` | `golang.org/x/crypto/sha3 v0.57.0`，commit `3f62bf119e84c6e35e8518a2958089ade622d1a3`；闭包另含 `golang.org/x/sys/cpu v0.48.0` | BSD-3-Clause |
| 签名恢复 `RecoverSender`；`internal/protocol/crypto.go` | `decred/dcrd/dcrec/secp256k1/v4 v4.0.1`，commit `1eff7272fddf441a1c722617337a8c44f9cec634`；仅该模块根包与 `/ecdsa` | ISC |

原生闭包以架构测试和 CI 的 `go list -deps` 为准；RLP 不使用反射结构体编解码、不暴露 geth 类型。仓库实现承担长度前缀、canonicality、全树检查、所有权、深度与整数宽度政策。历史 geth 运行库许可证副本保留在 `internal/protocol/testdata/runtime-licenses`，其存在不表示当前原生依赖。

三条路线的结论：成熟且闭包小的原语直接复用；不建设源码抽取系统，也不翻译通用 EELS 算法。实测直接导入 geth `trie` 带入 31 个 geth 包、共 73 个非标准库包，包括 core/types、rawdb、KZG。StackTrie 本身还依赖 common/types、共享 hasher、node_enc、encoding、bytepool；不具备已证明可直接收纳的独立文件闭包。本轮明确不引入该包、不声称已完成源码抽取论证。相比维护一个抽取分支，继续承担已有约百行不可变 MPT root 及短 Bloom 实现是当前的有限成本取舍，不留下并行后端或隐藏 fallback。

零 geth 包约束适用于原生生产编译图，直接导入和传递依赖均检查。adapter 或测试 oracle 升级 geth 不得扩大核心依赖。官方 Python RLP 0.1.6 作为参考语义和独立向量来源，不是生产运行库；本地 RLP 修改必须复跑正反例、fuzz、协议／Trie 向量和消费者合同。

## 来源唯一入口

Ethereum 官方原文、许可证与 fixtures 统一由 `internal/protocol/spec/SOURCE.json` 保管，包括 EELS、EIP/ERC、Python RLP/types 和 ethereum/tests。原语 testdata 只保留生成后的固定向量、参考执行适配、依赖要求、独立 secp256k1 backend 身份与运行库许可证；重复 EELS/RLP/EIP 源码及重复升级清单已删除。签名数值政策参照 EIP-2；地址文本 checksum 参照 ERC-55，均沿用固定来源。

## 接口与接受域

- `EncodeBytes` 编码字节串；`EncodeUint64` / `EncodeBig` 编码最短非负整数，零为 `0x80`。`EncodeBig(nil)` 视为零；负整数 panic，调用方只能传入已通过对象校验的内部数值。不能把这个编码入口直接暴露为不可信整数验证器。
- `EncodeList` 接受**已经编码**的子项，仅拼接并加 list prefix，不会二次编码或校验子项。协议字段顺序与宽度归生成/对象层。
- `AppendBytes` 和 `AppendListPrefix` 是 Trie 内部缓冲组装接口：可以复用调用方存储，必须使用返回的切片；`AppendBytes` 允许输入与目标重叠，`AppendListPrefix` 只写已知 payload 长度的前缀、不追加或验证 payload。原有 `Encode*` 的独立输出与 `Value` 的字节所有权保持不变。
- `Parse` 只接受一个完整 canonical RLP 值，检查全树的短/长形式、长度前导零、截断、尾随数据。先验证实际输入，再复制；不按声明长度预分配。`Value.Bytes` 返回独立字节，`List` 返回直接子项。整数前导零及位宽在 `Uint64` / `BigInt` 检查；`BigInt(0)` 无位宽上限，负 maxBits 拒绝。合法字节串 `0x00` 不等于合法整数零。
- 没有元素数量或总字节大小的额外上限：`List` 先按实际输入计数再一次分配，存储消耗与输入和所请求子项线性相关。原拟 `1<<20` 元素上限已移除，测试覆盖 **1,048,577 项**合法列表。`MaxDepth=64` 是栈保护策略，**不是 RLP 规范规则**；当前交易/授权/access-list/receipt/header/sidecar 的正常结构深度远低于该值。未来新增更深协议结构必须重新审查此策略。
- `Hash.Hex/String` 输出小写；`Address.Hex/String` 输出 ERC-55 checksum；两者 JSON 均输出小写 `0x` DATA。JSON 解码要求字符串、前缀、固定 32/20 字节，失败不改写接收值。内部 HexTo 构造器接受可选 `0x/0X`、奇数 nibble 左补零、短输入左补零、过长输入保留低位；它们不是 admission 校验器，非法 hex 返回零。`IsHexHash` 接受带/不带前缀的精确 32 字节 hex。`BytesToBloom` 左补零并拒绝超过 256 字节（panic，仅用于已校验输入）。
- `Keccak(parts...)` 对顺序拼接字节作 pre-NIST Keccak-256，不是 SHA3-256。`Bloom.Add` 把 hash 前三个 16-bit big-endian 字的低 11 位映射到 2048-bit bloom；address/topics 各自添加。Bloom 阳性不证明日志完整性。
- `OrderedRoot(values)` 使用 `RLP(index)` 原始 key，不 hash key；value 是原始协议 bytes，typed 前缀保留。按 nibble 词典序组织树；leaf/extension 用 hex-prefix，child RLP 长度 **小于 32** 直接嵌入 list，否则嵌入其 Keccak 字节；根始终形成 32 字节 hash。空 value 使用 EELS 默认值/删除含义；调用方应提供非空协议编码。只提供不可变 root 计算，不提供 state DB、Merkle proof 或执行验证。
- 空 MPT 根是 `Keccak(RLP(empty bytes))`；空 uncle-list hash 是 `Keccak(RLP(empty list))`。withdrawal 的执行层 trie 不等于 beacon SSZ root。
- `ValidateSignatureValues` 要求 parity 0/1、`1 <= r,s < N`；`homestead=true` 额外要求 `s <= N/2`。`RecoverSender` 先做同样检查，再转换为 Decred `[27+parity || R || S]`。不会把 parity 2/3 放行、不会模 N 约简、不会归一化 S 或修改输入。使用恢复公钥的 64 字节 `X||Y` Keccak 后低 20 字节形成地址。
- low-S、legacy/typed、chain ID 和 signing hash 由调用方负责。恢复成功不等于 RPC from 已被证明；RPC 全零签名特殊域也由对象层保留，不能为所有路径统一强制恢复。

## 独立向量与再生成

普通 Go 测试读取固定 JSON/源码材料，不需要参考 Python/Rust 环境或网络；生产 RLP 使用自有 Go 实现。geth 差分 oracle 另用于测试，不能作为唯一预期来源。

1. RLP 使用 ethereum/tests commit `c67e485ff8b5be9abc8ad15345ec21aa22e290d9` 的固定 `rlptest.json` / `invalidRLPTest.json`，同时覆盖整数、长度、所有权和资源边界。参考库固定为 **0.1.6**，不是先前研究时的 0.1.7。
2. `testdata/generate_reference_vectors.py` 装载未修改的固定 EELS MPT/bloom/hash 文件，使用 ethereum-rlp 0.1.6、ethereum-types 0.4.1、PyCryptodome 3.23.0，生成 `reference-vectors.json`。仅补足导入所需的 Account 占位、Log 数据容器、地址/根类型及 hex helper；未移植或替写 MPT、bloom、RLP、Keccak 算法。只证明 byte-valued、unsecured trie 子域。生成前校验 `internal/protocol/spec` 中全部来源 SHA-256，并直接加载其中固定 RLP/types。
3. 14 组有序 root 覆盖空输入、原始 typed bytes、空 value、31/32/33 字节 child 边界以及 index 127/128、255/256，最大固定样例 1024 项；另使用 ethereum/tests 的通用 trie 固定根核验 extension、branch terminal、删除及 hex-prefix。
4. 4 组 EELS bloom 覆盖空日志、零地址、多个 topic 和多个 log；7 组 hash 覆盖空/短输入、Keccak rate 135/136/137 字节、多个 block，以及 EIP-155 **明示 signing bytes/hash**。
5. 恢复失败/成功预期来自 bitcoin-core/secp256k1 v0.7.0 commit `a660a4976efe880bae7982ee410b9e0dc59ac983` 的 `test_ecdsa_recovery_edge_cases`。EIP-155 固定 r/s/hash 的 sender 用独立 `spec256k1 0.2.3` Python/Rust backend 计算；其实际 Windows wheel URL/SHA-256 在 `spec256k1-source.json`，不是此前研究的 0.2.4。该测试工具 metadata 未声明 license，未复制其二进制到交付源码。测试 high-S + 翻转 parity 在历史域恢复同地址、在 low-S 域拒绝，同时检查边界和不改写输入。
6. ERC-55 测试使用已固定官方文档的八个地址。ethereum/tests 历史向量不能单独证明预期独立于 geth；这里的 EELS/PyCryptodome、libsecp256k1 和 EIP 明示向量共同补足独立证据。本轮没有用 geth 生成这些期望值。

再生成只影响测试数据：将 `testdata/reference-requirements.txt` 安装到隔离环境或 `testdata/.reference-env`，运行该 Python 脚本。依赖环境被本地 `.gitignore` 排除；生产运行只依赖现有 Go 原语包。固定 JSON 绑定 SOURCE、builder、requirements 和恢复 backend 身份；普通测试检测身份变化并明确拒绝陈旧向量。更新身份必须实际执行参考 builder，不能只重盖摘要。

## 验证边界

基础原语测试不能替代所有消费者合同测试或最终原生依赖门禁。历史 Windows 验收曾遇到默认临时目录拒绝启动 test.exe；当时使用 `GOTOOLCHAIN=local`、`CGO_ENABLED=0` 和独立 `GOTMPDIR` 后实际执行通过，随后也通过 `CGO_ENABLED=1` 的普通／race 测试。该记录不代表本轮 Linux/Go 1.26.11 的验收；本轮命令、独立向量与三阶段基准见 [RLP 替换与 Trie 测量](../benchmarks/rlp-2026-12-01/README.md)。

官方来源身份与生成规则审计不消除原语证明责任。复用 Go/Decred 算法减轻本项目维护密码学底层实现的负担；版本升级、接口转换、签名接受域和向量仍须审计。本项目承担 RLP 编解码与接受政策、有限 MPT root、Bloom 索引与密码学接口转换；Keccak 和恢复算法由各自库维护。来源身份和有限向量不是完整语义证明。
