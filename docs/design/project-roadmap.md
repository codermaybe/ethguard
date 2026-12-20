# 项目路线图与新会话入口

**当前结论（2026-12-20）。** `84584dd7a1` 的 S15 本地 Linux 组合验收完成，主控接受 P00。相对 `v0.0.1-beta.5` 的 API 比较报告了不兼容变化，不代表发布放行；各版本证据及未跑范围见[正式验收记录](../benchmarks/cross-package-2026-12-18/verification.json)。下一步按[已版本化的包内优化计划](../tmp/package-optimization-order-draft.md)开展 P01 FeeHistory 单方法基线与审查，尚未实施。没有 S16，未授权修改跨包执行流、限额、签名或生命周期。

**当前架构状态（架构收口重构已完成）。** 当前源码已完成并发与内存治理简化、有界接口收口、读取裁决引擎统一以及 `internal/client` 扁平化：
- 并发与内存治理：`internal/runtime/lanes.go` 提供 5 条静态并发信号量车道 `Limiter`（`LaneLight=64`、`LaneHeavy=8`、`LaneSync=32`、`LaneReceiptPoll=8`、`LaneSubFetch=4`）与 `subSem=16`；`internal/runtime/decode_gate.go` 提供 `decodeGate`（`min(max(GOMAXPROCS, 1), 2)` 槽位）；`internal/runtime/memory_status.go` 的 `MemorySnapshot` 提供 8 个实时字段；`Config.MaxMemoryBytes` 默认 0 使用默认槽位，正值按比例缩放 `heavySlots` 和 `maxSubs`（下限 1）；`defaultReceiveLimits` 按 `WorkloadSmall`/`WorkloadDynamic`/`WorkloadHeavy` 提供静态响应上限（64KiB / 1MiB / 8MiB）及 `MaxRequestBytes=2MiB`。
- 订阅内存控制：`internal/subscription/memory.go` 保留单订阅局部 `AtomicMemoryBudget`、`PayloadArena`/`PayloadLease`、`estimateTransferBytes` 与 `RetainedNodes`，经 `RuntimeHooks.OnBytesChanged` 同步至 `runtime.TrackSubscriptionBytes`。
- 统一读取裁决管线：`ReadPlan.Engine` 指定唯一的 `ReadEngine`，其 `Process`、`Evaluate`、`Judge` 使用统一的 `ProcessedSlot` 和 `SlotObservation`。`adjudication` 在 `Resolve` 中校验逐源判断并统一生成摘要和故障。规范正文可经 `SlotInterner` 在观察槽之间去重。
- 请求固化：`FrozenRequest` 对调用方参数一次有界编码，`ValidateRequest` 校验冻结的 `RequestView`。`PrepareParam` 只允许方法替换一个声明的参数槽，默认值和参考改写也按槽执行。最终快照同时供 wire 和 `Decision.Prepared` 使用。
- 单一有界接口：`read.ReferenceStage.Establish`、`runtime.ReferenceService.Establish`、`read.Aggregator.ExecutePlan` 都接收单次调用的 `ReceiveLimits`。
- Client 与 Runtime：公开业务操作经 `executeOperation` 绑定生命周期与 capture。Client 负责公开 typed 输入和投影，Runtime 负责装配、准入、读取编排、广播和同步回执轮询。依赖互锁覆盖 Runtime 到 Client 和公开 typed 模型的直接导入限制。

以下各节保留历史阶段记录（包括 R1–R9 内存预算阶段、2026-12-06 响应形态迁移与 2026-12-08 风险审计）以维持历史溯源语境。

**自顶向下有限风险审计及独立复核（2026-12-08，历史阶段）。** 开工保存为 `9be72115`，后续审计修复与本次补修仍在未提交工作树。默认82包处置登记为63包不改、14包功能修复、3包测试修正、2包注释修正；主控末轮137个不同顶层测试的通过集合已独立复算。该结论限于风险主链与具名边界，不是全仓逐行审计、最终全套测试或发布放行。独立复核另发现并修复 `nativesmoke` 在正常 JSON 转义下未清除 error.data 中完整端点凭据的问题；新回归涵盖多query参数、slash／unicode转义、嵌套值及对象key，普通整包、定向race、vet与固定lint通过。

包级报告及日志已在本机OMP对应会话的 `local/` 目录定位：21份owner报告和8份其他引用材料均存在，核心材料抽查有支持。撤回独立复核初稿因未查到OMP路径而作出的“材料缺失／需补交”判断；当前无需复制到仓库，跨工作区移交时再考虑一并导出。临时评估材料在 `docs/tmp/top-down-quality-2026-12-08/`，接续入口为 `docs/tmp/top-down-quality-reassessment-handoff-2026-12-08.md`。本次初步评估已收束；下文历史全仓通过保持原日期语境。两处既有block测试errcheck、拟发布身份的完整门禁、真实平台／provider／Anvil、长fuzz／soak、生产容量标定及完整oracle重建保留为独立后续，不据此重开本轮审计。

**响应形态迁移已完成实现与本地验收（2026-12-06）。** 唯一合同为[官方具体响应形态与原始附加字段](response-aggregation.md)，设计提交`1959b987`，实现基线`9896c8e1`。最终全仓普通、包内race和跨包race各12,293个通过事件、7个skip；默认/Anvil lint、vet/build、四资产新鲜度、隔离specsync、模块/依赖及Windows交叉检查通过。132个正式测量进程及66对输入/官方输出核对通过，完整证据见[本轮验收报告](../benchmarks/response-aggregation-2026-12-06/README.md)。本地保存，无推送或发布；下面历史阶段保留当时语境。

本文可直接用于重启对话：说明当前架构、验收状态和独立未决事项，不依赖旧聊天、`docs/tmp/`或`/tmp`材料。具体业务合同由末尾链接的正式文档维护。

**官方具体响应形态与原始未知字段优化（2026-12-06，已验收）。** 同一生成模型产出具体成功分支规则，来源输入严格校验，原始未知字段仅由实际最终支持来源贡献，完整交付归同一账本。合法单源Forwarded已接通；read清空resolver扩展后按资格重建；旧full Core字段投票、截断和响应兼容修复退出。独立验收发现并修复revert解码回归与typed嵌套重复验证。5 MiB区块三源公开调用CPU/累计分配中位数降低65.00%/34.87%，typed区块累计分配降低23.02%；部分opaque分配及overlap内存观测仍回升，采样不证明统一峰值改善。首轮跨包超时及补验保留，最终新冻结树全仓跨包race完整通过。生产额度标定、真实Windows pipe/live provider/Anvil、长fuzz、独立transport负向fixture缺口及发布继续单列。

**内存保护后的五包职责整理与质量复核已完成（2026-12-05）。** 先核对14项关键资源不变量及实际断言，再按职责归并 runtime、adjudication、subscription、rpc、codec；生产文件117→74，1,226个顶层声明token和包级导入集合与 `cd173ee2` 一致，包边界、公开签名、金额公式与生命周期保持。两名执行者互相审查，主控独立验收；发现并增强 Decision.Clone 的三处底层字节隔离断言，三种故障均被旧测试漏过、被新断言捕获，生产实现原本正确。

本地提交：`c592d130`（runtime/rpc/codec）、`cc95963b`（adjudication/subscription）、`ff4716b1`（Clone断言）。本轮全仓普通与两轮coverage race各65个测试包、12,834个通过事件、6个skip、0失败；包内/跨包覆盖率75.5%/84.0%。Verification乱序race×2、默认/anvil lint、vet/build、生成/模块/依赖边界及Windows交叉检查通过；15场景/18独立进程、241操作全部符合场景预期。完整命令、真实拒绝、早期失败及输入身份见 [本轮结构与质量验收](../benchmarks/structure-quality-2026-12-05/README.md)，职责入口见 [代码库拓扑](codebase-topology.md)。这是本轮的新证据；下文R9c保留历史语境。生产标定、Sync进程峰值、真实Windows pipe/live provider/Anvil、长fuzz和发布仍独立，订阅六流×三源同步突发entry拒绝仍保留。

**R9c 与本轮 R4–R9 已完成本地验收（2026-12-05）。** 17项 adapter 真实链测试已迁入常规公开 Open/Status 测试，临时 overlay 桥移除。15场景/18独立进程最终矩阵全部通过，共241操作，成功/冲突/拒绝/取消分别统计；同步六流×三源突发的入口拒绝作为真实边界保留。全仓普通、包内与跨包 coverage 的全仓 race、Verification 乱序race×2、lint默认/anvil、vet/build、生成/模块/架构、Windows交叉build/vet及发布配置检查通过；具体计数、命令、coverage、原始失败与平台限制见 [R9c 实测与最终验收](../benchmarks/memory-budget-2026-12-04/README.md)。生产系数标定、真实Windows pipe/live provider/Anvil、长fuzz和发布仍独立。

**R9b 已独立验收（2026-12-04，历史切片）。** 公开 `MaxMemoryBytes`/严格 YAML、正值构造前置检查、同账本 `Status().Memory`、普通 native/adapter/Sync/三订阅及 HTTP/WSS/IPC 真实生命周期接线完成。零值只观察，正值使用既有受控能力；固定 B/E 与实际仍活跃的 A/R/E 分别呈现。新增35项顶层测试；九包定向、十五包整包、九包定向 race 与 root 真实 adapter overlay 整包 race 全通过，后者5.982s。1105份 Go/module/fixture/overlay 输入 SHA256 `b1afd3a60e3df4f2dc4a1f4c8c8e90da605a3b16eb5de542fe18d95309820a6e` 无漂移。首轮仅修新 WS 握手取消测试的错误预期，并加旧无观察构造对照，保原单源转发分类。该切片后续 R9c 已完成，见本文开头；本段保留当时验收范围，未宣称生产峰值标定或新版本发布。

**历史接续记录（2026-12-04）。** 用户已授权继续推进 R4–R9，按组验收；下述“在 R3 停止”是上一轮边界。起点 `c838bb88` 的 980 份 Go/模块输入已与 R3 最终快照逐文件核对一致。主控规划/验收，两名执行者在互斥文件范围工作，唯一 Go 测试令牌在主控。R4a/R4b 均已通过独立验收，R4 完成内部显式策略范围；R5 内部总量/常驻能力及 R6 双工/三类订阅亦已验收；R7 证据、交付及完整 Core 诊断已验收，继续 R8–R9。各组只有通过独立验收才更新为完成。

**R8c2 三类订阅适配（2026-12-04，已验收）。** Head/Logs/Receipts 的 bridge256MiB R、完整 setup A、From input 转交及 local D 均接同 Client owner；coordinator 等 setup 真退出才启动三 worker，native R 成功先退 entry，退出清图/退 whole R 后才关闭 Done。ordinary 保留原能力与转换额度；Head 可选目的 Process 保 FIFO/Close join，源与目的双持有至投影完成。

新增35个顶层测试（adapter9、根真实链8、runtime7、client7、Head4）。四包定向普通、十包受影响整包、真实链普通及四包定向race全部通过；overlay根整包race5.988s通过，含既有c1与新增c2。最终1079份输入无漂移，SHA256 fab0a29cacb15ff3a9b4b65e089be2187f7696de6307b346c393db67ec30871d。验收期仅窄修测试：synctest锁等待握手、baseline新增壳精确期望、reorg已知共同祖先及异步来源订阅关闭夹具。关闭用例证明来源eth_subscribe控制注册受阻时的Close，不冒称同步native setup回滚。R8完成内部显式策略范围，继续R9公开配置、零值观测、实测与最终全仓门禁；本片未宣称全仓race或生产峰值标定。

**R4a 入口与 owner 元数据（2026-12-04，已验收）。** 同一凭证先持有限 entry，再挂 owner，最后等待整次 bytes；entry-only 不能检查输入、借 D 或读取。等待失败仍由实际根在 context/owner 回调清理后释放；BeginCall 直接入口串联同一实现并在失败/panic 清理。总 deadline、排队 caller/owner 先因、普通模式与 Close 不 join/不退款保持。新增 9 个顶层行为测试通过；runtime/client 整包普通 1.890s/2.544s，定向 race 2.779s/2.891s。隔离 overlay 仅替换回旧 execution.go，新 owner 上限用例准确失败（20 个并发登记，零入口约束），当前实现通过。982 份输入验收后无漂移；未重跑全仓，不将 R4a 当作调度/总量完成。

