# 包内借用视图优化：2026-12-09 验收记录

标准合同：[admission-standards.md](../../design/admission-standards.md)。范围、所有权及未实施项：[实施审计记录](../../design/in-package-memory-implementation-2026-12-09.md)。

本页保留首轮 9e19f920 的测量与当时验证记录。最新状态：Step 2T 已完成，本次任务暂时结束；后续增量结果及已关闭的工具链环境缺口见 [Step 2T 报告](../in-package-memory-stage2t-2026-12-09/README.md)，完整阶段状态见 [收尾记录](../../design/in-package-memory-stage2t-2026-12-09.md)。

## 实测结论

144 个独立测试进程全部成功，六类 fixture 在两版、四种路径、三次重复间的 canonical 输出 SHA-256 一致。完整表格、来源事实与生命周期观测见 [RESULTS.md](RESULTS.md)，全部原始计数见 [measurements.json](measurements.json)。

以下为相同单源公开请求的累计分配中位数；receipt/log/FeeHistory 包括最终 typed 交付，hash-only block 为公开原始字节交付。它们不是精确峰值或所有负载下的保证。

| Fixture | 基线 MiB/请求 | 优化后 MiB/请求 | 减少 |
| --- | ---: | ---: | ---: |
| receipt 大 data | 99.06 | 36.36 | 63.3% |
| receipt 密集 logs | 93.50 | 49.00 | 47.6% |
| logs 大 data | 81.46 | 36.31 | 55.4% |
| logs 密集 rows | 84.22 | 46.79 | 44.4% |
| hash-only block | 90.10 | 31.03 | 65.6% |
| FeeHistory 大矩阵 | 124.62 | 63.80 | 48.8% |

同组来源准入层 source1 累计分配减少 69.7%–92.1%。单源公开路径的采样 HeapAlloc 最大值中位数也全部下降，具体数值见结果表；不将累计分配降幅当成峰值降幅。三源与三请求重叠的数据完整保留，但部分组合实际验证来源数不同，不作等工作量百分比结论。

小样本微基准中 FeeHistory64 的分配字节基本持平（约 100.5 KB → 100.2 KB/op），分配次数约增加 5.2%；大矩阵能消除显著的 Reward 中间树成本，不意味着所有 FeeHistory 形状都同幅受益。现有公开 typed/geth 出口及协议桥仍有必要或待收口的分配，本轮未调整 runtime 内存系数。

## 对照设计

最终大样本基线为 **026dfa15**，包含 ed0af5b9 的统一标准/完整 canonical 生成器及 FeeHistory 精确 header 绑定补充。优化版只替换表示与已证明的 Owned 移交；两版使用同一测量源码、fixture 和 Go 工具链。

工具链 Go 1.26.11 linux/amd64，GOMAXPROCS=5。最终测量二进制 SHA-256：

- baseline：69824745f4688a2db18ffd0c7a3250ca09c10ad15d1309c960f8313f3a99d624
- current：87c6c11157c5d2bf8593e3926f66224066cf50d2f66e2efe41102d59d97b5fc3

current 对应内存替换提交 **9e19f920**；测量开始后没有修改生产代码或测量 harness。二进制摘要用于辨识本次产物，不要求其他路径下重建产生相同摘要。

六种 fixture：receipt 大 data/密集 logs、独立 logs 大 data/密集 rows、75,000 个 transaction hashes 的 hash-only block、16×16,384 的 FeeHistory reward 矩阵。记录实际 RawBytes 与 SHA-256，不将“约 5 MiB”说成精确大小。fixture 包含有效 header/root 数据，公开路径保留相应参考绑定。

每个 shape×mode×版本×重复使用一个新测试进程，公开路径的 HTTP provider 位于独立子进程；构造、Open、一次 warmup 和显式 GC 在计量前完成。每项重复三次，baseline/current 交替顺序运行。没有同时运行其他本任务的测试或编译；宿主机并非专用隔离性能机器，时间和 RSS 仍可能受其他应用影响。

- source1：Parse + 注册方法 canonical processor + CanonicalResult，不含网络、参考依赖与最终 typed 交付。fixture backing 在进程内，构造分配不计入累计差值。
- public1/public3：一个完整公开请求，配置 1/3 个来源；receipt/log/FeeHistory 包括最终 typed 输出，hash-only 使用公开 Call 的字节输出。
- overlap3：三个并发公开请求，每请求配置三个来源；表中累计分配按三个请求求平均，采样最大值仍是整个进程，不能除以三冒充单请求峰值。

