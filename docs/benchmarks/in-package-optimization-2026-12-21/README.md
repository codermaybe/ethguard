# EthGuard 包内优化 P01–P11：结论与验收边界

**2026-12-21，P01–P11 已完成。** 11 项中，8 项修改生产代码，3 项保留原实现。最明确的局部收益是：单笔回执含 32 条日志时，处理耗时中位数从 983 µs 降到 466 µs；转换含 200 笔交易的区块时，每次累计少分配约 96 KB。公开 HTTP 调用没有足够证据支持同等幅度的提速。

本轮输入为 `26c8268ed8a7426115a341cfe78a0a15ab047cbf`，最终代码验收版本为 `238f654228d2a55c24206bda85cd0aafdb5b00e3`。结论仅适用于这次本地 Linux 定向验证，不沿用早期跨包验收结果，也不代表发布放行。

## 逐项决策

每项只处理同一责任内的重复工作。保留公开签名、请求接受域、单一约束失败的错误分类、来源与投票规则、依赖请求前提、资源上限、生命周期和返回值所有权。输入同时违反多个约束时，允许先报告任一真实错误；不能交付部分有效值。

| 编号与入口 | 采用的做法或保留理由 | 直接消费者与验证重点 | 生产提交 |
| --- | --- | --- | --- |
| P01 `feehistory.feeHistoryFields` | 保留。一次遍历对象成员，精确匹配六个官方名称，并非扫描整份文档六次。基准没有隔离出字段收集的独立成本。 | `eth_feeHistory` 对象、方法、门面、集成与三端点公开调用；请求窗口、reward、别名、精确小数及参考证据。 | 无 |
| P02 `receipt.PrepareBlockDocumentChecked` | 请求通过后，每批只形成一次目标 hash 或高度文本。每行仍完整检查，全部通过才编码。 | `eth_getBlockReceipts`、类型化接口与通用 `Call`；分别直接命中 hash、height，末行错不交付前缀。 | `a7509d1127` |
| P03 `receipt.validateView` | 完整 schema 检查后复用回执字段。原先四次读取同一日志的工作合为一次：字段、交易与区块绑定、数值范围、地址和 topic 的 Bloom 累加。 | 单笔、批量、同步回执及内容订阅；不解码无关的日志 data，不缓存整批行，保留与 geth 的独立 Bloom 对照。 | `3e20096854` |
| P04 `logBinding.checkFields` | 保留。过滤器边界已按请求解析；每行可能有不同的 hash 或高度，仍需正确处理转义和数值越界。 | hash 与范围两支分别覆盖 1/64 行、独立拒绝、原始 token、精确字段、整批失败和订阅来源证明。 | 无 |
| P05 `transaction.AdmitBlockConsensusBytes` | 用 `strconv.FormatUint` 和 `strconv.Itoa` 替代通用格式化。时间戳用带 `0x` 的十六进制；序号与已转换的十进制值比较，不改线上编码。 | 1/100 笔真实签名交易、完整块准入、方法及订阅；末笔时间戳和序号分别拒绝。保留链 ID、签名、哈希和副本检查。 | `49234fe460` |
| P06 `block.admitBlockCheckedCore` | 内部块哈希改为值。只删除已经由哈希构造、数组读取和逐项取款转换证明的后置判空，不删真实承诺检查。 | 完整块与仅头路径、交易根、取款分叉与根、同源叔块、限额、取消及订阅。12 个缺失、null 或空元素反例在两版均拒绝，未请求依赖或交付部分结果。 | `8acde08180` |
| P07 `response.collectExtensions` | 用 `slices.SortFunc` 逐级比较路径、长度、摘要、完整值字节和来源 Name、URL、ID。摘要相等不能替代字节相等。 | 零扩展、同值、异值、多来源和不合格来源；新增同长度且强制同摘要的异值用例，核对排序、分组及克隆隔离。 | `8f9faf4e06` |
| P08 `FrozenRequest.setParam` | 按最终槽数分别分配并复制语义表和线上字节表，写入目标槽后一起发布，省去先克隆再追加的扩容。 | 真实省略默认值的类型化接口与 `Call`、显式 `latest`、已有空槽、超预算；旧视图隔离、未改槽字节、原子性及回调次数不变。 | `d693a33664` |
| P09 `read.recordSlots` | 保留。静默记录器已提前返回，活跃记录器只追加实际尝试；无需为所有成员预分配或先扫描计数。 | 64 成员下区分静默和 0/1/3/64 次尝试。静默及活跃零尝试均为 0 B/op、0 allocs/op；零尝试仍交付应有事件。另验整轮事件、顺序、耗时及失败分类。 | 无 |
| P10 `sourcecapture.Capture.Record` | 在锁内先检查 Raw 与 Fields 合计是否已达 256 条，再计量元数据。不能把剩余字节为零当作所有记录均不可保留。 | 仅字节满、仅记录满、双耗尽、零字节记录、UTF-8 截断、独立计费、丢弃计数、并发快照和双来源真实交付。 | `be76672a6e` |
| P11 `ethadapter.ToGethBlock` | 交易通过字段、签名和哈希校验后，直接写入调用者报告，不再逐笔构造临时报告再合并。独立转换自持报告，sender 只验证。 | 五种交易、200 笔整块、末笔失败及公开 `BlockByHash`；保留遗漏项首次出现顺序、去重、失败前已完成的遗漏项、叔块及各根验证。 | `30dec93acf` |