**R4b 公平调度（2026-12-04，已验收）。** 完整金额决定 small/ordinary 类别；同一账本保留有限的两类入口和队列、类内 FIFO、small 字节余量。普通排队后停止新增 small 借用共享容量，旧借用实际退出后普通继续前进；不可能装入类别容量的请求立即资源拒绝。四项 Fast 参数仅供内部显式实验，无生产默认。新增 10 项独立行为测试及构造校验覆盖持续 small、类间隔离、取消/期限/Close、来源数改变分类、MaxUint64 与真实 HTTP 零额外网络。runtime/client 定向普通 0.157s/0.213s、整包普通 2.011s/2.587s，R4 entry/fairness 定向 race 2.489s/3.292s 全通过；984 份输入验收后无漂移。R4 完成不代表 B/E/R、双工或公开总预算完成。

**R5 总量与常驻归属能力（2026-12-04，内部实现已验收）。** 唯一 CapacityBytes 总额按 B+E+A+R 约束，B/E 构造期扣除、未用 E 不借业务；根完整准入后最多一次非阻塞留证，随根退出归还。有限常驻 owner 非阻塞新增/Resize，同锁保活动调用、fast 余量、基本调用和全部 owner 最大单轮需求；Resize 不能降 maxRound，只有释放 owner 才能降低全局需求。动态容量变更唤醒等待，已经无法装入的队首资源退出，后继继续。Close 不代还任何活动 owner。构造检验显式 B 的已知结构/拓扑/名额下限；额外 runtime/allocator/control backing allowance 与生产标定仍待，不能把结构下限当完整堆估算。

A 的 3 项构造/下限测试和 B 的 14 项独立行为测试通过，包含全局最大单轮反例、fast/活动根保护、并发与整数边界、真实 HTTP 零额外网络及满 E 不改业务。runtime/client 定向普通 0.160s/0.192s、整包普通 1.905s/2.617s、R5 加 R4 fairness 定向 race 2.512s/2.672s；989 份输入验收前后无漂移。真实连接/订阅消费者归 R6，capture 成功接线归 R7，完整生产参数与公开门禁归 R9/V2。

**R6a/b 双工调用和连接归属（2026-12-04，已验收）。** 显式完整 Duplex 策略接通 WSS/IPC bounded unary/identity；四类 cap 在根入场/拨号前检查连接 ceiling。Build 先取得固定双工 fleet 的全部 R，失败零网络并退还已获额度。Source 的唯一 retiring 屏障等旧 reader Done 后才重拨；关闭时有限 reaper 等晚到 dial 和实际 reader 清理，不提前退 R，也不 join 普通根。

streamrpc 同锁决定 pending 取消/提交，本地超限只拒该调用，连接超限保留 typed wire_limit 并扇出；交付底层容量等于长度，必要时只紧缩一次。WSS 首 header 字节起计完整消息期限，续片/control 不刷新，IPC 首非空白对象字节起计，空闲不计时。Done 等 reader、首次 abort/Close fanout 与读缓冲清理完成；晚到订阅清理不重建已清容器。物理组装下限按三个实际容量计算，已用 512+1+3583 字节分片反例排除错误 2L 估计；3L 加 pending/结构仍不包含全部 demux/allocator 开销，不能当生产堆界。

新增 31 个顶层测试，7 包定向普通、11 包整包普通及 7 包定向 race 全通过，999 份 Go/模块输入无漂移。真实 WSS/IPC Client 验证 ChainID、local cap 健康 0/0、无重试/重拨及实际退出归零。R6 整组尚未完成，订阅 Head/Logs/Receipts 的 A/R/D、控制清理与交付生命周期继续分片接入。

**R6c1 Head 与订阅资源接缝（2026-12-04，已验收）。** 建流的有限 entry 先于状态/桥接/来源快照，常驻取得后在 producer 启动前归还；Head 通知、恢复与 setup 共用 Client A/D，退订用已有有界 R 控制区。队列原因在账本锁内按生命周期/父恢复/请求/资源提交，晚取消不改写已提交资源失败；主动关闭仍为正常关闭。全局流 R 等 producer 实际退出且局部 FIFO/终态/外移审计持有清零。typed Appended 壳在发布前计额，源所有权内完成投影，恰好满额的 FIFO 仍能排空。

26 个新增顶层测试通过；五包定向普通全部通过。受影响整包 subscription/pool/runtime/client/transport/ethadapter 通过，架构检查发现 streamrpc 直接 JSON 安全依赖后，经 rpcwire 的单一常量来源修正，transport 与 verification 整包补验通过。五包新增与既有转移/关闭合同定向 race 全通过（1.056s/1.051s/3.316s/3.605s/1.027s）。最终 1009 份 Go/模块输入无漂移。首轮两个新夹具错误已修复；没有重跑最终树单次全仓，也没有峰值声明。R6c2 继续 Logs/Receipts 的组合建流与内容轮次归属。

**R6c2 Logs/Receipts 内容轮次（2026-12-04，已验收）。** 同一 setup entry 取得 A/D 后检查和编译原始 filter，再取得 Head+内容的组合 R；两份局部预算实际退休且清零后才退全局 owner。Header、fetch、resolve 由唯一 checked 公式声明，原保守 256×/64× 金额保留。Logs 两轮间先将交易产物交 R、退 A；Receipts 候选 R 与独立 resolve A 并存，获选 typed 结果复制前取得 R。D 不跨同源依赖网络。局部容量拒绝同锁提交取消原因，先取消不升级为 Resource，先 Resource 不被晚取消覆盖。

新增 18 个顶层测试，三包定向普通、16 包受影响整包（含 adapter 和架构互锁）及三包定向 race 全通过；race 用时 2.866s/2.832s/4.413s。真实 WSS/IPC×Logs/Receipts 均经过非空 block+receipt 证明，MaxCalls=1 可前进，组合容量或原输入不足零发网，关闭真实清理后归零。首轮暴露并修复 setup 空 parent 排队 panic，回滚夹具也已修正。1014 份 Go/模块输入验收前后无漂移。canonical 超限有直接单元检查，合法 presence/escaping 有实际 proof 用例；没有宣称证明所有规范化扩张界。uncle 依赖本片以 A/D 计数验证，真实 D=1 父子竞争沿 R3 证据，不声称新增该集成场景。R6 完成内部显式策略范围；继续 R7–R9，生产参数与峰值仍待 V2。

**R7a 可选证据与交付（2026-12-04，已验收）。** 完整 A 后单次非阻塞取得 E，确切 `sourcecapture.Capture` 绑定本根并显式传到 read/reference；E 不足保零留存及 Dropped/Truncated，业务额度和裁决不变。sourcecapture 唯一 checked 金额覆盖三代材料和固定 backing，额外分配/扫描 allowance 仍待标定。必要 Snapshot/capture 复制在原 A/E 和同一 D 下完成，再最终检查取消、publishOwned 转移所有权；已取消或 Close 的根仍完成独立事实交付后才退款。未知错误不在受控复制中触发任意回调，普通 Clone 保持原行为。

新增 27 个顶层测试，四包定向普通、七包受影响整包（含 adapter、架构、公开门面）及四包定向 race 全通过；race 用时1.027s/1.146s/2.704s/2.647s。HTTP/WSS/IPC×off/funded/zero/full 保业务与完整 A，D=1 初始参考/祖先/业务依赖和取消尾部均覆盖。首轮唯一失败为新 standalone anchor 夹具错误使用 Forwarded，已改两源 Majority 且保严格保证断言。1022份Go/module输入验收前后无漂移。取消测试证明阶段次序及等待真实D时持额，不宣称精确打断同步memcpy。R7b完整Core诊断和R8其余入口继续；未进行本片单次全仓、全仓race或峰值验收。

**R7b 完整 Core 诊断（2026-12-04，已验收）。** 内部 full 开关与各档五项限制一致校验，唯一诊断金额进入最初完整 A、fast 分类及最大单轮。重复/中间路径、叶子/value/source-reference 在分配前检查，最终 Core 在 projector 前检查。运行期本地耗尽返回 Unknown/ResourceLimit，保 N/Q、Prepared、Reference 及真实来源与健康；reference 投影失败仅撤销顶层投票关系。原聚合器仍唯一，默认有限扩展行为保留。

新增 29 个顶层测试；四包定向普通、九包受影响整包（含 adapter、架构、公开门面）及四包定向 race 全通过，race 用时 1.173s/1.035s/2.344s/2.865s。深度 2 长公共路径放大、各项 exact/不足、整数边界、真实根额外 A 与 fast 分类、D=1、capture/E 及 projector 提前返回均覆盖。首轮只修正新测试对既有 Recorder failed 状态的错误期待。1027 份 Go/module 输入验收前后无漂移。R7 完成内部范围，继续 R8/R9；实验 allowance、真实峰值/RSS 及生产参数仍待标定，本片不宣称全仓验收。

**R8a 泛型 Call、独立 Anchor 与 Raw Sample（2026-12-04，已验收）。** 三类入口使用显式、不可跨种类消费的根凭证。Generic 按注册计划取三档完整 A，沿非 strict 聚合；Anchor 取完整 Small，复用有界 stage 并保 StandaloneAnchor 强保证。Sample 取完整 Heavy，入口前以唯一 checked 下限筛查声明；方法与参数共享请求字节界，Freeze 与完整 Response.Clone 归同 A/D，不绑定 capture 或申请 E，保原 Collect 资格、顺序和取消后的部分观察。

新增 37 个顶层测试；三包定向、九包整包（含 pool、诊断工具、adapter、架构、公开门面）及三包定向 race 全通过，race 用时 1.275s/2.685s/3.206s。HTTP/WSS/IPC、完整额 exact/不足、凭证隔离、真实 cap、D=1、capture/E 和实际退款均有覆盖；Sample latest-tip 沿既有 pool 测试及默认接线审计，没有新增受控根该场景。首轮仅修新 IPC fixture 的过长 socket 路径，生产未改。1035 份 Go/module 输入验收前后无漂移。继续 R8b 广播/Sync、R8c adapter 及 R9；此片不代表全入口或生产峰值验收。

**R8b1 单轮广播（2026-12-04，已验收）。** SendRawTransaction/SendTransaction 在完整 Heavy 后检查真实 raw、唯一复制并完成 hash/hex；唯一 checked 写下限不足在 entry 前拒绝。pool 双 cap 预检全固定成员，保完整广播和 Forwarded 本地拒绝不换源。用户 MarshalBinary 与错误 hook 在 D 外；发送后必要裁决/材料/交付使用原 A 和 WithoutCancel 同 D，最终取消保已形成写事实。资源矩阵保 Q/floor、候选和 Attempted，发前拒入交付 WriteUnknown。

新增 31 个顶层测试（A 16/B 15）；四包定向、八包整包（含 adapter、架构、公开门面）及四包定向 race 全通过，race 用时 1.215s/1.017s/2.570s/2.877s。真实 HTTP/WSS/IPC、完整额与请求 exact/不足、证据四模式、同步 Close、D 等待时取消及来源健康均有覆盖。首轮唯一失败为新 hooks 测试误要求静态 B/E 也退款，仅修断言；1042 份 Go/module 输入验收前后无漂移。受控 Sync 及 adapter 继续 R8b2/R8c，随后 R9；本片不宣称全仓、峰值/RSS 或生产标定完成。

**上一轮 Client 内存保护（2026-12-04，历史完成边界 R3）。** R1 来源资源矩阵、R2 native HTTP 读取扩围、R3 唯一 Client 共享处理槽均已验收。本轮最终冻结树全仓普通测试 64 包通过、14 包无测试，六包定向 race 全通过。按用户要求在 R3 停止，handoff 已更新，本次任务结束；R4–R9 未实施。当前仍是显式内部策略，公开 Config 没有预算字段、没有生产默认系数，峰值与发布标定未闭合。