AllocBytes/Allocs 是 runtime 累计差值，包含 sampler、goroutine 与客户端工作；HeapMax/InuseMax/LiveMax/RSSMax 是 2ms 周期加起止采样的最大值，非精确峰值，四者不能相加。GC live 是最近一次 GC 的存活量，RSS 包含进程既有堆页和代码。WallNS/CPUNS 是计量窗口值。

Requests 为 provider 收到的主方法调用数，不等于验证完成数；Validated/Supports/Unassessed/Completed/Canceled 保留各公开请求的来源事实。早停可能让配置三源只完成两源，工作量不同不能直接归因于实现。MemoryAtReturn/MemoryAfterClose 是 nominal 生命周期计数，不是测得内存；用于记录剩余工作与关闭后的退休状态。

## 复现

~~~bash
export GOTMPDIR=/tmp GOCACHE=/tmp/ethguard-go-cache GOMAXPROCS=5
mkdir -p /tmp/ethguard-standard-026dfa15
git archive 026dfa15 | tar -x -C /tmp/ethguard-standard-026dfa15
cp internal/verification/memorybench/admission_measurement_test.go \
  /tmp/ethguard-standard-026dfa15/internal/verification/memorybench/
go -C /tmp/ethguard-standard-026dfa15 test -c \
  -o /tmp/ethguard-admission-baseline.test ./internal/verification/memorybench
go test -c -o /tmp/ethguard-admission-current.test ./internal/verification/memorybench
python3 scripts/admission-memory-measure.py \
  --baseline-binary /tmp/ethguard-admission-baseline.test \
  --current-binary /tmp/ethguard-admission-current.test \
  --output /tmp/ethguard-admission-final --repeat 3
~~~

该工具只启动本地 fixture HTTP 服务。测量数据保存在 measurements.json，完整命令输出由 runner 写到指定 output 目录。micro-baseline/current.txt 是此前 ed0af5b9 的 100ms×3 包内微基准，未包含最终公开链路；它们与大样本基线不同，不能混算比例。

## 验证结果与限制

- 生成器 corpus 对照、根类型/nullable/union 测试通过；五份生成资产在临时目录重生成后逐字节一致。
- 迁移对象、methods、values 包定向测试通过；新增 FeeHistory 精确阈值与巨大负指数测试、该组 race 检查通过。
- 全仓 go test -p 5 ./... 和 go test -race -p 5 ./... 已执行；没有 DATA RACE 报告，但不能宣称全仓绿灯。FeeHistory 精确 header 绑定是全仓运行后的审计补充，已另行通过 methods 定向测试与该组 race；不把它描述为最后代码再次全仓运行。
- 原始 49f0dc5a 复现的 facade 失败：TestEstimateGasNativeHTTPAndRawWSSMalformedAndAllError、TestTypedScalarsValidateOriginalStandardSpelling、TestPendingTransactionCountNullIsMalformed、TestPendingAllFailIsUnknown。
- 原始 49f0dc5a 复现的 integration 失败：TestEstimateAndAccessListObjectsOnTheWire、TestVerificationProtectedMutationFails、TestVerificationLocalWholeAnswerShapeBoundary。失败集中于既有单源/本地错误类别或失败结果判断，不由本次表示替换修正。
- 第一次普通全仓运行的 TestSyncWritePersistentReceiptObservationsTimeOut 出现一次计时敏感断言失败；同版全仓 race 通过该测试，隔离 -count=3 重跑通过；基线定向运行也通过。保留该不稳定性记录，不称已修复。
- 全仓首次发现的 values 旧 type=0xff 接受断言已按新标准更新，包内重跑和 race 通过。
- go vet 全仓通过；golangci-lint 2.15.0 默认/anvil 两种路径均通过。另修复原有 block provider 测试两处 errcheck，以实际处理退出错误并明确关闭响应体。
- 首轮 protocol 生成 freshness 未通过环境门：当时只有 Python 3.12.3，而生成器要求 3.11.x。后续 Step 2T 已在临时 CPython 3.11.9 环境完成此检查，未绕过 AST 版本限制；详见增量报告。

首轮测量不包含 Step 2T 去 json.Valid；该切片随后已完成并单独测量。Step 4 trusted typed/geth 出口仍未实施，所需可信参数通道见实施审计记录。runtime 内存系数未调整。
