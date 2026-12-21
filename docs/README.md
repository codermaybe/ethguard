# EthGuard 文档

**设计从[程序执行流程与模块职责](design/README.md)开始。** 先弄清这次操作向谁交付什么、需要哪些事实、哪里可以停止，再查相应专题。术语见[领域词表](../CONTEXT.md)，信任假设见[威胁模型](threat-model.md)。

| 问题 | 阅读入口 |
| --- | --- |
| 怎么调用、配置和排查？ | [客户端与诊断](guides/developer-experience.md) · [接入与 IPC](guides/access-plane-ipc-adapter.md) · [geth 兼容范围](guides/go-ethereum-compatibility-policy.md) |
| 请求指向哪里，哪些回答足以支持结论？ | [方法、参考点与支持规则](design/method-contracts.md) · [运行计划索引](reference/method-rules.md) · [逐方法引用矩阵](reference/moving-tag-matrix.md) |
| 回答如何成为业务值、错误和证据？ | [响应准入、裁决与交付](design/response-aggregation.md) |
| 谁负责收发、持续交付与资源释放？ | [传输](design/transport-contract.md) · [订阅](design/subscription-contract.md) · [资源限制](design/client-memory-budget.md) |
| 模型与协议计算依据从哪里来？ | [RPC 模型生成](maintenance/wire-codegen.md) · [协议生成与原语](maintenance/protocol-generation.md) |
| 如何取得证据或发布？ | [验证与回放](maintenance/method-verification-pipeline.md) · [方法与传输覆盖](maintenance/method-transport-coverage.md) · [线上观测](maintenance/live-canary-contract.md) · [发布门禁](maintenance/release-contract.md) |
| 哪些问题尚未决定？ | [项目状态与未决事项](project-roadmap.md) |

## 修改设计时

1. **说明场景。** 给出请求、所需保证、消费者和失败影响。区分官方协议、项目选择、当前实现与尚未提供的能力。旧代码、测试或验收记录本身不能证明行为必须保留。
2. **按依赖判断。** 不影响业务保证和副作用边界时，可以重排检查、合并遍历、更换内部表示或删除没有依据的兼容处理。若会改变方法接受域、公开保证、资源或生命周期政策，说明场景和取舍，单独决策。
3. **验证消费者。** 用独立依据检查合法结果、反例、停止范围、证据和资源释放。替换只复刻旧顺序或文案的断言，不删业务保证。性能变化另以等量工作测量。

`design/` 只讲程序怎样运行。使用说明、生成与验证操作、工作安排分别维护；包 README 定位代码。方法索引来自登记表，引用矩阵帮助审阅，不另设一套执行定义。

[决策](decisions.md)、[历史实验](archive/)、[测量](benchmarks/)和[样本](samples/)解释当时的选择与证据，不给今天的实现下指令。`tmp/` 默认忽略；其中已版本化的[协议隔离记录](tmp/core-protocol-isolation.md)和[包内优化提案](tmp/package-optimization-order-draft.md)是历史资料，不是行为规范。两批包内优化的取舍与验收范围见[测量记录](benchmarks/in-package-optimization-2026-12-21/README.md)。