本地身份重写只改变作者、提交者及继承的提交哈希，文件树与 bundle 一致；后续引用使用当前哈希，历史测量的原出处保留。导入前主分支有备份 `backup/master-before-bundle-20261203`，原 `repo.bundle` 保留为未跟踪输入，不提交。

| 检查点 | 当前 Git | 原 bundle Git |
| --- | --- | --- |
| 对照基线 | `c07e32dd` | `3853cbe` |
| 私有内存账本 | `481e840d` | `6120e4b` |
| Step 1a 主体 | `67d1dc74` | `1d70489` |
| 请求快照共享 / HTTP reader | `a0583694` / `fc1c2f0a` | `48795a5` / `f4b459e` |
| 参考响应上限 | `051b0063` | `46ca410` |
| RPC 错误与 ID 分配 | `4aa39a23` | `358c0a8` |
| 接续生产快照 | `3be99dee` | `ce8c48b` |

**历史验证口径与尚存性能缺口。** 下述记录按切片保留；旧状态由本文开头及 R1–R9 表的当前结论取代。旧 capture 的时序回归已在 R1 确定性修复。 旧主机报告阶段全仓普通测试、修正后的 read 整包复查、read/runtime/pool 定向 race 及后续 wire/reference 相关测试；这不等于全仓 race 或发布验收。新主机在同树 `3be99dee` 上运行 `go test -p 1 ./...`，集成用例 `TestResultCaptureMaterialIsInvocationScopedAndDefensive` 的固定 3 条材料断言失败；该用例定向 10 次有 5 次失败，合并前 `c07e32dd` 10 次通过。新的多数早停合同已有确定性模块用例，需在公开入口覆盖早停/完整观察和防御性复制，而非只放宽数量断言。[Step 1a 对照](../benchmarks/memory-budget-2026-12-03/step1a-results.md)只有单次累计分配，尚无约定的同 fixture 峰值证据及 Decode 回归门禁。当时基准脚本硬编码当前 Git 不可解析的 `3853cbe`；R9c 已补充两历史身份映射并核对真实 mapped archive，原对象缺失仍明确记为未独立验证历史树相等。历史测量不改写为新观察。

**简化路线已批准（2026-12-03）。** [目标合同 v5.0](client-memory-budget.md) 取代六个固定账户和逐源缩账要求：全传输硬限长、少数处理档位及请求事实、准备前整次调用预留、Client 共享重处理槽、清理后整体释放。P/Recv/Decode/Dep/R 保留为审计清单，不要求逐方法精确字节公式。现行 MaxMemoryBytes 是受控工作集准入额度，不是所有 Go 存活对象或 RSS 的精确硬上界。自定义 MarshalJSON 自身行为/原始产物归调用方代码边界，库内后续可控复制仍受约束；不禁止 marshaler、不要求预序列化或 Release。现行零值仅观测、正值启用准入；有限非零默认总额与生产标定仍独立。

两名执行者已完成入口/方法族的分配与所有权盘点，长期结论归入合同 §3.4；**盘点完成不代表档位已标定或调用已受控**。Address/Hash 在序列化前检查长度、超长诊断有界，保存为 `48b331bc`，client 定向与公开 facade 测试通过。wire error 的精确键 span 提取、独立 data 和畸形诊断限长，保存为 `83efaf28`，rpcwire 整包、10 秒差分 fuzz（224,050 次）通过；三次 1 MiB 未知字段提取微基准未见明显 CPU 回退。这些是局部证据，本批未运行全仓/race，不能证明完整调用峰值。

**前置两片已验收并本地提交。** v5.0 正式设计保存为 `004cdaff`。A2 `9654295f` 收口 Response 压缩表示，复用 SourceSummary/AnswerSummary，使已丢正文的事实不再伪装成完整 Response；原始/custom resolver 保留完整响应校验，摘要保留错误能力和 Exchange.Progress。B2 `0845a3b1` 修复 HTTP CallBounded 绕过较小 transport ceiling，local/wire 取较小者，相等归 local，保持独立非 2xx 诊断、健康中性及合法来源隔离。

B2 用旧 http.go 的隔离 overlay 准确复现绕过，再通过 HTTP 整包和 pool 限长定向测试。A2 通过 rpc/adjudication/read/runtime/methods/broadcast/rpcsample 普通测试、read 成员/早停/取消定向 race、facade typed/revert/取消定向测试及 pool 整包；最终 939 份 Go/模块输入 SHA-256 为 `c8c8e0fd0a3f25b72480c8500d25fb5891b434156a08e8c9f5578aa1c15f060a`，追加验证前后无漂移。上述范围不等于全仓/race、峰值压力或根准入验收，未重跑无影响套件。

**账本简化与身份探测前置片已验收。** A3a `f9ecc632` 原位删除六账户、准备升级、参考子租约与逐源 Shrink，只保留 `AcquireCall(ctx, bytes) → Release()`：有限入口/等待项、FIFO、队列自身期限、取消优先和 Close 唤醒；Close 不退款仍在工作的根。15 个账本行为测试普通及 race 均通过。B3a `69f02d77` 增加独立有界身份探测和 dialer 能力声明，pool 在拨号前检查全部固定成员，实例在探测前再次核对；身份探测本地超限零业务发送、零重试、健康 0/0。HTTP 与 pool 整包普通、本片 pool 定向 race 均通过，52 份相关源码指纹无漂移。旧仅 ResponseLimit 路径仍走普通探测，但实际缺失 BoundedCaller 时现返回独立能力错误，不再误报内存耗尽。上述前置能力由下述根接线消费，不单独代表完整资源结果矩阵或公开配置。

**内部根接线 A3b/B3b 已联合验收并保存为 `64e8a9b3`。** 范围为 native ChainID、默认有界诊断、HTTP、无参考/业务依赖。方法声明 Workload，runtime 推导显式内部策略的 `FixedBytes + N × PerMemberBytes` 并发放单次、单所有者的凭证；client 的唯一 executeOperation 在操作体准备前取得整次预留，经过 typed 转换、最终取消检查、finish 和 context 清理后整体归还。read 只消费两个接收上限，不接触账本。expectedChainID 非零时首次身份探测与业务票独立；多源 canonical 和单源 Forwarded 均经真实 HTTP 入口验收。WithResult/WithSourceEvidence、泛型调用、未声明方法、Sample、订阅及写入在实验模式发网前拒绝；WithResult 拒绝仍发布完成状态。策略仅经私有构造显式注入，公开 Config 没有新增字段或默认额度。

本片 rpc/adjudication/methods/read/runtime/client/rpcsample 整包普通测试及 facade 8 项定向回归通过；runtime `^TestCallMemory`、client `^(TestClientCallMemory|TestOperationOrdinaryMarshalerCanCloseSynchronously)`、read `^TestReceiveLimits` 定向 race 通过。全部使用单一测试令牌、`GOMAXPROCS=2`、`-p=1`、`-parallel=1`、`-count=1`。949 份 Go/模块输入逐文件与测试快照一致；按排序后的 `path + NUL + 原始字节 + NUL` 聚合 SHA-256 为 `4d192c8355bc519e1075513fc0861619fb031dc0033826c21e92e13795bd9094`。未重跑全仓或未受影响套件，不宣称全仓 race、峰值标定或发布验收。

**B4a/A4 单维来源资源矩阵已验收，保存于 `10a28a7b`（2026-12-04）。** Strict/raw、canonical 终局与纯 Evaluate 共用资源敏感判定：Majority 稳定结果保持交付，Unanimity 已知分裂保持冲突，本地未知仍可改变结论时返回 Unknown/nil Value/ReasonResourceLimit，并保留原 BodyLimitError。空候选 local 不再被 AllSourcesDown 吞掉。direct/no-options 仍按全部有效回答一致、Required=1 的原合同处理，不套多数规则。无合法 Answer 的接收拒绝保持 Unusable/Absent，不伪造 InterpretationExcluded；资源查询从真实来源事实即时派生，排除 HTTP 故障、能力错误、早停取消、调用取消和内部失败。pool 独立保持健康/重试职责，不依赖 adjudication。未新增早停状态或公开 API。

主控串行验收：adjudication/pool/read/methods 整包普通通过；runtime/client 新增 `^TestRuntimeResourceResult` / `^TestClientResourceResult` 通过；五包新增资源用例定向 race 全部通过。真实 HTTP 用例覆盖 Majority/Unanimity、N1 local/wire 对照、原始错误能力、固定 N/Q/候选、代表资格、最终取消和实际根释放；local 健康 0/0 且零重试，普通 HTTP503 保持三轮尝试及三次失败记录。初次端到端测试发现 URL 字段误调用及把普通503当零重试的草稿错误，仅修正两份测试后复验通过。pool/read 首次沙箱执行因本地监听 EPERM 退出，允许 loopback 后整包通过。955 份 Go/模块输入最终逐文件核对无漂移；日志与指纹留在忽略的 docs/tmp。没有全仓普通/race、峰值压力或发布验收。

**B4b eth_call 双维资源保护已验收，保存于 `10a28a7b`（2026-12-04）。** raw/saved/Evaluate 继续共用 execution/data 内核，并与 Strict 共用真实资源事实与结论稳定性判断。先处理 execution 的内部失败、已确定冲突和资源未知，再检查 data；execution 已成立但 local 可使具体 data 达到原冻结 Q 时，整项 Unknown/nil/ReasonResourceLimit，保留 execution 和 data 的已知维度事实。已有多数 Q 票 data 保持交付，missing/null 不补票，空 DATA 是具体票；data 分裂仍按原规则省略。代表只来自真实材料，前序仍在途须等，终态 local 不制造代表。资源拒绝前不复制交付正文；普通无 local 的空候选/身份错误 Required 及 direct/Forwarded 原语义保留。没有扩大 eth_call 根 gate 或有界 HTTP 工作集能力。

adjudication/read/methods 整包普通通过；runtime/client 既有资源用例及 integration 两项 capture 定向通过。adjudication/read/runtime/client/integration 的本片资源与 capture 定向 race 全部通过。958 份 Go/模块输入验收前后无漂移。本轮相对 B4a 改动六个文件：B 修改 call_revert.go 与私有资源内核、新增两份测试；A 修改 integration 的旧 capture 用例、新增早停隔离测试。旧 capture 固定三材料回归已确定性修复：Median 全轮严格三份材料；ChainID 全业务屏障与后序真实取消严格两份成功材料，连续两轮检查调用隔离和防御复制。无生产 capture 接线变更。没有全仓普通/race、峰值压力或发布验收。

**B4c / R1 策略矩阵已切片验收，保存于 `da3da97c`（2026-12-04）。** Median 使用真实 local 未知造成的 lower-median 区间；只有两端同值才 Selected，先排除 K<=L 避免负数除法截断。Local/raw pending/canonical pending 在首个可用来源前遇 local 即返回资源错误，选后 local 不反向影响，不增加后序 raw 处理。原始协议错误不因包装 Memory/Internal sentinel 被提升为本地失败；canonical pending 保留全配对检查并优先已存内部失败。输出代表只取真实材料。内部根 gate 未扩，R2 的工作集/形状与限额接线仍待完成，R1 通过不能替代完整 §5.2 / HTTP 里程碑。

B4c 新增两包普通和三包定向 race 均通过。已补一次全仓普通覆盖：初轮只有 block 旧基准 Retain 签名编译错误与 facade 旧早停材料断言失败，其余包通过；分别做单调用签名迁移和确定性首序异议测试修复后，block/facade 整包补验通过。未放宽三材料断言，未改变基准逻辑。此为初轮加受影响包补验，不冒称最终树单次整仓重跑或全仓 race。960 份 Go/模块输入仅上述两份测试在初轮后有明确变化，最终快照在补验后冻结。

