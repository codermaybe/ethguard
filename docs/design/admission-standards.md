# 响应准入标准与规范字节

> 历史阶段记录：本文记录 2026-12-09 包内内存优化阶段的标准基线；现行并发车道与内存治理实现见 [client-memory-budget.md](client-memory-budget.md)。

维护日期：2026-12-09。本文记录包内内存优化前统一的标准；源码基线为 49f0dc5a，后续优化须以本次标准统一提交作为差分基线。完整执行计划位于本地 docs/tmp/in-package-memory-optimization-plan-2026-12-09.md；本文件作为可版本化合同，不依赖该临时文件。

实施状态：Step 1–3 与限定范围的 Step 2T 已完成，本次任务暂时结束，Step 4 出口尚未实施。最终标准基线为 026dfa15；当前提交索引、验证记录和保留事项见 [阶段推进记录](in-package-memory-stage2t-2026-12-09.md)。

## 规则归属

固定 execution-apis 与显式勘误组成唯一有效 schema，同一 IR 生成 ethapi 与 response。输入接受域与规范输出策略分开；方法层只增加协议防伪、跨字段、请求绑定和明确的项目准入规则。特定出口的转换范围不能自动成为通用 wire 限制。详见 [生成合同](wire-codegen.md)。

| 范围 | schema 之外的规则与归属 | 当前决定 |
| --- | --- | --- |
| FeeHistory ratio | 原方法层 float64 往返门是历史表示限制 | 删除；生成层精确十进制与精确 [0,1] 范围是唯一数字准入标准。0.30000000000000001 合法；1.00000000000000001 非法 |
| FeeHistory 输出 | 原方法层固定小数与空数组省略 | 采用 CanonicalNumber 的科学指数 [-6,20] 固定表示规则；1e-7 保持科学记数。合法显式空 reward/blobGasUsedRatio 保留，缺失继续缺失；不改非法 null 或维度约束 |
| FeeHistory 关系 | base fee 长度比 ratio 多一、blob 维度、reward 行宽/行数、blockCount/percentiles 绑定 | ethobject 保留。请求 percentiles 的公开 float64 表示是另一个输入合同 |
| FeeHistory header 绑定 | 历史 bindFeeHistory 用 float64 比较 gasUsedRatio 与 header.gasUsed/gasLimit | 保留绝对容差 1e-12，改为精确十进制与精确有理数的闭区间比较，恰好等于容差时接受；gasLimit=0 时目标比值仍为零。极小指数按数位比较，不因 float64 下溢或指数展开收窄 schema。此项是 methods 的跨字段/header 承诺规则；先验证范围，再倒序逐 header 检查 base fee、gas ratio。reward 与下一块预测值不由此获得 header 证明 |
| Receipt 身份/完整性 | status/root 至少一项；status 0/1；mined logs 完整性；Bloom；非零 log hash 与父项绑定 | ethobject 保留。root/status 共存规则和零 log hash 容忍不变；普通 mined 准入仍拒绝顶层零 transaction/block hash |
| Receipt 类型 | EIP-2718 envelope 范围 | protected receipt 拒绝大于 0x7f；ethapi 的 HexByte schema 不因此改变。范围合法不代表已知类型、fork 激活、有效执行；承诺路径还须与同索引交易类型匹配 |
| Receipt 数值 | cumulativeGasUsed 的计算范围；transactionIndex/gasUsed/blobGasUsed、receipt 内 log 的 blockNumber/transactionIndex/logIndex/blockTimestamp 现有 uint64 域 | 提升为 receipt owner 的显式检查，所有受保护编码/准入与承诺入口共享，不再依赖 fromrpc 的额外物化。元数据限制属于项目合同，不将所有 QUANTITY 改为 uint64；独立 getLogs 不增加未声明限制 |
| Log | getLogs 必须是 log 数组，八项 mined 完整性，filter grammar 与 hash/height 绑定 | ethobject 保留；字段 schema 由生成层负责 |
| Block/header | header 自洽、声明 hash、完整交易顺序根/包含字段、withdrawals fork/root、uncles 根与计数 | 协议/关系归 ethobject；hash-only 与最小 reference 路径不承诺完整交易内容。MaxUncles、header/evidence 字节上限为项目资源合同 |
| Header/withdrawal 数值 | header 的 gasLimit/gasUsed/time/blobGasUsed/excessBlobGas/slotNumber、withdrawal index/validatorIndex/amount 的 uint64 转换 | 当前协议计算表示范围，保留；Number/Difficulty/BaseFee 仍用任意精度。不得凭 Go 字段类型新增全局 schema 勘误 |
| Transaction | 四项 pending/mined 上下文一致、签名载荷/hash、legacy chainId、parity/v、请求及包含字段绑定 | 协议/关系归对象 owner。nonce/gas/auth nonce 的 uint64、word 的 256 位及签名范围是当前计算约束；本次不扩成另一份 wire schema |
| AccessList | accessList 必须存在，error 不替代它 | 显式方法完整性规则；不额外排序/去重；生成层仍负责形态与规范表示 |
| Simulate | 两参数及生成请求 grammar、参考与 pending 策略 | 现有响应只检查 schema 和规范写出；不宣称执行防伪。本次不新增 block-count/timestamp 等未证明的规则 |
| 输出/External | 数组顺序、presence、独占字节；未知原值独立提取 | 不通过删除空值制造相等，不丢 External 完整未知值 |

