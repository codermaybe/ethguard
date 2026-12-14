# 内存优化阶段推进：Step 2T

> 历史阶段记录：本文记录 2026-12-09 Step 2T 阶段推进与测量结果；现行并发车道与内存治理实现见 [client-memory-budget.md](client-memory-budget.md)。

日期：2026-12-09。上一阶段基线为 af30736c（生产代码为 9e19f920）。本次完成生成 writer 到 adjudication 的受控 JSON 交接；Step 4 typed/geth 出口仍保留严格验证。

## 当前状态与任务收尾

截至 2026-12-09，按用户要求，本次任务暂时结束，不继续执行下一阶段。Step 1 标准统一、Step 2 Owned、Step 3 包内迁移、限定范围的 Step 2T、两轮测量及审计均已完成；整份计划未全部完成。

| 成果 | 提交 |
| --- | --- |
| 统一标准与生成根入口 | ed0af5b9 |
| FeeHistory 精确 header 绑定补充／性能标准基线 | 026dfa15 |
| 借用视图与 Owned 包内迁移 | 9e19f920 |
| 首轮测量与审计证据 | af30736c |
| Step 2T 一次性生成文档交接 | 7349bfc4 |
| Step 2T 增量测量与验证证据 | 0d42479e |

首轮 144/144 测量成功，完整单源累计分配减少 44.4%–65.6%；Step 2T 的 120/120 测量成功，相对上一阶段完整单源 CPU 中位数减少 4.8%–12.4%，分配基本持平。两轮均逐 fixture 核对 canonical 输出一致；这些是限定负载下的样本结果，不是精确峰值或生产性能保证。

最新验证：全仓普通测试仍有首轮已在原始基线复现的七组 facade/integration 失败；本阶段相关对象、methods、ethapi、adjudication、response 的 race 检查、全仓 vet、固定 lint 默认/anvil、五份 schema 生成资产 freshness 均通过。protocol freshness 已在临时 CPython 3.11.9 下通过；80 项 Python 测试首次 79 项通过，剩余一项指定 Go 1.26.11 后独立重跑通过。没有把定向 race 描述为本阶段全仓 race，也没有宣称全仓绿灯。

保留事项：Step 4 私有可信结果通道与 FeeHistory 仅物化出口曾以原型落地并完成 40 组独立进程测量，综合收益与跨层双出口维护成本后决定不合入 `master`，完整代码与测量证据归档于分支 `archive/step4-feehistory-outlet`（`433af4df`），决策记录见 [Step 4 归档说明](in-package-memory-step4-archived-2026-12-09.md)。未迁移的 Owned 生产者和独立 evidence 继续严格检查，runtime 内存系数未调整。下方 Step 4 清单保留为历史边界参考，不代表正在执行。临时 Python 构建位于 /tmp，后续环境可能需要重新准备；持久证据以版本库内报告和 JSON 为准。本地 docs/tmp 计划已同步，但仍按仓库规则保持忽略，不作为唯一交接记录。

## 实现与边界

response.CanonicalResultDocument 复用同一生成方法根 writer，只有完整 shape 校验、输出限额与独立缓冲区写出成功后才签发 CanonicalDocument。没有从任意 RawMessage 升级凭证的构造器，也没有可变字节 getter。它证明 writer 产物的 JSON 合法性，不证明协议语义、请求绑定或最终胜出方法。

凭证副本共享一个带 mutex 的消费状态，Take 原子地取出并清空缓冲区引用。零值和重复消费不能成为成功结果；多个副本并发消费只有一个所有者。对外取出字节后无法重新封装为凭证，因而不能先修改后再走免校验入口。输入仅在 writer 调用期间借用，写出后凭证不再持有输入 backing。

NewCanonicalResultDocument 独立检查 evidence 后消费凭证，直接散列并保存独占字节，省去 value 的 json.Valid。evidence 复制进结果；malformed evidence 返回零结果且不消费凭证，调用者可更正或丢弃。Take 成功后凭证状态不保留输出，后续结果 getter、候选共享与公开交付继续按原合同隔离。

已迁移 receipt 单条/批量、logs、hash-only block、FeeHistory、AccessList/Simulate 的 canonical processor。现有返回 RawMessage 的 ethobject 接口通过同一实现取出字节，保持严格输入与错误阶段；不在方法层重复生成、重新解析或手工拼装 JSON。receipt 仍逐行完成语义/绑定，logs 仍整批完整性先于 filter/绑定。

未迁移 transaction、full-block、通用 CheckedProcessor 和 block 的 null 快路径；这些仍使用 NewCanonicalResultOwned 并校验 value/evidence。没有通过重新扫描 raw 来制造凭证，也没有以 JSON 来源证明替代方法规则。运行时内存系数不变。

## 验证与审计

新增测试覆盖输入/输出/getter/evidence 隔离、合法 null 与零值区分、非法独立 evidence、失败不消费、token 副本重复及并发消费、取出后修改字节不能影响其他消费者、无效 schema/未知方法不能签发。官方成功结果 corpus 另外对照凭证输出与 Project → typed → Marshal 结果及精确容量。

Standards 审计未发现依赖方向或所有权规则违例；response 不依赖 adjudication/ethapi/协议包。Spec 审计未发现接受域、receipt/log 错误顺序或 nullable 根变化。审计指出的状态文档与 evidence 注释不一致已修正。审计采用同一个子 agent 顺序核对两轴，未增加并行代理数量。

最终检查和本阶段增量测量见 [阶段测量报告](../benchmarks/in-package-memory-stage2t-2026-12-09/README.md)。历史首轮测量保留原有基线及数据，不用本轮结果覆盖旧记录。

## Step 4 的下一实施边界

最小后续目标是 FeeHistory typed 出口，receipt 随后；不从可变的 rpc.Decision.Value 重建可信证明。

1. 生成方法根签发带固定 schema 根身份的不可变结果载体；由 adjudication 保留，不能由 raw + method 任意构造。比较与共享不暴露可变 backing。
2. 在 Outcome → read → runtime → client 建立私有选中结果通道。只在来源绑定、最终 corroboration、project 和取消边界全部通过后交付。令方法、选中字节、支持来源与本次调用一致，不能信任自定义 resolver 返回的任意证明。
3. 同一 schema IR 生成 FeeHistory 仅物化入口，消费上述类型；保持精确 Number 拼写、presence、空数组和二维 Reward。ethapi.Number 是字符串别名，不能直接用普通 json.Unmarshal 读取 numeric ratio。
4. 验证错误方法、零值/复制、跨调用/跨来源、resolver 更换 Value、绑定/取消失败、修改公开 Decision.Value、修改 typed 数组及其余严格入口。公开构造器和 raw decoder 继续严格。

当前没有可直接复用的仅物化生成出口；现有 typedresponse.Block reader 仍做 scalar、required、union 与数组断言。Step 4 涉及结果传递和生成器两个独立部分，未把 Step 2T 的 JSON 凭证当成这一阶段已经完成的证明。
