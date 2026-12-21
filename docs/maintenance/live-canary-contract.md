# Live canary：观察主网 RPC 与复核报告

Canary 回答的是：**这个提交在这一时间窗口，对这一组公开 HTTPS 端点执行固定请求时，实际拿到了什么证据？** `finalized` 是来源报告的标签，`Corroborated` 是固定来源间的支持。即使全部通过，也不能证明来源独立、链上正确性、最终性、没有共同停滞或未来可用性。需要指定方法或特定错误样本时用[定点采集](method-verification-pipeline.md)，不要把 canary 结果转成 golden。

## 先读报告，再看工作流

[报告](live-canary/report.schema.json)的 `state` 与 `run` / `rerun` **二进制**退出码对应。多种原因并存时 `failed` 优先于 `inconclusive`，没有原因且计划完整才可 `passed`。

| state | 退出码 | 如何判断 |
| --- | --- | --- |
| `passed` | 0 | 必需结论与证据成立。允许存在记录完整的少数异见或未妨碍结论的语义、形状故障；检查 `degraded` 步骤，不等同于每源成功 |
| `inconclusive` | 2 | 外部观察不足：列表或成员不可用、身份或参考点未获支持、限流、超时、不可达、门控、分歧或响应不足。可用性故障即使未阻止多数形成也不能算通过 |
| `failed` | 1 | 代码或契约受损，如成功返回错误链身份、请求绑定错误、分母改变、非法状态、证据缺失、typed 结果不符或摘要校验失败 |

退出 1 也可能是工具或文件错误。报告缺失、无效、校验失败或与退出码不一致时，保留日志并按执行失败处理，不能据此推断 provider 故障。`state_reasons` 用 `category`、`step_id` 和可用时的 `source_id` 定位；`detail` / `error_detail` 只是脱敏诊断，最多 512 个 Unicode 码点。观察开始前的失败可没有步骤，未形成业务裁决不等于来源异议。

[工作流](../../.github/workflows/live-canary.yml)对**报告交付**有不同要求，均以产物完整、退出码匹配为前提：

- 定时任务仅对 `inconclusive` 做报告交付；`failed`、无效证据或退出码不匹配仍失败。
- 预发布 tag（含 `-`）允许 `passed` 或 `inconclusive`；稳定 tag 与普通手动运行要求 `passed`。独立 tag push 不触发观察；仅 [release.yml](release-contract.md) 正式发布后通过 `workflow_call` 传入提交和版本复用该工作流。观察不会回滚发布。
- 看 Summary 中的真实状态和 `live-canary-<run_id>-<attempt>`，不要把绿色任务当作业务通过。观察与复核 artifact 配置保留 90 天；到期后只剩定位信息或摘要不等于仍可下载。

## 一次观察的边界

[Manifest](live-canary/manifest.schema.json) 记录提交、Go 与工具版本、runner 和 CI 身份、registry、成员、计划和预算。运行器从环境取得身份；本地只记录 Git HEAD，不证明工作区干净。`http_adapter` 是执行来源记录，不是切换开关。新观察明确为 `native`；能离线读历史文件不表示能执行它，缺失身份不能补填。

