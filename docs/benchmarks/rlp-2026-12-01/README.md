# RLP 替换与 Trie 测量

任务日期：2026-12-01。固定基准提交为 `de94de630631be31455b67f6dba9a5b117b8229e`，RLP 替换提交为 `fdc19b1`，独立 Trie 节点优化提交为 `b9d6484`。geth `v1.17.10` 继续用于 ethadapter 和测试 oracle，根 go.mod 保留该依赖；原生生产编译图禁止所有 geth 包。

**RLP 替换与 Trie 优化已通过本轮验收。** 初轮暂缓源于新增锚定测试的多数裁决假设和基准脚本的输入检查缺口。两项已独立修正，并完成定向复验和最终全仓 race。完整发布仍受既有 lint 问题限制。

## 同口径测量

正式结果使用同一台 Linux amd64 / Intel Core i5-8300H 主机、Go 1.26.11、CGO_ENABLED=1、GOMAXPROCS=1、`-cpu=1`、`-benchtime=500ms`、`-count=5`。基准代码 SHA-256 为 `02f77e5b658e294c2218780be3c5fb6a2ed2a6786caa97af9c676f42b47306c6`，三个阶段不改这份代码。所有样例在计时前验证输出，测试与基准共用输入和独立预期。

RLP 32/256 字节列表使用按固定规则推导的前缀；解码计入 Parse、List、Uint64 和 Bytes。Keccak 使用已固定独立 hash 向量。OrderedRoot 的 1/16/128/1024 项直接取已有 EELS 向量；这与此前临时 profile 的输入不同，不能混用数值。Header 从具名字段构造 frontier/prague/amsterdam 输入，对照固定 Python/EELS 的字节和 hash，避免通过生产 decoder 构造输入。

在相应提交上复跑（输出路径必须放在仓库外，避免干扰工作区）：

```sh
GOTMPDIR=/tmp GOCACHE=/tmp/ethguard-benchmark-cache bash scripts/bench_protocol.sh /tmp/protocol-benchmark.txt
```

修正后的脚本在创建或覆盖输出前检查被测包全树、外部 `SOURCE.json`／`official-python.json`、`go.mod`／`go.sum` 及脚本自身，拒绝 staged、unstaged 和相关 untracked 输入。无关工作区改动不阻止测量；`GOWORK=off` 与 `-mod=readonly` 固定使用该 checkout 的模块解析，避免父 workspace 或 vendor 选择改变构建。脚本读取 `go env GOFLAGS` 并拒绝任何非空有效值，包括环境变量及持久 Go 配置，防止 `-modfile`／`-overlay` 等参数替换已检查输入。输入清单须随 `protocolPrimitiveCases`／`readReferenceVectors` 的读取路径维护。

固定基准提交尚无脚本，可直接执行脚本中相同的 `go test` 命令。本次替换后测量使用在 `fdc19b1` 编译并保留的 `go test -c` 二进制，参数等价为 `-test.run '^$' -test.bench '^BenchmarkProtocolPrimitives$' -test.benchmem -test.benchtime=500ms -test.count=5 -test.cpu=1`，运行目录为 `internal/ethprotocol`。这使后续编辑不能改变被测实现。首轮替换后测量开头与编译任务重叠，整轮弃作正式对照，待所有编译结束后完整重跑五次。

`before.txt` 保留 geth 版本的全部 140 条原始测量及提交号；替换后和优化后同样保留全部样本。结果表使用五次中位数，不以单次最优值判定收益。五次短测提供可复跑比较，不作为统计置信度声明。

## 三阶段正式结果

每格依次为 **ns/op / B/op / allocs/op**，均取五次中位数。原始样本：[替换前](before.txt)（`de94de6`）、[替换后](after.txt)（`fdc19b1`）、[优化后](optimized.txt)（`b9d6484`），每组 28 个样例 × 5 次；Hash/HashRepeated 是未修改路径的对照。

