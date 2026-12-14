# 包内内存优化实施与审计记录

> 历史阶段记录：本文记录 2026-12-09 包内内存优化阶段的实施与审计结果；现行并发车道与内存治理实现见 [client-memory-budget.md](client-memory-budget.md)。

日期：2026-12-09。历史源码基线为 49f0dc5a，初次标准基线为 ed0af5b9，精确 header 绑定审计补充提交为 026dfa15；最终大样本对照使用 026dfa15。规则合同见 [admission-standards.md](admission-standards.md)。本文件记录落地范围与边界，不把临时计划中的全部目标当成已经完成。

最新状态：本次任务已于 2026-12-09 按用户要求暂时结束；Step 2T 后续切片已完成，Step 4 出口未实施。提交索引、最新验证限制与恢复入口统一见 [阶段推进记录](in-package-memory-stage2t-2026-12-09.md)。

## 已实施的链路

- 同一 schema IR 生成全部 31 个方法根的 CanonicalResult，覆盖数组、nullable、union、scalar；对象入口覆盖 Receipt、Log、FeeHistoryResult、Transaction、AccessListResult 等。完整 shape 校验后精确计量，输出字节限额检查先于独立分配。官方成功结果 corpus 与 Project → ethapi → Marshal 独立对照。
- receipt 普通 Prepare 在原始借用视图上做完整 schema、mined-log 完整性、status/root、子 hash 绑定、Bloom、数值宽度及请求绑定；整批最后一次生成 canonical 数组。普通准入不构造 ethapi.Receipt/protocol.Receipt，不解码 log.data。实际 RLP/trie 承诺消费者保留必要数据解码。Encode 与批量 typed 解码也共用语义检查。
- logs 保留整批 schema → 整批 completeness → filter → 行绑定顺序，用借用字段直接写出。hash 数组仍拒绝；未给独立 logs 增加 receipt 的元数据宽度限制。
- block hash-only 直接写 CanonicalBlock，保留 header 自洽和请求检查；full-block 删除重复 source map 与手写 wire scalar 清单，使用生成的 BlockFields 保留存在性/withdrawals 分叉检查。交易和叔块承诺没有削弱。
- FeeHistory header 绑定采用精确分数与既定闭区间绝对容差 1e-12，避免浮点在阈值边缘决定接受域；极小科学指数不展开。
- FeeHistory 先统一精确数字、presence、输出表示，再复用维度与请求检查直接写 canonical；二维 Reward 中间 typed 树退出普通准入。Normalize 的历史十进制比较键仍为独立能力。
- transaction 使用生成 canonical 结果构造协议检查需要的 typed 值，消除一次回序列化；协议载荷桥保留。Candidate.Canonical 仍返回隔离副本，此副本直接 Owned 移交。
- AccessList/Simulate 直接使用 canonical processor，无逐源 typed 结果树或 string(canonical) 比较键。AccessList 显式要求 accessList 存在；pending 路径走保存后的 canonical 结果，并保留来源事实和错误分母。

## 所有权和安全门审计

| 边界 | 当前证明与处理 |
| --- | --- |
| 每个来源主响应 | read 层完整 jsonsafe.Parse；checked processor 只借用该不可变 Value，未保留原始视图 |
| 单独 raw API | 各自 Parse；不依赖函数名推断输入可信 |
| 同源 header/其他依赖响应 | 每份独立输入各有安全门；不是整个请求只允许 Parse 一次 |
| logs 多响应拼接 | 子输入安全不推出合成总预算；保留整体扫描与总限额 |
| 生成 canonical | 独立精确大小缓冲区，完整字段校验；输出增长有 MaxBodyBytes 门 |
| Owned 移交 | receipt/log/block/FeeHistory 的 fresh writer 输出、transaction getter 副本、strict CheckedProcessor 已声明转移所有权的结果；移交成功后不写入 |
| evidence | 与 value 独立检查并复制；无从 value 推导 evidence 可信的捷径 |
| getter/候选共享/交付 | 保留隔离副本与 CandidateTable 原合同；已有 owned/interner tests 覆盖独立 evidence 和交付后修改 |
| External | 仍从来源原始未知值独立提取，生成 writer 的字段裁剪不代替 External |
| public typed/geth | 仍通过严格入口物化；必要转换不能按来源减少的收益冒充为全链路消失 |

receipt hex 快路径仅在完整 schema 校验后且 IsPlainJSONString 成立时使用固定偏移；合法转义走 JSON 解码回退，地址大小写由 schema/codec 统一处理。独立 geth Bloom oracle、高字节地址、转义 hex、大 data、输出别名测试覆盖该边界。

## 独立保留的后续切片

Step 2T 在后续切片中已实施生成 writer 的一次性 CanonicalDocument 交接，范围与证据见 [阶段推进记录](in-package-memory-stage2t-2026-12-09.md)。初轮 9e19f920 测量尚未包含此切片。新入口只移除有 writer 来源证明的 value JSON 扫描，evidence 保留独立检查；普通 Owned 和未迁移生产者保持严格。该凭证不等于最终 typed 消费者的方法专属证明。

Step 4 的 trusted typed 出口 **未实施**。Decode*Admitted 仍接受普通 RawMessage，rpc.Decision.Value 可由外部构造和修改，不能直接当作不可伪造证明。后续须从方法专属准入结果到最终 decoder 建立完整不可变参数通道，再生成“只物化”路径，并验证复制、零值、重复消费、返回字节修改及失败回收。当前严格出口是有意保留的安全边界，不是已完成的去重验优化。

geth 适配的 map → Marshal → geth 解码、full-block 交易协议桥与交付端 Transactions()、header typed 模型仍存在。本次不修改 runtime A/R/D 账本、CandidateTable 框架或 memory_plan 系数。

## 统一审计

Standards 审计核对 schema/表示/协议/项目范围的分层，未发现确定的 Owned 或借用视图安全缺陷。已修正文档中仅列 CanonicalBlock 的陈旧说明，移除 full-block 重复 wire scalar 清单。

首轮 Spec 审计确认前三个实施阶段的主要路径落地；当时独立保留的 Step 2T 已在后续实现并另行审计，Step 4 出口仍未实施。测试迁移保留 receipt 逐行绑定和 logs 整批完整性优先级、错误类别、null/absence、独立 evidence、未知字段和来源分母语义。性能结论以独立进程报告为准，不能仅凭删除 typed 树宣称峰值收益。

完整性能数据、复现命令及最终验证记录见 [测量报告](../benchmarks/in-package-memory-2026-12-09/README.md)。

首轮独立进程测量 144/144 成功，六类 fixture 在两版和所有路径上的 canonical 输出摘要一致。同工作量单源公开请求的累计分配减少 44.4%–65.6%，来源准入层减少 69.7%–92.1%；这些结论限定于报告内的大样本。全部样本返回及关闭后的活动工作、驻留工作、等待者计数为零，调用方仍持有结果 evidence。首轮全仓普通/race 有原始基线复现的七组失败；定向检查、vet、固定 lint 通过，protocol freshness 当时受 Python 3.11 环境缺失限制。Step 2T 后续已在临时 Python 3.11.9 环境完成 protocol freshness，最新验证状态见阶段推进记录。上述未实施出口切片不包含在验收成果中。
