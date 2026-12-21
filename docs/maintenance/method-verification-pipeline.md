# 方法验证、采集与证据

从要证明的业务结论选择验证入口。例如，「节点返回了 `null`」「客户端把合法缺失交付为 `ErrNotFound`」「多个来源对同一参考点的缺失达成一致」需要三种不同证据。用[方法合同](../design/method-contracts.md)确定请求与结果的含义，用[聚合与交付](../design/response-aggregation.md)确定消费者能看到什么，用[方法与传输覆盖](method-transport-coverage.md)定位入口。

## 先确定证据范围

| 要回答的问题 | 合适的证据 | 不能由此推出 |
| --- | --- | --- |
| 字段、编码、承诺是否符合独立预期 | 固定版本的官方向量、独立 schema 或[承诺向量](../../internal/verification/integration/testdata/README.md) | 交易已执行、对象确实上链 |
| 指定来源组合下调用方会得到什么 | 走真实公开入口的本地对端、故障和并发场景 | 公网节点曾返回该形态 |
| 交易从待处理到出块、回滚后如何可见 | 固定版本的本地 Anvil 进程和独立查询 | 主网历史或多源独立性 |
| 某来源曾经如何回答 | 有请求、时间、身份与摘要的脱敏记录 | 永久兼容或链上正确性 |
| 当前代码如何解释一组历史响应 | 对冻结内容的离线回放，标明实际走到的边界 | 新的外部观察或缺失的参考路径 |
| 指定提交能否在公开端点上完成固定计划 | [Live canary](live-canary-contract.md) 的 manifest、报告和外部运行身份 | 链共识、最终性或长期可用性 |

默认测试不访问公网 RPC，可以使用进程内、loopback 或本机 IPC 对端。合成数据、变异反例、本地链、真实捕获应分别标明。内容摘要用于检查同一性，不能证明作者、提供者或响应本身可信。

## 方法、字段与场景如何对齐

从[注册规则索引](../reference/method-rules.md)查方法，从[引用矩阵](../reference/moving-tag-matrix.md)查 tag、参数位置和适用场景。索引由代码生成，矩阵用于审阅行为；两者都不是第二套执行定义。对照注册方法、固定官方 schema、[字段去向](../../internal/verification/integration/field_lifecycle_test.go)和[决策场景](../../internal/verification/integration/method_scenarios_test.go)查找缺项和重复。行数和测试名只能定位用例，不能证明行为。

```sh
go test ./internal/rpccall/methods -run '^TestMethodRulesMatchIndex$' -count=1
go test ./internal/verification/integration -run '^TestVerification' -count=1
```

只有在规则有意变更时才给第一条命令设置 `ETHGUARD_UPDATE_METHOD_RULES=1`，并审阅生成差异。字段变更应能解释它是请求绑定、主结果比较、承诺验证、派生值、[扩展或诊断](../design/response-aggregation.md)，还是需要拒绝的输入。仅能被模型解码不说明字段已受保护。

按 RPC 方法和场景筛选单例，例如 `go test ./internal/verification/integration -run '^TestVerificationMethodScenarioCoverage$/^eth_getBalance$/^quorum-boundary$' -count=1`。`eth_blockNumber` 从共同参考点投影高度，核对的是同高、错峰、单源超前、支持不足和无效参考头，不用节点返回的高度标量投票。

## 用对照样本找出语义边界

- **同义与异义。** 选择不同键序、合法转义等同义输入，再改变一个受保护字段。区分 DATA 的长度与前导零、QUANTITY 的合法编码、缺失、显式 `null`、空数组和空字节。检查公开值是否仍表达原始声明，不能借默认值、重编码或跨源拼接修复坏响应。
- **来源可用与内容可接受。** 即使所有来源都返回同一个错误 hash、坏签名或缺失必需字段，也不能凭一致而接受。反之，合法异值不是传输故障。未知字段、附属信息和诊断截断不应改变主结果的支持集合。
- **判定边界。** 对照一致、少数异见、离群、部分或全部故障、冲突、合法不存在与 pending。严格多数示例：固定 5 个成员、floor 为 2，3 个同值可达门槛；仅 2 个同值，其余故障是支持不足，另有 2 个合法异值则需检查冲突。不要把多数公式套到选择、单源转发或每个 pending 结果上。
- **多维回答。** 例如 `eth_call` 的执行结论与 revert data 分别核对；缺失或 `null` 对 data 维度可弃权，不能把它们当作 `0x` 或具体字节。按维度核对支持、异见、弃权和实际交付，不能跨维度累计票数。

