# Phase 4：粗粒度内存保护校准

2026-12-10，Linux/amd64、Go 1.26.11。沿用唯一 `MaxMemoryBytes` 账本、零值观察／正值准入、Small/Dynamic/Heavy 三档与共享 `D=2`；收敛重复 allowance，未探测宿主 RAM/cgroup，也未引入逐方法或逐链配置。

## 输入与复现

测量基点为 Phase 2 `68456ee187a0c0f1ea237489de3a14d528e22d33` 上的冻结工作区。输入清单摘要为 `1e2bc4f353e8b82e34d25facadbf228f2d27447220c2706099640995ce858d89`，测试二进制摘要为 `4d19fe507f86e5ab54ef17296111cff7e69ca69655b12e21ece3f0eef2167a8a`。本报告及归档在测量冻结后形成，最终提交本身不是测量时的工作区指纹。

```bash
GOTMPDIR=/tmp/ethguard-go-tmp GOCACHE=/tmp/ethguard-go-cache \
  python3 -B scripts/memory-budget-measure.py --output /tmp/ethguard-memory-phase4-fresh
```

输出目录必须为空或不存在。固定 `GOMAXPROCS=2`、`GOGC=100`、`GOMEMLIMIT=off`、`GOWORK=off`，编译 `-p=1`，每进程 `-parallel=1 -count=1`；编译、测试与测量串行执行。15 场景、18 独立进程全部通过，共 273 次记录操作：235 success、8 conflict、19 resource-rejection、8 canceled、3 other-error。错误和冲突不是业务成功。

采样包括同进程 fixture、服务端、消费者与采样器，不是 Client 独占成本。仅基线前主动 GC 一次，运行及真实退出期间持续采样；目标间隔 2ms，进程内平均间隔范围 1.59–13.46ms，最大间隔 81.43ms，可能遗漏短峰。p95 是有限操作样本的描述统计；订阅暂停 100ms 不计入已就绪 receive，不能据此推导端到端吞吐或通知时延。

## 最终矩阵

| 场景 | 进程数 | HeapAlloc 峰 MiB | RSS 峰 MiB | 名义合计峰 MiB | 名义/Heap | 操作 p95 ms |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `block-native-n1-k1-observe-same` | 2 | 57.02–57.09 | 86.32–90.94 | 401.26 | 7.03–7.04 | 265.39–274.01 |
| `block-adapter-n3-k1-enforce-same` | 1 | 126.15 | 169.86 | 739.05 | 5.86 | 635.51 |
| `block-native-n3-k2-enforce-distinct` | 1 | 178.17 | 209.68 | 1379.59 | 7.74 | 713.05 |
| `block-adapter-n5-k2-observe-distinct` | 1 | 298.12 | 335.91 | 2531.86 | 8.49 | 1720.52 |
| `subscriptions-n3-observe` | 1 | 4.74 | 33.29 | 1610.65 | 340.14 | 0.04 |
| `subscriptions-n3-enforce` | 2 | 4.80–4.88 | 33.78–33.80 | 1966.55 | 402.89–409.53 | 0.14–0.15 |
| `http-n1-k4-observe-slow` | 1 | 2.24 | 28.62 | 106.69 | 47.72 | 262.85 |
| `http-n3-k40-enforce-admission` | 2 | 3.34–3.45 | 31.28–31.29 | 82.77 | 23.99–24.76 | 412.14–416.78 |
| `http-n5-k1-enforce-slow` | 1 | 2.54 | 28.86 | 28.28 | 11.13 | 121.87 |
| `http-n5-k12-observe-cancel` | 1 | 3.37 | 31.38 | 433.73 | 128.86 | 304.80 |
| `ws-n1-observe-fragmented` | 1 | 5.89 | 33.50 | 197.18 | 33.50 | 26.42 |
| `ws-n1-enforce-fragmented` | 1 | 6.08 | 33.75 | 89.13 | 14.65 | 25.82 |
| `ws-n1-observe-long-error` | 1 | 5.36 | 32.55 | 170.13 | 31.75 | 50.07 |
| `ws-n1-enforce-long-error` | 1 | 5.18 | 32.11 | 62.08 | 11.99 | 21.14 |
| `ws-n1-observe-long-path` | 1 | 2.98 | 30.39 | 505.43 | 169.74 | 20.69 |

单位 MiB=2^20 bytes、GiB=2^30 bytes；范围来自同场景重复进程。完整 HeapInuse、基线、时间线、参数、来源 fixture hash 和最终状态保存在原始 JSON。

18 个进程全部满足 `PeakTotalBytes >= heap_alloc_peak`；`Closed=true`，A/R/Eactive、ObservedRoots、ActiveWorkItems、ResidentOwners、EvidenceOwners、LocalActivities、Entries、Waiters 全部归零，无 CurrentOverflow/EverOverflow。固定 B/Edeclared 保留。合计峰是同一时刻的 B+max(Edeclared,Eactive)+A+R，不是各分项独立峰值之和。场景还等待实际 worker、客户端和服务端退出，不只检查账本。

## 与 R9c 的名义峰对照

下表对应历史 [2026-12-04 报告](../memory-budget-2026-12-04/README.md)；不是同一冻结实现的单变量实验。期间还包含 Phase 1 直转和 Phase 2 CanonicalDocument 收口。5MiB、64 笔签名交易与 Core 不变，但本轮 fixture 去掉旧 header 的非法可选 null，原始 hash 和 padding 因而变化；不能冒充逐字节相同输入。订阅由历史逐流推送恢复为六流三源同步突发。

