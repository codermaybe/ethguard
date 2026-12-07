# ethapi：标准数据模型与设计约束

`ethapi` 是 EthGuard 的标准数据模型包，提供 Ethereum Execution APIs 的 Request／Response 类型、标量、严格 JSON 构造器与编解码。

- **职责边界**：只承载标准模型与严格校验，不承载网络 RPC 调用（归 `ethguard.Client`）、不依赖执行引擎或传输层、不引入 `go-ethereum` 类型（geth 类型转换归独立 `ethadapter`）。
- **使用方式**：普通调用方直接使用已提交的 `types.gen.go`，无需运行生成器或联网。

```go
quantity, err := ethapi.NewQuantity(json.RawMessage(`"0x1"`))
```

## 设计原则与核心约束

1. **生成物只读**：`types.gen.go`、`types.audit.json`、`internal/rpcschema/response/{readers,results}.gen.go` 与 `internal/rpcschema/typedresponse/block.gen.go` 由同一个 `internal/rpcschema/gen` 模型离线生成，**严禁手工修改生成文件**。内部 typed bridge 复用同源规则，不允许手写平行 DTO；公开 raw 构造器的严格安全边界不变。
2. **两层定义、权威清晰**：
   - **官方原件只读**（固定 commit 的 Execution APIs 定义）作为标准锚点；
   - **审定修正（Overlay）** 显式记录依据与退出条件，只在官方定义存在缺陷或滞后于已定案协议／主网事实时提供**临时覆盖**，不把项目修正冒称为原始官方要求；上游追平后须审阅退休。
3. **标准校验、合法表示与方法职责分离**：
   - **接受域（标准校验）**：公开 `New…` 构造器严格执行有效 schema（字段存在性、required／nullable、`oneOf`/`anyOf`、数组与精确数值约束）；例如 `"0x01"` 不是合法 QUANTITY、奇数位不是合法 DATA。
   - **表示政策**：仅作用于已通过严格校验的合法输入（例如地址小写化），绝不借表示转换放宽非法输入。
   - **来源响应**：官方字段按原始输入校验，不修复非法大小写、数量、缺失字段或 null；未知成员按具体成功分支识别，整个原始 value 经独立 Extensions 通道交付。调用方构造便利与 RPC 错误信封的既有方法规则保持各自职责，详见[响应聚合合同](../docs/design/response-aggregation.md)。
4. **不变量边界**：
   - 直接构造 Go 结构体须由调用者自行维持相同不变量；`MarshalJSON` 编码既有值，不承诺重新执行完整 schema 校验（保留 union 分支选择与开放请求 extras 校验）。
   - `ValidateCreateAccessListResult(v)` 可直接检查 AccessList 结果值的完整方法根约束。其接受结果等价于将 `v.MarshalJSON()` 交给 `NewCreateAccessListResult`，但不编码或修改 `v`。它不恢复原始字段存在性、别名顺序或 provider 扩展，也不承担 JSON 安全预算；目前仅开放这一方法根试点。
   - 模型构造通过只证明数据形态符合有效 schema，不替代请求绑定、区块／交易／收据内容承诺或多源裁决。
   - 下游消费保证按入口区分：typed Block／Header 要求相应完整模型；通用区块 `Call(..., false)` 同样要求完整官方 Block 形态及适用协议检查。reference 层从完整校验后的 Header 提取 number／hash／parentHash，不以身份字段代替完整形态校验（见[消费测试](../internal/verification/facade/standard_block_contract_test.go)）。
5. **依赖与构建红线**：
   - 允许依赖方向为 `rpccall/methods、ethobject → ethapi → rpcschema/response → jsonsafe、codec`；内部生成的 `typedresponse → ethapi、response` 供对象 owner 消费，`response` 与 `codec` 不反向导入 ethapi，公开 ethapi 签名不泄漏 internal 类型；生成器不导入运行时执行包；
   - 生产运行时 `rpcschema.Read()`／`ReadOriginal()` 零 Manifest 加载、零 `types.audit.json` 反读。

## 权威材料索引

| 材料 | 唯一职责 |
| --- | --- |
| [固定来源](../internal/rpcschema/spec/README.md) | 官方版本、原件与向量身份 |
| [生成契约 Manifest](../internal/rpcschema/manifest.json) | 唯一人写的提取／生成范围、命名、别名与字段序契约 |
| [审定修正 Overlay](../internal/rpcschema/spec/errata/README.md) | 显式结构补丁、DATA 规则与退出条件 |
| [审计总账](types.audit.json) | 实际类型来源、逐节点约束、Overlay 应用与覆盖（不推断运行时消费） |
| [完整工程合同](../docs/design/wire-codegen.md) | 提取、Overlay、编译、离线／在线同步升级与门禁规范 |
| [消费者契约测试](../internal/rpccall/methods/standard_consumption_test.go) | 已注册读方法的实际执行与严格输出验证 |

## 维护与验证

修改 Manifest、Overlay 或编译器后，在仓库根目录离线重生成并验证：

```sh
go generate ./ethapi
go test ./internal/rpcschema ./internal/rpcschema/gen ./internal/rpcschema/response ./internal/rpcschema/typedresponse ./ethapi
```

普通生成全程离线且确定；上游同步（`cmd/specsync`）、双向差异检查（`cmd/specdiff`）与发布门禁见[完整工程合同](../docs/design/wire-codegen.md)。
