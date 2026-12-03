# 内存基准复现说明（3853cbe，2026-12-03）

状态：**已完成 64 KiB smoke、5 MiB block/aggregate/strict/rpcwire/WSS、receipts 的 1x 基线及 aggregate/strict Heap profile**。全部在隔离基线串行执行、通过；实测表见 `results.md`，原始数值和命令见 `measurements.json`。这是单次观测，未作重复统计或峰值标定。此文件是必要的复现入口；过程记录、原始运行日志放忽略的 `docs/tmp/`，二进制和 profile 放系统临时目录。

## 输入身份与机器

- 固定生产基线：`3853cbe06be0cdd4921b89ad4d1d9ce2b929cc4b`，通过 `git archive` 导出，未从共享工作区复制生产文件。
- 归档 SHA-256：`2156c52826be26931a24a39867afc04e7ac3e46ac01771f1fada88968eb0fbcd`。
- `inputs.json` 保存归档、三个测试覆盖文件及脚本指纹。Prepare 已逐字节核对 1,649 个基线文件，拒绝未知额外文件及生产文件变化。每批 Go 执行前后再次验证。
- 测量目录：`C:\Users\Administrator\AppData\Local\Temp\ethguard-memory-baseline-3853cbe-49c806e8\source`。自动定位信息保存在 `docs/tmp/memory-budget-2026-12-03-baseline-location.txt`，可显式传 `-BaselineRoot`。
- 机器：Intel Core i5-6500 @ 3.20 GHz，4 物理核 / 4 逻辑处理器；Windows 10 专业版，10.0.19045；OS 可见内存 33,433,716 KiB（约 31.89 GiB）。采集时间：2026-12-03 15:28–15:31 +08:00。未记录机器名等无关身份。
- 已实际运行的工具查询：`go version` → `go version go1.27.3 windows/amd64`；`go env` → `GOOS=windows GOARCH=amd64 GOTOOLCHAIN=local CGO_ENABLED=1 GOAMD64=v1`，有效 GOFLAGS 为空。`go.mod` 声明 Go 1.26.11；历史性能报告使用 1.26.11，**本批不能直接对历史 ns/op 做回归判断**。
- 运行器固定 `GOMAXPROCS=2`、`-p 1`、`-cpu=2`、`-parallel=1`、`GOWORK=off`、`GOGC=100`、`GOMEMLIMIT=off`、`-mod=readonly`，清除影响测量的 GODEBUG 和 GOFLAGS；结束后恢复原环境。没有 CPU 亲和性或独占宿主保证。主控应保证其他 Go 编译/测试不同时执行。

## 覆盖与计时边界

| 入口 | 本次复用/新增 | 测量内容与局限 |
| --- | --- | --- |
| `adjudication.BenchmarkAggregateFields` | 复用 | 小标量、receipt 形状、logs 数组；三源一致/等价/分歧。无对象准入或网络。 |
| `block.BenchmarkMemoryBudgetAggregateFields` | 新增 | 64 KiB 与精确 5 MiB 原文，5 个独立原体；完全相同 vs 同 Core 不同扩展；固定 quorum=3。断言无 malformed、扩展分歧产生 5 个 residual。 |
| `block.BenchmarkBlockObject` | 复用 | 1/100 签名交易与匹配交易根，Encode 和 AdmitBlock 单独计时。 |
| `block.BenchmarkMemoryBudgetBlockPipeline` | 新增 | 64 KiB/5 MiB 合法合成区块，分 Encode、AdmitBlock、AdmitThenEncode；最后一种刻意量化基线分离准入/编码链路的叠加成本。 |
| `methods.BenchmarkStrictResolveReceipt` | 复用 | captured receipt 的 narrow-key / canonical-bytes 原始 resolver，不代表新 canonical route。 |
| `block.BenchmarkMemoryBudgetStrictCanonical` | 新增 | 实际 `CanonicalStrict.ResolveCanonicalCorroborated`：五份同 Core 和五份合法不同 Core；准入、规范化、CanonicalResult 构造在计时外。包含聚类、裁决、提交及 outcome 装配，不冒充单独 cluster 微基准；断言支持数与 Conflict/Corroborated 状态。 |
| `methods.BenchmarkBlockReceiptsCanonicalValue` | 复用 | 0/1/100/1000 份重复 captured receipt 的列表编码；不是完整块收据证明。 |
| `read.BenchmarkBlockReceiptsCanonicalMicro/Aggregate` | 复用 | 1/16 份重复 receipt 的 canonical 处理及本地三源 HTTP 聚合。保留既有 fixture 局限，非 5 MiB 全路径。 |
| `rpcwire.BenchmarkCompleteCallDelivery/DecodeResponsePublicConsumption/RequestEncoding` | 复用 | 小响应、公开重复消费；RequestEncoding 中 prepared-array-remarshal 是历史对照原型，不是生产新 API。 |
| `rpcwire.BenchmarkMemoryBudgetRPCWire` | 新增 | 64 KiB/5 MiB DATA 形状结果；CompleteCall、CompleteCallDecode（每次新目标）、DecodeResponse 分开；不包含网络或块准入。 |
| `native.BenchmarkMemoryBudgetWSSReceive` | 新增 | 实际 frameReader：64 KiB/5 MiB JSON 消息，完整单帧、16 KiB 分片，5 MiB 另有 64 KiB 分片；计入 frame 分配、append 扩容及 UTF-8 检查。复用连接 reader，按独立手工 frame fixture 校验内容。无 TLS/socket/demux/JSON 准入；输出实际 message cap。 |
| `wss.BenchmarkCallRoundTrip` | 复用 | 已有 loopback 小标量往返，补充 socket/streamrpc/rpcwire 消费路径，非 TLS 大消息测量。 |

