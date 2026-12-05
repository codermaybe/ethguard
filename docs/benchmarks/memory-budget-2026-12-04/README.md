# R9c：公开入口内存保护与独立进程实测

测量于 2026-12-04，最终本地门禁于 2026-12-05 完成；Linux/amd64，Go 1.26.11。R9c 完成 17 项 adapter 真实链测试的公共入口迁移、最小峰值矩阵与历史基准身份映射。该报告记录有限负载下的行为及运行峰值，不把名义预留当成 Go 堆或 RSS 的硬上限，也不宣称整个 V2 性能、生产参数标定或新版本发布完成。

## 输入与复现

测量基点为 R9b `f757563778cef428ce61a6eedf1d5546b51487a1` 上的冻结工作区；最终实现提交：`b947b48279983aea3ae50c8fbd6d27f4c6be26b8`。`measurement-inputs.json` 逐文件记录实际输入，测量 runner 计算的输入清单摘要（manifest_sha256）为 `773a5e108a19924cc19e922302764c54015f6ac8ba0a0b217b4f11221c33df88`。主控验收另用 path+NUL+raw+NUL 算法：attempt5 的 1870 输入为 `e08c07f3677a4562b440ccf81d8f26124e1ca4d6e864c224cbad062ad3ce3ece`，attempt6 为 `a653b8f3797685cac71da659b35b7ad3606779bfc29f7d4aa30c0bbfd117ec25`。两者只差主控 gate/suite 的日志目的地，Go、fixture、module 与正式脚本相同。报告和正式设计文档在门禁后更新，所以不能将报告提交本身冒充当时的原始指纹。

```bash
GOTMPDIR=/tmp/ethguard-go-tmp GOCACHE=/tmp/ethguard-go-cache \
  python3 -B scripts/memory-budget-measure.py --output /tmp/ethguard-memory-fresh-run
```

在仓库根执行；输出目录须为空或不存在，runner 拒绝覆盖已有证据。默认编译一次，然后顺序启动 15 个 case；native N1 大块、受控准入压力和受控订阅各重复两次，共 18 个独立进程。输入变化、业务预期不符或动态持有者未实际退休都会失败。普通单元测试默认跳过 `TestMemoryMeasurement`，不能把这个 skip 当作已测量。

固定 `GOMAXPROCS=2`、`GOGC=100`、`GOMEMLIMIT=off`、`GOWORK=off`，编译 `-p=1`，测试 `-parallel=1`。fixture、模拟服务和 Client 在基线前创建，基线前只主动 GC 一次；运行与 Finish/真实退出期间持续采样，不用运行期强制 GC 制造低谷。2ms 为目标采样间隔；实际均值在 1.59–16.13ms，单间隔最大 66.22ms，可能漏掉短峰。显式 checkpoint 也计入实际间隔。

HeapAlloc/HeapInuse 和 Linux `/proc/self/statm` RSS 均为同进程值，包含 fixture、服务端、消费者和采样器。峰值不是 Client 独占成本，baseline/时间线在原始 JSON 中。p95 为该进程全部已记录操作的描述统计；样本很少、类别混合，没有置信区间。订阅的 100ms 消费暂停不计入每次已经就绪的 Next/channel receive，故其 p95 不能当作端到端通知延迟或吞吐。

多数正值成功场景使用 64GiB **名义**容量；它不分配 64GiB 内存，也不是产品容量建议。准入压力 case 单独从同公开 endpoint 的 probe 得出精确有限容量，参数保存在各 raw JSON。

## 最终矩阵

18 个进程全部通过，共 241 次记录操作：187 success、8 conflict、35 resource-rejection、8 canceled、3 other-error。每一类均有场景级语义断言；后三种错误及冲突不计为业务成功。`other-error` 是普通 WS 大错误的顶层 `ErrNoValidResponse`，另验证唯一来源 Cause 的协议 code/message 与完整 error.data。

