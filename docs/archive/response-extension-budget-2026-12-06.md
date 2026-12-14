# 响应扩展工作集账本（历史设计）

本文保留 2026-12-06 的工作集预留公式供历史验收追溯。Workset 与 runtime 账本已退出生产路径；现行限制见 [内存保护合同](../design/client-memory-budget.md)。以下内容不作为当前实现要求。

### 5.3 同一账本覆盖全部同时存活数据

设接收上限为 R、来源数为 N。未知子树互不重叠，因此单源 V 不超过 R；这不包含路径、条目、桶及来源列表。

生成的具体形态须能提供保守的官方路径前缀界 A，数组索引宽度由统一结构上限限定。单源 E 不超过整文档值数或 R/4：每个未知成员至少消耗两个 key 引号、冒号和一个 value 字节。可用 P <= 3R + E*(A+1) 作为保守路径界，再由精确计量核对。不同未知成员的 key 原始拼写互不重叠；正常 UTF-8 的 Pointer 转义最多翻倍，非法 UTF-8 解码为 U+FFFD 最多三倍，JSON 转义解码不会超过这个界。这些边界必须有针对性测试，不能把路径字节界当作完整物理内存上界。

现有 Workset 必须覆盖：所有 N 个来源的候选暂存，原始响应与处理模型重叠，不同官方候选的规范正文，未知字段的值及元数据，去重分组和最终交付，以及实际需要的 capture/audit 隔离副本。不能只按去重后的最终结果预留，也不能让先到的败者占用共享输出额度而永久挤掉后来的赢家。

扩展处理不增加第二套账本。删除旧 full field diagnostics 的生产开关和专项公式后，新的受控形状与临时量仍归同一次调用的完整工作集。未知字段完整交付没有正常截断或省略分支。

扩展存储的大小与接收上限由 `ReceiveLimits` 与 `jsonsafe` 结构上限（`MaxValues=1<<20`、嵌套深度 32、每对象 4096 个 key）约束，生成层通过 `MaxResultPrefixBytes(indexDigits)` 提供官方路径前缀上界。

```text
perSource = 2P + 3T
          + E*(sizeof(extensionValue) + sizeof(extensionRef)
               + 2*sizeof(ExtensionField) + 2*sizeof(SourceRef))
          + sizeof(ExtensionSample)
total = N*perSource + 2*sizeof(ExtensionSet)
        + 2*MaxNestingDepth*sizeof(string)
```

暂存记录只含 Path/Value；排序引用只含来源索引、字段索引与摘要。平坦引用排序后先计数再精确分配输出及来源 backing，避免 map 桶和逐组切片。2P 覆盖保留路径及临时/快照路径；3T 覆盖原值、输出和首次隔离快照；两份字段/来源数组覆盖交付与快照。来源文本借用不可变配置。这是可审核的存储基数，native 仍应用既有外层 allowance，其他显式工作档位同样将基数纳入整次准入；原始响应/typed 模型等现有金额保持独立，不从中扣减。所有 sizeof 来自实际 owner 类型，不手填假想 Go 壳大小。

工作集额度仍是保守准入声明，不是精确 heap/RSS 上界。不得因累计分配下降就降低名义系数。多个来源提供不同大值时，输出本身的字节成本不可消除；官方大型 input、logs、交易数组也必须独立验收。