表中提交是单项回退边界。回退时只反向撤销对应项，在当时的实际版本重跑该项及消费者验证。P03 的对照版本已含 P02，不能把两项收益重复计算。

## 怎样理解测量结果

环境为 Intel Core i5-8300H、Linux amd64、Go 1.26.12。设置 `GOMAXPROCS=2 GOGC=100 GOMEMLIMIT=off GOWORK=off`，Go 测试使用 `-buildvcs=false -p=1 -parallel=1`，基准另用 `-cpu=2 -benchmem`。正式对照串行运行，按 **A → B → B → A** 排列，每轮 `-count=2`，每版四份样本。A 是该项改前实现，B 只引入该项改动；同一行保持夹具、分支和调用次数一致。仅做现状调查的 P01、P04、P09 不构造 B 版。

下表为各项独立基准的中位数，`N` 为每份样本执行次数。`B/op` 是每次操作累计分配的字节数，不是峰值、驻留量或 RSS。偶数份样本的中位数可能带小数。各行工作量不同，不合计百分比，也不用对象耗时推算网络延迟。

| 场景 | N | ns/op，A → B | B/op，A → B | allocs/op，A → B |
| --- | ---: | ---: | ---: | ---: |
| P02，16 行回执，hash | 32 | 269480 → 269259.5 | 50816 → 47696 | 1765 → 1720 |
| P02，16 行回执，height | 32 | 277651 → 281708 | 46576 → 46336 | 1742 → 1727 |
| P03，单笔回执，32 条日志 | 60 | 983198 → 466121.5 | 71553 → 62194 | 3068 → 2191 |
| P03，8 笔回执，每笔 4 条日志 | 60 | 1076208 → 636297 | 95644 → 85279 | 3888 → 2920 |
| P05，100 笔交易包含校验 | 12 | 984652 → 924503.5 | 377584 → 377518 | 10480 → 10290 |
| P06，合法取款路径 | 32 | 68747 → 78501 | 15728 → 15696.5 | 381 → 380 |
| P07，5 来源，每源 32 个同值扩展 | 2500 | 134834 → 101151.5 | 18808 → 18688 | 6 → 3 |
| P08，省略默认参数 | 32 | 19587 → 14952.5 | 3808 → 3776 | 74 → 72 |
| P10，仅记录数已满 | 100000 | 30.175 → 21.96 | 0 → 0 | 0 → 0 |
| P11，200 笔交易的完整区块转换 | 32 | 1705802.5 → 1537461.5 | 408189.5 → 312074.5 | 9387.5 → 8586.5 |
| P11，200 笔中末笔哈希错误 | 32 | 1110981 → 1140323 | 395739.5 → 300171 | 9213.5 → 8417 |

### 收益、代价和反证

- **P02：以批量为目标。** 单行分配次数不变；空数组会多做一次格式化，hash 多 208 B、3 次分配，height 多 16 B、1 次分配。没有额外扫描数组或手写 JSON 判空来消除这项代价。逐行绑定不等于证明链上回执齐全。
- **P03：收益来自少读日志。** 32 条日志的单笔处理耗时范围从 910–1063 µs 降至 458–483 µs，批量从 1010–1370 µs 降至 619–664 µs。末行缺字段时，前面合法行已计算绑定与 Bloom，分配从 287 增至 303 次，约多 1281 B。单笔、批量、同步写入的公开调用耗时范围重叠。
- **P05–P08：不把中位数变化一律算作提速。** P05 的主要证据是少分配；P06 主要改善可读性，合法取款耗时范围 62.9–77.2 与 64.3–123.1 µs 重叠。P07 预提取后的收集成本不包含 JSON 解析和扩展提取。P08 只有省略参数时才能证明追加分支的收益，显式参数不是替代证据。
- **P10：收益只适用于记录满的分支。** 仅记录满时为 29.82–32.08 → 18.44–23.56 ns/op；仅字节满时两版重叠。独立快照中位数从 20.55 增至 24.94 µs，分配不变；该计时段不调用 `Record`，不能归因于这次检查前移。公开交付未观察到稳定提速。
- **P11：整块主要节省分配。** 整块转换耗时范围 1.464–1.776 与 1.470–1.566 ms 重叠。单笔 type 2 初测每份 256 次，耗时中位数 5147.5 → 6703.5 ns/op；另做每份 10000 次的独立对照，结果为 5944.5 → 5383.5 ns/op，两版均为 2016 B、54 次分配，未复现退化。两轮数据不合并。三端点公开请求不保证每次都有三票；另用双来源固定工作量，32 次调用逐份核对到 64 次业务请求。

## FeeHistory 的证据边界与未决问题

