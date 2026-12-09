# Step 2T：一次性交接的增量测量

本报告只对照上一阶段 af30736c（生产代码 9e19f920）与新增 CanonicalDocument 路径 7349bfc4。上一轮消除 typed/protocol 中间树的收益不归入本轮。

收尾状态（2026-12-09）：本报告及原始证据已提交为 0d42479e。本次任务按用户要求暂时结束，Step 4 未启动；当前完成项、验证限制与恢复入口见 [阶段收尾记录](../../design/in-package-memory-stage2t-2026-12-09.md)。

## 实测结果

120/120 独立进程成功，六类 fixture 在两版及两种路径上的输入/输出摘要逐类一致，所有样本实际验证和支持来源均为一个。五次中位数显示，source1 CPU 减少 9.0%–20.5%，public1 CPU 减少 4.8%–12.4%；累计分配基本持平，不能宣称再获得上一轮的内存降幅。完整数据见 [RESULTS.md](RESULTS.md) 和 [measurements.json](measurements.json)。

| Fixture | 来源准入 CPU 减少 | 完整单源 CPU 减少 |
| --- | ---: | ---: |
| receipt 大 data | 11.6% | 6.4% |
| receipt 密集 logs | 9.0% | 5.0% |
| logs 大 data | 9.7% | 6.2% |
| logs 密集 rows | 10.6% | 4.8% |
| hash-only block | 20.5% | 12.4% |
| FeeHistory 大矩阵 | 12.1% | 6.4% |

所有样本返回及关闭后的活动工作、驻留工作、等待者计数为零；公开结果仍持有 evidence。省去扫描缩短了采样窗口，sampler 的累计分配也略减；不要把这部分微小字节差异归为对象表示优化。

独立交接微基准的五次中位数如下（含 writer，原始输出见 [micro-handoff.txt](micro-handoff.txt)）：

| 输入 | Owned 时间 | Document 时间 | Owned → Document 字节/次 | 分配次数 |
| --- | ---: | ---: | ---: | ---: |
| 小 quantity | 363.5 ns | 352.4 ns | 69 → 101 | 2 → 3 |
| 5 MiB DATA | 37.12 ms | 21.72 ms | 5,251,473 → 5,251,168 | 3 → 3 |

小 quantity 明确多出 32 B 和一次分配，时间差很小；这不是适合机械替换全部标量的零成本凭证。大 DATA 的时间收益支持省去扫描的方向，但不代表完整调用会减少相同比例。生产小标量未迁移。

## 方法

沿用 admission_measurement_test.go 的六类 fixture 和 source1/public1 两种模式，每版各重复五次，共 120 个独立测试进程，baseline/current 交替运行。公开路径保留相同 typed 交付（hash-only block 为公开原始字节）。两版使用同一 harness、Go 1.26.11 linux/amd64、GOMAXPROCS=5。构造、Open、warmup 与显式 GC 不计入窗口。

累计分配包含 sampler 等开销；Heap/RSS 为 2ms 采样最大值，不是精确峰值。Wall 与 CPU 的小幅差异受宿主噪声影响；五次重复只描述本机样本，不作统计显著性或生产吞吐保证。详尽采样和来源计数保留在 measurements.json。基线二进制复用上一轮 current，避免重新混入标准化变化。

二进制 SHA-256：

- baseline：87c6c11157c5d2bf8593e3926f66224066cf50d2f66e2efe41102d59d97b5fc3
- current：f2200937fd3f73755c75e7734c42de1fd1e1de381603bd942a496c8da27ffc88

~~~bash
export GOTMPDIR=/tmp GOCACHE=/tmp/ethguard-go-cache GOMAXPROCS=5
# 在 af30736c 的独立 checkout 中构建 baseline；在本切片构建 current。
go test -c -o /tmp/ethguard-admission-document.test ./internal/verification/memorybench
python3 scripts/admission-memory-measure.py \
  --baseline-binary /tmp/ethguard-admission-current.test \
  --current-binary /tmp/ethguard-admission-document.test \
  --modes source1 public1 --repeat 5 \
  --output /tmp/ethguard-step2t-measure
go test ./internal/rpccall/adjudication -run '^$' \
  -bench '^BenchmarkCanonicalDocumentHandoff$' -benchmem -benchtime=300ms -count=5
~~~

独立微基准比较相同 writer 后的 Owned 与 Document 交接，包含凭证分配和 mutex，而非单独计时 json.Valid。小标量用于观察固定成本，5 MiB DATA 用于观察省去扫描的收益；它不代表完整 Ethereum 请求。生产小标量仍用原有严格入口。

## 验证

- 完整普通测试已执行；仅剩此前在原始基线复现的七组 facade/integration 失败，清单见首轮报告。
- 修改对象、methods、ethapi、adjudication 与 response 的 race 检查通过，无 DATA RACE；本阶段没有把旧版全仓 race 当作新版全仓 race。
- 全仓 vet、固定 golangci-lint 2.15.0 默认/anvil 通过。
- 五份 schema 生成资产临时重生成后逐字节一致。
- protocol freshness 在临时构建的 CPython 3.11.9 下通过，未放宽生成器的 AST 版本限制，也未更改系统 Python。
- protocol 生成器 80 项测试首次 79 项通过，1 项受系统 Go 1.25.3 与 GOTOOLCHAIN=local 冲突影响；将 PATH 指向已使用的 Go 1.26.11 后，该项独立重跑通过。未修改源码或测试来绕过工具链合同。
- Standards 与 Spec 两轴审计未发现安全或行为阻塞项；状态文档与 evidence 注释已修正。

范围、一次性所有权证明及下一阶段边界见 [阶段推进记录](../../design/in-package-memory-stage2t-2026-12-09.md)。Step 4 typed/geth 出口仍严格，不包含在本轮收益中；runtime 内存系数未调整。