新增区块 fixture 固定私钥、nonce、时间和交易数据；64 KiB 用 4 个交易，5 MiB 用 64 个交易。多数原文字节来自**签名交易 input**，余量由一个 provider extension 补齐到精确目标长度。各源独立持有原体；只改单个扩展字符时，逐源 Encode 必须得到同 Core。不同 Core 场景连同 header hash、交易包含位置一起重建，避免用非法字段变异假装有效分歧。日志输出 raw/core 长度、交易数、input 字节数、扩展大小和 SHA-256。

这些是可通过当前 admission 的合成 source-local 材料，不是 provider 采样，也不证明 EVM 执行或真实链状态。构建、签名、交易根、预检、reader 初始化均排除于 benchmark timer。

## 排队命令

先在仓库根执行（无 Go、无需编译令牌）：

```powershell
./scripts/memory-budget-baseline.ps1 -Phase Prepare
```

下面各行**逐条**取得主控编译令牌后运行，不并行、不后台排队。运行器调用的测试都是 `GOMAXPROCS=2 go test -p 1`；完整展开命令写入各自原始日志。

```powershell
# 第一批：所有新增路径各一次，确认 fixture 与断言。预估 2–8 分钟，冷编译可能更久。
./scripts/memory-budget-baseline.ps1 -Phase Smoke -Case block -Bench '^BenchmarkMemoryBudget' 
./scripts/memory-budget-baseline.ps1 -Phase Smoke -Case rpcwire
./scripts/memory-budget-baseline.ps1 -Phase Smoke -Case wss

# 大对象默认 1x，每组 3 次；保持旧机器总负担可控。预计 2–8 分钟。
./scripts/memory-budget-baseline.ps1 -Phase Bench -Case block
./scripts/memory-budget-baseline.ps1 -Phase Bench -Case aggregate
./scripts/memory-budget-baseline.ps1 -Phase Bench -Case strict
./scripts/memory-budget-baseline.ps1 -Phase Bench -Case rpcwire
./scripts/memory-budget-baseline.ps1 -Phase Bench -Case wss

# 复用对照：默认 200ms、count=3。预计 2–6 分钟，均为短跑。
./scripts/memory-budget-baseline.ps1 -Phase Bench -Case existing-fields
./scripts/memory-budget-baseline.ps1 -Phase Bench -Case existing-block
./scripts/memory-budget-baseline.ps1 -Phase Bench -Case existing-strict
./scripts/memory-budget-baseline.ps1 -Phase Bench -Case receipts
./scripts/memory-budget-baseline.ps1 -Phase Bench -Case receipts-route
./scripts/memory-budget-baseline.ps1 -Phase Bench -Case existing-wire
./scripts/memory-budget-baseline.ps1 -Phase Bench -Case wss-roundtrip

# Profile 每次指定一个叶子，和计时测量完全分开。每条预计 20–120 秒。
./scripts/memory-budget-baseline.ps1 -Phase Heap -Case aggregate -Bench '^BenchmarkMemoryBudgetAggregateFields$/^bytes-5242880$/^5-different-extensions$'
./scripts/memory-budget-baseline.ps1 -Phase Heap -Case block -Bench '^BenchmarkMemoryBudgetBlockPipeline$/^bytes-5242880$/^AdmitThenEncode$'
./scripts/memory-budget-baseline.ps1 -Phase Heap -Case strict -Bench '^BenchmarkMemoryBudgetStrictCanonical$/^bytes-5242880$/^5-same-core$'
./scripts/memory-budget-baseline.ps1 -Phase Heap -Case strict -Bench '^BenchmarkMemoryBudgetStrictCanonical$/^bytes-5242880$/^5-distinct-cores$'
./scripts/memory-budget-baseline.ps1 -Phase Heap -Case rpcwire -Bench '^BenchmarkMemoryBudgetRPCWire$/^bytes-5242880$/^CompleteCallDecode$'
./scripts/memory-budget-baseline.ps1 -Phase Heap -Case wss -Bench '^BenchmarkMemoryBudgetWSSReceive$/^bytes-5242880$/^fragment-16384$'
./scripts/memory-budget-baseline.ps1 -Phase Heap -Case receipts -Bench '^BenchmarkBlockReceiptsCanonicalValue$/^receipts-1000$'

# CPU 仅归因；2s 计时可采到足够工作，仍需识别 setup 在 profile 中的占比。
./scripts/memory-budget-baseline.ps1 -Phase CPU -Case aggregate -Bench '^BenchmarkMemoryBudgetAggregateFields$/^bytes-5242880$/^5-different-extensions$' -Benchtime 2s
```

