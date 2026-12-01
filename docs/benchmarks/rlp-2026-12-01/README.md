# RLP 替换与 Trie 测量

任务日期：2026-12-01。固定基准提交为 `de94de630631be31455b67f6dba9a5b117b8229e`，RLP 替换提交为 `fdc19b1`。geth `v1.17.10` 继续用于 ethadapter 和测试 oracle，根 go.mod 保留该依赖；原生生产编译图禁止所有 geth 包。

## 同口径测量

正式结果使用同一台 Linux amd64 / Intel Core i5-8300H 主机、Go 1.26.11、CGO_ENABLED=1、GOMAXPROCS=1、`-cpu=1`、`-benchtime=500ms`、`-count=5`。基准代码 SHA-256 为 `02f77e5b658e294c2218780be3c5fb6a2ed2a6786caa97af9c676f42b47306c6`，三个阶段不改这份代码。所有样例在计时前验证输出，测试与基准共用输入和独立预期。

RLP 32/256 字节列表使用按固定规则推导的前缀；解码计入 Parse、List、Uint64 和 Bytes。Keccak 使用已固定独立 hash 向量。OrderedRoot 的 1/16/128/1024 项直接取已有 EELS 向量；这与此前临时 profile 的输入不同，不能混用数值。Header 从具名字段构造 frontier/prague/amsterdam 输入，对照固定 Python/EELS 的字节和 hash，避免通过生产 decoder 构造输入。

在相应提交上复跑（输出路径必须放在仓库外，避免干扰工作区）：

```sh
GOTMPDIR=/tmp GOCACHE=/tmp/ethguard-benchmark-cache bash scripts/bench_protocol.sh /tmp/protocol-benchmark.txt
```

固定基准提交尚无脚本，可直接执行脚本中相同的 `go test` 命令。本次替换后测量使用在 `fdc19b1` 编译并保留的 `go test -c` 二进制，参数等价为 `-test.run '^$' -test.bench '^BenchmarkProtocolPrimitives$' -test.benchmem -test.benchtime=500ms -test.count=5 -test.cpu=1`，运行目录为 `internal/ethprotocol`。这使后续编辑不能改变被测实现。首轮替换后测量开头与编译任务重叠，整轮弃作正式对照，待所有编译结束后完整重跑五次。

`before.txt` 保留 geth 版本的全部 140 条原始测量及提交号；替换后和优化后同样保留全部样本。结果表使用五次中位数，不以单次最优值判定收益。五次短测提供可复跑比较，不作为统计置信度声明。

## 正确性与依赖检查

RLP 保持原接口、最短整数、全树验证、64 层 list 上限、ErrInvalid/ErrLimit 和所有权。新增 55/56、255/256、65535/65536 边界、1–8 字节声明长度截断/溢出、深层非法后代和复制隔离测试；FuzzParse 增加旧 geth 适配器接受域和错误类别差分。官方固定向量仍是主预期。

消费者新增 9 fork 的具名 Header 输入和 hash 篡改拒绝，以及公共锚定入口、固定 signed 交易、blob 广播 wrapper。独立完整区块向量由锁定 EELS/Python 计算交易根、提款根、回执根与 Header hash，真实准入/回执校验路径对照，并分别拒绝三种 body 篡改。参考构建器与复跑说明在 `internal/verification/integration/testdata`。

本机原先只有 Python 3.12；本次从官方 Python 3.11.9 源码构建隔离解释器，实际重新生成 protocol.audit.json 并通过 `--check`。未放宽生成器版本约束，未手改审计摘要。78 项 Python 测试通过；其 Go 子进程显式使用与 go.mod 一致的 Go 1.26.11。
