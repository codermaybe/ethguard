# 内存优化阶段记录：Step 4（FeeHistory 可信出口原型已归档、未合入主线）

日期：2026-12-09。基线：`44740dc8`（Step 1–3 与 Step 2T 收尾状态）。完整原型代码、测试与 40 组独立进程基准证据已归档在分支 `archive/step4-feehistory-outlet`（提交 `433af4df`），**不合入 `master`**。

## 决策结论

`master` 停留在 `44740dc8` 的统一模型：**准入层产出不可变规范字节（Step 1–3 + Step 2T），typed 出口统一走严格解码（`values.Decode*`）**。

不合入 Step 4 的原因：
1. **流程与心智模型分裂**：主线从单一“规范字节 → 严格解码”契约，分裂为“带私有 `CanonicalValue` 证明的免校验物化路径”与“无证明回退的严格解码路径”两套语义。
2. **跨层安全维护面过重**：私有证明通道横跨 5 个包（`response` → `adjudication` → `read` → `runtime` → `client`），外加第 6 份代码生成资产（`internal/rpcschema/typedresponse/feehistory.gen.go`）及其 CI/release/sync 门禁。安全不变量（防止自定义 resolver、篡改 `Decision.Value`/异议/来源判定、跨调用复用、取消泄露）需要长期持续维护。
3. **当前已证明收益与维护成本不匹配**：仅覆盖 `eth_feeHistory` 一个方法，在限定大矩阵压测下主要减少累计分配与部分 CPU，未观察到显著峰值堆/RSS 下降，且无近期将其复用到多个高负载方法的明确计划。

## 原型实现摘要（归档于 `archive/step4-feehistory-outlet` @ `433af4df`）

1. **不可变方法根证明与游标**（`internal/rpcschema/response/{document,cursor}.go`）
   - `CanonicalDocument.Seal() -> CanonicalValue` 与 `Take()` 共用一次性转移状态，保留生成 writer 签发的 method 根身份，不暴露可变 buffer。
   - `CanonicalValue.Cursor(method)` 提供只读 token 游标 `CanonicalCursor`，仅接受精确匹配的 method 根。
2. **私有选中结果通道**（`internal/rpccall/adjudication/{canonical,outcome,read_plan,strict,selected}.go`、`internal/rpccall/read/{aggregator,invocation}.go`、`internal/runtime/operations.go`）
   - `canonicalOrigin` 在 `CandidateTable` interning 下保留每个 supporter 的处理来源身份；内置 resolver 通过 `rememberCanonical` 记录私有 `canonicalSelection`。
   - `Outcome.SelectedCanonical` 核对方法、规则、选中字节、support/dissent/分组、evidence 与本次调用一致；缺失证明（如自定义 resolver）或不可比较错误身份回退严格路径，篡改则拒绝证明。
   - `AggregateStrictSelected` / `ReadStrictSelected` 在 corroboration、project 与取消边界全部通过后交付 `CanonicalValue`，失败立即清零。
3. **同 IR 生成的仅物化出口**（`internal/rpcschema/gen/emit_materialized_response.go` → `internal/rpcschema/typedresponse/feehistory.gen.go`、`internal/client/{values/facade,contract_execution}.go`）
   - 由同一 schema IR 生成 `MaterializeFeeHistory(response.CanonicalValue)`，保留精确 `ethapi.Number` 拼写、可选字段 presence、空数组与二维 `Reward`，输出独立 Go 切片。
   - `feeHistoryExec` 在存在证明时走 `values.MaterializeFeeHistory`，否则回退 `values.DecodeFeeHistory`。

## 实测与审计证据摘要（归档分支 `docs/benchmarks/in-package-memory-step4-2026-12-09/`）

测试对象：`eth_feeHistory` 极端大矩阵 fixture（16 行 × 16,384 列 = 262,144 个 reward，约 5 MiB），Go 1.26.11 linux/amd64、`GOMAXPROCS=5`，40/40 独立进程全部成功，canonical 与公开 typed 输出 SHA-256 逐组一致。

| 模式 | 口径 | 累计分配变化 | CPU 变化 | Wall 变化 | 采样 HeapAlloc 最大值（全样本中位数） |
| --- | --- | ---: | ---: | ---: | ---: |
| `public1` | 配对样本（5 对，均完成 1 源） | -22.33% | -13.91% | -7.79% | `23.03 → 22.76 MiB`（-1.2%） |
| `public3` | 配对样本（4 对，均 2 源早停完成） | -12.57% | -7.91% | -3.62% | `57.50 → 55.00 MiB`（-4.3%） |
| `overlap3` | 配对样本（仅 1 对） | -11.98% | +3.53% | +31.89% | `127.47 → 114.57 MiB` |

- 全样本 5 次中位数（含工作量不一致样本）：`public1` Alloc `63.78 → 49.55 MiB`（-22.31%）、`Mallocs` `435,738 → 435,183`；`public3` Alloc `113.36 → 99.08 MiB`（-12.59%）、`Mallocs` `444,506 → 443,966`；`RSS` 两组均略有波动上升（`49.30 → 56.19`、`82.27 → 83.39 MiB`）。
- 局部出口微基准 `BenchmarkFeeHistoryTypedOutlet`（4,096 × 8 reward，5 次中位数）：strict `4.213 ms / 1,443,046 B / 49,192 allocs` vs materialize `1.481 ms / 727,589 B / 36,875 allocs`（时间 -64.8%、分配字节 -49.6%，不含网络/裁决/绑定）。
- 局限说明：`HeapAlloc`/`RSS` 为 2ms 采样最大值，并非精确峰值；`public3` 匹配对均只完成 2 源，不能泛化为 3 源全完成收益；`overlap3` 仅 1 对匹配，不足以定性。
- 验证状态：归档前 6 份生成资产 freshness、双配置 lint、vet 通过；全仓 race 无数据竞争（保留基线已记录的 7 组 facade/integration 失败）。

## 附：geth 出口审计结论（可用于后续独立优化参考）

本轮源码审计确认 `ethadapter` 侧各对象真实转换成本并不相同：
- `FeeHistory`、`Receipt`、`Log`、`Header`：均为直接按字段构造目标类型，不存在通用 `map → Marshal → geth JSON` 重复序列化链。
- `Transaction`、`Full Block`、`Simulate`：确有 `Marshal → strict model / map → geth JSON` 重复表示桥（`ToGethTransaction` / `ToGethBlock` / `simulateResult`），若后续需要优化出口，应作为独立方法切片单独评估，不依赖本次 `FeeHistory` 证明通道。

## 后续重新评估门槛

仅当满足以下条件时，再考虑从 `archive/step4-feehistory-outlet`（`433af4df`）恢复或复用该通道：
1. 有真实生产流量数据表明，多个高频大载荷 typed 出口（而非单个 `FeeHistory`）成为显著内存/CPU 瓶颈；
2. 愿意为跨层私有证明通道与双出口模式承担长期安全审计与维护成本。