**R2a 参考/依赖限额能力已切片验收，保存于 `643d075d`（2026-12-04）。** read.ReceiveLimits 统一业务/身份/参考/依赖 cap 和 custom Read 累计响应上限；参考阶段逐调用复制配置，初始头、RangeEnd 与 parent 传播同一父限额，未改共享实例。pool 完整双 cap 同源入口保留旧入口兼容，library custom Read 按每源 remaining 在回包交给方法拼接前扣额，单次取 dependency 与剩余额度较小值；准备前核对参考能力，失败保留真实 Reference/Prepared/原因。初始全 local 不降为 AllSourcesDown，真正阻塞的 parent local 不伪装路径冲突；另一 supplier 已补齐 parent 的局部失败只保诊断，不影响已知关系。没有扩大 root gate。

R2a 新增三包定向普通通过（pool0.005s/read0.046s/runtime0.173s），三包整包通过（7.817s/4.715s/1.800s），同范围新增定向 race 通过（1.019s/1.061s/1.201s）；963 份输入前后无漂移。参考/依赖能力完成不代表方法工作集、native 准入或 HTTP 扩围完成。

**R2b / 组2 native HTTP 读取扩围已切片验收，保存于 `af50a66e`（2026-12-04）。** 27 注册 read 声明三档；26 个有 native 入口的方法已从原 typed 参数前门贯通唯一根凭证、参考/业务/依赖 caps、处理和 typed 交付，net_listening 仅内部计划能力。Small/Dynamic/Heavy 全部由显式内部 Workset 提供最大支持形状及 Fixed+N×PerMember 金额，无生产默认或标定声明。当前已删除旧 Quantity 配置及专用工作形态；ChainID 使用完整 Small，并在方法文件内持有无参数、无 reference／依赖的规则。配置缺档前置 unsupported，已配置但容量不够的档位按资源拒绝。

nativeRead 在唯一 executeOperation 内先 Acquire 最大档，再有界检查原 typed 参数和 TxSender 辅助输入，随后才允许 toCallArg/生成型 Marshal/大整数/交易转换；不通过 ctx 偷传凭证。method-owned facts 对 fee count×percentile、fullTx、logs span 等做 checked 约束，准备与冻结只复核不加款；同源实际依赖次数跨 custom Read/processor/Bind 共用原 memberSlot 计数，0 表示严格零。有界 Freeze 对用户 MarshalJSON/Text/IsZero 只调用一次，其原产物回库后先检查再转义/复制；library generated CallMsg/Simulate 则先检查原字段，不冒充用户边界。普通 nil-policy 流程保持，泛型 Call、独立 Anchor、capture 成功、adapter/写/订阅仍按 R7/R8 前置拒绝。此为内部显式策略的实现验收，不能当作已标定生产额度、RSS 上限或公开预算发布。

R2b adjudication/methods 整包通过；read/client 整包与 native HTTP family 成功/失败矩阵通过；runtime 普通 trace 夹具显式清除其未审计新增 hook 的 workload 声明后整包补验通过，生产 validator 未放宽。五包新增输入/三档/native 定向 race 通过。973 份输入记录了最后 tag/IsZero 标准 JSON 差分修正与该 trace 夹具迁移，最终树冻结。R3 完成后再做本次最终全仓普通覆盖。

**R3 唯一 Client 共享 D 已通过上一轮最终验收（2026-12-04）。** runtime 构造一个显式 `ProcessingSlots > 0` 的 gate，read 每段 ProcessingScope、逐调用参考 stage、native 输入转换和 typed 交付共用同一对象。纯处理在 D 内；网络、同源依赖、Recorder/Logger 和用户 MarshalJSON/Text/IsZero 回调在 D 外，返回后沿原 ctx 恢复。nil-policy 的 nil gate 不增加取消检查。scope Close 终态不可复活，release 幂等；D 不释放调用字节预留，Close 不 join 普通根。

新增测试覆盖 D=1/2、等待及获准后取消、真实 HTTP 多根并进、叔块/feeHistory/logs 同源依赖、opaque 回调再入、Recorder/Close 和 typed 最终取消。参考等待 D 取消保留已收集的 N/Q/来源/parent 诊断；已完成网络 attempt 的时限不冒充后续 D 等待时限。真实等待 D 的未处理 Result 用 pool 内部原因标记保持健康中性，普通方法主动取消沿既有传输健康，已 Validated/HTTP/RPC 事实不被取消覆盖。首轮全仓暴露的普通健康回归已精确修复，旧测试未放宽；read/pool/runtime 定向复验通过。最终冻结树 `go test -p=1 -parallel=1 -count=1 ./...`：64 包通过、14 包无测试，integration 78.535s；adjudication/methods/read/pool/runtime/client 六包定向 race 全通过。980 份 Go/模块输入验收后逐文件无漂移，排序 path+NUL+原字节+NUL 聚合 SHA-256 为 `d4545b5117a6b1e085ef9f695f1b7c73c93852d7b3ff89a16c0db74747f00b7b`。命令日志和逐文件指纹保存在忽略的 docs/tmp；本轮没有峰值、全仓 race 或发布验收声明。

**执行与接续。** 用户已授权主控规划、分派和验收，并发至多两名执行者；A 负责 runtime/client 及明确授权的集成测试，B 负责 adjudication/read/methods/pool/transport。本轮按互斥文件切片推进 R4–R9；唯一 Go 令牌在主控，源码冻结后串行验收。小切片可自行本地 Git 保存，不再逐片确认、不推送远端；repo.bundle 保持未跟踪输入。忽略的 docs/tmp 报告和 handoff 不进入 Git bundle，恢复时须另行携带。

关闭仍遵循现有公共完成范围：Client.Close 停准入、唤醒等待并关闭连接/订阅交付，不新增所有普通 operation 的同步 join。普通根由自己的 done 在 typed/finish 和实际清理结束后归还预留；Close 返回不能作为根已退出的证明。关闭归零验收先等待实际调用退出，另验 Close 返回而根尚未完成时预留仍持有。同步 Recorder/Logger 或用户 marshaler 内的 Close 不得因新增全根等待而形成自等。

| 顺序 | 交付与前置关系 | 接续状态 / 放行要求 |
| --- | --- | --- |
| 1 | 表示/HTTP 前置片；少数档位与形状/所有权审计 | A2/B2 已提交；档位仍未标定，不以 B/op 当峰值 |
| 2 | runtime 准入接 client 根生命周期及 native 读取 | ChainID 前置闭环及 R1/R2 native 扩围完成；系数与峰值标定待完成 |
| 3 | 参考实际限额装配、业务/Bind/叔块等接收限制 | R2a/R2b 完成 native HTTP 范围；双工、订阅和其余入口由 R6–R8 接通并验收 |
| 4 | §5.2 来源矩阵、Client 共享 D、早停与末位退出 | R1 矩阵完成；R3 D=1 父子进展及取消已验收，细节见上 |
| 5 | Step 1b 默认有界诊断 HTTP 工作集准入里程碑 | native HTTP 根/形状/限额/D 与公开 MaxMemoryBytes 已接通；R9c 完成最小峰值证据，生产标定仍独立 |
| 6 | Step 2 WSS/IPC 常驻接收、取消提交点、订阅归属 | 连接/调用最坏重叠预留，替代工作集与终态验收后才删旧 256×/64× |
| 7 | capture、完整诊断、Anchor、write/sync、Sample、adapter 全入口 | R7/R8 完成归属与进展验收，R9 已公开唯一字段与普通观测并完成本地最终门禁 |
| 8 | 重复峰值/短程压力/代表性负载及发布标定 | 分列准入用量、存活堆、HeapInuse、RSS、p95/拒绝率；不许固定比例猜默认 |

**本次执行边界。** 用户授权继续推进下表 R4–R9，按组验收；R3 停止要求仅属于上一轮。小切片由主控自主分派、验收和本地保存，无需逐片确认。

**R8b2 Sync 切片验收（2026-12-04）**：17 个 Go 文件新增 28 顶层测试，单 entry/fresh child、固定 maxA/FIFO/fast、广播前 R+最大轮与固定 receipt shape、轮间 A=0 保 E/R、HTTP/WSS/IPC cap/健康/实际退休、第三轮拒入保 LastAttempt3/LastObservation2、用户回调 Close、取消后 root R/D 交付均通过。两包定向、九包整包（含订阅/bridge、adapter、架构/facade）和 runtime/client 内存及证据定向 race 全部 PASS。1049 份 Go/module 输入前后无漂移，SHA256 449716abbb1fdc37a6e3d62d2e6748cd36c1f6e9be36fac69ee67f351aa1b13f。首轮仅新双工 fixture 将 ByNumber inclusion 误计为 ByHash，窄修精确请求参数/次数断言后重验，生产未改。未执行本片全仓或峰值/RSS标定；继续 R8c、R9。

**本轮完成与后续边界（2026-12-05）**：R1–R9 实现、本地最终门禁及最小独立进程实测已完成；真实消费者由R6–R8接通，R9提供公开配置和零值观测。V2 的长期性能/Decode回归、生产参数标定、跨平台真实负载与发布仍为独立事项，不用有限短测声称整个专题完成。

**R8c1 unary/Sync 适配切片验收（2026-12-04）**：新增30个顶层测试，覆盖同owner完整转换金额、单entry/精确view、前置失败不消费capture、五交易布局/原始shape、首轮一次编码、独立audit/E4、最终取消与同步observer Close。四包定向、相关九包整包及额外公开facade、显式overlay根真实HTTP/双工集成全部通过；四包定向race和overlay根整包race通过。最终1067项Go/module及overlay输入无漂移，SHA256 bb7e2d5295af619bff9c5395a5f77e825c0a496998dfec9252abe9b0431fd322。验收期间仅修新测试配置、精确架构/覆盖清单及夹具方法/退休断言；生产代码未因测试失败改动。WebSocket fixture使用ws端点，未新增TLS握手证据；IPC为本机Unix。overlay只接入私有实验策略，不替换生产执行。继续R8c2订阅桥与R9；未宣称全仓、峰值/RSS或生产标定完成。

| 工作包 | 当前状态与范围 |
| --- | --- |
| R1 资源裁决矩阵 | Strict/canonical、eth_call、Median/Local/pending 均已切片验收；真实入口扩围随 R2 完成 |
| R2 HTTP 读取扩围 | R2a/R2b 已完成内部 native 读取能力与逐类验收；系数/峰值与公开配置不在本组 |
| R3 共享重处理槽 | 已完成并验收：同一 Client gate、纯处理/同源依赖/用户回调边界、D=1 父子前进与 typed；最终全仓普通及定向 race 通过 |
| R4 准入与调度 | 已验收：entry 先于 owner 登记，完整金额分类，两类有限名额/队列、small 余量与普通防饥饿；参数仍待生产标定 |
| R5 总量与常驻归属 | B/E 静态扣额、结构下限、root E、有限常驻与全局最大单轮前进已验收，真实消费者及公开入口由R6–R9完成；生产allowance标定仍独立 |
| R6 双工与订阅 | 已验收内部显式策略：WSS/IPC 调用和连接 R、Head/Logs/Receipts 的 A/R/D、组合建流、跨轮/交付及实际退休；生产金额标定仍归后续 V2 |
| R7 证据和交付 | 已验收内部显式策略：根 E/`sourcecapture.Capture`、WithResult 成功、prepare→commit→publishOwned、取消尾部；完整 Core 五项声明与唯一额外 A、本地耗尽及投影限额 |
| R8 其余公开入口 | R8a Generic/Anchor/Sample、R8b1 单轮广播、R8b2 Sync 跨轮、R8c1 adapter unary/Sync及R8c2三类订阅bridge均已验收内部显式策略 |
| R9 公开配置及观测（历史阶段） | R9a/b/c 历史阶段记录；当前源码已收口为静态并发车道 `Limiter` + `decodeGate` 与实时 `MemorySnapshot`，详见文首“当前架构状态” |

**R9a 内核切片验收（2026-12-04）**：新增27项顶层测试，read/runtime定向、九包整包、read/runtime/client定向race及根overlay真实adapter链race全部通过。最后一项5.893s；1085份Go/module/overlay输入SHA256 `89e91d744d06fb167cf75c30a1e231d7c50b5b85a32632d52f16ded76f1f0d1d`，前后无漂移，格式和diff检查通过。观察模式不授受控能力，真实持有/溢出恢复、E不双计、合计峰值和等待拒绝分别验证。公开Open尚未激活，公式为候选声明，不是堆/RSS标定。用户选择先完成通用保护与观测，以实测确定参数，继续R9b/R9c。

