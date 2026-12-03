# 3853cbe 实测结果（2026-12-03）

本批全部使用 Go 1.27.3 / Windows amd64 / i5-6500，`GOMAXPROCS=2 go test -p 1 -cpu=2 -parallel=1 -mod=readonly`。主控授予单编译令牌，2026-12-03 15:48–15:59 +08:00 串行执行；完成后已释放令牌。全部成功批次的命令、fixture SHA-256、原始 benchmark 行和日志指纹在 `measurements.json`。

下表都是 **`-benchtime=1x -count=1`，无 profile 的单次值**。用于固定输入的第一轮基线，不能从单次延迟推断稳定分布或统计显著性。MiB = 1,048,576 bytes；B/op 为累计分配，绝不是峰值或上界。

| 用例 | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| 5 MiB Block Encode | 219,299,800 | 249,638,968 | 33,226 |
| 5 MiB Block AdmitBlock | 550,961,400 | 451,422,896 | 97,835 |
| 5 MiB Block AdmitThenEncode | 637,422,900 | 726,048,264 | 131,058 |
| 5×5 MiB AggregateFields 完全相同 | 32,514,300 | 48,274,680 | 28,205 |
| 5×5 MiB AggregateFields 同 Core 不同扩展 | 160,833,600 | 233,672,048 | 81,231 |
| StrictCanonical 五份同 Core | 41,469,500 | 106,157,520 | 40 |
| StrictCanonical 五份不同 Core | 42,302,100 | 125,458,784 | 70 |
| rpcwire CompleteCall，5 MiB result | 8,840,200 | 5,244,632 | 27 |
| rpcwire CompleteCallDecode，5 MiB result | 29,935,900 | 10,487,512 | 28 |
| rpcwire DecodeResponse，5 MiB result | 9,044,800 | 10,487,576 | 30 |
| WSS 5 MiB 单帧 | 2,764,200 | 10,485,792 | 5 |
| WSS 5 MiB / 16 KiB 分片，320 帧 | 9,605,900 | 33,401,360 | 1,301 |
| WSS 5 MiB / 64 KiB 分片，80 帧 | 7,867,300 | 30,688,576 | 337 |
| EncodeBlock receipts-0 | 9,800 | 1,192 | 15 |
| EncodeBlock receipts-1 | 228,200 | 48,664 | 472 |
| EncodeBlock receipts-100 | 8,969,600 | 2,285,216 | 18,583 |
| EncodeBlock receipts-1000 | 70,200,200 | 22,731,504 | 185,209 |

64 KiB 所有新增路径的 smoke 及 `TestMemoryBudgetBlockFixture` 通过，数值保留在 measurements。大区块每源原体 5,242,880 bytes，标准 Core 为 4,823,255 bytes。不同 Core 的最后一个变体因时间字段十六进制长度变化为 4,823,320 bytes；其 `canonical-bytes/op` 辅助输出用第一份 Core×5，仅是名义输入量，精确合计为 24,116,340 bytes，不据此计算硬边界。WSS 返回容量：单帧 5,242,880 bytes；16 KiB 分片 5,758,976 bytes；64 KiB 分片 5,267,456 bytes。

## Heap：累计分配与保活量分开

独立 profile 批次采用 `-memprofilerate=65536 -benchtime=1x -count=1`，对输入基座、最后结果分别保活并强制两次 GC。下表是 `runtime.MemStats` 的 checkpoint 原值，**不是峰值**；输入含 benchmark fixture 的原体/Core/预建 canonical 值，不能当作单个 Client 的常驻开销。

| Profile | inputs HeapAlloc | retained HeapAlloc | 差值 | inputs HeapInuse | retained HeapInuse |
| --- | ---: | ---: | ---: | ---: | ---: |
| AggregateFields，同 Core 不同扩展 | 36,768,848 | 44,761,016 | 7,992,168 | 38,109,184 | 46,112,768 |
| StrictCanonical，同 Core | 60,892,560 | 65,728,392 | 4,835,832 | 62,234,624 | 67,084,288 |

`aggregate-profile.md`、`strict-profile.md` 保存 `inuse_space` 两点归因和 `alloc_space` 前后差分（带 profile 指纹）。完整二进制与 profile 在隔离目录 `runs/*Heap-*` 下，过程原始日志在忽略的 `docs/tmp/memory-budget-2026-12-03/`。

差分命令（PowerShell 中必须对带变量的 `-base=` 参数加双引号）：

```powershell
$env:GOMAXPROCS = '2'
go tool pprof -top -nodecount=20 -sample_index=alloc_space "-base=$inputsProfile" $testBinary $retainedProfile
```

观察到的归因：

- AggregateFields 差分 alloc_space 约 224.34 MiB（含 profile 写入约 2 MiB 自身开销）；`AggregateFields` 累计约 222.17 MiB。JSON decoder fetch 约 84.95 MiB；`collectFieldCandidates` 自身约 28.34 MiB、累计约 81.54 MiB。累计调用栈重叠，**不能把 cum 列相加**。
- StrictCanonical 差分约 103.52 MiB；解析器/fixture 大量准备分配已由 inputs 基点排除。实际 resolver 累计约 101.23 MiB，`clusterCanonical` 自身约 46.02 MiB，`CanonicalResult.Value` 与 `rankClusters` 自身各约 23.01 MiB，`firstRepresentative` 与 `CommitCanonical` 各约 4.60 MiB。这里直接支持减少重复正文复制的后续工作；并不说明同等数值同时存活。
- 未做基点差分的 aggregate profile 总 alloc_space 约 2,258.58 MiB，含所有 fixture 构建与准入预检。把它称作单次 AggregateFields 成本会产生错误结论，本报告不采用该口径。

本批无 CPU profile、RSS 采样或复制重叠峰值测量；不跑 soak。没有据此设置公开配置或硬预算系数。Recv/Decode 的硬边界还需输入长度/路径数推导、容量所有权证明，以及后续短程并发/取消验证。