时间均为待排队估计，不是实测时长。Smoke 失败后先修复基准再重跑，不把错误路径的低成本当成功基线。大对象单次耗时受 GC 和调度影响明显；最终至少保留每组 3 个原始值，报告中位数及范围，不声称统计显著改善。

## 解释 profile 与最终数据

- `B/op` 是计时区间累计分配 / 次数，`allocs/op` 是累计分配次数 / 次数；都不是存活量、峰值、RSS 或预算硬上界。`ns/op` 是此 benchmark 边界下平均耗时，不是用户调用 p95。
- `alloc_space` 是 profile 覆盖期间累计分配的采样估计。Go heap profile 也包含 fixture 构造、预检、测试框架与未计时阶段；不能把整个 profile 总量直接除 `b.N` 冒充阶段 B/op。新基准写 `inputs` 与 `retained` checkpoint，可以另用 `go tool pprof -sample_index=alloc_space -base inputs.pprof ... retained.pprof` 看两点间的归因（仍含 checkpoint 采样自身的小量开销）。
- `inuse_space` 是采样时仍存活的堆，默认退出 heap profile 通常已丢掉最后结果，不能代表调用中留存。新基准的两个 checkpoint 显式保活输入/最后输出并各做两次 GC，便于观察固定输入基座和最后结果；两次 GC 会排空部分 pool，**不是生产 GC 行为，也捕获不到瞬时复制重叠峰值**。
- `HeapAlloc` / `HeapInuse` / `HeapSys` 来自 checkpoint 的 `runtime.MemStats`，分别说明 live object bytes、堆 span 占用、堆虚拟地址保留；这些同样不是受控字节账本，也不是 RSS。Profile 采用 64 KiB 采样率，是归因近似；默认不逐分配跟踪以保护旧机器。
- 同时持有输入和结果、fixture 父闭包及测试框架造成基座；对照 checkpoint 不等于精确逐对象归属。WSS `message-cap-bytes/op` 只报告输出切片容量，未包含仍在途的帧及扩容旧缓冲。
- 所有 profile 时间数据仅用于诊断，不与未开启 profile 的基准耗时混用。CPU/heap 二进制输出在临时 run 目录，原始日志在 `docs/tmp/`。仅核验后的必要结果表及证据指纹进入本目录。

## 尚未证明的部分与后续验证

本次已获得单次 ns/op、B/op、allocs/op、两份 Heap profile 和两个保活 checkpoint，但仍不能给出已标定的 Recv/Decode 系数。尚未执行重复统计、CPU profile、既有小样本对照矩阵或 receipts 完整聚合；这些复现命令保留为后续选项，不冒充已执行。之后需设计短程容量验证，区分逻辑账本、瞬时 live heap 和宿主 RSS。

后续同 fixture 新旧源码比较需同 Go 版本/CPU 设置，串行交错旧→新→新→旧。先验证真实重复原体与规范正文持有减少，再比较分配；不得用更大的中间状态/包装遮蔽持有。需要另外覆盖完整 5 源 read 编排、收据大列表、HTTP/IPC、TLS WSS、大消息取消/分片时限、慢订阅、capture、参考/依赖轮次，以及固定输入范围内的短程峰值观测；本次不跑 soak。

参数面只公开 `MaxMemoryBytes`，上述 fixture 大小、GOGC、profile 路径都是测试控制项。内部比例、系数、队列、W/D 不新增公开配置；B/op 或单个样本不能决定硬预算系数。