| 样例 | 替换前 geth | 自有 RLP | 节点优化后 |
| --- | ---: | ---: | ---: |
| `RLP/32` | 241.4 / 104 / 3 | 115.7 / 98 / 3 | 111.6 / 98 / 3 |
| `RLPDecode/32` | 221.5 / 128 / 3 | 216 / 128 / 3 | 211.3 / 128 / 3 |
| `RLP/256` | 341 / 584 / 3 | 192.4 / 578 / 3 | 187.2 / 578 / 3 |
| `RLPDecode/256` | 325.5 / 592 / 3 | 289.8 / 592 / 3 | 293.2 / 592 / 3 |
| `Hash/empty` | 472.6 / 0 / 0 | 465.9 / 0 / 0 | 465.4 / 0 / 0 |
| `HashRepeated/empty` | 933.8 / 0 / 0 | 947.8 / 0 / 0 | 940.4 / 0 / 0 |
| `Hash/abc` | 484.2 / 0 / 0 | 473.4 / 0 / 0 | 475.6 / 0 / 0 |
| `HashRepeated/abc` | 972.4 / 0 / 0 | 951.5 / 0 / 0 | 942.1 / 0 / 0 |
| `Hash/rate_minus_1` | 492.5 / 0 / 0 | 486.6 / 0 / 0 | 492.3 / 0 / 0 |
| `HashRepeated/rate_minus_1` | 977.3 / 0 / 0 | 970.6 / 0 / 0 | 978.1 / 0 / 0 |
| `Hash/rate` | 899.6 / 0 / 0 | 911.3 / 0 / 0 | 902.5 / 0 / 0 |
| `HashRepeated/rate` | 1788 / 0 / 0 | 1810 / 0 / 0 | 1794 / 0 / 0 |
| `Hash/rate_plus_1` | 913.5 / 0 / 0 | 910.5 / 0 / 0 | 913.8 / 0 / 0 |
| `HashRepeated/rate_plus_1` | 1823 / 0 / 0 | 1828 / 0 / 0 | 1819 / 0 / 0 |
| `Hash/many_blocks` | 3512 / 0 / 0 | 3635 / 0 / 0 | 3495 / 0 / 0 |
| `HashRepeated/many_blocks` | 7042 / 0 / 0 | 7170 / 0 / 0 | 7192 / 0 / 0 |
| `Hash/EIP155_explicit_signing_hash` | 489.8 / 0 / 0 | 487.3 / 0 / 0 | 483.4 / 0 / 0 |
| `HashRepeated/EIP155_explicit_signing_hash` | 967.7 / 0 / 0 | 959.4 / 0 / 0 | 964.9 / 0 / 0 |
| `Root/1` | 898.8 / 96 / 8 | 744.8 / 88 / 8 | 716.2 / 88 / 5 |
| `Root/16` | 9757 / 2056 / 137 | 6422 / 1864 / 137 | 4808 / 1584 / 42 |
| `Root/128` | 123328 / 27225 / 1014 | 91793 / 25688 / 1014 | 70080 / 9072 / 268 |
| `Root/1024` | 994314 / 221426 / 8104 | 719465 / 214760 / 8104 | 547192 / 64376 / 2062 |
| `HeaderEncode/frontier` | 1544 / 1288 / 16 | 739.5 / 1256 / 16 | 723.8 / 1256 / 16 |
| `HeaderHash/frontier` | 4153 / 1288 / 16 | 3119 / 1256 / 16 | 3097 / 1256 / 16 |
| `HeaderEncode/prague` | 2012 / 1576 / 22 | 990 / 1529 / 22 | 983.5 / 1529 / 22 |
| `HeaderHash/prague` | 4535 / 1576 / 22 | 3374 / 1529 / 22 | 3349 / 1529 / 22 |
| `HeaderEncode/amsterdam` | 2382 / 1640 / 24 | 1059 / 1579 / 24 | 1062 / 1579 / 24 |
| `HeaderHash/amsterdam` | 5433 / 1640 / 24 | 3896 / 1579 / 24 | 3907 / 1579 / 24 |