## 从调用方核对副作用

用相同请求、来源身份和可独立判断的响应，分别看原生 `Call`、typed 调用及适用的 `ethadapter`。比较实际发出的请求、参考点、业务值、保证等级、可匹配错误和审计材料；不同入口有意的投影差异按各自合同判断。合法缺失可以同时有获支持的 JSON `null` 和 typed `ErrNotFound`，有诊断候选值也不表示业务成功。

核对每个成员实际处置和代表源，不只比较计数。未尝试、未评估、弃权和来源故障不能填成异见；整轮故障与逐源故障分开。验证来源健康是否记到应负责任的一方，调用方取消、客户端关闭、内部收敛或本地预算耗尽不能凭空变成节点故障。

对写入检查实际广播及回执查询，区分未发送、可能已发送和已获接受。对流检查重组、慢消费者和无匹配内容时的推进。对失败、取消、超限和关闭检查新增工作是否停止、在途任务是否退出、资源是否释放；看到错误或读到流终态本身不能证明关闭已经完成。

## 选择验证入口

从仓库根目录运行。按受影响的消费者选包和用例；命令列出的是验证方式，不是通过记录。能从[公开入口](../../internal/verification/facade/README.md)观察的行为按消费者得到的结果和副作用验证，不要求每次执行经历相同的内部步骤。确需访问私有状态的验证留在所属包。

| 入口 | 场景 |
| --- | --- |
| `go test ./internal/verification/facade ./ethadapter` | 公开调用、传输对端、返回值、适配器转换与 channel 消费 |
| `go test ./internal/verification/integration` | 跨模块行为、来源证据、参考点、写入、独立承诺和字段变异 |
| `go test ./internal/diagnostics/rpcsample -count=1` | 计划、批次、摘要、请求身份、内容回放与篡改反例 |
| `bash scripts/ci_check.sh inventory` | 列出当前构建条件下没有直接测试文件的包，供核对跨包验证归属；不衡量断言充分性 |

并发与关闭问题应对相关用例另跑 `-race`；跨包覆盖率、全仓 race、发布 fuzz 与平台任务的区别见[发布门禁](release-contract.md)。报告应注明提交、输入出处、平台、实际运行范围、结果和未观察部分。

## 捕获与 golden

### 从观察到可回放批次

[采集命令与格式](../../cmd/rpcsample/README.md)使用 `ethguard.rpc-sample-plan/v1`。配置好[计划所需的环境变量](../../internal/diagnostics/rpcsample/testdata/plans/README.md)后，以下命令**访问真实端点**，将结果写到新的仓外目录：

```sh
out=$(mktemp -d)
go run ./cmd/rpcsample -plan internal/diagnostics/rpcsample/testdata/plans/read-local.plan.json \
  -timeout 30s -max-response-bytes 33554432 -out "$out"
```

普通采集为每个请求与来源组合记录一次观察，生成 `index.json` 和 `records/<request-id>--<source-id>.json`。检查配置错误、实际送达、HTTP 状态、截断、JSON-RPC 错误和响应原文；成功写文件并不表示请求成功。空 body 的 429 / 403 不是可计票的空值。显式 `-scenario transaction` 另有固定历史交易的发现、身份和差异报告，要求输出目录事前不存在，也不生成兼容性结论。

活动批次在 [rpcsample/testdata](../../internal/diagnostics/rpcsample/testdata/) 的 `<feature>/<batch-id>/` 下。普通采集不会自动补齐以下材料：

| 文件 | 审阅要点 |
| --- | --- |
| `batch.json` | `ethguard.batch/v1`：feature、批次、网络、时间、可得的 fork / 客户端背景及必要的 `reference_context`。网关返回的版本不证明后端一致 |
| `index.json` 与 `records/` | 来源代号、观察时间、请求与结果、失败成员、持久化文件原始字节的 SHA-256。目录、batch、expect 的 feature 一致；index 不另定义 feature |
| `expect.json` | `ethguard.expect/v1` 固定 **HTTP** 样本：实际请求、成员数、mode / floor、逐源准入与比较键、故障、各维度证据、删减和决策。它是可审阅的数据，不是条件脚本 |

