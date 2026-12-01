# 独立消费者承诺向量

`independent-commitments.json` 由 `generate_commitment_vectors.py` 实际执行仓库已固定的 EELS MPT、Shanghai Header/Receipt/Withdrawal、Prague 交易定义和 ethereum-rlp 0.1.6 生成。Keccak 使用 PyCryptodome 3.23.0；不执行 Go 或 geth。所有官方源码与原始交易向量仍由 `internal/protocolspec/SOURCE.json` 管理，没有复制官方源码。

输入包含 ethereum/tests 的 `RightVRSTest` 与 `accessListStorage32Bytes` 签名交易、已有 `official-python.json` 的 Shanghai 提款，以及具名的无日志回执和区块头。官方交易 fixture 保留上游 geth t8n 填充元数据；本文件的交易哈希另由 Python Keccak 核对，三个根和 Header RLP/hash 由独立 Python/EELS 路径生成。

该样例只证明完整响应的字节与承诺、交易/回执类型和位置绑定。它是合成区块，不是已上链区块，不证明执行结果、链状态或 fork 激活有效性。Go 测试先通过 Header 检查、完整区块接纳，再以其交易视图验证回执根，并确认交易、提款和回执篡改分别触发对应根不匹配。

在仓库根目录，使用 CPython 3.11 和隔离的依赖目录复跑：

```sh
python3.11 -m pip install --no-compile --target /tmp/ethguard-commitment-runtime pycryptodome==3.23.0
python3.11 -I -S -B internal/verification/integration/testdata/generate_commitment_vectors.py --runtime /tmp/ethguard-commitment-runtime
python3.11 -I -S -B internal/verification/integration/testdata/generate_commitment_vectors.py --runtime /tmp/ethguard-commitment-runtime --check
go test ./internal/verification/integration -run '^TestFullBlockAndReceiptsAgainstIndependentEELSCommitments$'
```

构建器优先加载仓库锁定的 types/RLP 和 mypy/typing wheel；隔离目录仅提供 Crypto。生成前核对 SOURCE 中的全部文件身份；产物绑定 SOURCE、两个原始交易 fixture、已有协议向量和生成器辅助文件。普通 Go 测试读取固定 JSON 并核对绑定身份，不需要 Python 或网络。

产物记录 Python 补丁版本及 Crypto 文件树摘要（排除 `__pycache__` 和 `.pyc`）。本次执行环境为 CPython 3.11.9、Linux amd64、PyCryptodome 3.23.0。`--check` 对完整产物逐字比较；不同 Python 补丁版本或 Crypto 平台二进制会改变环境记录，需实际重新生成并审阅差异，不能只修改身份摘要。
