# Step 1a 固定输入对照（2026-12-03）

生产代码 `358c0a8`，主阶段 `1d70489`。沿用基线 `3853cbe` 的不可变合成 fixture、同机 Go1.27.3 / Windows amd64 / i5-6500，GOMAXPROCS=2，全局单条编译／测量任务。原始 benchmark 行、命令和输入／代码指纹见 [step1a-measurements.json](step1a-measurements.json)，基线见 [results.md](results.md)。

每项仅运行一次，`-benchtime=1x -count=1`，不启用 profile。所有结果均为累计分配，不能当作同时存活峰值、RSS、用户调用 p95 或预算倍率。

| 固定输入路径 | 基线 B/op | 当前 B/op | 当前 allocs/op | 当前 ns/op |
| --- | ---: | ---: | ---: | ---: |
| 5 MiB 区块 AdmitThenEncode → SinglePass | 726,048,264 | 411,437,296 | 97,709 | 965,765,700 |
| 五源同 Core 不同扩展，全树聚合 → bounded 扩展 | 233,672,048 | 147,777,816 | 47,446 | 214,162,700 |
| 五源相同规范值 StrictCanonical → CandidateTable + resolve | 106,157,520 | 4,831,000 | 23 | 6,727,400 |

输入原体 5,242,880 bytes，canonical 4,823,255 bytes，64 条独立签名交易。SinglePass 包含 CanonicalResult 构造；候选基准与旧基准一样在计时前准备输入及逐源结果，当前计时包含去重及最后交付复制，不代表完整 RPC 调用。bounded fixture 的各源大 vendor 字符串超过单值上限，最终留存值为零；它测量新的默认有界诊断合同，不能声称完整诊断信息量相同。

此前工作树对 SinglePass 的一次观察为 486,382,112 B/op，bounded 为 151,094,096 B/op；代码微调、GC 与分配池状态均会影响单次值。本批不据此推断稳定百分比或统计显著提速；时间也没有端到端改善证明。确定的结构收益由单次处理计数、候选字节共享／碰撞分离、扩展留存边界及请求快照共享测试约束。

仍需完成方法解码与交付成本上界、并发取消峰值、WSS/IPC、订阅和 capture 的全路径预算，以及 Step 3 重复统计和压力标定。当前数据不支持启用 Client 级硬内存保证。