| 场景（见 runner 同名 case） | 进程数 | HeapAlloc 峰 MiB | HeapInuse 峰 MiB | RSS 峰 MiB | 名义合计峰 GiB | 操作 p95 ms |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `block-native-n1-k1-observe-same` | 2 | 89.60–94.09 | 90.71–95.20 | 114.93–116.33 | 5.77 | 1509.09–1810.39 |
| `block-adapter-n3-k1-enforce-same` | 1 | 156.83 | 157.92 | 187.76 | 22.98 | 5296.49 |
| `block-native-n3-k2-enforce-distinct` | 1 | 245.77 | 247.01 | 302.75 | 20.72 | 4451.13 |
| `block-adapter-n5-k2-observe-distinct` | 1 | 327.36 | 328.66 | 386.95 | 72.98 | 6817.63 |
| `subscriptions-n3-observe` | 1 | 7.15 | 8.59 | 28.42 | 11.72 | 0.05 |
| `subscriptions-n3-enforce` | 2 | 6.79–7.31 | 8.25–8.63 | 28.31–28.88 | 28.72 | 0.10–0.13 |
| `http-n1-k4-observe-slow` | 1 | 2.34 | 3.32 | 22.60 | 1.28 | 263.19 |
| `http-n3-k24-enforce-admission` | 2 | 2.89–3.04 | 3.97–4.03 | 22.61–22.74 | 0.92 | 117.40–117.84 |
| `http-n5-k1-enforce-slow` | 1 | 2.84 | 3.96 | 21.92 | 0.05 | 121.95 |
| `http-n5-k12-observe-cancel` | 1 | 3.20 | 4.27 | 22.23 | 6.34 | 283.01 |
| `ws-n1-observe-fragmented` | 1 | 6.64 | 7.67 | 25.52 | 0.94 | 27.40 |
| `ws-n1-enforce-fragmented` | 1 | 6.72 | 7.85 | 25.14 | 0.60 | 27.06 |
| `ws-n1-observe-long-error` | 1 | 6.48 | 7.51 | 25.09 | 0.48 | 54.12 |
| `ws-n1-enforce-long-error` | 1 | 5.29 | 6.43 | 23.31 | 0.14 | 21.01 |
| `ws-n1-observe-long-path` | 1 | 3.45 | 4.64 | 23.06 | 5.60 | 20.92 |

单位为 MiB=2^20 bytes、GiB=2^30 bytes。范围来自同场景两次进程；单数值仅测一次。各参数、fixture 完整 hash、基线/峰值/末态、操作数和样本均保留在 `measurement-summary.json` 与 `measurements.tar.gz`。

| 场景 | B MiB | E声明 MiB | A峰 GiB | R峰 GiB | E活跃峰 MiB |
| --- | ---: | ---: | ---: | ---: | ---: |
| `block-native-n1-k1-observe-same` | 0.465 | 24.742 | 5.747 | 0.000 | 0.000 |
| `block-adapter-n3-k1-enforce-same` | 0.787 | 24.742 | 22.952 | 0.000 | 0.000 |
| `block-native-n3-k2-enforce-distinct` | 0.787 | 24.742 | 20.691 | 0.000 | 0.000 |
| `block-adapter-n5-k2-observe-distinct` | 1.109 | 24.742 | 72.955 | 0.000 | 0.000 |
| `subscriptions-n3-observe` | 0.375 | 24.742 | 10.333 | 8.298 | 0.000 |
| `subscriptions-n3-enforce` | 0.375 | 24.742 | 21.417 | 7.278 | 0.000 |
| `http-n1-k4-observe-slow` | 0.465 | 24.742 | 1.258 | 0.000 | 0.000 |
| `http-n3-k24-enforce-admission` | 0.787 | 24.742 | 0.898 | 0.000 | 0.000 |
| `http-n5-k1-enforce-slow` | 1.109 | 24.742 | 0.025 | 0.000 | 0.000 |
| `http-n5-k12-observe-cancel` | 1.109 | 24.742 | 6.319 | 0.000 | 0.000 |
| `ws-n1-observe-fragmented` | 0.328 | 24.742 | 0.460 | 0.453 | 0.000 |
| `ws-n1-enforce-fragmented` | 0.328 | 24.742 | 0.460 | 0.114 | 0.000 |
| `ws-n1-observe-long-error` | 0.328 | 24.742 | 0.002 | 0.453 | 0.000 |
| `ws-n1-enforce-long-error` | 0.328 | 24.742 | 0.002 | 0.114 | 0.000 |
| `ws-n1-observe-long-path` | 0.328 | 24.742 | 5.122 | 0.453 | 10.309 |

名义合计峰值记录同一时刻 B+Eaccounted+A+R，不等于各分项独立峰值之和。Eaccounted=max(Edeclared,Eactive)，不能再把 Eactive 加一次。最终所有 case 的 `Closed=true`，A/R/Eactive、ObservedRoots、ActiveWorkItems、ResidentOwners、EvidenceOwners、LocalActivities、Entries、Waiters 都为零；固定 B/Edeclared 保留。Nominal/Incomplete 均为 true，未发生 CurrentOverflow/EverOverflow。真实 worker、客户端及服务端退出另由场景等待，不能只用账本归零代替退出。

## 负载与已知边界