专项验收 V1 的确定性回归和最终全仓普通/race门禁已通过。V2 已完成旧基准映射与 R9c 最小峰值/RSS/短压证据；长期 Decode/性能回归、生产参数标定及正式发布尚未完成。后续实测可据证据提出局部优化，不因本次有限矩阵下调保守参数。

**执行职责。** 主控仅规划、正式文档、验收和任务/测试排程；两名执行者在互不重叠范围实施。编译、测试与基准始终单任务串行，统一 `GOMAXPROCS=2`、`-p=1`、测试 `-parallel=1`；按稳定切片验证并提交，不重复已通过且未受影响的大套件。保持 12 个一级 internal 目录和现有 owner，无万能 manager、平行 V2 或重复长期状态。正式合同各归原主文档，执行分工、命令日志与草稿留在忽略的 `docs/tmp/`。该目录不会进入 bundle；恢复时先依据本路线图重建任务表，再检查工作区中尚未提交的改动，不能假定旧执行者仍存活。公开 Decision 派生切片改方法为独立延后工作。

**内部目录迁移（2026-12-02）** 当前工作树采用 12 个内部入口。查询读写、订阅和生成工具从[模块地图](codebase-topology.md)进入。按旧文件名查找实现可用[目录对照表](directory-layout-proposal.md)。以下验收数字分别属于各自注明的历史批次。

**接入平面验收（2026-11-28）：S0–S6 已通过本地及 PR #13 远端验收；Windows adapter、真实 named pipe 与 CodeQL 门禁已通过。** [统一接入、IPC 与 ethadapter 合同](access-plane-ipc-adapter.md)已完成统一单／多源构造、单源 moving-tag Reference、端点及配置推导、不可变订阅能力、共享 WSS／IPC 双工核、47 项精确 geth 签名、严格转换与审计、默认订阅策略及三类 channel 桥。固定成员不降级、Forwarded 诚实状态、原生撤回终止和共享 Close 完成屏障均有独立反例。实现及边界修复已以 `7fdda4b` 合入 master，保留阶段提交历史；当前准备 beta.4 的中英文 README 与发布文档，尚未发布。

