# internal/ethobject：以太坊对象检查与规范编码

本目录负责头部、区块、交易、收据、日志、访问列表、费用历史和同步状态等对象的完整性、适用的协议承诺、请求绑定与规范编码。`hexcompat` 仅用于调用方交易输入的构造便利，不修复来源回答。

- `internal/rpcschema/response` 与 [ethapi](../../ethapi/README.md) 共享[官方形态规则](../../docs/maintenance/wire-codegen.md)。对象检查使用实际成功分支、精确成员名与原始存在性，不另维护一份字段表。规范拼写不能令非法输入通过。
- 按用途区分证明：头部自哈希不证明区块正文；交易载荷自洽不证明来源声明的 `from`；收据日志与 bloom 一致不证明整组收据根。只有取得相应材料并完成检查，才能交付对应的承诺结论。
- 每份不可信输入都要满足完整 JSON 安全和资源限制。同一不可变输入的已检查视图可以复用，检查、绑定、计算与写出可以合并。重新编码或合成的内容须满足自己的边界；独占存储不等于已经验证。借用不超过输入寿命，跨调用不复用本轮请求或来源证据，交付的可变数据与内部状态隔离。

`internal/rpccall/methods` 负责方法装配，`internal/rpccall/adjudication` 负责多源裁决，`internal/client/values` 负责公开值投影。对象层不反向依赖这些执行和交付模块。见[执行流程](../../docs/design/README.md)、[方法合同](../../docs/design/method-contracts.md)与[响应聚合](../../docs/design/response-aggregation.md)。
