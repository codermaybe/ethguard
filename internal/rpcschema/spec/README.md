# Execution APIs 固定来源

[VERSION](VERSION) 对应 [ethereum/execution-apis `981aa66d79364be8322a9c358aaf0a571cca0873`](https://github.com/ethereum/execution-apis/tree/981aa66d79364be8322a9c358aaf0a571cca0873)。[SOURCE.json](SOURCE.json) 记录来源类别、官方 specgen 参数与实际工具链、解引用后的 OpenRPC、各提取物和向量清单的摘要。这里的 schema 与 `.io` 是来源证据，不手工修订。

| 当前材料 | 如何读 |
| --- | --- |
| [inventory.json](inventory.json) | 上游完整库存，93 个方法；保留原始位置、结果及有序参数描述摘要。 |
| [methods.json](methods.json)、[requests.json](requests.json) | 按 [Manifest](../manifest.json) 提取的 31 个结果与 51 个 `eth_`／`net_` 请求。提取不表示已生成或注册。 |
| [vectors/SOURCE.json](vectors/SOURCE.json) | 逐文件原始摘要。226 份 `.io` 有 227 次 RPC 交换，185 个成功 result、42 个顶层错误。一个文件可以有多次交换。 |
| [errata/](errata/README.md) | 从原件形成有效定义的审定修正及其退出条件；[migrations/](migrations/) 是历史记录，不是生效规则。 |

这些数字描述当前快照，不是下次同步的目标。原件装配核对向量清单身份，`specsync` 和独立测试还核对向量文件本身。用 `go test ./internal/rpcschema/builder ./internal/rpcschema/conformance ./internal/rpcschema` 复核来源与勘误。

升级、离线复现和差异审阅使用[可复现同步与候选验收](../../../docs/maintenance/wire-codegen.md#可复现同步与候选验收)。使用 [ethapi](../../../ethapi/README.md) 不需要运行这些工具。