1,024 条输入：依赖替换使中位耗时降低 27.64%，不改变 8,104 次分配；独立节点优化在自有实现上再降低耗时 23.94%、字节分配 70.02%、分配次数 74.56%。最终相对 geth 基线耗时降低 44.97%。三阶段五次耗时范围分别为 969,705–1,001,568、706,805–722,451、546,230–564,961 ns/op；优化后最慢样本仍快于替换后最快样本。128 条的相应范围为 122,603–125,999、90,265–93,891、69,883–71,210 ns/op。

小输入 Root/1 相对自有基线耗时降低 3.84%，B/op 维持 88，分配 8→5；Root/16 耗时降低 25.13%。HeaderHash 的 frontier/prague/amsterdam 中位耗时相对自有基线分别变化 −0.71%、−0.74%、+0.28%，五次范围重叠，分配不变；RLPDecode/256 的 +1.17% 同样处于重叠范围内。不把这些小幅变动解读为稳定收益或回退。

## 优化与重新采样

`b9d6484` 只改变 Trie 节点 RLP 的组装：递归追加到一个缓冲区，保留偏移以适应扩容，子节点完成后再按 32 字节边界嵌入或归约为 hash。列表先预留一个前缀字节，仅长列表扩展；compact path 使用局部小缓冲。保留索引 RLP、nibble key 分配、排序和节点分组逻辑。原有返回独立字节的 RLP 接口不变，追加接口显式使用调用方缓冲区。

在 `fdc19b1` 与 `b9d6484` 分别用相同 Root/1024 输入进行 2 秒 CPU／内存采样，采样不混入正式五次计时：

```sh
go test -c ./internal/ethprotocol -o /tmp/protocol.test
cd internal/ethprotocol
GOMAXPROCS=1 /tmp/protocol.test -test.run '^$' \
  -test.bench '^BenchmarkProtocolPrimitives/Root/1024$' \
  -test.benchmem -test.benchtime=2s -test.count=1 -test.cpu=1 \
  -test.memprofile=/tmp/protocol-mem.pprof -test.cpuprofile=/tmp/protocol-cpu.pprof
go tool pprof -top -alloc_objects /tmp/protocol.test /tmp/protocol-mem.pprof
go tool pprof -top /tmp/protocol.test /tmp/protocol-cpu.pprof
```

| 采样项 | 自有 RLP | 节点优化后 |
| --- | ---: | ---: |
| RLP 输出 `encodingBuffer`，alloc_objects flat | 83.61% | 42.03% |
| Trie 节点编码，alloc_objects cumulative | 79.44% | 0.89% |
| `EncodeUint64`，alloc_objects cumulative | 9.30% | 48.40% |
| `toNibbles`，alloc_objects flat | 10.91% | 49.67% |
| Keccak permutation，CPU flat | 53.91% | 61.73% |

这些百分比是采样估计、包含一次 fixture 初始化，不能当作每次操作的精确分配计数；精确比较使用上表 benchmem。优化后 RLP 输出分配来自索引编码，已不是 Trie 节点输出。新的 CPU 样本中，索引编码累计 4.12%、nibble 转换 3.29%、排序 3.70%；Keccak 整体累计 72.43%。本轮停止在已验证的节点优化：大输入的耗时和分配均稳定下降，小输入及 Header 路径无可见回退。后续若继续压低分配，优先评估 RLP(index) 与 nibble key 的存储，再独立提交和测量；当前样本不支持优先改排序或重写树结构。

## 正确性与依赖检查

RLP 保持原接口、最短整数、全树验证、64 层 list 上限、ErrInvalid/ErrLimit 和所有权。新增 55/56、255/256、65535/65536 边界、1–8 字节声明长度截断/溢出、深层非法后代和复制隔离测试；FuzzParse 增加旧 geth 适配器接受域和错误类别差分。官方固定向量仍是主预期。