`Normalize` 生成独立比较键；`Encode` 生成规范对象；`ValidateForRequest` 做对象完整性及请求数量检查。生产 `processFeeHistory` 使用已通过 JSON 安全检查的视图，独立验证请求、窗口和 reward 宽度，再做对象维度及完整 schema 检查、生成规范结果。它没有先生成比较键再把键当业务值解码。单看相似的循环，不能认定这些责任可以互相替代。

P01 四组测试分别通过 39、1229、1、10 条（含子测试和种子），无跳过。三组基准命中七个叶子：对象 `Admission` 实际计时 `Normalize`，独立 `Encode` 与方法 `CanonicalProcessing` 各测 1/64 块；公开 `FeeHistory` 使用本地三端点、1 块、高度 16、一个百分位。方法基准不含参考网络路径。前五个旧准入顺序案例同时含多种错误，最后一个单独违反 `oldestBlock` 约束；拒绝、错误责任和无部分输出不能随首错文案一起删掉。

有选定参考时，范围必须结束于选定高度；同一来源沿父哈希逐头验证历史 base fee 和 gas 使用比例，比例按精确十进制误差不超过 `1e-12` 判断。头部不能证明 reward 或下一块预测值。pending 另走观察路径。

**独立未决问题，仅有静态证据。** 通用 `Call` 的 newest block 若为 JSON 数字，或为带前导零、总长 66 且数值仍能装入 `uint64` 的十六进制字符串，`internal/rpccall/methods/workload.go` 的 `requestQuantity` 与 `internal/rpccall/adjudication/reference.go` 的 `referenceValue` 可能给出不同结论。后者只识别字符串，并把长度 66 视作显式哈希。不能据此声称所有非 pending 输入都已验证父链。这两种输入未做专项运行验证，本轮未改变接受域或参考政策。

## 测量前提与最终验收

三处测量前提单独修复，不作为生产收益：

1. `a488443d7b`：合成参考头把未启用的可选字段写为 `null`。原 `FeeHistory` 基准在业务扇出前失败，生产校验明确拒绝 `blobGasUsed:null`。仅在夹具构造时省略未启用字段，保留严格校验，重新运行 P01 全部七条命令。
2. `946b6abfd6`：完整块夹具从同一份规范参考头构造，消除 `BlockByHash` 的同类失败。正式 A/B 均使用修复后的相同输入，原失败不是性能样本。
3. `7f4391c176`：两个回执聚合基准要求三来源支持，但原配置允许两票后停止。仅把基准的最低支持数固定为 3，保留三来源、输入和三支持断言。单笔及批量 1/16 行三个叶子各两份、每份 3 次均通过。生产投票和停止条件不变。

`238f654228` 只恢复被编辑 Go 文件原有的非执行权限。最终版本对 15 个修改过的 Go 文件执行 `gofmt -l`，无输出；对 15 个包定向回归，201 个顶层测试全部命中，含子测试 **821 通过、0 跳过、0 失败**。无临时覆盖文件的公开 `FeeHistory` 与 `BlockByHash` 基准各执行 2 次并通过，仅用于确认入口有效。

以下是从仓库根目录可独立重跑的代表性检查，非完整 821 条清单。按顺序运行，检查实际叶子名及退出状态；不要把空匹配算作通过。上表部分隔离基准使用临时 Go overlay，不是仓库常驻命令，这些检查不重建历史样本。

```sh
export GOMAXPROCS=2 GOGC=100 GOMEMLIMIT=off GOWORK=off
check() { go test -buildvcs=false -p=1 -parallel=1 -count=1 "$@"; }
check -v ./internal/ethobject/feehistory ./internal/ethobject/receipt
check -v -run '^TestFeeHistory' ./internal/rpccall/methods
check -v -run '^TestTypedFeeHistoryTransportFixture$' ./internal/verification/facade
check -v -run '^TestVerificationMethodScenarioFeeHistory$' ./internal/verification/integration
check -v -run '^TestExtensionsEqualLengthHashCollisionOrdersRawBytesAndSources$' ./internal/rpcschema/response
check -run '^$' -bench '^BenchmarkBlockReceiptsCanonicalAggregate$/^Receipts(1|16)$/^canonical$' -benchmem -cpu=2 -benchtime=3x ./internal/rpccall/read
check -run '^$' -bench '^BenchmarkToGethBlock$' -benchmem -cpu=2 -benchtime=32x ./ethadapter
ETHGUARD_MEMORYBENCH_FILTER='^Native/FeeHistory$' check -run '^$' -bench '^BenchmarkMemoryMethods$/^FeeHistory$' -benchmem -cpu=2 -benchtime=2x ./internal/verification/memorybench
ETHGUARD_MEMORYBENCH_FILTER='^Adapter/BlockByHash$' check -run '^$' -bench '^BenchmarkMemoryAdapter$/^BlockByHash$' -benchmem -cpu=2 -benchtime=2x ./internal/verification/memorybench
```

本轮未执行全仓测试、race、Windows、Anvil、外部真实 provider、长期稳定性或生产 RSS 测量。并发快照用例通过不等于 race 检测通过；本地多端点也不等于真实网络负载。
