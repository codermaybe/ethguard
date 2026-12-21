# Execution APIs：来源、编译与升级

同一份有效 schema 供公开 `ethapi`、来源响应的字段识别、校验和规范编码使用。它定义数据形态，不注册方法、不判定来源可信，也不定义执行协议的字节顺序。使用模型见 [ethapi](../../ethapi/README.md)，处理真实来源见[单源响应与扩展](../design/response-aggregation.md)，计算内容承诺见[协议生成](protocol-generation.md)。

## 从哪里改

| 变化 | 修改入口 | 应能回答 |
| --- | --- | --- |
| 上游新增方法、参数、字段或官方向量 | 用 `specsync` 从固定 commit 重建[原件](../../internal/rpcschema/spec/README.md) | 上游确切位置、构建方式和原始字节是什么？ |
| 选用哪个结果、请求参数或子模型，公开叫什么 | [Manifest](../../internal/rpcschema/manifest.json) | 所选节点、名称、别名、输出字段序和表示政策分别绑定到哪里？ |
| 官方定义与明确的协议依据相悖 | [审定勘误](../../internal/rpcschema/spec/errata/README.md) | 哪些具体节点受影响，有什么证据，何时退出？ |
| 新 schema 关键字或组合 | [编译器](../../internal/rpcschema/gen/)与独立反例 | 是否能在每个使用该节点的入口保全约束？ |
| 业务完整性、请求绑定、算法或交付范围 | [方法](../design/method-contracts.md)与[返回值](../design/response-aggregation.md) | 哪个真实消费者需要更强条件？不要改原件迎合某个供应商或出口。 |

上游**存在**看 `inventory.json`，**已收录**看原始提取物与 Manifest，**已生成**看[审计](../../ethapi/types.audit.json)，**实际消费**看入口行为。完整库存保留 `/methods/N`、结果及参数 schema 摘要和有序参数描述；一个 Header 子模型不是一个已注册的完整 Block 方法。无向量、未选择或只消费部分字段都应如实区分。

`/methods/N` 指向上游 OpenRPC 中的位置，不是库存按名称排序后的行号。读入完整库存时，索引必须是无符号、无多余前导零的十进制数，并恰好覆盖 `0` 到方法数减一各一次。单凭库存不能证明某个名称在上游的实际位置；需要复核对应关系时，用同一份上游材料重新提取并比较。

## 有效定义与勘误

`ReadOriginal` 读取经身份核对的原件，`Read` 返回原件加全部审定修正的结果。对应的 `ReadOriginalFrom`／`ReadFrom` 可读取以候选 `spec/` 为根的文件系统。Manifest 是离线提取和编译的选择依据，生成审计是输出；二者都不反过来授权运行期输入。

当前勘误各解决一个有界问题：

- 独立交易查询的 `blockHash`、`blockNumber`、`blockTimestamp`、`transactionIndex` 必须出现，但允许显式 null；不扩展块内交易的接受域，不替缺失位置补值。
- Simulate 的 `blockStateCalls` 以对象数组表达原有字段，不添加执行、数量或时间规则。
- `eth_getLogs` 的两个数组分支都能匹配 `[]`，只在此结果根把 `oneOf` 改为 `anyOf`。能构造非空 hash 数组不表示受保护方法接受它。
- DATA 按 EIP-1474 以完整字节表示，允许空值和前导零。仅改清单列明的节点，不推及 StorageKey、HexByte 和 QUANTITY。

结构修正使用局部前后条件守护的 RFC 6902 操作；DATA 规则还绑定路径和其余节点身份。保留依据、退出条件及跨规则依赖；原件、原始向量和原始 conformance 结果不改写。对每个目标分别审阅 `applicable`、`already-satisfied`（上游可能已修复）、`review-required`（身份或结构冲突）。一项已满足不代表整组可退休；未处理的退休候选、冲突或选中范围内未经审阅的旧 DATA 模式均不能进入正常生成。精确例外与校验规则见[勘误目录](../../internal/rpcschema/spec/errata/README.md)。

## 编译时必须能证明什么

**范围没有漂移。** `resultMethods` 选择结果，`requestInventoryPrefixes` 确定提取的请求库存，`requestRoots` 选择方法、参数序号和可选的 RFC 6901 子路径；子选择还绑定节点摘要。例如收据订阅选的是 `eth_subscribe` 第二个参数的 `/oneOf/2`，不是整个订阅 union。更改提取范围需重新提取。遗漏、冗余选择、路径或摘要漂移、未命中的命名和表示规则、Go 名称冲突均应暴露，不能靠遍历次序改名。只有约束和构造语义都相同才可共用模型；审计仍保留全部来源路径。

**组合语义没有改变。** required 与 nullable 独立；`oneOf` 恰好一个匹配，`anyOf` 至少一个匹配且通常按声明顺序选首个成功表示。显式 null 分支的 `anyOf` 用空选择表示 null。公共字段和分支约束同时成立，数组每个元素都要满足所选规则。类型标签、首元素或 Go 类型只能排除不可能的候选，不能证明整值合法。

**投影不会制造新解释。** 去掉未声明成员不能改变 `oneOf` 的唯一性或让 `anyOf` 改选更早的分支；同时匹配的响应分支在重叠输入上还必须有相同的官方成员边界。互斥 JSON 类型、必需且不同的单值标识、互斥数组元素类型可提供证明；空数组没有元素可供猜测。`not.required` 依据完整原对象判断，`uniqueItems` 依据递归精确值判断。无法保全唯一性、未知字段归属或官方路径上界时拒绝生成，不退化为所有分支字段的并集。