消费者新增 9 fork 的具名 Header 输入和 hash 篡改拒绝，以及公共锚定入口、固定 signed 交易、blob 广播 wrapper。独立完整区块向量由锁定 EELS/Python 计算交易根、提款根、回执根与 Header hash，真实准入/回执校验路径对照，并分别拒绝三种 body 篡改。参考构建器与复跑说明在 `internal/verification/integration/testdata`。

本机原先只有 Python 3.12；本次从官方 Python 3.11.9 源码构建隔离解释器，实际重新生成 protocol.audit.json 并通过 `--check`。未放宽生成器版本约束，未手改审计摘要。78 项 Python 测试通过；其 Go 子进程显式使用与 go.mod 一致的 Go 1.26.11。

## 验收命令与范围

以下使用 Linux amd64、Go 1.26.11；`GOTMPDIR=/tmp` 与独立 `/tmp` Go cache 只解决本机目录权限，不修改项目工具链。需要监听本机 HTTP/WebSocket 的测试在授权的沙箱外执行。

| 检查 | 命令／结果 |
| --- | --- |
| 原生编译图 | `go list -deps . ./internal/runtime ./internal/pool ./internal/rpcengine ./rpc ./ethapi ./internal/transport/wss`；geth 与 ethadapter 包数量均为 0；架构测试及 CI 同步执行全包禁令 |
| 协议与消费者 | RLP 正反例、EELS 协议／Trie 向量、具名 Header hash 及篡改拒绝、signed/blob 广播解析、完整区块交易／提款／回执根，普通和 race 测试通过 |
| FuzzParse | `go test ./internal/ethprotocol/rlp -run '^$' -fuzz '^FuzzParse$' -fuzztime=1000000x -parallel=2 -timeout=10m`；最终实现 1,000,000 次执行通过（31.921s），包括旧 geth 接受域／错误类别差分 |
| 32 位 | `GOARCH=386 CGO_ENABLED=0 go test ./internal/ethprotocol/rlp -count=1`；实际执行通过（0.091s） |
| ethadapter 合同 | 整包 race 通过，最终全仓运行中 17.332s；go.mod、go.sum、ethadapter 代码与起始提交一致 |
| 验证专项 | `go test ./internal/verification/integration -run '^TestVerification' -race -count=2 -shuffle=on` 通过（99.042s） |
| 生成审计 | Python 3.11.9 重新生成后 `internal/protocolgen/generate.py --check` 通过；78 项 unittest 通过（122.791s）；完整区块参考 builder `--check` 通过 |
| 构建及分析 | `go mod tidy -diff`、`go vet ./...`、`go build ./...`、`go test -tags anvil -run '^$' ./...`、gofmt、shell 语法、wire 生成新鲜度、actionlint v1.7.12 均通过 |
| lint | golangci-lint 2.15.0 默认及 anvil 全仓扫描有既有 40 项；18 个涉及文件均与 `48e57d6` 字节一致；最终 `--new-from-rev=48e57d6` 为 0 issues |
| 漏洞扫描 | govulncheck v1.9.0：0 个可达漏洞；8 个仅在 required modules 的公告，无受影响导入包／调用 |

未执行真实 Anvil 链、外部 provider 或 Windows named pipe 验收。历史 Windows 记录不代替本次 Linux 验收。全仓 lint 的既有失败仍阻止宣称完整发布门禁全绿。

最终全仓命令为 `ETHGUARD_REQUIRE_COMPLETE=1 go test -race -p=2 ./...`。首次运行除 integration 外全部通过，包括 subscription 336.308s、ethadapter 17.332s、facade 25.168s；integration 的 `TestSyncWriteRootEvidenceWithoutCapture` 出现 `unexpected canceled raw evidence`：依赖 `eth_getBlockByNumber` 已带 Header 原文，却同时标记 `request no longer needed after decision`。

