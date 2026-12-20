# ethapi：Ethereum Execution APIs 数据模型

`ethapi` 提供请求、结果、标量及其 JSON 构造器。使用已提交的模型即可，不需要联网或运行生成器。发起 RPC 调用用 `ethguard.Client`；geth 类型转换由 `ethadapter` 提供。

```go
quantity, err := ethapi.NewQuantity(json.RawMessage(`"0x1"`))
```

## 何时使用哪个入口

- **从 JSON 构造**：`New…` 按固定 Execution APIs 加[审定勘误](../internal/rpcschema/spec/errata/README.md)检查类型、取值、组合、必需性与可空性。`"0x01"` 不是合法 QUANTITY，奇数位 hex 不是合法 DATA。合法地址可规范为小写；校验不替你修复非法拼写、补缺失字段或删除 null。
- **编码已有值**：`MarshalJSON` 表达当前 Go 值。手工赋值或修改后，调用者负责维持模型约束；编码成功不等于重新通过整份 schema。注意空数组、nil slice 和省略字段可能编码为不同结果。
- **检查 AccessList 结果值**：`ValidateCreateAccessListResult(v)` 只读检查值按编码语义是否符合该结果根。比如 `AccessList` 字段为 nil 指针表示省略，指向 nil slice 会编码为非法的 null，指向空 slice 则是合法的 `[]`。它不恢复原始 JSON、扩展或输入资源限制，也不替方法判断必需的业务内容。

## 额外字段与保证范围

JSON 成员名区分大小写。封闭对象拒绝未知 key；开放请求对象用 `AdditionalProperties` 保留额外输入，不能覆盖任何声明字段。开放结果模型只投影声明字段。模型的 JSON 往返不是原文导出。

通过 Client 读取时，符合交付资格的来源可以在 `Decision.Extensions` 中提供[未声明成员的原始值](../docs/design/response-aggregation.md)。它们不混入标准模型。模型构造成功也不代表已验证对象哈希、请求绑定、内容承诺或多源一致性；见[方法保证](../docs/design/method-contracts.md)与[返回值](../docs/design/response-aggregation.md)。

维护者可从[固定来源](../internal/rpcschema/spec/README.md)、[生成审计](types.audit.json)及[再生成和升级指南](../docs/maintenance/wire-codegen.md)追溯模型。不要手改生成文件。