本次无需新增官方 schema 勘误。FeeHistory 差异来自历史手写限制；receipt 类型属于协议语义；元数据宽度是项目合同。EIP-2718 范围依据见 [固定规范](../../internal/protocol/spec/eips/EIPS/eip-2718.md) 的 Receipts 条款。uint64 宽度不等于“RLP 只能编码 uint64”。

主要源码归属：FeeHistory 的 validateDimensions/PrepareResponseChecked 与 methods.bindFeeHistory/feeHistoryGasRatioMatches；receipt 的 validateView/validateReceiptNumbers；log 的 ValidateFields/responseBinding；block 的 AdmitBlockChecked/EncodeForRequestChecked；header.prepareChecked；transaction 的 prepareValueChecked/payloadFromValue/Candidate；methods.canonicalAccessList 与独立 accesslist.Encode；methods.canonicalSimulateV1。规范写出通过 response.CanonicalResult 与同源对象入口。完整 block 直接使用生成的 BlockFields 检查 body 字段存在性，标量形态由 CanonicalBlock 的完整 validator 统一负责；最小 header/reference 路径保留自身的字段提取。

## 阶段与信任

每份独立不可信输入各过一次完整 JSON 安全门，内部借用同一不可变 Value。依赖响应各有入口；合成 logs 必须独立证明全局字节数、深度、值数与 backing 保活预算，不能因为子输入合规就删除重验。

Owned 只消除可证明独占字节的复制，保留 value/evidence JSON 校验。Trusted 是另行证明的切片：私有字段不是线性所有权，须覆盖零值、复制、切片别名与失败回收；value 的可信性不证明 evidence。没有完成证明时保持严格路径。

Step 2T 已对 receipt、logs、hash-only block、FeeHistory、AccessList/Simulate 建立生成 writer 的 CanonicalDocument → NewCanonicalResultDocument 交接。凭证无任意字节构造入口，复制共享一次性消费状态；Take 后清除底层缓冲区引用。只有该入口免除 value 的 json.Valid，evidence 仍独立检查并复制，失败检查不消费凭证。普通 Owned、transaction、full-block、通用处理器及 block 的 null 快路径保持严格。

Step 4 的 typed/geth 出口去重验仍未实施。Decode*Admitted 接收普通字节，CanonicalResult 的交接不携带可供最终消费者使用的方法专属 schema 证明；出口因此保留完整校验，geth 适配的 map/Marshal/Unmarshal 仍待独立改造。不得仅凭 Admitted 命名、JSON 凭证或上游已经规范写出就跳过安全门。

普通 receipt Prepare 证明逐行形态、语义与请求绑定，不证明 receiptsRoot。bindReferenceReceipts 仅绑定区块身份；订阅内容路径经 VerifyBlockRows/VerifyBlockCommitment 才计算 receiptsRoot，必要的协议树与 data 解码属于后者。

错误阶段保持：receipt 批量先整份 JSON 安全、根形态、request，再逐行检查并绑定；logs 先全批 schema、全批 mined 完整性，再 filter grammar、行绑定。明确变更的接受域更新测试；其他差分须解释，不能把内存改造用作静默改变语义的理由。

## 验证与性能基线

官方原件/有效 schema 与独立 conformance 是形态 oracle；生成 CanonicalResult 与公开 typed 编码按全部官方成功结果对照。规则变化另用精确数字、空数组、type 0x7f/0x80/0xff、uint64 最大与溢出、零 hash、错误顺序用例验证。

内存替换使用统一标准后的源码身份作逐字节差分，不能要求已裁决改变的输入仍与旧版本一致。累计分配不等于峰值；HeapAlloc、GC live、RSS 采样不相加，实际完成来源数与早停事实必须保留。独立进程实测及统一审计前不调整 memory_plan 系数。