按 diagnosing-bugs 流程在独立 `git archive 48e57d6` 副本上核对：同名测试 race ×100 和整 integration 包各通过一次，但 `go test -race ./internal/verification/integration -run '^TestSyncWriteRootEvidenceWithoutCapture$' -count=100 -cpu=1,2,4,8` 的 400 次运行有 12 次相同失败（64.085s），均在 CPU=1 组，其余三组各 100 次通过，没有 DATA RACE 报告，证明此断言失败在起始代码已存在。最终代码单例 ×100 通过（18.255s），整 integration 包 `-race -count=1` 通过（81.179s）。没有修改、禁用或放宽该测试及生产取消逻辑；本轮只确认既有复现，不声称已定位或修复完整时序原因。

同一全仓命令最终复查退出码为 0：integration 重新执行通过（80.101s），其余未变包复用此前通过的测试缓存。此结果与首次失败及基线复现并列保留，不能据此宣称既有时序问题已消失。

## 初轮审查与后续纠正

使用 implement 流程完成独立提交与验收，按 review 流程由两个 subagent 分别审查 `git diff 48e57d6...b9d6484`，规格为本次用户的两阶段执行目标。

### Standards

初轮未发现违反已读文档规范的硬性问题。依赖与职责符合 `codebase-topology.md` 和 `protocol-generation.md`：RLP 仅依赖标准库，fork／字段规则保留在协议层。长度转换、溢出防护与所有权符合 `protocol-primitives.md` 和 `.golangci.yml` 的人工审查要求；独立向量及合成数据标识符合 `docs/design/README.md` 的证据规则。没有并行生产后端或 fallback。

判断性建议是在接口文档补充追加缓冲合同，已落实到 `protocol-primitives.md`。用户要求交付的原始基准样本属于关键证据。初轮的“0 项问题”结论遗漏了后续独立复验发现的脚本输入门禁缺口：脚本只检查 `internal/ethprotocol`，却还读取 `internal/protocolspec` 中的官方向量和 SOURCE；模块文件同样会影响被测构建。未提交输入因此可能被错误记到 HEAD 上。

修正后的脚本覆盖前述全部输入，并在启动测量或覆盖证据文件前拒绝输入差异和非空有效 `GOFLAGS`。新增 `TestProtocolBenchmarkInputGate` 使用隔离的真实 Git 仓库与 Go 替身验证 16 种场景，包括外部官方向量、来源声明、本地参考输入、模块文件、脚本自身、未跟踪源码，以及环境和持久配置中的 Go 参数；无关改动仍可运行。用旧脚本运行脏官方向量场景，门禁未拒绝且 Go 替身成功执行，回归测试按预期失败（`missing actionable rejection: <nil>`）；修正后全部通过。另用真实 Go 1.26.11 和独立临时 `GOENV` 设置 `GOFLAGS=-mod=mod`，进程环境置 `GOFLAGS=` 后仍读到持久值，新脚本退出 1 且原证据文件不变，确认没有依赖替身掩盖配置行为。

### Spec

初轮未发现遗漏、范围扩张或实现错误。RLP 的接口、所有权及错误合同保留；依赖门禁、独立消费者向量和分离提交符合要求。Trie 递归只保留缓冲偏移，先完成子节点再按 `<32`／`≥32` 归约；父前缀扩展采用重叠安全复制，terminal 仍是第 17 项；索引、排序及空值语义保持。新增边界、扩容、长路径和重叠测试覆盖对应风险。

该轴为静态审查，遗漏了新增测试对并发裁决的错误假设。用户独立复验 `TestAnchorNamedHeaderHasIndependentHashAndRejectsForgery -race -cpu=1 -count=100` 失败 1 次：三个来源中两票已足够达成多数，第三个请求可以在到达服务端前被取消，测试却要求三个来源都收到请求。这个新增测试缺陷与前述 `TestSyncWriteRootEvidenceWithoutCapture` 是两项不同问题；不能将它归为起始提交已有失败。