- **5MiB 大块**：每份 JSON 精确 5MiB，含 64 笔签名交易及 tx trie/header 承诺，native/adapter 都走真实公开入口。same Core 保正常多数早停；distinct 要求所有候选处理完成且返回 ErrConflict。相异项只改变保留进 Core 的官方 `size` 声明，仍是同一 header/hash，不声称不同物理链块或完整 Ethereum 执行真值。
- **订阅慢消费**：同一个 Client 上 native+adapter 的 Head/Logs/Receipts 六流、三个 peer、12 个 resident owner，两轮、每轮 16 tx/16 logs、暂停 100ms，共 49 次公开操作。建立每流时等待真实来源注册与 entry/A 退休。最终成功负载使用 `push_schedule=serial-by-stream-three-sources`：逐流向三源通知并等该流 pending，最终六流同时待消费。
- **同步突发的真实失败**：attempt3 曾把六流×三源同步通知。普通模式 49 操作成功；两次受控模式都在 7 次 setup 操作后无法达到全部 pending，各出现 `RejectedEntries=1`，其他五类拒绝为零，末态动态持有者仍归零。固定的 6 个 ordinary 入口会限制该并发，即使名义容量为 64GiB。后续按流调度的成功测量没有消除或覆盖这一事实，也未修改生产名额或提高容量。
- **默认准入压力**：每次 24 调用，2 fast 活跃、6 ordinary 等待、16 entry 拒绝；释放后 8 个获准操作成功；本场景 entry 拒绝率为 16/24（66.7%），不外推为一般业务拒绝率。两次均 `RejectedEntries=16`、WaitCount=6、其他拒绝计数为零，累计等待 415.45–418.39ms、最长 117.39–117.82ms。默认同类 entry 与 queue 名额相等，先检查 entry，因此公开默认的 Queue 拒绝分支被 entry 上限支配；`RejectedQueue=0` 如实保留。内部自定义名额的 queue-full 确定性证据仍在 runtime 测试中。
- **取消/HTTP/WS**：取消 case 为 8 次 canceled 和 4 次存活成功；慢 HTTP 与碎片 WS 验证真实完整结果。PendingCodeAt 和 pending FeeHistory 是 source-local，不冒充历史参考头证明。普通 WS 256KiB error.data 完整保留且顶层精确 ErrNoValidResponse；正值 local cap 三次资源拒绝。该局部接收拒绝不增加全局准入拒绝计数，不能把两类计数混合。
- **长路径**：16KiB provider 字段名低于 wire-key 扫描界与 raw 保留界，最终 SourceEvidence 路径最多 4KiB。它不是官方 schema 字段，也不是 Full Core diagnostics 的实测。

attempt2 的完整矩阵为 14 PASS/4 FAIL：三个订阅用未选择 union 分支的空 FilterQuery，另一个普通长错误误期望顶层 ProtocolError。仅修测试输入与精确错误预期。attempt3 暴露上面的真实入口边界；attempt4 五个定向进程通过；最后 attempt5 完整矩阵通过。较早失败的 JSON、日志及输入指纹都保存在 `earlier-measurements.tar.gz`，没有覆盖或筛除不利结果。

## 参数判断

此次证据支持保留已审计的名义声明和公开零观察/正值准入语义；它不支持降低保守系数、声称任意容量/并发目标或把预留/物理峰值比率当作安全覆盖率。大块与订阅可见名义预留明显高于本次进程峰值，但 workload、同进程成本和短采样都不足以推出可通用下调的系数。

公开正值计划当前使用 8 个入口/8 个等待名额、fast 各 2、D=2、等待期限 1s、resident 名额为双工成员数+16。金额由方法声明和配置拓扑确定；不会探宿主 RAM/cgroup 选份额。是否设置非零默认总额、长期 Decode/性能回归阈值及跨平台真实负载标定是后续独立工作。Sync 的 3/10 跨轮 R 有功能与生命周期测试，但本轮 15 场景没有直接测量 Sync 进程峰值。

## 常规测试与最终门禁

所有下列最终命令退出 0，逐门禁输入检查无漂移。Go 使用 1.26.11；尾部协议生成按仓库要求使用 Python 3.11.18。普通、race、cross-race 每轮均实际执行 65 个测试包，12,813 个测试及子测试 pass 事件、7 个 skip、0 fail；包含父/子测试的事件数不能视为独立用例数。race 两轮各另有 13 个只有覆盖率输出的包。