最终冻结的 841 个 Go／模块／CI 与 lint 输入无漂移。全仓普通／race 各 59 个测试包、10,433 个测试及子测试通过事件，另 8 包无测试，零失败、零跳过测试；Verification race 两次乱序复验通过。原生及 Windows build／vet、Windows 测试交叉编译、Plan 9 fallback 构建、默认／anvil lint、anvil 编译、tidy、生成 Go／audit 一致、actionlint及格式／diff门禁通过；govulncheck 为零可达漏洞。具体复现命令及范围见[最终验收记录](access-plane-ipc-adapter.md#8-最终本地验收与剩余平台门禁2026-11-28)。

默认预算通过每块 240 笔交易／720 条日志、20 块原子重组和实际双请求并发，关闭后 Head／内容账本归零；测量是合成负载下的抽样保留额度，不是 RSS 或真实主网保证。验收期间发现并修复共享 typed FeeHistory 编码、streamrpc typed nil 清理、Head 主动关闭终态顺序及 Close 读锁范围回归；旧 fixture 随已冻结合同迁移。本轮没有新增 provider 采集、真实 Anvil 执行或正式发布。默认策略与桥接证据见[订阅合同](subscription-contract.md)，设计决定见 ADR 0076–0081。下文保留前序架构阶段记录，其“本轮”范围不替代本次验收。

**PR #13 复验：** 修复提交 `3fdb6b7` 的 CI run `46129611512` 全部必需检查通过，CodeQL 汇总成功。Windows job `140931942348` 的 adapter race 与独立真实 named pipe 步骤均成功，关闭首轮失败；完整经过见[复验与合并记录](access-plane-ipc-adapter.md#pr-13-复验通过与合入-master2026-11-28)。beta.4 发布绑定最终 master SHA，由维护者手动启动 release，另跑发布质量门禁、API diff、fuzz 与构建，全部通过后自动发布；不依赖 Environment 或第二人审批。

**同日独立终审追加修复：** 已用公开入口反例复现并修复 adapter 的 earliest `-5` 漏映射及 event／terminal 审计继承 setup 取消期限；预算首因三种确定性交错符合既有合同，Err 租约仅澄清缓冲发布移交点。仅两个 adapter 生产文件改变，补丁后主控 adapter 整包 race 208 个通过事件、零失败／跳过，lint／vet通过；独立回归先红后绿。上段全仓 10,433 事件属于补丁前完整基线，不冒充再次全仓执行；追加证据见[接入设计](access-plane-ipc-adapter.md#独立终审后的边界修复2026-11-28)。

**当前状态（2026-11-28）：ethapi 标准管线已完成实施、本地主控验收及 Gemini 外部终审，结论 PASS、零阻塞缺陷。** 唯一构建 Manifest、规则型 Overlay、双向 specdiff、离线 specsync 和运行时严格根消费已落地；长期合同见 [标准生成与升级合同](wire-codegen.md)，包用户入口见 [ethapi README](../../ethapi/README.md)。完整 release_check（含 55 个测试包的 race）、18 个发布二进制构建及发布版 specsync 完整离线演练均通过。原有公开声明无删除或改签名；`net_version` 负非零值和 FeeHistory 部分非法数组输入的接受域收紧、Block 最小身份分支的保证范围均已显式记录。该结论不包含新一轮性能优化、真实 provider replay 或正式发布；当前按阶段保存为本地提交，未推送。

**性能优化（2026-11-28）：Wave 0 → 1A → 1B → 2A → 2B → 3 已完成本地主控终审，尚待 Gemini 独立外审。** 性能代码相对 `0550b7a` 保存为五个本地提交，最后为 `e40851d`，未推送。严格标量与 JSON 快路径、Receipt 同一字节复用、AccessList 唯一方法根值验证试点、Block／Transaction 局部复用、投影单次分段和请求拼装已落地。终审拦下投影首版 CPU 回退，修正后重新通过全仓普通／race 各 55 测试包及静态检查。最初基线到终态的同样本测量显示典型 Quantity 编码约快 83%、AccessList64 约快 56%、Log64 约快 46%，三源 HTTP 不主张普遍稳定提速。Block／Logs 的 Canonical 路线扩围、Transaction wiremask 改造及异构 field aggregation 经审计后保留当前实现，边界和理由已记录。可直接转交 [性能终审交接](performance-final-review.md)；完整阶段数据、已知成本与复现口径见 [性能分阶段验证](performance-verification.md)。

**前一架构阶段（2026-11-28）：目录与 SDK 职责收敛、对象旧入口删除、诊断执行身份收口及交易表示简化已通过独立组合验收，保存为 `58af037`。** 前轮生产基线 `f251f67` 的组合验收和对象分支 `10f3323` 的文档整理均已保留。主控负责规划、正式文档与独立验收，两个执行者承担互斥范围内的代码修改；下方“本轮减法与验收”保留该架构阶段的证据，不将其计为后续性能优化成果。

当前远端 master 为 PR #13 的合并节点 `7fdda4b`，其文件树与修复提交 `3fdb6b7` 相同。历史合并 `de04b7d` 接合 PR #12 的 `c6855ca` 与对象分支，全部后续阶段提交保留在 master 历史；旧分支不再作为发布入口。中英文 README 和本次证据同步完成后，从 master 准备 `v0.0.1-beta.4`，用户负责远端推送与网页启动发布。

## 本轮减法与验收

1. **已完成 Git 恢复。** 纳入对象分支遗漏的路线图、拓扑及审查配置；保留未完成对象补丁和现行导航修正。先确认历史包含关系，不从旧 TMP 方案重新搬目录。
2. **已删除六个仅测试消费的对象旧入口。** transaction 包级 `Encode/Admit/AdmitInBlock/Validate`、receipt 的 `AdmitTransaction/AdmitBlock` 退出。测试通过生产使用的 Prepare/Candidate 验证独立预期，保留 null、绑定、签名、canonical 值及错误顺序；旧新互比胶水退出，未新增兼容壳。
3. **已封口 canary 历史执行身份。** `baseManifest` 唯一负责新材料的 native 身份；缺失、null、空白或 geth 的历史身份保持可读，不能默认转换成 native 执行。Executor 在建立状态／客户端前统一检查；CLI rerun 和离线 check-rerun 共用检查，recheck 在 checkout 历史源码之前执行准入。发布 schema 覆盖真实新输出与历史可读形态，原材料及 digest 保真。
4. **已删除交易准备链的整树重复转换。** wiremask 已投影并折叠 hex，随后直接进入生成模型；分支验证成功后只规范该分支 typed V／YParity 与 7702 授权项的 HexByte。此路径不再调用 `hexcompat.Transaction`；独立 typed raw、block、simulate 的真实消费者继续使用 hexcompat。比较掩码、公开 schema、开放字段回填和 pending 检查各保留自身职责。裁剪可能因 HTML 转义扩大输入，故保留中间 JSON 安全门及其错误优先级。
5. **已完成组合验收。** 两位执行者互相只读审查均无阻塞项；主控独立完成普通／race、反例、结构门、静态检查、工作流和生成一致性，并串行对照真实消费者成本。新验收与下方历史结果分别记账。

本轮全仓普通与最终 race 均通过：各 53 个测试包、8197 个测试及子测试事件，另 8 包无测试文件，无失败或测试用例跳过。普通全仓之后只有同步写入测试断言修正，最终 integration 包普通复验 867 个事件通过，最终 race 覆盖该修正。交易表示的 355 输入冻结差分通过，完整 canonical 字节、错误文本／类型及 sentinel 分类一致；超大 HTML 转义膨胀另有确定性边界反例。此前独立确认的“缺 adapter 仍执行”及“新 native 输出被 schema 拒绝”两项反例均已修复并复验。

默认／anvil 两路 lint、vet、build、anvil 编译、tidy、workflow 的 actionlint／ShellCheck、独立生成 Go／audit 逐字节对照均通过。deadcode 仅报告既有四个测试接口 stub，无生产死码。最终验收前后的 1071 份 Go／JSON／YAML 输入哈希一致；格式、diff 与旧目录／入口扫描通过。

首次全仓 race 的 integration 包暴露既有测试问题：同步写入超时会保留终轮请求错误，测试却要求全部材料成功；没有 data race 报告。旧基线与当前实现的相同时序探针各 3 次同位置失败。修正仅涉及测试，保留成功原文、广播次数、预算与请求绑定的严格检查；完整响应与 deadline 可并存，但不能算作成功票。部分终轮仍可能形成 NotFound／Conflict／InsufficientSupport，观察结论与最终操作超时分别校验。主控独立四格真实客户端探针在旧断言下均失败、最终断言下均通过；17 格 helper 正反例验证正文、来源与故障绑定，防止以接受合法时序为由放过伪造或重复材料。全中断场景仍精确要求 LastAttempt=3／LastObservation=2、三源空正文错误及一次 collect 错误。上述修正已纳入最终普通 integration 与全仓 race 验收。

本轮交易表示成本以 A2 前后实现为对照，同机 Go1.26.11、GOMAXPROCS=2，预编译二进制按旧→新→新→旧串行测量。只替换交易 encodeCanonical 实现，不重复计算前轮目录／P0 收益。

| 本地固定 fixture | 分配次数变化 | 分配字节变化 | 耗时观察 |
| --- | --- | --- | --- |
| TransactionByHash Normalize／Process | 每次各减少 61 次（1616→1555／1682→1621） | 约 −3.8%／−3.7% | 初测 Normalize −3.4%、Process +3.7%；加长样本复测为 −4.8%／−2.3%，不据此宣称稳定提速 |
| 实际 Aggregate，1／3／5 源 | 约 −3.1%／−3.5%／−3.6% | 约 −2.9%／−3.4%／−3.5% | 中位数变化 +0.8%／−0.5%／+0.1%；每组仍有约 2.5–2.7ms 与 5.8–5.9ms 双峰 |
| 公开 TransactionByHash，8KB／64KB | 约 −4.0%／−5.0% | 约 −1.3%／−0.5% | 合并样本中位数 +2.9%／+1.6%；相对前后旧组的变化范围为 +1.4%～+5.4%／−1.5%～+4.1% |

分配下降可重复，端到端耗时没有稳定改善。本轮接受的是删除重复表示工作及其确定分配收益，不将该表解释为生产延迟保证或已消除所有历史性能差距。方法初测每组 250ms×3、复测 500ms×5；真实聚合与公开载荷每组固定 100 次×2。可复现入口为 `internal/rpccall/methods/transaction_bench_test.go`、`internal/rpccall/read/transaction_route_aggregate_bench_test.go`、`internal/verification/facade/transaction_fullpath_bench_test.go`；旧表示主体可由 `de04b7d` 的交易 encode.go 恢复，临时冻结副本与测量日志不作为恢复前置条件。

## 当前架构与接续

- 对象行为集中到 `internal/ethobject` 单树，block owner 同时服务方法准入、订阅内容证明与 direct raw 解码；生成、通用 codec、对象规则和 typed 交付各有明确职责。
- `rpc` 保留公开请求、响应、裁定及证据数据；执行机制进入 `internal/rpccall/adjudication`，装配由 `internal/runtime` 拥有。Canonical 处理合同与 raw resolver 互斥，独立 `Normalize` 服务诊断与 typed 比较键；生产调用按固定成员 Basis 消费构造时的规则。
- 独立 reference 查询归单个 `runtime.ReferenceService`，root 直接消费证据并交付 hash／height 与 CallResult。默认与 finalized preset 仍保留各自构造规则，stage 继续拥有 tag 路由、候选／确认与失败的部分证据；服务收敛不统一这些业务规则。
- Head／Logs／Receipts 执行统一属于 `internal/subscription`，根门面保留稳定 alias、默认策略构造、入口适配及外围订阅交付关闭登记。根读取按账户状态、block/header、transaction/receipt/log、contract execution 和 simulate 业务归组；诊断工具与 fixture 集中到 `internal/diagnostics`，核心不能反向导入诊断。
- SDK 直接收口旧执行接口，不保留旧路径 alias 或转发入口。外部诊断通过 `Client.Sources()` 值快照与 `Client.Sample()` 原始采样，取代 `Client.Pool()`；`Sample` 保留真实 `rpc.Response`，不运行 reference、admission 或裁定。`HTTPAdapter`／`WithHTTPAdapter`／`DialerOption` 和已退休的 `AnchorCacheTTL` 配置已删除，transport 由端点推导为原生 HTTP、WSS 或 IPC。

以上是明确的公开 API 变化，不能用前序性能轮“公开签名不变”概括。当前细节以 [代码库拓扑](codebase-topology.md)、[Transport 合同](transport-contract.md)、[返回值合同](return-value-design.md) 与各方法／订阅合同为准。

前轮结构收敛已合入 `6269d19`，后续 WSS 修复已保存为 `f251f67`。该生产基线的全仓普通／race 各 53 个测试包、8072 个测试及子测试事件通过，另有 8 包无测试，无失败或测试用例跳过。Verification 以 race、`-count=2 -shuffle=on -run '^TestVerification'` 复验，1124 个测试及子测试事件通过，无失败或跳过。恢复轮另外复跑该基线全仓普通测试和 subscription/runtime/WSS/facade 四包 race，均通过；这些结果不覆盖本次新补丁。

前轮 Linux build／vet、Windows amd64（CGO=0）交叉 build／vet、anvil 编译、默认／anvil 两路 lint 与 staticcheck 均通过；deadcode 仅报告原有 4 个测试接口 stub，无生产死码。此前 tidy 结果及独立 wiregen Go／audit 产物在该提交再次比对一致，全 Go 格式与 diff 检查通过。workflow 当时通过 actionlint／ShellCheck；本次 workflow 修改另行检查。anvil 当时仅编译，未执行本地链；本轮未新增真实 provider 观察。

IPC 与 geth 类型适配在后续接入平面专题已按页首范围完成本地及远端验收，Windows 运行门禁已由 PR #13 实机测试关闭。完整 Simulate 语义、F1、共享 Hub／持久化、真实 provider／Anvil 执行及正式发布仍是独立议题。Head RequestTimeout 是否覆盖解码及等锁后的接纳仍属未决合同，未认定为生产缺陷，也未在本轮修改其行为。

组合验收中已修复 Head 既有的 recovery exhausted 故障（`b7e0150`）：没有 Q target 时恢复双方祖先，不以旧 committed tip 截断搜索，ledger 不回退。组合普通验收还暴露了旧 WSS 绑定前预算失败的清理窗口：失败的建立尝试尚未退出时，后续未知通知可重新建立缓存。该行为在旧基线也能复现；`f251f67` 按仍活跃的建立尝试判断缓存归属，保留失败标记及其他活跃尝试的通知，并在最后一个活跃尝试结束后清理。独立回归控制 pump 退出先后，不把 `Err` 接收改成完成屏障；实际合同归 [WSS wire](wss-wire-contract.md)。

本地成本复测以 `3fba19c` 为旧基线、`509f71e` 为新实现，在同一时窗按旧→新→旧串行执行。Fields 的 18 个场景分配次数全部一致；receipt／logs 耗时差为 −7.75%～+3.36%，scalar 为 −12.78%～+3.88%。HTTP 聚合的 100ms 样本出现冷启动双峰，另以固定 200 次迭代、每组 3 次复测：preparation 两场景耗时差约 0%～+3.04%，transaction canonical 的 1／3／5 源为 −1.24%～+0.96%，分配次数差均小于 0.05%。这些范围比较新实现与前、后两组旧基线的中位数；未复现此前跨时窗观察到的 15%～41% 普遍上升，但只覆盖本地 fixture，不能据此宣称生产无回退或普遍提速。该测量提交先于最终 reference 服务收敛与 WSS 修复，不是本轮最终提交的实测结果。

以下标为“历史记录”的章节保留各阶段当时的实现、成本与验证边界；其中“本轮”“当前”指该历史阶段，不作为本次任务的新执行指令。

## 历史记录：P0–P3 性能改造与评估前基线

性能轮父基线为 `c8c7f82`。ethapi 标准生成与 P0–P3 性能切片当时已通过本地独立验收；用户随后授权整体评估并修复确认问题，当前架构收敛已接续该工作。此前公共数据管线 A-G、27 个注册 read 方法、响应模型、广播／同步写入、Sender／Header／Anchor、NewHead／Logs／Receipts 及跨入口生命周期均保存了各自验收记录。质量治理七切片和最小安全升级的 Go1.26.11 基线普通／race 各 52 包、7096 测试事件及漏洞复扫属于此前范围，边界见发布合同。

本轮代码提交按职责分开：字段聚合 `026b967`、扩展投影 `7b7493b`、根标量 JSON 验证 `a17ea9c`、固定 hex 生成 `8aa7e9d`、BlockReceipts canonical 复用 `b1ba5b0`、Forwarded 路线复用 `ebd33ae`。提交不改变公开签名、固定成员与门槛、完整 Evaluation、原始来源证据、错误阶段或指纹合同。

- 聚合直接收集已验证树；仅全部有效结果原字节完全相同时复用解析，混合结果保留通用路径。标准观察投影只收集扩展；空扩展仍解码 core，省去重编码和哈希，保留浮点溢出等原错误。
- JSON 仅以标准库接受合法根标量，容器和任何失败仍走原 Token walker。固定 hex 只覆盖三个精确 pattern，规则归属见 [生成合同](wire-codegen.md)。不扩大大小、深度或键数预算。
- BlockReceipts 复用每条已验证的 canonical 字节；Forwarded 与 pending-local 使用注册引擎的处理合同，不再有未知方法专用透传引擎或 SingleSource 能力。整列表安全门、首错顺序及内部故障归因见 [代码库拓扑](codebase-topology.md)。

最终组合普通/race 各 54 包、7994 测试及子测试通过，8 包无测试文件，无失败或测试用例跳过；JSON、固定 hex、字段聚合三组新旧差分 fuzz 各通过 100 万次（输入预算 64KiB，大边界另有确定性测试）。vet/build、tidy、固定 lint 2.15.0 默认/anvil、anvil 编译和生成源码/audit 一致性均通过，未运行真实链。首次构建曾有旧沙箱模块缓存只读警告，退出 0。
本地串行基准以已验收 P0 为 P1–P3 基线：BlockReceipts 真实调用链 B/op 下降约 27%–34%，Forwarded 四方法约 22%–41%；端到端延迟仍约 19ms，无稳定改善。根标量典型 Validate 从 8 次分配降至 0；1MiB 字符串末尾非法转义的拒绝耗时约增加至 1.78 倍，保留此取舍。整容器预筛因非法前缀加大尾部导致拒绝成本放大已撤回。性能测试与冻结参考保存在对应源码包；本地表格/原始日志仍按临时材料规则保存，不成为第二份合同。

该性能轮的后续整体评估与架构收敛已推进；本节保留当时的优化和成本记录。当前范围、已完成事项及独立未决项以上方入口为准，不再从评估前计划重新执行。

## 历史记录：标准生成与当时的外部适配待办

局部入口为 [ethapi README](../../ethapi/README.md)，来源、勘误、生成和表示的唯一详细合同为 [wire-codegen](wire-codegen.md)。本轮保留官方原件和原三份勘误，新增 22 份 DATA 勘误覆盖 64 个节点，显式修正完整字节约束。构造器先检查有效 schema，再执行合法值表示政策；精确字段名、封闭对象、数值 const 和组合字符串身份均有独立反例。开放结果投影可能改变组合分支时，生成期必须证明稳定，否则拒绝生成。该证明不进入库运行时。

消费者既有大小写、HexByte 及字段投影兼容已移至明确前置 owner，原始来源证据保持；CallMsg／Simulate 原始请求和直接标准构造仍按有效 schema。公开模型声明及函数签名保持，Go 和 audit 均可从固定来源重新生成。本轮不补整项缺失 schema 的通用注册机制，不升级来源或依赖。

成本分别记账：用户确认生成期成本不作为库调用性能问题，运行时必要规则可以付出少量性能成本；不由此接受任意回退。去除重复 transaction 解码和无变化重编码后，固定本机样本三次中位值如下，基线 `981683e` → 本轮实现：

| 运行路径 | ns/op | B/op | allocs/op |
| --- | --- | --- | --- |
| TypedProjectionRawBlock | 387892 → 425723 | 86715 → 102941 | 1376 → 1709 |
| TransactionByHashNormalize | 202185 → 245127 | 62499 → 84345 | 1220 → 1616 |
| TransactionByHashAdmit | 242602 → 282763 | 64243 → 86107 | 1284 → 1680 |

复现入口为 `internal/client/values/typed_projection_cost_bench_test.go` 和 `internal/rpccall/methods/transaction_bench_test.go`，参数 `-run '^$' -bench '^(BenchmarkTypedProjectionRawBlock|BenchmarkTransactionByHash(Normalize|Admit))$' -benchmem -benchtime=500ms -count=3 -cpu=2`。耗时约增加 10%／21%／17%，分配也增加；构造器局部样本的分配下降不代表消费者整体下降。这些是本地固定 fixture，不代表网络或生产延迟。

首次全仓普通验收失败后，已修复依赖旧宽容构造器的 Block／TransactionSender／Simulate 消费入口及测试 helper。另一个 Receipts reorg 测试在旧 HEAD 和当前均复现，原因是异步两源通知与有限历史 fixture 的调度；仅在该测试中用 synctest 和查询 gate 确定事件顺序，保留全部原断言，不改生产恢复逻辑。该修正的独立 overlay 在 race 下覆盖 CPU 1/2/8 共 300 次，落入仓库后普通 300 次和 race 60 次通过。

最终独立验收通过：`go test -p 2 -json ./... -count=1` 与 `go test -race -p 2 -json ./... -count=1` 各 54 包、7263 测试事件通过，8 包无测试，无失败或测试跳过。`go vet ./...`、`go build ./...`、固定 lint2.15.0 的默认/anvil 全仓检查均通过，lint 两路各 0 issues；`go test -p 2 -tags anvil -run '^$' ./...` 完成 64 包编译检查，未运行本地链。独立生成 Go/audit 逐字节一致，9 份官方原件／原勘误／依赖身份保持，65 份本轮 Go/JSON 文件在验收前后内容不变，格式与 diff 检查通过。当前生成 41 objects、435 fields、12 unions、25 shims，audit 覆盖 32 个选择根及 772 条标量／对象政策路径，不能称为所有 schema 节点的完整索引。

首次汇报已完成，用户要求结束本次工作，将IPC提供及以下议题列入下一轮待执行规划；具体计划保存在现有module-simplification TMP README，本次不启动新能力实施。事实入口为 [兼容政策](go-ethereum-compatibility-policy.md) 与 [方法覆盖](method-transport-coverage.md)：

| 讨论方向 | 现行行为及需决定的事项 |
| --- | --- |
| IPC 与连接构造 | 当时支持 HTTP(S)/WS(S)，普通 Dial 要求至少两个不同端点，单源显式选择；IPC 的平台范围及其来源、订阅和生命周期语义留作独立设计 |
| geth 类型适配 | common.Address/Hash 及业务对象在适配层转换；审查缺失/null/零值、数值范围、失败和调用方生态接口，不改标准生成模型来承接 |
| 对外行为 | policy+Next/Basis/Close 订阅、pending 支持范围、moving tag/reference、同步发送和错误 helper 均有独立合同；逐项决定保留、解释或提供适配 |

完整 Simulate 语义、F1、共享 Hub/持久化、真实 provider/Anvil 执行和发布证据继续独立。本次验收不将历史待办自动标为完成。

## 历史记录：响应模型与责任合同

响应模型于2026-11-21完成验收：HTTP/WSS unary与rpcwire使用`rpc.Response{Exchange, Answer}`；方法拒绝保留原回答，Resolver强制返回逐源Outcome，Sources/Adjudication及canary/replay消费者已完整迁移。框架保存提交为`6fb6a2b`；同步写入方法级审查也已完成，ReceiptWait保留最后receipt尝试与最近观察，广播保持独立。

NewHead于2026-11-23完成实现与独立验收：单订阅Tip+DAG、连续原子路径、完整重组、冻结证人与审计，以及WSS有界通知和长期回收已接入。普通/race全仓测试、vet、build、tidy、生成资产一致性与格式检查通过。2026-11-24按用户授权在`audit/rpc-quality`逐文件分组保存：`efe95f6`为Sender/Header/Anchor补证与注释，`ee589ce`为NewHead、Logs、共享订阅基础及receipts局部修复；此前基线为`e7ac360`。正式文档随后的独立提交记录合同与接续点；没有推送。恢复工作先核对实际Git状态，不把已保存等同已发布。以下A-G/read成本与验证记录属于此前基线。

- 2026-11-20 已完成 A-G 与本轮 27 个 read 方法的代码验收，本轮父基线为 `943133e`。新会话先用 `git log`、`git status` 和未提交差异核对实际实现提交与工作树，不覆盖已有改动。此前 `8e0e77a` 的 AccessList 字段/生成类型复用和 codec 字符串优化保持。
- 项目当前固定Go **1.26.12**；2026-12-20 的 release gate 为修复 govulncheck 命中的标准库问题从1.26.11提升。Go1.27.3只做过隔离评估，生产JSON import、生成器及生成资产保持。**Go1.27暂不引入**，后续整体评估，收益不计入现有实现优化。
- 现行设计文档系列、公开`ethapi`类型迁移和首轮逐模块整理已完成。目标仍为固定go-ethereum v1.17.10的47项目标方法名称集合，已有27个注册读RPC以及独立写入、订阅和派生能力；这些数量不代表完整兼容。
- A-G 公共管线已验收：准备事实冻结、显式 reference evidence、来源槽位与传输所有权、Outcome 裁定、双 facade 交付/观测均已核对；frozen params transport 仍等待端到端瓶颈证据，exported ReferenceStage 的兼容风险留待发布说明。
- 两个交易查询、单收据与 BlockReceipts 的 strict canonical 路径已接入；有 canonical 消费能力的 Forwarded 也可复用。receipt 复用已校验 canonical 字节；AccessList 仍使用现有方法规则和生成模型，不以新增 processor 数量衡量完成度。
- FeeHistory 准入保留生成模型，count 绑定复用其事实，标准值不再经过十六进制与十进制往返；十进制只用于历史比较键。Log 交付标准模型，保留精确键准入、别名和 timestamp 的原错误阶段；raw typed 复用检查产物，已准入 typed 仅做安全门与投影。receipt raw 比较键不做无业务变换的 JSON 往返；默认 canonical processor 不变。

### 已知成本与验证边界

固定Go1.26.10，本轮AccessList的64项对象编码约由1.160ms降到0.829ms，分配次数约3638降到2480；真实Aggregate的1/3/5来源大列表耗时约下降9%/12%/13%。这些是本地固定fixture的对照，不是生产延迟或CPU使用率。相对最初手写编码仍有成本差距，尚未接受所有性能回退。

变更相关全仓测试、race、vet、build、tidy、架构／方法互锁、生成新鲜度及字符串／AccessList各10万次定向race fuzz通过。65项差分矩阵的接受、输出字节和本矩阵错误文本与原基线一致；有限矩阵不等于完整输入域证明。

额外JSONsafe race fuzz完成100万次。额外wire normalizer race fuzz在最后报告654606次、运行超过12分钟后人工中止；未观察到反例，**不算通过，仍待独立诊断和完成**，不直接归因于环境或新代码。未进行本轮真实provider采集、Anvil重跑或正式发布。历史证据不代替未来目标提交的验收。

可复现入口在已跟踪源码：

- 对象基准：`internal/ethobject/accesslist/bench_test.go`；归因基准：同目录`cost_decomposition_bench_test.go`。
- 真实聚合基准：`internal/rpccall/read/accesslist_route_bench_test.go`，覆盖空／典型／64项和1/3/5来源；同一fixture保留冻结旧encoder控制组。
- 独立字节对照及fuzz：`internal/rpcschema/codec/helpers_test.go`；条目接受域与顺序反例：`internal/ethobject/accesslist/acceptance_domain_test.go`。
- Log真实消费者反例：`internal/client/values/log_alias_projection_test.go`、`internal/ethobject/receipt/log_alias_test.go`。

临时日志可以缺失；根据以上基准、测试和Git历史重新验证即可，不能因临时文件不存在阻塞接续。

## 历史记录：公共数据管线验收

管线概览：调用输入 → 请求准备／冻结 → 执行计划与reference → 来源调度／采集 → 逐源处理 → 聚类／裁定 → typed结果、证据与最终记账。

这是审查数据依赖的顺序，不是要求机械移动现有检查。先沿真实调用链说明每段输入、输出、谁拥有数据、何时需要复制；复用已完成的工作，保留必要的独立检查与错误阶段。方法专属schema／绑定／算法知识继续由方法和对象模块拥有。

| 顺序 | 工作 | 完成条件 |
| --- | --- | --- |
| P1 | 调用入口、参数检查、所有权与冻结 | 调用方值不被修改；用户marshaler不重复执行；语义请求、wire参数与记录保持一致；失败在正确阶段返回 |
| P2 | 计划、模式、reference和路线冻结 | 声明与实际能力一致；应建立reference时只有一条明确路径；失败不发业务请求；后续消费冻结事实，不反复推断 |
| P3 | 来源选择、调度、采集与原始响应交接 | 区分未尝试、gated、传输失败与返回值；固定成员分母；原文保真，重复信封处理／数据转换有明确理由 |
| P4 | 逐源结果到裁定、交付与最终记账 | 复用已验证表示；梳理canonical构造、getter、分簇、排名、commit间的复制；内部只读消费与对外独立副本分清；fault、健康、证据和清理各有唯一完成责任 |

**新会话不再从 P1 重做。** 本表保留已验收的责任合同。需要修改时，先核对当前工作树和对应正式合同，再为具体方法或独立专题制定计划；响应模型及NewHead替换已经完成，其余独立专题仍按各自计划执行。

阶段一不要求新建通用框架、大型处理结果对象或公开API；已有ReadPlan、CanonicalResult等表示优先沿用。发现相似代码先核实是否重复做同一工作，不以helper合并或源码行数减少代替收益。可以选择方法作为管线验证样本，但不提前展开该方法的全面精调。

阶段一已完成，公共流向、数据交接和生命周期已由反例、全局测试/race及相关 benchmark 核对。本结论不将冻参 transport 延期项或外部兼容风险自动关闭。

## 历史记录：27 个 read 方法精调验收

本轮范围是当前 27 个注册 read spec，逐个建立输入/输出域、请求关系、依赖查询、错误阶段、主值/附属证据和处理次数，再由执行模型书面交付、规划模型验收。保留现状的方法也分别记录理由。以下表格区分本轮已核对的实现与仍需独立裁决的政策；不把 read 精调等同完整模拟语义、写入/订阅专题或真实 provider 兼容。

| 方法方向 | 本轮结论与独立未决项 |
| --- | --- |
| 标量与本地观测 | 默认 strict canonical-bytes 每成功源一次 Encode（内部 normalize），比较/提交复用字节；by-hash count 保留 normalizer-key 与 null；Median/CallRevert 仍各有两次规范处理及不同错误阶段；Local 保留首合法来源、空 provenance/零 representative、选中源编码失败不改选。net_version 实测接受零、负值、加号和前导零；当前无正值 gate，是否收紧及与 ChainID 的关系另行裁决 |
| FeeHistory | 准入整对象解析 3→2，丢弃 key 构造 1→0，count 复用模型；精确 reward 与 struct alias 不合并。Number/ratio、supported 子区间、optional presence 政策仍独立 |
| AccessList | 现有生成类型/字段复用及错误顺序保留，未创建第二套 prepared 模型。顶层必需/null 折合是现行方法规则，未静默放宽 |
| Log／Receipt | logs 包装器顶层解析 2→1；receipt raw Normalize 额外 key decode/encode 各1→0。共享 log exact-key 准入与编码 alias 双遍保持，查询、receipt、typed订阅和同源 Pull 反例通过；默认 receipt processor 继续复用已校验字节 |
| Transaction／Block／Header | 两个交易 Candidate 单次准备及各自 pending/mined 域保留；block 生产按完整 canonical bytes 聚类，独立 Normalize/reference identity 不是默认窄键。header-only 的保证与完整体绑定/commitment 区分；geth 签名/hash/bloom/trie/uncle 转换保留，旧注释已纠正 |
| CallRevert／Median／Local／SimulateV1 | 分别核对裁定、presence、reference/pending、typed 与 Selected 上限。Simulate 用户 payload/base marshaler各一次，生成模型与 trust gate 各有消费者；完整模拟语义和 provider 观察仍独立 |
| 写入／订阅 | 不属于这 27 个 read spec 精调的新增实现范围。已有冻结/尝试/同源Pull消费者反例保持，未决政策进入独立专题 |

保留项也须明确说明理由。生成模型存在不代表可删方法规则；解析函数共用不代表同一响应只解析一次；typed边界的独立检查不自动属于浪费。

本轮局部成本证据：投影 wildcard 完整交付 176→136 allocs/op；FeeHistory 1/64-block 准入中位耗时约降 15.8%/15.1%；logs 1/64-row 准入约降 8.2%/9.7%；receipt raw narrow-key resolve 约降12.7%，默认 canonical-bytes 控制分配不变。纯标量投影耗时持平。这些是本地固定 fixture 的局部测量，不能等同网络 Aggregate、生产延迟或已接受全部性能差距。

当前生产代码的 `go test ./... -count=1`、`go test -race ./... -count=1`、`go vet ./...`、`go build ./...` 已通过；重新生成的 Go/审计资产与受跟踪文件逐字节一致。上述结果是本轮工作树验证，未新增真实 provider 采集，未解决前述独立 wire 大预算 fuzz 待办，不代表正式发布验收。

### 历史审查范围：read spec 之外的方法与能力

2026-11-20 用户确定继续考察上述27个读RPC之外的方法。这些入口的反馈、可交付信息、证据与锚点关系更复杂；广播、同步写入、NewHead及后续入口分别保存了下表中的验收记录。

当时依据 catalog、公开 facade 和 [覆盖清单](method-transport-coverage.md) 盘点独立写入及同步等待、订阅、派生与生命周期入口，以及显式 unsupported 能力。47 个上游公开方法与 27 个注册读 RPC 的口径不同，不能用相减确定剩余任务，也不能将 facade 名称不同自动当成新 RPC。

审查分别确认反馈所表达的接受、观察、确认或未知事实，成功值、错误、诊断与来源材料的边界，以及请求／区块／交易／会话锚点在等待、重组和恢复中的有效性。成员与门槛、原文与规范值、顺序与所有权、取消／关闭、重试或重放由各自合同和反例支持，不机械套用读方法的裁定与 reference 规则。各项的调用者、接受域、错误阶段、反例、成本证据与未决政策随后迁回正式合同，临时计划不作为新的执行顺序。

写入的accepted／unknown／rejected与链上观察关系归 [方法合同](method-contracts.md) 和 [返回值合同](return-value-design.md)；NewHead连续路径、证人、审计、恢复与终止，以及Logs/Receipts完整证明和交付归 [订阅合同](subscription-contract.md)；锚点保证归 [reference合同](reference-freshness-policy.md)。现行保证与待裁决事项分别记录，unsupported不自动变为新增实现任务。F1／剩余S1、工具链、provider证据和发布缺口继续独立维护。

### 非 read 入口验收记录（2026-11-23 至 2026-11-25）

以下序号仅用于索引历史验收记录；当前工作范围与独立未决事项以上方入口为准。

| 序号 | 入口与验收责任 | 当时验收状态 |
| --- | --- | --- |
| 1 | SendRawTransaction、SendTransaction：广播反馈、签名/hash 绑定、来源拒绝材料、固定门槛 | 已验收；本轮统一Sources/Adjudication，区分支持不足、实际分歧、协议拒绝和hash不匹配，保留error.data presence |
| 2 | SendRawTransactionSync、SendTransactionSync：广播与收据观察的组合、超时/取消、证据与重组保证范围 | 已完成方法级验收；12项输入/反馈/证据/锚点/生命周期/预算矩阵核对通过，四入口及capture的26个定向顶层测试通过；保留现有实现。仅保留最后尝试与最近观察，不增加完整历史或链上/重组保证 |
| 3 | SubscribeNewHead：连续路径、冻结评估、hash恢复、完整重组、审计与回收 | 已验收；root/view使用policy与Next/Basis/Close，Q路径证人和对象供应分离，迟到观察进入后续评估；删除旧channel/gap/逐高度轮次出口。全仓普通/race、vet/build及生成资产检查通过，长期内存和解码成本证据见订阅合同 |
| 4 | TransactionSender：输入交易与block/index绑定、官方from声明和事实交付 | 已验收；生产实现保留，官方from异值与共同声明的HTTP/raw WSS及root/view补证完成；11项方法定向普通/race通过 |
| 5 | Header 视图、AnchorBlockHash/ForTag/Height：派生与锚点绑定、事实交付 | 均已验收；Header 5项定向普通/race及6项内核普通检查，Anchor 26项普通/25项独立race通过；运行实现保留，finalized preset的default/latest例外已明确 |
| 6 | SubscribeFilterLogs | 已验收（2026-11-24）；Head出生后的完整过滤连续流、policy+Next/Basis/Close、实时range/hash无历史补播；完整块证明、重组/零命中/字段/审计及资源均已核对；全仓普通/race各51包通过 |
| 7 | SubscribeTransactionReceipts | 已验收（2026-11-25）；完整块证明和固定Q官方字段互证，root/view统一policy+Next；共享内容owner及旧桥接删除完成，整仓普通/race各51包通过，静态和生成资产检查通过 |
| 8 | Close/Unsubscribe/取消及显式 unsupported：资源完成、错误与能力边界 | 已完成（2026-11-25）；来源准入/退休、唯一退订、生产耗尽及完成屏障收口；root/view三流关闭/能力/策略拒绝补证，冻结代码整仓普通/race各51包通过 |
| 9 | 全仓质量治理：静态检查扩围及整体执行流程审查 | 七切片及最小安全升级已验收；17规则默认/anvil全仓门禁接入本地/CI/release。最终普通/race各52包7096测试事件、vet/build/生成/平台覆盖及0可达漏洞通过；边界及上游fixture失败归发布合同 |

响应结果模型、同步写入方法级审查和NewHead分别完成，不能相互替代验收。NewHead的500高度完整Header测试交付598个delta，消费后稳定状态预算峰值39,669 B，Close后归零；3,000步合成tracker保留峰值7,259 B，300块恢复后图容量缩回16。这些是预算账本测量，不是Go heap/RSS硬上限。按hash请求与push的来源会话绑定不证明相同TCP连接；Gate只记录等待到期并重评估，RPC期限与重试另行配置；Client.Close触发异步Head清理，Head.Close提供完成屏障。完整使用约定、审计导出和成本限制由订阅合同拥有。

2026-11-24验收记录：Logs已完成本地方法验收，正式范围/交付见订阅合同第7节，验证历史见第9节，Logs TMP已清理。最终全仓普通/race使用-p 2，各51包通过、9包无测试；vet/build和格式检查通过。此前NewHead fixture重复关闭及新增Logs WSS fixture缺字段/错时间戳均已修正，历史失败记录保留；首次并行整仓普通曾出现既有同步写入250ms观察断言失败，最终降低争用复验通过，该方法未改。没有新增provider/Anvil或发布证据。

Receipts实现时已确认nil/未设置/空集合全量实时、首源候选而非最终锚、固定Q出生块及出生后完整性。2026-11-25用户确认根证明完整性、其余官方字段固定Q互证，不新增链分叉配置。实现保留既有过滤/生命周期修复和block_commitment内核，复用Head/Logs及规范值裁定，完成供应与独立提交/交付/资源；Logs通过不等于Receipt派生字段已证明。其生命周期随后随跨入口收敛一并验收，现行范围见订阅合同。

2026-11-25验收记录：Receipts完整流及跨入口生命周期已通过本地验收，Go内容保存为f40a9e8；质量治理随后按数值边界、确定冗余、类型事实、错误/工具、资源/结构和全仓门禁推进。可读性与行为一起验收，保留有真实职责的直接实现、快照值复制及错误原因优先级；结构规则只用于定位，不以零告警或机械拆函数替代整体效果。新共享lint入口固定2.15.0，撤销整测试/工具路径豁免，默认/anvil与生成代码均纳入；G115和类型断言按范围/构造证明保留审查报告。实现基线全仓普通/race各52包7096测试事件通过，8包无测试，无失败/测试跳过。最终govulncheck发现3项可达告警后，用户明确授权Go1.26.11、OTel1.47.0同族及Gorilla修复伪版本的最小安全升级，新基线已重新独立普通/race、静态/生成及跨平台验收通过，漏洞扫描0可达/0导入包、7仅模块层报告；真实代理契约通过，上游两个旧/新版本均失败的夹具明确保留。TMP已清空。版本、报告及完成状态以[发布合同](release-contract.md)为准。Go1.27、F1、完整Simulate、共享Hub/single-flight、持久化、provider/Anvil实际执行及发布仍独立；用户随后授权按改动分组保存：数值/资源7908ab5、类型事实59fae6b、错误/测试d86b903、lint/CI bc1bf17、安全升级7493d0d，正式文档单独提交；未推送，TMP保持忽略。

以上是已有入口的合同与实现审查，不把`47−27`作为待办数。NewHead公开配置与事件接口已定；其余S1、F1默认值、真实provider、工具链和发布保持独立，无收益的实现允许有证据保留。

## 独立运行期专题与工具链评估

| 专题 | 当前事实与未决项 |
| --- | --- |
| F1 freshness | 已有请求scope和tip样本过期机制；默认lag、样本窗口／最低覆盖、豁免、结构化原因及finalized／单源组合未定，不能从零重新实施或自行选默认值 |
| S1订阅 | NewHead的路径/证据/策略/内存/终态已验收；Logs完整实时批次及终态/预算/方法生命周期已验收；receipts完整证明及固定Q字段连续流已验收。诊断及provider行为继续独立。共享Hub与持久化没有纳入本轮 |
| Go与JSON | Go1.27暂缓引入。已知保留旧JSON API也能受益于新内核，但B/op可能增加；直接使用json/v2默认语义会改变大小写匹配、重复键、UTF-8、空数组和omitempty，需独立验收 |
| 验证维护 | 手工feature／noCapture登记、cell到真实断言的追溯、canary阈值互锁、时间敏感测试及未完成wire大预算fuzz，分别诊断，不用自述表代替独立断言 |

这些专题保持现行行为，不成为本轮结构收敛的隐含改动；改变保证时应明确目标、影响和验收。

## 外部证据与发布验收

补齐实际所需的交易类型生命周期、真实provider方言／状态／订阅观察、跨传输乱序／背压／重连／取消和材料证据。离线、Anvil与真实provider分别记账，既有捕获与日期化证据不改写成新观察。

对最终目标提交执行发布合同的完整门禁、兼容／API报告、构建与产物检查。内部优化、有限矩阵或一次全仓测试通过，均不能推出完整provider兼容或稳定发布已验收。没有明确授权不推送、发PR或发布。

## 共同保持的边界

- 官方字段／标量规则归已审计来源和生成层；方法关系及绑定归方法模块；coordinator不解释Ethereum schema。
- 保持冻结成员、分母、裁定门槛和代表源等业务保证；正常dissent不成为健康失败，每次真实尝试最终记账一次。结果模型专题可按明确的新合同替换错误分类及表示，其他专题不得借整理隐改错误语义。
- 原始响应、canonical主值、Provenance、Diagnostics和Extensions职责不同，不能互相补字段或冒充来源材料。
- canonical处理只在现有合同允许的路线使用；pending-local／Forwarded保留其语义。Block、Median、Local、CallRevert、写入和订阅不强行套用同一处理器。
- 不为性能引入跨调用缓存、自动重试／写重放，或借新的统一表示改变接受域。必要算法桥、信任边界检查及对外交付隔离继续保留。
- 在已确定合同内连续完成任务；普通失败自行修复。未决政策默认保留当前行为，记录后继续可独立执行的事项，不设等待用户回复的常规中间审计点。
- 整段确定性工作结束后独立验收，不把执行者的“完成”直接作为验收结论；人员、模型与并行范围以本次授权为准，不继承历史阶段安排。
- 允许完整重写有效文档，避免多代说明拼接；阶段材料只存`docs/tmp/`并忽略，不新增`docs/design/tmp`，不force-add临时日志。正式合同、当前路线图、必要测试及基准进入Git。

## 正式合同入口

| 需要了解 | 负责人文档 |
| --- | --- |
| 模块职责、ReadPlan与执行路线 | [代码库拓扑](codebase-topology.md) |
| 方法保证、分母、门槛、请求绑定及待裁决差异 | [方法合同](method-contracts.md) |
| Value、presence、typed、原文与附属材料 | [返回值合同](return-value-design.md) |
| 官方来源、勘误、生成及新鲜度 | [生成合同](wire-codegen.md) |
| tag／pending与传输能力 | [引用矩阵](moving-tag-matrix.md)、[覆盖清单](method-transport-coverage.md)、[兼容政策](go-ethereum-compatibility-policy.md) |
| F1／S1 | [reference合同](reference-freshness-policy.md)、[订阅合同](subscription-contract.md) |
| 行为证据与发布检查 | [验证合同](method-verification-pipeline.md)、[发布合同](release-contract.md) |
| 历史原因 | [决策档案](../decisions.md)，ID和日期保留，旧Status不自动支配当前实现 |

`Corroborated`表示provider-backed cross-source evidence（配置provider之间的佐证），不是Ethereum consensus、canonical chain或cryptographic finality证明。正式行为以各owner合同为准；本文记录工作状态与未决事项，不成为第二份方法规范。