**成员。** `run` 抓取一次 [Chainlist](https://chainlist.org/rpcs.json)，它只提供候选，不分配信任。`chainlist-sorted-v2` 合并 chain ID 1 的 RPC 条目，接受 URL 字符串或带 `url` 的对象。排除非法 URL、fragment、非 HTTPS、userinfo、敏感 query 名及含凭据特征的路径（模板、UUID、长十六进制段、`/v2/` 或 `/v3/` 后的 key 等）。端点身份归一化 scheme、host、默认端口和根路径，保留其他路径与 query；同一身份保留首项，按身份字节序取前 12 个，编号 `node-01` 起。少于 3 个不发业务请求。

`selection` 记录候选数、被过滤项的摘要与原因、选中 URL 和有序成员摘要。`voting_basis_sha256` 按顺序对每项 `source_id + "\t" + url + "\n"` 拼接求 SHA-256。失败、冷却或限流不换成员，不缩小分母。要求支持的步骤按 `Q = max(2, ⌊N/2⌋ + 1)` 核对业务和参考点各自的支持；单源转发或局部选择不能替代。

**网络与隐私。** registry 上限 32 MiB、抓取预算 60 秒；执行计划预算 300 秒，步骤与参考点声明预算均为 30 秒，不能按步骤在同一次观察里重试取优。抓取不可信社区列表并访问所选端点会暴露运行环境的网络身份，宜使用隔离且限制出站的 runner。选中 URL 会公开，过滤器不保证识别所有自定义凭据。发布前审查材料；若有泄露风险，停止传播并处置，不能改写选中 URL 后沿用原身份。原始 registry 与脱敏副本分别记摘要；抓取不可用时没有可核验的副本。

## `mainnet-canary-v1` 观察什么

[固定计划](../../internal/diagnostics/livecanary/manifest.go)内联到 manifest，`plan.sha256` 绑定规范 JSON 的 `{id, steps}`，不含摘要本身。身份不成立或未建立全程所需的参考点时，后续依赖请求没有依据；报告保留已有步骤与失败原因。

| 步骤 | 业务检查与证据范围 |
| --- | --- |
| `identity.chain-id` | `eth_chainId` 获得支持且等于 1。来源无法达成身份结论，区别于代码以成功状态交付错误身份 |
| `reference.finalized-balance` | 固定地址的 `eth_getBalance` 明确请求 `finalized`；参考点与余额分别获支持，实际请求绑定该 hash。此参考点是唯一的 **run reference** |
| `pinned.block` | `eth_getBlockByHash($reference.hash, false)` 返回获支持的对象；不据此宣称完整区块体已验证 |
| `business.fee-history.finalized` | `eth_feeHistory(2, finalized, [25,50,75])` 独立建立 **step reference**，以它的高度替换 newestBlock。可与 run reference 不同，不刷新后者 |
| `typed.block` | 原生 `BlockByHash` 的 typed hash 和高度对应 run reference；报告不保存此次内部 Decision，不能当作第二份逐源裁决证据 |
| `negative.notfound-receipt` | 零交易 hash 查询得到获支持的 `null`，回执解码为 `not_found`。这是预期的不存在线索，不是超时或任意错误均可通过 |

审阅时对照 `logical_request`、**实际观察的** `prepared_request` 和该步骤的 `reference`。`$reference.hash` 只取自余额步骤。不能从期望参数倒推真实请求，或把另一调用的参考点当成本次证据。对有裁决的步骤，核对 `participants` 与选中成员顺序、`n`、逐源 `sources` 处置、支持与异见、代表源、值类型与摘要。未尝试、排除、未评估不补为异见；来源故障与整轮故障分开，参考点另行核对。`invariants` 中 `null` 表示不适用，`shape_matches_plan` 单独漂移可表现为 `degraded`。`source_health` 是本次运行的健康摘要，不替代逐源事实。

## 运行与复核

仓库根目录执行 `go test ./cmd/livecanary ./internal/diagnostics/livecanary` 只验证离线逻辑。[Manifest 示例](live-canary/manifest.example.json)与[报告示例](live-canary/report.example.json)为合成数据。校验时读取 [live-canary/](live-canary/) 下的 schema；`$id` 是 v1 schema 的稳定标识，不是文件下载地址。

需要联网诊断时，在目标提交的干净 checkout 中把产物写到新目录；直接运行构建好的程序以保留退出码：

```sh
out=$(mktemp -d)
go build -trimpath -o "$out/livecanary" ./cmd/livecanary
"$out/livecanary" run -out "$out/manifest.json"
```

`run` 同目录写报告和可用的 registry 副本。只取列表用 `fetch -out <manifest.json>`；用已核验的快照描述符离线构造清单用 `manifest -snapshot <snapshot.json> -out <manifest.json>`，两者都不是完整观察。

下载可信工作流 artifact 后，令 `bundle` 为解包目录，分别核对文件清单、内部关联和重跑资格：

```sh
go run ./cmd/livecanary verify -dir "$bundle"
go run ./cmd/livecanary check-rerun -manifest "$bundle/manifest.json"
```

`verify` 核对 run ID、plan、manifest 原始字节摘要和可用的 registry 副本摘要，不判断 `passed`，也不验证 runner 身份。摘要只能绑定内容、不是签名，对外引用还需要可追溯的仓库、run、attempt、提交与 artifact。不要把本地重跑称为外部复核。

[独立复核工作流](../../.github/workflows/live-canary-recheck.yml)手动输入 `source_run_id`、`source_artifact`，可再固定 `expected_manifest_sha256`。仅使用可信来源：任务先用当前工具验证原产物关联和执行身份，再检出并构建原 manifest 指向的源码，最后才访问其成员。它拒绝 `failed` 原报告；用原提交的 `rerun -manifest <manifest.json> -out <new-report.json>` **重新联网**，不重新取 Chainlist；原报告和复跑报告分别保留。用当前工具离线比较：

```sh
go run ./cmd/livecanary compare -manifest "$bundle/manifest.json" \
  -original "$bundle/report.json" -recheck "$recheck/report.json" \
  -out "$recheck/comparison.json"
```

`repeatable=true` 表示 `identical` 或仅 `provider_fluctuation`，不要求两次链值、参考高度、支持成员或故障相同。`code_mismatch`、`registry_drift` 不通过，包括两次重复违反同一代码不变量。复核成功不提升任一次观察的状态：即使两次观察都为 `inconclusive`，比较结果也可能是 `repeatable=true`。