| 门禁 | 结果 | 命令耗时 |
| --- | --- | ---: |
| 默认/anvil lint 2.15.0 | 0 issues | 79.927s |
| 最终 15 场景/18 进程矩阵 | 全部通过 | 172.571s |
| 全仓普通 | 65 个实际测试包通过 | 263.875s |
| 全仓 race，包内 coverage | 75.5% statements | 950.014s |
| 全仓 race，跨包 coverage | 84.0% statements | 1211.094s |
| Verification race ×2 shuffled | 551 个唯一测试/子测试各两次，共 1102 pass 事件 | 111.415s |
| vet / build | 全仓通过 | 17.517s / 17.156s |
| anvil compile-only | 通过，未启动链 | 30.578s |
| hygiene | gofmt、diff、tidy、wire/protocol freshness、80 项 Python 单测、shell 语法通过 | 62.781s |
| native 依赖与独立 geth oracle | 通过 | 0.415s |
| Windows amd64 交叉 build/vet | 通过 | 80.973s |
| 测量/历史工具 Python 测试 | 7 项通过 | 0.465s |
| 历史 mapped archive | 双 comment 兼容及文件内容校验通过 | 4.324s |
| govulncheck 1.9.0 | No vulnerabilities found | 15.246s |
| GoReleaser 2.20.0 / actionlint 1.7.12 | 配置检查通过 | 0.367s / 0.065s |
| release candidate gate 定向 race | 20 子测试及父测试通过，无 skip | 2.569s |

三轮全仓的七个 skip 为：显式 runner 才运行的 `TestMemoryMeasurement`、四个未授权 live provider 测试、native backend 未支持的 owned connect-proxy 分支，以及当时缺 jq 的 `TestReleaseCandidateGate`。独立测量已执行；jq 缺口已补验，其他外部/不支持分支保留范围限制。可选 `coder_candidate` 标签未另行执行。

尾部门禁与环境相关的三次失败记录也完整保留：全仓普通 attempt5 在工作区快照过程中遇到主控日志写入；把日志移出仓库后 attempt6 普通与两轮 race 均通过同一隔离生成测试。hygiene attempt6 因 Python 3.12.3 不符合已审 AST 版本而拒绝；attempt7 使用 Python 3.11 后，嵌套 `GOTOOLCHAIN=local` 揭示主机 Go 1.25.3 启动器（主命令原由它自动切到 1.26.11）；attempt8 的 PATH 直接指向已缓存 Go 1.26.11 后全部通过。未绕过版本检查、未改测试来消除这些环境失败。

17 项原 overlay adapter 测试已迁为常规 root external tests，使用公开 Open/Status；四个 testdata 桥文件及临时 overlay 脚本已删除。公共同 endpoint probe 取得 exact 容量，原 D=1、MaxCalls=1、可变 E 等可注入反例仍由内部单元测试覆盖；完整映射见证据中的 `adapter-migration.md`。lint 清理保留退款前清引用、局部错误所有权和精确错误身份断言，只给这些具体行添加说明，未放宽 `.golangci.yml`。

测试中的 release candidate gate 在全仓轮次因缺 jq 跳过，使用固定 jq 1.8.1 官方校验产物后，已单独通过 race 复验；该测试只使用本地 git/gh stub，不发远端请求或发布。

本地未执行 Windows 真实 named pipe、远端 provider/canary、实际 Anvil 链、长 fuzz、PowerShell 基准入口或正式发布。Windows cross build/vet 与 Anvil 编译不代表这些运行环境完成。

## 历史基准身份

`3853cbe06be0cdd4921b89ad4d1d9ce2b929cc4b` 映射到 `c07e32dda684ec30bc12ad4fb06836d85fd39bcc`；`ce8c48b` 映射到 `3be99deeda738e890c981592b41079d4e2c37879`。脚本记录 historical/resolved 两身份及 resolved tree；对每一映射，若历史与 mapped 两个对象都存在，则逐项核验 tree；不同即拒绝等同。

当前库无法解析两个原历史 commit；`both_trees_verified_equal=false`。主控从 baseline 的真实 mapped tree 生成 1649 文件 archive，分别用 resolved/旧历史 comment 验证兼容性及全部文件内容。这不是独立证明缺失历史树的相等。旧 Windows/Go1.27.3 报告的原始出处保留，本轮 Linux/Go1.26.11 数字不能伪装同机前后对比。没有改动或提交用户原有 `repo.bundle`。

## 证据文件

- `measurement-summary.json`、`measurement-inputs.json`：最终逐场景结果、参数、输入指纹。
- `measurements.tar.gz`：最终完整 JSON 时间线、进程日志及 build log；不含约 44MiB 的测试二进制，二进制 hash 记录在 summary。
- `earlier-measurements.tar.gz`：attempt2/3/4 全部原始测量结果，包括失败。
- `acceptance-summary.json`、`acceptance-evidence.tar.gz`：最终门禁命令/结果、原始日志、coverage、输入 manifest、主控脚本、历史映射证据与迁移说明。
- `SHA256SUMS`：上述可独立核对的产物摘要。
