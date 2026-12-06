# internal/rpcschema/codec：共享标量原语、JSON 快路径与规范编码

本包提供由 `ethapi` 生成代码、`internal/ethobject`、`internal/rpccall/methods` 共用的底层标量严格校验、确定性 JSON 编解码与合法值的规范编码。

文件按数值域组织：`hex.go` 集中十六进制检查与规范编码，`decimal.go` 集中精确数值和 ratio，`json.go` 集中通用 JSON 解码、编码和相等。严格谓词不修复非规范响应，也不扩大接受域。

## 职责边界与不变量

1. **零反向依赖**：本包不得导入 `ethapi`、执行引擎、传输层或 `go-ethereum`，生成的 `response` 与 `ethapi` 可依赖本包，不能产生反向依赖。
2. **原始响应严格检查与合法规范化分步执行**：
   - `hex.go` 中的 `IsCanonicalQuantity`、`IsCanonicalQuantity64`、`IsCanonicalQuantity256`、`IsWholeByteData`、`IsAddress`、`IsHexByte`、`IsStorageKey`、`IsLowerFixedHex`，以及 `decimal.go` 中的 `IsCanonicalDecimal`只执行与官方有效 schema 逐字符等价的 ASCII 严格检查，**绝不在其内部混入任何兼容转换**；
   - 供应商响应不得在检查前进行大小写、前导零或十进制修复；schema 明确允许的 Address/HexByte 表示只在完整分支验证后规范化；
   - 剩余调用方输入辅助函数遵守各自调用合同，不能作为响应接受域的旁路。
3. **JSON 字符串快路径边界（`json.go`）**：
   - `DecodeJSONString` 仅对首尾双引号且内部全部为 `0x20 <= c < 0x7f`（无 `"` 与 `\`）的完整 ASCII 字符串走拷贝快路径（返回独立拥有字节的 `string`）；
   - 任何转义、非 ASCII、控制字符、空白包裹或畸形输入一律回退 `encoding/json.Unmarshal`，确保 Unicode 替换与错误语义完全一致。
4. **精确 pattern 绑定原则**：
   - 编译器只对精确匹配的官方 pattern 绑定本包 ASCII 原语（例如 `Address` 允许混合大小写、`StorageKey` 允许 0–64 位、`HexByte` 的折叠受组合上下文控制）；任何新出现或近似 pattern 自动回退正则，不按类型名静默套用。

## 关联权威文档

- 标准模型与生成约束：[ethapi/README.md](../../../ethapi/README.md)、[类型生成合同](../../../docs/design/wire-codegen.md)
- 当前严格输入与生成形态：[响应聚合合同](../../../docs/design/response-aggregation.md)