只提交经审查的脱敏材料。凭据、header、路径与 query、私有地址、响应和错误回显都要检查；工具脱敏不能代替人工复核。除必要的脱敏纠正外，冻结 record 与 index 不重写，格式或 fork 变化另建批次。影响 golden 的修改应说明外部依据及分类差异，不用当前输出自证；未经复核的外来样本不能单独成为放宽安全规则的依据。

### 参考点与回放范围

`rpcsample` 按计划请求，不替多个节点建立共同参考点。要记录 `eth_getLogs` 或 `eth_feeHistory` 的 `safe` / `finalized` 场景，在 [batch 的 reference_context 示例](../../internal/diagnostics/rpcsample/testdata/read-blockref/2026-10-21/batch.json)所示的业务 `request_id` 下关联：

- `logical_request`、`tag`、`established_at` 和有序 `members`，包含失败来源；两个标签分别记录，不回退到 `latest`。
- `reference_records` 指向真实参考响应及其来源、文件摘要，含适用的确认请求；这些辅助记录不是新的业务 golden。
- `expected_reference` 记录高度、hash、状态和支持者，用于核对历史材料，不作为当前参考点注入。业务 record 保留实际 wire 请求：日志范围等相应边界使用高度，费用历史只替换 `newestBlock`。核对 method 与 params，JSON-RPC ID 仅用于传输关联。

**历史内容回放不是完整的当前调用。** [回放范围](../../internal/diagnostics/rpcsample/README.md)包括已有请求、内容准入、规范化及样本内的适用裁决。上下文校验说明记录彼此匹配，不能补出缺失的参考建立、包含关系或父路径。旧 `eth_blockNumber` 样本只验证逐源标量和比较键。完整执行要另用具备必要材料的公开调用或集成测试，不能用合成祖先冒充采集事实。

接入新批次时，区分「记录中出现过方法」「实际执行 expect 回放」「目标情形确实出现」三层。[样本清单与回放入口](../../internal/diagnostics/rpcsample/batch_expect_test.go)需能定位新批次、检查缺失或无效引用、执行相应断言。日志空与非空、syncing 的 `false` 与进度对象等按响应内容判定，不能按请求名填报。真实 WSS 帧、合成保真测试与 HTTP golden 互不替代。

## 显式本地链

```sh
go test -tags=anvil ./internal/verification/anvil -run '^TestTransactionLifecycle$' -count=1 -v
```

[本地执行环境](../../internal/verification/testkit/anvil/anvil.go)固定 Anvil 1.7.1 及提交、Shanghai、chain ID 31337 和 genesis。可用 `ANVIL_BIN` 指定二进制；`ETHGUARD_ANVIL_ARTIFACT_DIR` 指向尚不存在的目录以保留有界交换、执行身份与证据。仅用本地开发账户和 loopback，结束或失败均需关闭客户端并回收进程。缺工具或版本不符不是通过。

[交易生命周期用例](../../internal/verification/anvil/transaction_lifecycle_test.go)核对 pending、出块、按 hash / 块索引 / 回执的关系、推进后的历史对象、回滚可见性与重启隔离。该版本 pending 响应缺少必需的 `blockTimestamp`，保留真实响应并验证拒绝，不补造 `null`。HTTP 与 WebSocket 连到同一进程，仍是一个来源。fork 依赖远端状态，不能因有缓存就声称离线可用。

## 采集工具与材料保留

- [rpcsample](../../cmd/rpcsample/)保存定点请求；[shapeprobe](../../cmd/shapeprobe/)比较来源形态；[livecanary](../../cmd/livecanary/)负责固定计划与复核。对应离线测试在 `internal/diagnostics`，例如 `go test ./internal/diagnostics/shapeprobe ./internal/diagnostics/chainlist`。
- [wsscapture](../../cmd/wsscapture/)、[nativesmoke](../../cmd/nativesmoke/) 和 [soak](../../cmd/soak/) 用于帧观察、互操作和持续观察。`go test ./cmd/wsscapture ./cmd/nativesmoke ./cmd/soak` 不等于实际访问端点。脱敏、截断后的错误预览可能不是完整 JSON，不能用来重建原文。
- 官方来源、生成物与升级工具见 [RPC 模型生成](wire-codegen.md)与[协议生成](protocol-generation.md)。测试所用样本随消费者维护；有日期与采集背景的[历史材料](../samples/)另行保留。外部产物引用注明定位、摘要和可用范围，不能把临时路径当成长期可验证的附件。