**请求和响应的用途不同。** 请求的封闭对象拒绝未声明 key；开放对象保留 `AdditionalProperties`，不得覆盖声明字段，即使该字段省略。封闭同型 `patternProperties` 字典逐项验证键和值，区分键的原始大小写。Simulate 的 base 允许 quantity、tag、裸 hash 或规定的两种封闭对象；对象中的 `blockNumber` 不是 tag，32 字节 hash 不能按数量缩短。省略参数的默认值属于方法，不给 schema 增加 null。公开结果构造器与供应商扩展分离的区别见[响应规则](../design/response-aggregation.md)。

**每个生成入口都能兑现所选约束。** 仅对精确匹配的 pattern 使用等价[标量检查](../../internal/rpcschema/codec/README.md)；常量、枚举、数值范围、数组长度、递归唯一性和表示策略不能彼此覆盖。`valueValidationResults` 只为显式选择的完整结果根生成 Go 值验证，目前为 AccessList。新约束超出目标入口能力（如不能保真的对象组合、当前未支持的 `allOf`）应报出来源并拒绝生成，不能把漏检留给业务层。

## 离线再生成与复核

在仓库根目录，使用已准备的 Go 工具链与模块缓存：

```sh
go generate ./ethapi
go test ./internal/rpcschema/... ./ethapi
go test ./internal/rpccall/methods ./internal/ethobject/...
```

一次生成对应同一输入的五份产物：`ethapi/types.gen.go`、`ethapi/types.audit.json`、`internal/rpcschema/response/{readers,results}.gen.go`、`internal/rpcschema/typedresponse/block.gen.go`。最后一项供完整区块消费，不是另一套交易模型。审计关联原始与有效根、Manifest、勘误前后身份、约束、模型路径及四份 Go 文件摘要。不要手改产物。新鲜度检查在临时目录重生并逐份比较；包初始化的版本检查不能替代它。

## 可复现同步与候选验收

`cmd/specsync` 一次只接受一种输入。以下命令三选一；环境变量指定真实材料，`OUT` 是**尚不存在的仓外目录**。不要在同步期间修改作为基线的工作区。

```sh
# 联网：完整小写 commit，执行该版本官方 specgen
go run ./cmd/specsync -commit "$COMMIT" -out "$OUT"
# 离线：官方 origin、HEAD 可核对，含未跟踪文件在内的干净 checkout
go run ./cmd/specsync -upstream-dir "$CHECKOUT" -out "$OUT"
# 离线：重新使用已经审定的材料，不运行上游构建
go run ./cmd/specsync -openrpc "$MATERIAL/openrpc.json" \
  -vectors-dir "$MATERIAL/spec/vectors" -source "$MATERIAL/material-source.json" -out "$OUT"
```

材料模式核对去引用 OpenRPC、构建身份、向量清单与逐文件摘要。官方材料必须与当前工作区已审定身份一致；新 commit 只能通过前两种模式引入。自报摘要不能授予官方身份。`category: fixture` 只用于演练真实生成和隔离编译，不能成为生产来源。

可用 `-go-tool` 指定已安装的 Go，`-manifest` 指定候选选择，`-workspace` 指定基线。子进程固定本地工具链；离线模式不下载依赖，不回退联网。`go run` 启动器和模块需事先准备，也可直接使用发布的 `specsync`。`-prepare-only` 只准备材料和诊断，不产生就绪结论。

**审阅候选而非覆盖当前版本。** 查看 `report.json` 的 `problems`、原始与有效差异、逐目标勘误状态、原始 conformance、生成文件与公开签名变化。对照 `spec/`、`generated/`、`logs/` 和 `snapshot.json` 核实实际输入、命令与证据。准备过程中失败可从已生成的报告诊断；未完成的候选不作为有效定义。需要单独查看差异或重生候选时：

```sh
go run ./cmd/specdiff -before-dir internal/rpcschema/spec -after-dir "$OUT/spec" -json
TMP=$(mktemp -d)
go run ./internal/rpcschema/gen -source-dir "$OUT/spec" -manifest internal/rpcschema/manifest.json \
  -out "$TMP/types.gen.go" -audit-out "$TMP/types.audit.json" \
  -response-out "$TMP/response" -typed-response-out "$TMP/typedresponse"
```

单独重生须使用与候选相同的 Manifest。`specdiff` 同时检查请求、结果、参数序号／名称／必需性、约束和字段顺序；`-check` 要求包括原始字节在内无差异。

默认官方候选在 `workspace/` 中隔离验证：基线包含未提交改动，快照中的原件、选择和全部生成物使用同一版本。工具执行 `go test -p 2 ./...`、`go vet ./...` 和 `go build ./...`；fixture 仅编译，不能宣称通过消费者验证。`ready=true` 只表示适用的本地检查完成，`publishable` 仍为 false。审阅后才一并采纳来源、勘误、选择、产物及受影响消费者；工具不提交、不发布，也不代做外部回放。

## 如何判断升级正确

- [原始 conformance](../../internal/rpcschema/conformance/)保留上游缺陷。官方 `.io` 的成功 result 用于构造、编码和再次读取；顶层 RPC 错误不能当成非法 result，它的请求仍可能合法。
- [生成器测试](../../internal/rpcschema/gen/)用变异和独立反例核对编译拒绝与生成后的行为；[输出对照](../../ethapi/response_canonical_test.go)要求两侧各自成功，保留值、存在性和规范字节，不能把共同拒绝算作一致。
- [实际消费测试](../../internal/rpccall/methods/standard_consumption_test.go)从注册方法执行正反例，核对成功输出。另查对象关系、订阅、typed 与适配入口；不能从代表源原文补缺失字段来让下游通过。来源摘要、产物新鲜和行为正确是三种证据。
