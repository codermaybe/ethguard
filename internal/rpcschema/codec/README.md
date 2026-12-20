# RPC 标量与 JSON 编码

`codec` 为生成模型、对象和方法提供可共享的标量检查与确定性表示。它不解释方法、选择响应分支或判定来源，也不依赖 `ethapi`、执行引擎、传输或 geth。

- [十六进制](hex.go)：严格检查必须等价于来源的精确 pattern。Address、HexByte、StorageKey、DATA 和 QUANTITY 的合法拼写不同，不能按 Go 类型名猜测新约束。允许的表示折合不能改变原字符串的分支、枚举或唯一性判断。
- [精确十进制](decimal.go)：`CanonicalNumber` 保留精确数值；`CompareNumbers` 比较已验证的 JSON 数，不展开指数。范围来自具体 schema，不来自浮点可表示性或输出格式。
- [JSON 字符串](json.go)：合法转义与 Unicode 按 JSON 解码语义处理。能读出局部字符串不证明整份输入安全，也不授权修复非法响应。面向调用方的宽容转换不能作为来源检查。

接受域的来源和编译条件见[生成指南](../../../docs/maintenance/wire-codegen.md)；原始拼写、规范字节与扩展的区别见[响应规则](../../../docs/design/response-aggregation.md)。可用 `go test ./internal/rpcschema/codec ./internal/rpcschema/gen ./ethapi` 核对标量和真实生成入口。