| 场景 | R9c 名义峰 GiB | 本轮降幅（当前值见上表） |
| --- | ---: | ---: |
| `block-native-n1-k1-observe-same` | 5.771 | 93.2% |
| `block-adapter-n3-k1-enforce-same` | 22.977 | 96.9% |
| `block-native-n3-k2-enforce-distinct` | 20.715 | 93.5% |
| `block-adapter-n5-k2-observe-distinct` | 72.980 | 96.6% |
| `subscriptions-n3-observe` | 11.718 | 86.6% |
| `subscriptions-n3-enforce` | 28.720 | 93.3% |

## 校准与容量边界

- 默认入口／等待各 32、fast 各 4，ordinary 各 28；处理槽仍为 2。名额与字节容量解耦，不将更多等待者解释为更多并发重处理权。
- 六流三源恢复为 `simultaneous-six-streams-three-sources`，两轮、每轮 16 tx/16 logs、六流均暂停消费，保留 49 次公开操作。最终两次受控进程均 49 success，六类全局拒绝均为零；峰值 entry 两次均为 8，12 个 resident owner。该负载仍使用 64GiB 名义容量，不代表六流默认可放入 1GiB。
- 16 总入口／12 ordinary 的第一次完整矩阵为 17/18 PASS：受控订阅第二次重复出现 `RejectedEntries=1`，只有 7/49 操作成功。失败 JSON、日志与输入指纹完整保留；未改回逐流推送规避。改为 32 后，两个定向 case 各三进程均通过，再执行最终 18 进程。
- 准入压力 case 改名为 `http-n3-k40-enforce-admission`，每进程 4 fast 持有、28 ordinary 等待、8 entry 拒绝，释放后 32 次实际调用成功。两次均 WaitCount=PeakWaiters=28、RejectedEntries=8，其他全局拒绝为零。默认同类 entry 上限仍先于 queue 检查；没有把 Queue=0 伪装成覆盖 queue-full。
- 三源 adapter 5MiB 完整块 case 改用 **1GiB** 正值容量，两次真实公开读取成功，名义峰 739.05MiB，无准入拒绝。另有常规 `TestMemoryPhase4OneGiBBlockSmallAndSubscription`：同一 Client 保持 Head 订阅，完成 5MiB `BlockByNumber` 与并发 Small 查询，再验证后续 Head、关闭和真实退休；名义峰 943.64MiB，entry 峰 3。没有用提高总容量替代这个断言。
- Evidence 默认约 24.74MiB 未另行降低；Head/Logs/Receipts 默认常驻为 32/128/256MiB，adapter bridge 为 64MiB。这些仍按声明上限整额预留，不随当前小消息的长度自动退额。

### 未达的理想目标

**不能声称本轮已把所有场景降到 2×–6×。** 三源 adapter 大块最终为 5.86×，同二进制前一完整矩阵为 6.49×；其他大块最终为约 7.0×–8.5×，六流订阅为 403×–410×。订阅 fixture 很小，而多流常驻和最大轮次按相同的大消息、并发及留存上限申领，固定额度仍占主导。将其进一步按本次实际 payload 缩小会改变现有整额准入模型，或仅对这个小 fixture 有效；本轮保留明确的容量边界与粗分档，不作这种特化。

观察与准入使用同源公式，但普通传输与正值入口的接收上限、轮次生命周期不同，观察峰不保证与正值所需容量相等。采样中的名义覆盖不是对任意合法或恶意形状、Go 堆、GC 垃圾或 RSS 的上界证明；`Nominal/Incomplete=true` 保留。跨链生产校准和长期阈值尚未完成。

## 最终验证

命令固定 `GOMAXPROCS=2`、`-p=1`，测试另带 `-parallel=1 -count=1`；下列证据覆盖最终生产代码；订阅失败边界用例修正后重跑该包 race，其余六包结果保持有效。矩阵、普通、vet、lint、订阅 race 和混合用例均在最后修改后串行执行：

| 门禁 | 结果 |
| --- | --- |
| `go vet -p=1 ./...` | 通过 |
| `go test -p=1 -parallel=1 -count=1 ./...` | 68 个实际测试包通过，0 失败 |
| 受影响及调用方包 `-race` | read、adjudication、runtime、subscription、ethadapter、client、facade 全部通过；subscription 修正后重跑 |
| `bash scripts/lint.sh` | golangci-lint 2.15.0，默认与 anvil 各 0 issues；未启动实际链 |
| `TestMemoryPhase4OneGiBBlockSmallAndSubscription` | 通过，1GiB 混合容量与真实退休 |
| logs／receipts 容量失败 `-race` | response、workspace、head-transfer、candidate、winner 均通过，审计和不推进断言未放宽 |
| `python3 -B scripts/test-memory-budget-tools.py` | 8 项通过 |

完整命令和初次 race 的两项旧固定容量失败记录见 acceptance 证据；旧测试的预算输入改为唯一轮次公式少一字节，没有删除错误、审计或归零断言。未运行全仓 race coverage、远端 provider、Windows 真实 named pipe、实际 Anvil 链、长 fuzz 或发布。

## 证据文件

- `measurement-summary.json`、`measurement-inputs.json`：最终 18 进程汇总与冻结输入清单。
- `measurements.tar.gz`：最终各 case 的完整 JSON 时间线、进程日志与编译日志；不含测试二进制。
- `earlier-measurements.tar.gz`：16-entry 的失败完整矩阵、32-entry 的六个定向校准进程与第一次通过的完整矩阵，包括原始输入、汇总和失败日志；未筛除不利结果。
- `acceptance-summary.json`、`acceptance-evidence.tar.gz`：最终命令／结果与 vet、普通、race、默认／anvil lint 原始日志。
- `SHA256SUMS`：上述文件与本报告的摘要。历史 `2026-12-04` 目录未修改。