修正只将该 fixture 的来源数改为 2，并解释默认 `Q=max(2, floor(N/2)+1)` 下两源均为必需响应。原具名 Header、独立固定 hash、伪造声明拒绝和逐源原生传输断言全部保留，生产多数裁决逻辑未改。主任务修正前按相同条件运行 100 次均通过（4.117s），不否定用户报告的偶发失败；修正后 `go test -race ./internal/verification/integration -run '^TestAnchorNamedHeaderHasIndependentHashAndRejectsForgery$' -cpu=1 -count=100 -v` 全部通过（3.926s），`go test ./internal/verification/integration -run '^TestAnchor' -count=1 -v` 通过（1.642s，含 HTTP/WSS 路径）。

### 本轮修正复验与交叉审查

本轮修复分为两个独立提交：`9e29a5a` 修正锚定来源 fixture，`954aed1` 收紧基准输入门禁并加入脚本合同测试。

锚定修正和最初 14 项脚本合同加入后，`ETHGUARD_REQUIRE_COMPLETE=1 go test -race -p=2 ./...` 通过；integration 重新运行 79.347s，verification 重新运行 4.232s，多数未变包复用缓存。随后交叉审查发现有效 `GOFLAGS` 可通过 `-modfile`／`-overlay` 绕过输入归属检查，补齐拒绝行为和两个回归场景后，`go test -race ./internal/verification -run '^TestProtocolBenchmarkInputGate$' -count=1 -v` 的全部 16 项通过（1.463s）。最后一次脚本修改后没有重复全仓 race；上述定向复验覆盖该修改。

最终 `go vet ./internal/verification ./internal/verification/integration`、`bash -n scripts/bench_protocol.sh` 和 `git diff --check` 通过；`golangci-lint run --config .golangci.yml --new-from-rev=a02e2b4 ./...` 为 0 issues。本轮没有变更 RLP／Trie 生产实现、历史基准代码或原始性能样本。

两个 subagent 以 `a02e2b4` 为固定起点分别完成本轮 Standards 与 Spec 交叉审查，排除用户已有的 WSS 基准改动。Standards 未发现剩余硬性违约：两源 fixture 符合固定多数门槛，脚本和测试归属 verification/tooling，证据文档区分历史结果与本轮纠正。Spec 未发现本轮两项修正范围内的剩余遗漏或错误：独立 hash 与伪造拒绝保留，实际基准输入和有效 Go 参数受门禁约束，拒绝不会覆盖既有证据。两轴结论均为限定范围复核，不替代整体最终验收。

### 用户独立性能复验

用户报告同机、同 Go、各五次的 OrderedRoot/1024 中位耗时为 1,002,577 → 710,067 → 544,000 ns/op；Trie 优化相对自有 RLP 基线降低 23.39%，分配次数从 8,104 降至 2,062。用户同时核对三个阶段的基准代码、向量及模块文件 Git 内容一致，28 组中位数全部与原始样本吻合。主任务也重新核对这三个提交间上述输入无差异。

本段数字来自用户提供的复验摘要，不替换前述原始 420 条测量；未将未提供的独立原始日志记作本报告附件。

## 最终验收

在全部修正后的代码上复跑 `ETHGUARD_REQUIRE_COMPLETE=1 go test -race -p=2 ./...`，退出码为 0。订阅、验证、集成及 `ethadapter` 套件均通过。修正后的双来源锚定测试在 `-race -cpu=1 -count=100` 下通过，基准门禁的 16 项合同及真实 Go 持久配置拒绝检查也通过。Linux、Windows、Darwin 的 amd64 原生编译图均无 geth 和 `ethadapter` 包。

全仓 lint 仍报告 40 项，涉及的 18 个文件均与迁移起始提交 `48e57d6` 一致，变更范围 lint 为 0。既有取消证据偶发失败的基线复现记录继续有效。本轮复验使用本机测试和跨平台编译依赖检查，真实 Anvil 链、外部 provider 和 Windows named pipe 的验证范围见上文。
