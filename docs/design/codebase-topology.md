# 代码库拓扑与模块所有权

截至 2026-12-06，当前工作树的 `internal/` 有 12 个一级目录。具体响应形态与未知字段迁移已完成本地验收，当前所有权以 [响应聚合合同](response-aggregation.md) 为准，证据见[本轮验收报告](../benchmarks/response-aggregation-2026-12-06/README.md)；下文早期验收与实测记录仅证明对应历史版本。下表是日常找实现的入口。需要从旧路径定位文件时，查[目录迁移对照表](directory-layout-proposal.md)。

## 1. 模块地图

| `internal/` 一级入口 | 从这里查什么 |
| --- | --- |
| [chainpath](../../internal/chainpath) | 在已验证的父子路径上选择共同参考块，读取和订阅共用。 |
| [client](../../internal/client) | 客户端生命周期、调用者输入、结果与错误交付。`values` 将原始或已准入的 RPC 值投影为公开 Go 值，供解码、读取和订阅使用。 |
| [diagnostics](../../internal/diagnostics) | 采样、离线回放、形态探测及 canary 报告。 |
| [ethobject](../../internal/ethobject) | 校验来源声明，核对交易哈希与区块承诺，把响应绑定到请求。 |
| [jsonsafe](../../internal/jsonsafe) | JSON 结构、资源预算与共享响应体字节上限。 |
| [protocol](../../internal/protocol) | 协议类型、RLP、哈希与内容承诺。`fromrpc` 将已检查的 `ethapi` 值转换为协议计算输入。`spec` 存固定材料，`gen` 离线生成 Go 与审计产物。 |
| [rpccall](../../internal/rpccall) | `methods` 装配方法规则，`read` 编排一次读取，`adjudication` 提供读取与订阅使用的冻结支持规则和裁决。`broadcast` 解释发送响应并裁决交易传播。`fieldprojection` 提取具体形态外的未知原值，`sourcecapture` 独立保存显式审计原文。 |
| [rpcschema](../../internal/rpcschema) | 装配固定 execution-apis 来源与勘误，生成公开 `ethapi` 和内部具体响应 reader／projection，维护升级工具与共享 `codec`。 |
| [runtime](../../internal/runtime) | 装配来源与执行计划，驱动参考点取数、广播 I/O、同步回执轮询。 |
| [sources](../../internal/sources) | `endpoint` 规范化来源身份，`pool` 调度固定成员，`transport` 执行 HTTP、WSS 和 IPC 收发。 |
| [subscription](../../internal/subscription) | 跟踪连续路径，证明并交付订阅内容。`bridge` 协调适配器交付登记与关闭。 |
| [verification](../../internal/verification) | 跨包依赖、公开门面与集成验收，`testkit` 保存共享夹具和差分 oracle。 |

| Module | 拥有的知识与入口 | 不应拥有 |
| --- | --- | --- |
| `ethadapter.Client` | 公开 geth 类型转换、精确业务签名与观察；完整块消费公开 uncle Provenance；通过内置桥接的固定预算和关闭登记将原生订阅转交 geth channel | 网络、投票、订阅执行实现或独立执行 owner |
| root `ethguard.Client` | 公开构造、方法签名、结果与订阅类型，委托给原生客户端实现 | 执行编排、捕获状态机和来源能力 |
| `internal/client` | 原生客户端生命周期、Go 参数转换、每次调用的结果与证据捕获、订阅入口与交付登记、诊断快照 | 具体传输、读取阶段和裁决算法 |
| `internal/runtime` | 唯一生产装配入口，持有连接池、方法计划和参考点执行；提供读取、广播、回执等待及原始采样 | 公开调用签名、结果捕获与 geth 类型转换 |
| `internal/sources/pool` | 固定成员、source 生命周期、健康、调度、fan-out，消费 Transport Port | Ethereum 字段含义、裁决公式 |
| `internal/rpccall/read` | invocation 顺序、reference／业务轮、收集与证据装配 | 具体 transport、字段语义、schema 解释 |
| `rpc` | 公开 Request、Response、Observation、Decision、来源摘要与 evidence 数据合同，以及纯值辅助函数 | Resolver、执行编排、裁决算法、内部执行包依赖 |
| `internal/rpccall/adjudication` | Resolver、ReadPlan、Invocation／Basis、canonical 处理、Outcome 与读取裁决；资源事实查询仅借用 transport Port 的能力 sentinel | 网络连接、对象字段语义、methods／read／pool／runtime 反依赖 |
| `internal/rpccall/broadcast` | 解释逐源发送响应，按冻结支持规则与本地交易哈希裁决传播结果 | 发送 I/O、回执获取与轮询 |
| `internal/rpccall/fieldprojection` | 消费生成的具体响应形态，先计量后复制未知成员的完整原始 value | schema 解释、全分支白名单、来源收集、字段投票 |
| `internal/rpccall/methods` | 请求语义、admission、比较键、encoder 与 reference 需求的装配、catalog | transport 生命周期、另一套 quorum 循环 |
| `internal/chainpath` | 仅依赖标准库的父子路径与固定多数共同参考选择算法 | pool、methods、read、runtime、ethapi、geth 或网络知识 |
| `ethapi`／`internal/rpcschema/codec` | 公开 schema 生成业务模型／共享数值和 JSON 原语 | 传输、投票、执行策略 |
| `internal/rpcschema` | 固定参考 bundle／显式标准勘误的统一读取与身份检查 | 按来源或调用动态改写 schema、响应兼容或方法注册 |
| `internal/ethobject/{header,block,transaction,receipt,log,accesslist,feehistory,syncing}` | 唯一对象树：结构、显式投影、规范编码、内容承诺与请求绑定；查询和订阅共用相应内核，可消费 rpc 数据合同 | adjudication、methods、read、pool、runtime、subscription、facade 反依赖及投票 |
| `internal/rpcschema/response` | 共享生成的固定槽 reader、完整 validator／selector、官方投影、未知成员遍历及前缀界 | `ethapi` 反依赖、协议验证、方法绑定、字段投票 |
| `internal/protocol`／`internal/protocol/rlp` | 固定官方来源生成的私有协议值／编码及经审计的 RLP、hash、bloom、MPT、签名恢复原语 | RPC 模型、网络、fork 选择、执行有效性与 geth 依赖 |
| `internal/protocol/fromrpc` | 将已检查的交易、头、回执与提款映射成 `protocol` 值，检查计算所需的数值范围 | JSON 解码、请求绑定、投票 |
| `internal/protocol/spec`／`internal/protocol/gen` | 固定来源、许可证、选择与兼容 Manifest；离线 AST 提取、协议编码生成及覆盖审计 | 请求期解释、动态来源升级、公开 RPC 模型 |
| `internal/rpcschema/gen` | 从同一 IR 生成 ethapi、response 及 audit；证明分支与未知边界稳定性 | 运行期 schema 解释、provider 修复或方法绑定 |
| `internal/ethobject/hexcompat` | 仅为调用者构造的 Transaction 输入提供按已选分支的有限拼写便利 | 来源响应处理、任意未知字段解释、schema 校验、业务派生或承诺 |
| `internal/client/values` | 原始或已准入的 RPC 值到公开 Go 类型的投影，供公开解码、读取与订阅使用 | source collection、投票、网络取数 |
| `internal/diagnostics/{livecanary,shapeprobe,rpcsample,chainlist,fieldinventory}` | canary、形态探测、采集／回放、registry 与离线声明字段 inventory；消费核心能力 | 被核心生产包反向导入、生产字段投票或独立实现核心规则 |
| `internal/sources/transport` | Port-only 类型、能力与中立 sentinel | 方法 policy、quorum、安全裁决 |
| `internal/sources/transport/{http,wss,ipc}` | 原生 HTTP、WSS 握手／帧、IPC 平台拨号／有界 JSON 边界与物理连接薄装配 | 把 provider 错误重新解释为业务共识；依赖 ethclient |
| `internal/sources/transport/jsonrpc/streamrpc` | 双工 pending/demux、通知租约与 pre-bind、订阅建立清理及 graceful/abort；消费 MessageConn 三态写处置 | 具体 WSS/IPC 依赖、物理写锁、业务裁定、重连／重放 |
| `internal/sources/transport/jsonrpc/rpcwire` | 原生传输共用的JSON-RPC信封、请求ID关联与协议错误保真 | 方法解释、来源健康与裁决 |
| `internal/subscription` | Head/Logs/Receipts 状态机、Tip+DAG、连续路径/重组、过滤与内容证明、worker/恢复、证人/审计、预算/队列与来源 attempt 代次归属；通过注入能力编排 | 连接实现、pool/runtime/methods 具体依赖、第二套内容投票器、复用unary CallResult假装流式生命周期 |
| `internal/subscription/bridge` | 原生订阅建立时登记适配器 worker，将 channel 交付进度关联到同一个原生状态记录 | 具体客户端、geth 值转换、网络与裁决 |
| `internal/rpccall/sourcecapture` | `Capture` 拥有 invocation 来源材料、留存预算与截断事实；交付 `rpc.SourceEvidence`，不承担 `client.ResultCapture` 的一次结果发布 | 方法裁决、source连接与对adjudication的反依赖 |
| `internal/jsonsafe` | 完整 JSON 语法、重复 key、正文／深度／成员／值数上限与借用子树视图 | Ethereum 方法字段规则、执行编排 |
| `internal/verification`、`internal/verification/testkit`、`rpctest` | 公开 seam 的黑盒、跨模块和 fixture 验证 | 被生产 Module 反向导入或成为生产事实源 |
| `internal/sources/endpoint` | 标准库纯解析；不可变端点类型、传输、拨号目标与规范身份 | 网络、配置装配、运行时与具体传输依赖 |
| `config` | 公开配置数据、装载、同一规范化校验、id/transport补全与相对路径冻结 | runtime装配与网络连接 |
| `observe` | 被动事件记录与公开HealthSnapshot值 | retry、调度与安全决策 |
| `cmd`／`examples` | 操作入口、捕获与示例 | 独立实现核心规则 |

### 根门面与公开边界

根包的六个 Go 文件提供薄门面。`client.go` 提供构造、生命周期入口和诊断查询，`rpc.go` 声明读写和原始 RPC 方法，`subscription.go` 声明流接口，`result.go` 聚合结果与错误类型，`doc.go` 提供包说明；`adapter.go` 转发内置适配层的有限 owner 合同，不暴露 runtime 或预算句柄。

`ethguard.Open` 委托给 `internal/client`。该包转换公开配置、绑定调用生命周期并组装 `CallResult`；静态配置规范化由 `config.Normalize` 拥有，`internal/runtime.Compose` 调用它后装配执行图。根包仅直接导出纯解码器与订阅类型／默认策略，不承接执行装配。实现白盒测试留在其归属包，公开入口和仓库级契约分别由 `internal/verification/facade` 和 `internal/verification` 验证。根目录不放置测试或测量 Go 文件；`TestRootGoFilesAreFacadeFiles` 对全部根 Go 文件核对上述六文件清单，根包无直接测试的原因由测试库存互锁记录。

| 操作 | 从哪里读代码 |
| --- | --- |
| `BalanceAt` 等常规读取 | [state_reads.go](../../internal/client/state_reads.go) 等公开方法经 `callTyped` 进入 `internal/rpccall/read`。运行时从 `internal/rpccall/methods` 装配 `ReadPlan`，由 read 依次执行参考点建立、收集、准入和裁决。结构化值按方法经 `internal/client/values` 交付。 |
| `Anchor*` 和按移动 tag 查询 Block／Header | 独立锚定经 [anchor.go](../../internal/client/anchor.go) 调用运行时参考点服务。Block／Header 走同一已注册的读取计划，在同一次调用内建立参考点、按 hash 请求并绑定响应。 |
| 交易写入 | [internal/runtime/write.go](../../internal/runtime/write.go) 编排广播和同步回执等待。`internal/ethobject/transaction` 校验签名交易并计算哈希，`internal/sources/pool` 调度发送。[broadcast](../../internal/rpccall/broadcast) 解释各来源响应并裁决传播结果。同步入口随后通过已注册的回执读取计划轮询。 |
| NewHead、Logs、Receipts 订阅 | [subscription.go](../../subscription.go) 提供公开入口，[`internal/client`](../../internal/client/subscription.go) 绑定进度回调及固定成员能力。`internal/subscription` 驱动路径和内容交付，`ethadapter` 将交付转换为 geth channel。 |
| `Status`、`Sources`、`Sample` | [status.go](../../internal/client/status.go) 将 `internal/subscription` 的进度快照与已存的来源健康值组合成公开报告。订阅状态历史、停滞判断和日志 worker 随订阅实现维护。`Sources` 和显式发起原始请求的 `Sample` 位于 [diagnostics.go](../../internal/client/diagnostics.go)。 |

`internal/client` 的读取实现按业务归组。`state_reads.go`拥有身份、账户状态与节点状态；`block_reads.go`拥有block、header与height；`transaction_reads.go`拥有交易、receipt与log查询；`contract_execution.go`拥有call、revert、gas、fee与access-list；`simulate.go`拥有模拟。`read_helpers.go`只集中共享typed读与输入校验。原生`ethguard.Client`直接交付业务值与`CallResult`；外围`ethadapter.Client`消费这些公开入口并转换geth类型，两个面共享同一执行所有者。Block 与 Header 共用运行时的参考点和取数流程，各自由其投影构造公开值。回执的 hash 和高度绑定由已注册计划及对象准入负责。

公开SDK只保留原生`ethguard.Client`和兼容`ethadapter.Client`两个执行面，配合ethapi业务模型、rpc数据合同、config、observe及订阅稳定类型。ethadapter 消费 root／ethapi／rpc 公开合同，并使用 `internal/subscription/bridge` 登记交付和上报进度。其依赖受架构互锁限制；根与internal原生执行图不链接ethadapter、ethclient或bind/v2。47项精确签名、channel桥及关闭登记边界均已本地验收。`rpc`不暴露执行计划、resolver或裁决实现。原公开的来源池、读取编排、RPC 方法和投影执行包已移入各自internal owner，无旧路径alias或forwarder；Client.Pool()已退出，诊断首选无I/O的Status，Sources提供健康值快照，Sample显式采集原始响应，均不暴露pool/source执行能力。根包保留订阅入口、类型 alias 和默认策略构造。Head／Logs／Receipts 状态机和状态记录属于 `internal/subscription`。

`internal/diagnostics` 集中 livecanary、shapeprobe、rpcsample、chainlist 与 fieldinventory，连同各自活动 fixture 一起归属。fieldinventory 只服务离线报告和测试覆盖，不能反向成为运行期字段分类规则。采集和离线回放共用rpcsample的批次格式。诊断消费核心，核心生产包禁止导入整个 diagnostics 树；命令、rpctest、testkit和公开验证各留在原有边界。归档decisions与samples保留其历史provenance，不随代码路径迁移改写记录。

公共 `gethcompat` 构造与单源 Simulate seam 退出。`internal/verification/testkit/gethoracle` 仅供测试和显式诊断使用，`internal/verification/testkit/protocoloracle` 仅将独立 geth 编码的测试材料转换为原生协议值；两者都不是生产 runtime。native 执行图不得依赖任何 geth 包。迁移边界见 [兼容政策](go-ethereum-compatibility-policy.md)。

完整块的对象 owner 同时供方法准入、订阅内容证明和 direct raw 解码使用。`block.AdmitBlock` 保留通过完整 shape 编码与承诺检查的 `FullBlock`；方法复用保留的规范值与叔块证据，订阅按需从规范块解析交易，不再经方法 catalog 绕行或对原文执行第二次 Encode。未知字段在来源官方准入后提取，同源叔块调用仍保留独立来源证据。`block.DecodeWithEvidence` 共用该对象的 header/body 投影与生成构造，保留 direct raw 的 header/hash、payload、空非空根及叔块证据检查；它不证明完整交易 trie。`client/values` 只做公开值交付、NotFound 与错误映射，已准入的 Block 仍仅检查生成形态，不重新要求已从 Value 剔除的叔块 bodies。

目录必须隐藏实际行为并拥有清楚的 seam；不为视觉分组创建浅层 forwarding package。`internal/rpccall/methods` 保持一个生产模块，不因文件数增加就拆成名词包。

独立 `Anchor*` 通过运行时参考点服务查询，要求 `Corroborated` 证据。移动 tag 的 Block／Header 查询和其他业务读通过已注册计划进入共享 `ReferenceStage`，单源可使用 `Forwarded` 参考点。建立失败时，读取决策保留该次调用已经形成的参考证据。

`internal/subscription` 是三种订阅的唯一执行 owner，root 提供公开入口及类型，`internal/client` 负责与 Client 生命周期接合。该 owner 通过注入能力编排，不拥有连接实现；固定成员快照回调保持查询/策略验证与成员获取的既有顺序，Source 的订阅、unary 与真实 Response 能力由调用方提供。Logs与Receipts的私有`contentSubscription[E]`只共用typed FIFO、版本提交、预算、请求登记、租约、窗口审计和关闭完成屏障；泛型参数仅表示交付值。各方法保留具体内容准备、过滤、证明、重试和公开事件。Receipts使用`internal/rpccall/adjudication.CanonicalOutcomeResolver`固定成员裁定，`pool.Source.Call`保留真实Response，`CallContext`只作投影；不新增通用pipeline或另一套Q算法。旧收据channel、事件Aggregator、Pull探测及累计票据预算已从工作区移除，最终方法验收状态见路线图。

Head主锁串行拥有来源 SourceEpoch／attempt 代次的准入与退休、路径状态和停止；每个runSource唯一拥有inner及锁外退订，生产机会耗尽与wg实际退出分开。reapWork只等待实际工作再释放工作资源，owner watcher独立保护未消费队列，并由各订阅Close单独等待。锁方向为Head→queue/gate/budget、content→budget；网络、等待和Estimate位于主锁外，不引入Head/content嵌套锁。`Client.Close` 封闭内置桥接的登记、取消 owner、关闭 pool，并等待已登记的适配器完成交付。登记锁外执行停止与等待。直接创建的原生流仍以自身Close作为完成屏障。NextWithBudget先取得接收方额度再释放原生租约，Terminated／TerminalError独立发布稳定生产终态；Close仅短暂获取读取锁等待移交结束，清理等待在锁外完成。

显式内存策略通过 `subscription.Resources/PreparedRound/Round` 注入 Client 的同一 A/R/D，接口归订阅，实现在 runtime；来源继承本轮限额，经 pool 返回完整 `rpc.Response`。client 在状态/桥接登记前取得有限 setup entry，建流 R 成功后交接。Head 通知和恢复拉取使用完整轮次 A，取消后的有界退订使用建流时已有的每源 R 控制工作区。局部预算同时满足 producer 已退出与持有清零才释放全局 R；FIFO 及外移审计可继续持有。typed Head 投影在源事件退款前完成，其新增壳额度在发布前取得。streamrpc 仅依赖 wire codec 和中立 transport/rpc，通用 JSON 安全限额由 rpcwire 引用单一来源。Logs/Receipts 在同一 setup entry 下以 A/D 检查原 filter，组合 Head+内容 R 成立后才启动。订阅拥有唯一 ContentResourceSpecs 标量公式；runtime 复用它确定最大单轮。block/receipt/header/resolve 分轮使用 A，留存产物先交局部 R，resolve 独立取 A/D；两个局部 owner 均退休且持有清零才归还组合 R。局部容量和取消原因同锁提交。

未知字段的暂存、去重、来源列表与交付复制由 `adjudication.ExtensionWorksetBytes` 声明，runtime 和 read 将其纳入现有整次工作集；不另建账本。旧完整 Core 字段诊断及其专项预算、逐叶投票和截断出口已退出。sourcecapture 的唯一 `Capture` 继续独立拥有显式原始材料的 E 金额与留存，client 的 `ResultCapture` 拥有一次结果发布；必要副本仍在同一 A/E/D 内完成。

R8c1 的 unary/Sync 适配调用通过 std-only `internal/client/adapterbridge` 合同进入同一个 client owner。root 仅转发；client 以精确短命 view 复用 native body，并拥有 From/native/To/audit 的唯一生命周期；runtime 选择完整金额和3/4代 E，ethadapter 拥有 geth shape、转换与有限报告。架构门只额外允许这一精确合同包，不开放整个 internal/client；一级 internal 目录仍为12个。

R8c2 的三类订阅也通过该合同接入同一 owner。client 持有 setup view 与 Bind/Commit coordinator；runtime 持有完整 setup A、bridge whole R、最多8个 local token 及其 D 能力。ethadapter 的共用 subscriptionFlow 拥有转换、FIFO、sender 与终态清理，ordinary 保留原转换额度及能力集。input 在 From 前转交 whole R 的私有槽，work 实际退出后清除；原生 R 成功即退 setup A/entry，coordinator 放行后才启动三 worker。退出 join worker/native、交付终态并清图后，runtime 退 whole R，再 Complete/Done/detach。Head 队列只在目的支持 Process 时投影于 D，nextMu 保 FIFO 与 Close join，q.mu 不跨 D 等待。

R9a 在 runtime 原 `memoryBudget` 内加入固定 observe/enforce 模式、非授权观察句柄及标量快照，复用 A/R/E 字段和同一把锁，没有第二账本或观察 owner 表。read 拥有唯一纯 native 工作额公式及真实壳分项；runtime 的纯默认 plan 组合拓扑、raw/write 下限、连接和证据声明，并提供 borrowed 配置长度下限。R9b 已接通公开 `MaxMemoryBytes` 与 `Status().Memory`：零值沿原业务流程仅记录，正值按纯 plan 装配既有受控能力。client 拥有普通/adapter 精确 view 根和真实 E，runtime 拥有 Sync 各轮及唯一账本，transport 拥有 HTTP header/duplex 代次，subscription 拥有局部预算及原 watcher 的观察引用。观察接口不授 Process/Reserve/网络能力；关闭后仍被调用者保留的流只留 ledger factory，不反向持 runtime/pool。

R9c 的 `adapter_memory_test.go` 与 `adapter_subscription_memory_test.go` 现归 `internal/verification/facade`，通过公开 Open/Status 验证17项真实适配链，已移除 testdata 构造桥。公开内存配置与普通观测测试，以及 `memory_measurement*_test.go` 同归该包；测量与常规验收共享同包适配链夹具，不复制或另建生产 owner。测量只在显式选择 case 时运行；`scripts/memory-budget-measure.py` 编译 facade 测试包一次，再顺序启动独立进程，输出完整 fixture/input 指纹、业务分类、Status 与 heap/RSS 时间线。历史测量的源码路径与指纹保留原记录，迁移不改写旧证据。合包会改变测试二进制和进程初始化基线，新测量须以自身输入与二进制指纹记录，不能将路径迁移视为性能等价证明。结果与已知突发入口边界见 [R9c 实测与最终验收](../benchmarks/memory-budget-2026-12-04/README.md)。

### 包内职责导航（2026-12-05）

文件整理保持上述包边界与单一执行 owner；后续具体响应形态迁移按已确认合同收紧来源接受域并替换字段交付机制。类型与其复制方法共处；同一账本的申请和退款相邻；普通与受控执行的同一业务拉取共处。文件数量用于描述结果，不作为职责清晰的判断标准。

| 包 | 从哪里读职责 |
| --- | --- |
| `runtime` | `runtime.go`/`composition.go` 装配；`memory_policy.go` 校验策略与结构下限，`memory_plan.go` 给出纯默认金额；`memory_budget.go` 拥有同一账本、租约和常驻申请/退款；`call_admission.go` 拥有 entry、完整准入、输入/证据凭证及释放。`memory_observation.go` 是同账本观察内核，`observation_plan.go` 是观察金额计划；D、连接、订阅及 adapter 保留各自完整职责。Sync 跨轮状态与 retained 公式同归 `transaction_session.go`。 |
| `rpccall/adjudication` | `request.go` 扫描和冻结输入，`request_encoder.go` 完成有界编码；`read_plan.go` 描述执行计划，`reference.go` 集中参考需求和重写，`invocation.go` 冻结成员与上下文；`corroboration.go`/`canonical.go`/`outcome.go` 提供共同裁决规则，Strict、Median、CallRevert、SingleSource 算法保持独立；`extensions.go` 只按 Path 与原始 Value 去重最终支持来源的扩展，`extension_workset.go` 拥有唯一 checked 存储声明；旧逐叶聚合文件已删除。 |
| `subscription` | `memory.go` 拥有局部预算和转移估算，`resources.go` 声明受控/观察合同，`resource_rounds.go` 准备完整轮次并持有跨轮产物；Head 的生命周期、来源尝试和恢复分别在 `newhead_subscription.go`/`head_sources.go`/`head_recovery.go`；Logs/Receipts 的生命周期与内容拉取分别在 `*_subscription.go`/`*_fetch.go`，普通与受控 supplier 相邻。`block_content.go` 拥有两种内容流共享的交易取数和完整区块承诺证明，`logs_content.go`/`receipts_content.go` 保留各自交付投影。共享内容错误归 `content_subscription.go`，来源能力归 `source.go`，进度和稳定终因归 `status.go`；默认策略跟随各自流类型。 |
| `rpc` | `request.go`/`reference.go` 为请求与参考，`response.go`/`sources.go` 为响应与来源事实，`decision.go`/`write.go` 为裁决合同，`evidence.go` 为字段和来源材料，`errors.go`/`values.go` 为错误与纯值。各类型的 Clone 跟随类型；包文档统一说明错误共享与可变数据复制合同。 |
| `rpcschema/gen`／`response` | `response.go` 编译共享形态并证明边界；`emit_response.go` 生成 reader／validator／selector，`emit_response_walk.go` 生成投影、未知遍历与前缀界，`emit_typed_response.go` 连接公开类型。所有产物来自同一 IR。 |
| `rpcschema/codec` | `hex.go` 拥有严格十六进制原语及调用者输入所需便利；`decimal.go` 拥有精确十进制数值及 ratio；`json.go` 拥有 JSON 字符串、相等和编解码。来源响应不在检查前使用宽松转换。 |

从资源生命周期定位时，先看 runtime 的账本和调用凭证，再沿 client 的执行/交付与 subscription 的轮次/转移回到最后持有者。subscription 拥有资源接口、runtime 提供实现的方向保持不变；观察句柄不授予执行能力。`methods` 的一 RPC 方法一文件、协议原语与平台 build-tag 文件继续保留。

### 响应事实与裁定的模块归属（2026-11-21，已验收）

公开诊断首选无网络I/O的`Client.Status()`，包含来源健康和有界订阅摘要。底层诊断还提供`Client.Sources()` 的 `SourceSnapshot{Source rpc.SourceRef, Health observe.HealthSnapshot}` 值快照与 `Client.Sample(ctx, method, params...)` 原始采样进入。`HealthSnapshot` 的定义属于 `observe`，pool 只生产该数据。`Sample` 复用 client lifecycle、单次参数冻结及 Collect 的来源顺序、eligibility/健康和默认 latest-tip gate，使用单次调用的总context边界，无期限时应用内部有限默认；完整返回 `rpc.Observation.Response` 与 Attempted/Source，Evidence 为空，不做 reference、admit 或裁决，也不经过限额 capture。收集错误与已有 observation 一同返回；响应可变字节由调用方独占。soak 的 deep-dive 保持第二轮真实请求与 Normalize 聚类。公开 API 不暴露 pool/source 执行句柄；pool 唯一生产工厂为 `NewWithMembers`。

本轮响应结果模型采用通信交换与回答含义两个事实域。`rpc`拥有可交付的中立Response及裁定事实；`internal/sources/transport/{http,wss,ipc}`产生实际通信事实，`internal/sources/transport/jsonrpc/rpcwire`拥有信封及请求关联；`internal/rpccall/methods`及对象模块解释方法内容；`internal/sources/pool`负责调度与健康，`internal/rpccall/read`编排并消费解释结果，runtime 组合执行操作，root 负责公开交付。Decision与operation不成为新的网络层。

逐源数据使用同一个`rpc.Response`：`pool.Emission`附加Source、Attempted、RTT和同源准入evidence，`rpc.Observation`继续携带它，不复制平面的value/error三元组。`Answer.Interpretation`记录方法准入、完成验证、拒绝、局部候选排除或内部失败；它不重写Exchange，也不删除原Answer.Kind与载荷。候选高度不适用属于局部排除，不能伪造来源未回答。错误投影和候选资格读取集中在Response；下游不从error反向重建协议答案。

内部执行接口统一为`adjudication.Resolver.Resolve → adjudication.Outcome`，声明跨源能力的resolver通过`ResolveCorroborated → Outcome`消费冻结Basis中的构造规则。Outcome拥有本次解释形成的方法判断及来源关系；输入Observation继续拥有通信及协议事实。公开`SourceSummary`把两者投影为Exchange、Answer摘要与Relation，不保留另一份完整result。健康与事件只消费这些判断，不能再次Normalize或CanonicalOf。canonical resolver仍因输入是已处理结果而保留独立入口，它不是可选Outcome旁路。

`rpc/response.go`拥有两层事实及其合法性检查，`rpc/sources.go`拥有公开来源摘要，`rpc/decision.go`与`rpc/write.go`拥有可交付的裁定及写入数据。`internal/rpccall/adjudication/outcome.go`拥有逐源判断与摘要投影，`internal/rpccall/adjudication/corroboration.go`拥有支持门槛、候选排名投影及共同裁定规则，`internal/rpccall/broadcast/write.go`拥有传播裁定及本地交易hash绑定。`internal/client/call_result.go`、`internal/runtime/write.go`与`internal/client/result_capture.go`分别拥有操作结果、同步等待和复制交付；根包只公开相应入口与类型。公开数据合同不导入执行引擎；内部算法直接消费这些合同，不保留旧路径的别名或转发入口。

用户确认无兼容负担，允许直接替换旧接口和结果表示；全部消费者与测试在同一专题迁移，旧出口与临时转换必须删除后才能验收。文件继续按实际业务职责组织，不建立浅层分组包或平行V2实现。详细执行合同在现有module-simplification总纲及ethguard模块记录中维护；整体迁移已通过全仓验收，订阅生命周期专题保持独立。

### 方法自治组织

全部注册读方法采用同一组织：每个方法文件拥有自己的 RPC 名称、公开业务接口映射、现有 MethodSpec／只读 MethodDescriptor，以及方法特定的准备、业务校验与请求绑定。公开 Go 签名仍在 root／ethadapter；一个底层 RPC 策略可服务多个公开入口，不为目录整齐复制策略。

`spec_inventory.go` 与 catalog 对全部方法只收集其所属文件给出的定义，不再次展开配置；集中方法名称表已退役，每个 RPC 拼写由其方法文件唯一声明。方法之间不得调用对方的准备或校验函数；共用对象校验和编码依赖相应 internal/ethobject，通用 codec 依赖 internal/rpcschema/codec。按方法的白盒测试随同名文件，跨方法输出一致性与公开路径测试仍按既有验证 owner 保留。

本小节仅说明方法文件的知识归属；方法自治的文件组织本身不改变方法集合、兼容规则、quorum、保护域或证据合同。本轮整体架构收敛另含明确的 SDK 接口收口，公开边界以上文为准，不能把这项局部组织约束理解为整轮无 API 变化。后续模块优化可以重选内部接口和表示，但须依据明确目标及行为验收，不借组织整理移除能力。

官方字段和分支的完整约束由 `rpcschema/gen` 编译到 `response`；`ethapi` 的私有 parser 复用该 reader／selector，负责公开类型构造与合法表示规范化。方法文件只拥有方法接受域、请求／参考绑定与 processor 装配；共享对象的协议转换、内容一致性和规范编码留在 `ethobject`。Receipt／Log 的查询、订阅和 typed 入口共用同一对象检查，`client/values` 保留交付与错误映射职责。

来源原文只读。`ProjectResult` 或命名模型投影先校验具体官方形态，再生成独立的官方 JSON；它不补字段、不折合非法 null、不修复 hex。交易不会把其他分支成员补回 Core。`hexcompat.Transaction` 仅服务调用者交易输入，Filter 的调用者便利由 `log` 的输入代码拥有。Syncing 的对象 owner 额外保持 false-or-progress 方法规则；完整生成与表示合同见 [wire-codegen](wire-codegen.md)。

## 2. 依赖与稳定 seam

```mermaid
flowchart TD
    Adapter[兼容 ethadapter.Client] --> Facade[原生 Root Client]
    Adapter --> Bridge[internal/subscription/bridge]
    Facade --> Client[internal/client]
    Client --> Bridge
    Client --> Runtime[internal/runtime]
    Facade --> Values[internal/client/values]
    Client --> Values
    Client --> Subscription[internal/subscription]
    Subscription --> Values
    Subscription --> Sources[注入 Source 能力]
    Subscription --> Objects
    Subscription --> RPC
    Subscription --> Engine
    Subscription --> Port
    Runtime --> Pool[internal/sources/pool]
    Runtime --> Read[internal/rpccall/read]
    Runtime --> Methods[internal/rpccall/methods]
    Read --> Projection[internal/rpccall/fieldprojection]
    Runtime --> Reference[internal/chainpath]
    Runtime --> Values
    Runtime --> Engine[internal/rpccall/adjudication]
    Runtime --> Broadcast[internal/rpccall/broadcast]
    Broadcast --> Engine
    Runtime --> Adapters
    Read --> Engine
    Read --> Pool
    Read --> Stage[ReferenceStage seam]
    Runtime -. 实现 .-> Stage
    Methods --> Engine
    Projection --> Engine
    Projection --> Shape[internal/rpcschema/response]
    Engine --> Shape
    Objects --> Shape
    Models --> Shape
    Shape --> Codec
    Shape --> JSON[internal/jsonsafe]
    Engine --> RPC[rpc 数据合同与纯值函数]
    Methods --> Objects[internal/ethobject]
    Methods --> Codec[internal/rpcschema/codec]
    Objects --> FromRPC[internal/protocol/fromrpc]
    FromRPC --> Protocol[internal/protocol]
    FromRPC --> Models[ethapi]
    Objects --> RPC
    Pool --> RPC
    Pool --> Port[Transport Port]
    Adapters[Native HTTP WSS IPC] --> Port
    Reference --> Standard[仅标准库与已验证路径值]
    Runtime --> Objects
    Subscription --> Reference
```

箭头表示依赖能力或契约。`internal/chainpath`仅拥有已验证路径上的固定多数选择算法，不导入项目包、不采集网络响应。runtime 的 `ReferenceStage`／`ReferenceService` 通过 pool 收集完整区块头，交给对象模块验证承诺，再使用纯路径算法选择当前可支持的最高共同块。`ReadPlan`声明请求的参考需求、按来源执行的 Read／Bind 和结果投影；read 在同一 Invocation 与冻结 Basis 内编排，记录参考及依赖证据，不嵌套另一轮顶层 Aggregate。

构造入口统一按固定配置源数选定规则：0 源拒绝、1 源 Forwarded／Floor=0、2+ 不同源 Majority／Floor=2。业务 reference 与独立 Anchor 共用建立算法，由 adjudication 按用途与冻结 Basis 判定可用性；单源业务允许诚实 Forwarded pin，独立 Anchor 仍要求 Corroborated。Open/OpenContext 消费共享`ethguard.Config`，Adapter复用同一执行所有者。

硬规则：

1. Interface 由消费者定义；Transport Port不携带方法resolver装配，纯路径算法只消费已验证路径值。
2. Adapter 负责协议、传输形状和生命周期，不做 admit、quorum、conflict。
3. `rpc` 只保留公开数据、协议合同与纯值函数，不导入内部执行包。Resolver、ReadPlan、Outcome 与裁决机制属于 `internal/rpccall/adjudication`；canonical 处理 seam 属于 adjudication（`internal/rpccall/adjudication/canonical.go` 的处理类型）与 read（invocation 私有的路线冻结与每源处理阶段）；方法 processor 属于各自方法文件，经 MethodSpec/ReadPlan 声明装配——rpc 不解释字段，read 不解释 schema，plan 是唯一通道，无第二份注册维度（合同见下文“Canonical 单源处理路线”）。
4. pool 不解释 Ethereum 方法参数；read 不解释字段表；生产不导入 verification／testkit。
5. 只有一个 Composition Root 和一个原生 typed 实现。ethadapter 转换公开 geth 类型及 NotFound sentinel，通过内置桥接登记 channel 交付；原生客户端负责执行、重试、JSON 接受和证据。Core以审计补全的ethapi模型接受业务对象，原生错误归 rpc 数据合同，普通标量编解码不依赖 geth。对象、typed 与订阅内容检查统一消费原生协议投影；RLP 使用仓库内 Go 实现，核心直接导入及完整原生编译图均禁止所有 geth 包；协议层不得反向依赖 RPC 或执行层。
6. 对象结构、编码与请求绑定只属于 internal/ethobject 单树；对象允许依赖 rpc 数据合同，禁止反向导入 adjudication、methods、read、pool、projection、runtime 或 root facade。标量原语属于 rpcschema/codec，离线生成器属于 rpcschema/gen；生产不得导入 testkit 的 encoder coverage helper。
7. 订阅仅由 internal/subscription 执行，允许消费 adjudication 及中立 transport port；禁止导入 root、pool、runtime、methods 或具体 transport。白盒测试随 owner，公开入口验收归 `internal/verification/facade`，仓库级契约归 `internal/verification`。
8. 生产当前装配 native HTTP／WSS／IPC；endpoint 纯解析拥有传输推导与身份，config 统一规范化，runtime 消费已冻结目标并选择 dialer，pool 保存构造期有界订阅能力。IPC复用共享双工核，平台拨号与消息边界属于传输模块。SDK 不暴露 HTTP adapter 开关或 dialer 注入。geth 的具体 client／rpc 仅用于现有静态 interlock 允许的测试和显式诊断，历史观察保持原 provenance。
9. 核心生产包禁止导入整个 `internal/diagnostics` 树，包括未来新增子包。interlock 按包边界排除 cmd、examples、rpctest、diagnostics、testkit、verification 消费树，其余生产包默认受保护；新增核心 helper 不需逐包登记。诊断目录迁移保留原始 fixture 内容与历史 provenance。

## 3. 单次读取与阶段所有权

一个逻辑调用拥有一个 Invocation 和冻结 Basis。reference 与业务轮共享该身份，不嵌套 Aggregate；成员故障、gate 或准入拒绝均不缩小分母。

```mermaid
flowchart TD
    Input[调用方 Go 值] --> Admission[有界预检与整次准入]
    Admission --> Snapshot[一次受控序列化与完整 JSON 安全检查]
    Snapshot --> Prepare[owned 语义请求／默认值／方法准备与 pending 检查]
    Prepare --> Reference[共同 reference／重写]
    Reference --> Wire[最终冻结参数：wire 与 Prepared 同字节]
    Wire --> Receive[收集：协议信封与方法正文分离]
    Receive --> Safety[完整方法正文 JSON 安全检查]
    Safety --> Official[具体官方形态／对象准入／同源绑定]
    Official --> Candidate[规范候选与原始未知 token 分别保存]
    Candidate --> Resolve[固定 Basis 裁决与支持来源冻结]
    Resolve --> Delivery[官方 Value／合格来源 Extensions／typed 交付]
```

### JSON 阶段与信任边界

此流程是所有注册读取的共同约束，不是另一套方法注册表。`read` 拥有阶段顺序，`jsonsafe` 拥有整域安全，生成层拥有具体形态，`ethobject` 拥有对象一致性与请求绑定；resolver 只消费已记录的逐源事实。方法不能用额外的 raw 入口跳过其中一层。

**请求入口：先冻结表示，再解释语义。** 有界预检只借用调用方值统计资源形状，不能据原生 Go 类型决定 reference／pending。取得根调用预留后才序列化；任意用户 MarshalJSON 只执行一次，回调返回后先检查产物再复制，期间不持有 processing permit。完整快照必须在解码和任何 reference 网络之前通过 JSON 安全检查；语义解码使用 `json.Number`，不能经 float64 丢失整数。原生 string、命名类型、RawMessage、map、struct 和自定义 marshaler 只要产生同一合法 JSON，就必须进入同一安全路线。nil 参数列表与空数组保持区别。

`MethodSpec.Prepare`／`ReadPlan.Prepare` 消费库持有的只读语义请求，返回库持有的准备结果；不得改写调用方对象或引入第二次用户回调。准备结果必须在 reference 推导前形成确定的 JSON 语义。Simulate 的生成请求校验属于该阶段，不再拥有独立的调用方快照路径。声明的可选参考默认值按解码后的 null／缺失物化；`eth_createAccessList` 和 `eth_estimateGas` 使用 latest。必填参考不因这条规则自动获得默认值，pending、显式 hash／高度和 requireCanonical 继续遵守各方法合同。

**参考与发送：只允许库持有值发生显式转换。** requirement、pending、rewrite 和后续来源处理不得分别读取调用方值或不同次 marshaler 输出。reference 只在本 invocation 的冻结 Basis 上建立；失败不发业务请求。最终参数冻结后的同一快照同时供 wire 与 `Decision.Prepared` 使用，处理路线和来源准入读取其只读语义。调用方序列化一次不等于库持有值只编码一次；默认值、方法准备和 reference 重写后的编码属于受控转换，不得借此再次执行用户代码。无变化路径可复用既有快照，不用整树相等比较猜测是否发生改变。

**接收与解释：信封不是方法结果。** transport 保持自己的 ID、result/error、正文限长及历史信封兼容合同；不以方法 JSON 检查静默改写信封接受域。只有成功 result 能进入成功处理器；只有声明支持错误语义的方法才解释 RPC error。参与该语义的错误正文也先过完整 JSON 安全检查。完整文档的非法后缀、decoded 重复 key、超深／超多值／超限正文必须在 null、NotFound、空数组、分支选择及任何依赖查询之前拒绝，未知子树不能豁免。

`jsonsafe` 统一正文大小、深度、每对象 key 和整文档 value 上限；字符串解码遵循 `encoding/json` 既有 UTF-8／转义语义，不另造一套解码规则。成员名按解码后的精确字符串匹配，重复检查先于投影；大小写别名是未知 key，不能替代官方字段。只有 JSON 的四种空白可围绕 null；非法空白和超限空白不能变成合法缺失值。合法 null 的业务含义由方法决定，不在共享 parser 中统一成成功或失败。

同一未修改正文只在其信任入口执行一次完整安全扫描，并以不可伪造原始字节的 `jsonsafe.Value` 视图或已检查的类型值向下传递。来源处理槽把同一个视图交给 canonical／checked 方法处理、reference 绑定和未知字段提取；只有这些消费者结束后才释放原文。Strict、Median、Local 和 eth_call 的增量评估、最终裁决只读保存的比较值、规范正文与来源事实，不重新执行方法处理。`*Checked` 入口只消费该视图，禁止用 raw 字节加一个可信布尔值绕过检查。独立 raw 解码与离线 resolver 仍各有输入安全门，但安装了 checked 处理器时共用其解释内核。typed 投影优先使用生成的 nullable 结果构造器，一次完成完整安全与形态检查后再处理 null；不在每个 helper 上先 Validate、再交另一个 raw parser。投影／编码／拼接确实产生新字节时才建立新安全边界，不把相同 raw 在多个层次重新包装为“新输入”。

**对象与材料：校验对象，不修复来源。** 先验证原始具体官方形态，再作协议计算、声明一致性和请求绑定；required、nullable 与类型分支不能由零值或别名补齐。交易 raw 解码必须复用 owner 的 payload hash、protected legacy chainId 和包含上下文检查，不以“能重建 hash”代替完整准入，也不扩张为 sender recovery 或 inclusion proof。规范 Value、来源证据与未知字段分别存储，只有前者参加既有官方比较。

未知 value 的原始 token 不能进入会 compact／重编码它的通用 JSON encoder。范围日志等组合读取先验证各子结果及同源绑定，计量后按最终顺序直接拼接借用的完整行 token，再检查组合文档的全局安全界；每个子结果合格不代表总字节／总 value 数合格。借用视图保持原数组存活，因此同时限制累计原文留存与最终输出字节。仅允许重建数组标点和外围空白，不改写未知 value 内部空白、键序、数值或转义。

**raw 与 admitted typed 入口有不同前提。** 公开 raw 解码和订阅原始事件没有上游准入证明，必须走完整安全与对象检查；null 判断不能提前返回。内部 `*Admitted` 投影只消费对应成功方法提交的 `Decision.Value`，仍检查最终字节安全和公开形态，不重跑已经完成的协议计算，不得用于任意 raw 字节。规范编码、范围拼接和 typed 构造各自生成新字节时，都不能继承旧正文的大小保证。

**失败与生命周期保持原归属。** 请求非法在发网前返回；来源正文、对象或绑定失败记录相应来源 fault，该来源不贡献支持但仍在冻结分母；库内资源拒绝保持健康中性。主裁决失败不交付 Value／Extensions，合法 null、revert 与后处理错误按返回值合同保留各自已形成事实；不能靠重试另一条 raw 路线、降低门槛或选另一来源掩盖失败。敌对输入必须在正常验证流程中拒绝，不能依赖 panic 恢复代替边界检查。早停冻结支持与扩展资格，晚到结果只做 I/O 清理及健康收尾；预留直到真实清理与交付完成才整体释放。

新增或修改方法时，必须在已有 owner 上说明：默认／null／pending、具体形态、对象与请求绑定、规范值、未知 token、资源界和错误出口。验收至少包含等价 Go 表示、一次回调、非法完整文档、合法／非法 null、分支 required／nullable、错误绑定、固定分母、组合结果上限及 raw／admitted 调用链；不接受只测 resolver 或源码文本互锁替代这些行为。

`AdmissionCaller` 是 invocation/source 级依赖，由 coordinator 注入，不能放入静态 spec 或让 resolver 执行网络。

投票 fan-out 在全部请求结束时冻结 context 的终止类别与原因，分别保留 `Err` 和 `Cause`。聚合出口将两者映射为 collection error：自定义原因不替代 `context.Canceled`，调用方 deadline 保留 `context.DeadlineExceeded`；内部采集 deadline 仍是轮次故障。多数完成取消以 `ErrDecisionComplete` 区分，不作为未完成来源的健康失败。Client 生命周期入口只补充先发生的 owner-close 归属，不把调用方先发生的取消改判为关闭。

### Reference 声明

`ReferenceSpec` 的 `Kind` 表达 none／hash-at／height-at／height-fields-at，`ImplicitTag`声明无显式区块参数但依赖时间观察的请求；`Positions` 是字符串参数位置，`ParamPos` 与 `Fields` 是对象高度字段，`EIP1898` 表示同一位置的对象形态。requirement 和 rewrite 来自同一声明，不再独立猜测。level 来自请求；safe/finalized 不复用 latest evidence。字段缺省、mixed tags、显式 pin、pending 和 requireCanonical 的逐方法行为见 [引用矩阵](moving-tag-matrix.md)。

`ReferenceStage`由runtime驱动完整头采集、校验和缺失父路径补取，再调用纯路径选择算法。每次invocation建立自己的参考，无跨调用缓存；明确高度保留该高度，safe/finalized保留请求层级。裸number/hash字段不能代替完整头。resolver不读取URL、不持有连接、不建立参考。业务`ReadPlan.Read`与`Bind`在同一调用边界内执行来源依赖：日志按完整冻结路径逐块按hash读取，feeHistory校验窗口头承诺，交易和回执校验来源报告的包含块；失败保留对应阶段证据，不缩小多数分母。

### Resolver 能力

方法编译声明选择 Strict、Median、Local 等算法；执行计划不再另存 resolver 类别或 `RequiresAgreement` 标志。raw 路线以 `CorroboratingResolver` 的实际能力确定固定成员裁定与保证门，canonical 路线消费自身的处理和裁定合同；描述标签不能替代可执行能力。

| 类别 | 现行能力与语义 |
| --- | --- |
| Strict／CanonicalStrict | raw Strict 接收原始观察；CanonicalStrict 只接收已处理观察；两者共用裁决内核 |
| Block 方法 | 单次 ProcessCanonical 验证请求和对象，以 canonical bytes 聚类；Bind 校验已建立参考的高度与 hash；runtime 建立参考时要求完整头自洽 |
| CallRevert | execution 与 data 独立裁决，共享 Outcome 内核；data 弃权不冒充 Reject；provider 文案只是上下文 |
| Median／Local | 强制返回逐源Outcome；普通解析与编码，Selected 封顶；构造规则与字段观察均不赋予 agreement |
| Forward／pending-local | 强制返回逐源Outcome；只判断实际处理的来源，后续来源保持未评估，不推导跨源一致 |

SDK 成员与 Corroboration 在构造时确定，read／runtime 接收值配置；不再有共享可变配置、Set／Snapshot 或可选 snapOK 分支。每次 invocation 仍在请求前冻结成员身份和规则副本到 Basis。生产 Strict／CallRevert 与唯一 canonical 入口消费该规则；直接引擎与 reference 的 raw resolver 保留各自真实构造合同。Required 由实际 resolver 形成，coordinator 核对输入与冻结成员一致，不能在 Validate 后覆写 Required 或 Basis。详见决策 0074。

配置只保留现行能力。旧 AnchorCacheTTL 字段及迁移专用校验已删除；YAML 未知字段仍由通用配置解析拒绝，reference 每次调用重新建立。原始材料捕获必须提供明确预算，不保留过渡默认值。见决策 0075。

Resolver只要求Resolve；Normalize是MethodSpec／ReadPlan独立能力；准备、准入及reference属于ReadPlan。MethodRule直接读取resolver与plan声明，CanonicalOf直接读取编码能力，不再遍历装饰链。Outcome是Resolver本身的强制合同，不是额外的可选能力。编译校验resolver种类、KeySource投影以及processor 与 raw resolver／encoder 的互斥关系；agreement直接来自可执行能力，不另存或同步第二份agreement标志。运行时对执行合同和Outcome覆盖矛盾返回内部合同错误。KeySource 不从 encoder 是否存在推断；normalizer+encoder 可表达窄键与较宽值，具体装配见生成索引。Block 方法不拥有 resolver wrapper；对象准入由 processor 一次完成。head 身份、full/header/null、请求绑定和 body 承诺分别验证。

### Canonical 单源处理路线

`CanonicalProcessor` 接收冻结语义请求、来源原文与同源 caller，返回不可变 `CanonicalResult`。结果只带 canonical JSON 与可选准入 evidence；不带来源、请求或跨调用缓存。合法 null 是非空的 `"null"`，零 result 表示无成功结果，getter 返回副本。

ReadPlan 的执行合同互斥：raw 路线携带 Resolver；canonical 路线携带 CanonicalRead（Process 与 CanonicalOutcomeResolver），不装配 raw Resolver／Encode。旧 MethodSpec.Admit 与 ReadPlan.Admit 已退出。缺失或混合合同在 reference／业务网络之前拒绝。Normalize 独立供 Client.Normalize、typed 数量解析与诊断工具使用，不参与 canonical 裁决。处理路线在 prepare 末尾冻结一次，后续阶段共同消费。区块、日志和 feeHistory 与交易／收据方法均使用 canonical 处理；canonical pending 直接从已处理成员中按冻结顺序选择，保持 Selected，不重跑方法处理。Forwarded 保持单源选择语义。

显式声明 canonical-bytes 编码的 raw Strict 在普通多源调用中适配到同一已处理路线，继续复用 CanonicalStrict；normalizer-key 与协议错误投票策略保留自身合同。eth_call 的单源执行／data 事实保存在同一 memberSlot，纯 Evaluate 与最终 Resolve 共用双维度裁决内核，只有最终交付构造可变正文与证据。未发布 data 的分支保守等满，不以 execution 多数提前固定可能变化的代表。

- 每可用来源执行一次 processor；canonical resolver 直接消费结果，不重跑 raw normalizer/encoder，不在失败后重试或回退。
- 失败来源保留槽位且无结果；成功必须有结果。非法 JSON、错误的槽位配对、成功缺结果、非零 result+error 是 `ErrInvalidCanonicalResult`，整轮失败，不能归罪 provider。
- 每个源仍完成一次健康 finalizer；完整成功可计健康成功，本地容量排除和内部合同错误均为中性，不新增来源失败或伪造成功。原始协议／传输故障保持自身归因。
- 方法处理失败保持 `admission: %w` 归因、同源依赖捕获和并发槽位语义。raw standalone 路线的 encode/normalize 故障阶段保持原合同。
- Transaction 通过 `Prepare → Candidate.AdmitByHash/AdmitInBlock` 交付已绑定的规范值。`Prepare` 使用生成的具体形态投影与 typed parser；Candidate 单源复用该模型完成协议与包含关系检查。合法 Address 和 HexByte 在分支安全时规范化；其他分支字段归未知，不回填。Block 的非 null 包含字段通过 `inclusion.go` 映射到同一 query 检查内核，手写五分支复制由完整字段回归保护。
- BlockReceipts 复用逐条 receipt 准入已验证的 canonical bytes；保持 null、列表形状、请求、逐条完整验证与绑定的原顺序，成功后才编码数组。整列表的大小和深度由 coordinator 的 `RejectUnsafeJSON` 前置安全门保护；逐条检查不替代整列表检查，不再保留重复准备的 raw Admit／Encode 适配器。
- 两路共用聚类、排序、裁定、verdict 与提交内核；raw finish 保留 encoder 声明门，canonical 直接提交已验证结果。
- 编译只允许 Strict + canonical-bytes 的 CanonicalRead；独立 Normalize 保留，raw Encode 必须为空。CallRevert、Median、Local 保留其语义入口；Forward／pending 的选择不依赖候选聚类来授予 agreement。

### 读取内存所有权与诊断

read 的长期成员状态仅由冻结顺序的 `[]memberSlot` 拥有。收包后在单个处理槽内完成 JSON 安全、方法处理、参考绑定及未知原值提取；默认路径随后释放原体。adjudication 的 CandidateTable 按 SHA-256 与长度选桶、按字节相等去重，仅共享规范正文；逐源证据保持原来源。公开交付复制获选正文，临时 resolver／event 投影视图不再另持平行状态。默认规范/eth_call 路线在校验、绑定及材料提取后，将通信/解释事实保存在既有 AnswerSummary 中并清空完整 Response；摘要和完整响应在同一 slot 内互斥。需要原文的 raw resolver 保留完整 Response，原始入口仍执行正文存在性检查；不再为完整 Core 字段诊断额外保留响应。

主流程分 Prepare、Observe、Finalize 三个所有权阶段；准备阶段先取得完整快照语义，再按上述顺序执行方法准备、reference 与最终参数冻结。纯候选评价不调用方法 hook；早停须保证代表源此前的成员已完成，随后冻结观察，末位 I/O 只负责清理和健康结算。规范处理通过后统一使用 InterpretationValidated，旧 Admitted 中间态退出。

`jsonsafe` 对整份文档先执行语法、重复 key 和资源检查，包括 `MaxValues=1<<20`。`fieldprojection` 消费生成的 `WalkUnknown`，在第一个未知成员停下，保留完整原始 value token；只生成该成员的 JSON Pointer，不展开其内部对象或数组。提取先计量 E/P/V，再精确分配并取得原值所有权。最终 read 按正式 Outcome 的支持关系筛选样本，adjudication 以 Path、摘要和完整字节去重，交付同路径的所有原文版本与来源。未知值不投票、不按旧条数／字节上限截断；失败官方裁决不交付扩展。只有显式审计捕获按自己的预算保存原文，离线 fieldinventory 不参与生产分类。

Client 工作集准入的具体账本由 runtime 拥有，私有实现以同一凭证先取得有限 entry，再登记 owner、等待整次 bytes，清理后整体 Release；两类有限入口/队列按完整金额分类，类内 FIFO，small 保留余量和普通等待后的借用限制保证进展。内部显式策略已接通 26 个 native HTTP 读取方法：27 个注册 read 的 Workload 与可选 RequestFacts 经 Compile 进入 ReadPlan，专属事实位于相应方法文件，无专属事实的方法不安装空 hook，runtime 只消费 Small/Dynamic/Heavy 三档完整 Workset，按固定成员、最大形状和显式系数推导整次金额；client 的唯一 executeOperation 在操作体准备前取得单次凭证，持有至 typed 转换、最终取消检查、finish 与 context 清理结束。read 只接收不可变 ReceiveLimits，请求形状、业务/身份/参考/依赖 cap、累计留存和实际依赖限次在准备或接收前约束；pool/transport 执行完整信封限长，lease 不向下传播。runtime 同时拥有唯一 processingGate，read 的 ProcessingScope、逐调用参考 stage 和 client typed 转换共用它；网络、Recorder/Logger 与用户序列化回调在 D 外，依赖返回后沿原 ctx 重新取得 D，不能嵌套等待。公开 `MaxMemoryBytes=0` 不启用该受控策略，仅记录真实生命周期的名义额度；正值按固定拓扑和唯一声明启用。

同一 runtime 账本也拥有内部 B/E/A/R 总量：B/E 静态扣除，CallReservation 单次取得可选 E 并随根释放；ResidentReservation 非阻塞新增/Resize、独立实际释放，有限 owner 集合同锁检查全局最大单轮需求及 fast 余量。输入为显式内部策略，已知结构下限只校验最低元数据，不是生产总堆公式。显式 Duplex 策略已将固定 WSS/IPC fleet 在 Build 前取得 R，再以窄 release 钩移交 pool；Source 的唯一 retiring 屏障防止旧 reader 未退出时重拨。streamrpc 拥有带 local cap 的 pending 和真实 Done，物理 WSS/IPC 拥有首字节起算的整消息期限与最终读 backing 清理；各层不导入 runtime 凭证。三类订阅已接入同一资源供应接缝。sourcecapture 拥有唯一证据金额函数、固定容量留存和零留存壳；runtime 在完整 A 后单次准备 E 并绑定确切 `sourcecapture.Capture`，consumeCall/read/reference 通过 `EvidenceCapture` 显式复核同一实例，不以 context 中存在 Capture 当作额度凭证。

Close 只封闭准入、唤醒等待并沿原合同关闭 pool/订阅，不新增普通根同步 join，也不代替根释放。HTTP/WSS/IPC 已有独立 ChainIDBounded；pool 冻结所选 dialer 的完整有界读取能力与双工 ceiling，拨号前预检固定成员、探测前回查实例，能力缺失独立于内存不足。实验模式的未支持入口、方法与诊断组合在发网前拒绝。Strict/canonical、eth_call 双维、Median/Local/pending 资源矩阵、native HTTP 扩围和显式双工调用已切片验收；共享 D 的本批验收记录见路线图。受控结果捕获与材料交付已验收：client 在仍持 A/E 时用同一 D 完成 Snapshot 和独立交付副本，再最终检查取消、publishOwned 转移所有权；清私有引用后退款。必要尾部可在取消后借 D，不继续网络。Generic/Anchor/Sample、单轮广播、Sync 跨轮及 adapter unary/Sync/三类订阅已有内部接线与对应历史验收；本轮扩展工作集替换须重新验收。owner 回调已在有限 entry 内登记并在归还前清理；不能视为已发布的总预算能力，参见 [目标合同](client-memory-budget.md)。

Generic/Anchor/RawSample 的 entry kind 与凭证由 runtime 同锁验证。Generic 的 read.AggregateWithLimits 只是原非 strict 算法的有界入口；ReferenceService 与业务 reference 共用 boundedStage 校验/复制，但独立 Anchor 显式保 StandaloneAnchor purpose。Sample 使用完整 Heavy 及唯一最低声明筛查，共用 client 的有限 entry/owner/A 生命周期，不进入 capture 发布流程；raw 方法与参数共享请求界，原 Collect 后必要完整克隆仍借同 D。三类入口的 HTTP/WSS/IPC、取消与退款已独立验收。

单轮 Broadcast 使用独立根种类与完整 Heavy，runtime 拥有唯一写请求界和最低声明公式；typed 的用户编码在 A/E 内、D 外恰一次，runtime 在长度界后才 clone/hash/hex。pool 的 WithBroadcastLimits 在全固定 basis preflight 后传真实双 cap，broadcast 模块以显式 ProcessingScope 在 D 内复制/解释/聚类，窄错误 hook 外移；唯一 SourceResourceCause 驱动写资源终局。发送结束并 join 后在原 A/WithoutCancel 同 D 完成交付，取消保已发送及 Accepted 事实，不自动重试。Sync 由独立 TransactionSync 根持有一个 entry、固定 max(Aw,Ar) 分类及唯一 R，首广播和各回执使用全新 child token；transaction_session.go 负责 exact 身份、生命周期及 checked 3Aw+10Ar+64KiB 公式，memory_budget.go 的唯一 FIFO 内核负责逐轮准入。write.go 的 WaitForReceipt 与普通 BroadcastAndWait 复用同一 polling 内核；产物交 R 后才退本轮 A，轮间 entry/E/R 保留，最终 root R/D 完成独立交付。client/write.go 的首轮 helper 使私有 raw 不跨轮留存；无新普通根 join。

## 4. 后续整体优化的设计标准

当前模块划分是基线。文档阶段先完整说明有效合同、实际实现和差距，保存独立 Git 版本，再实施代码优化。允许重选内部表示、状态和接口；有外部影响的合同变化单独说明，不能把历史实现安排当永久要求，也不能借重写静默改变保证。

先审查 read 的 invocation 状态、阶段结果、fault／health／材料和所有退出路径，再沿调用链逐模块处理。接口应隐藏业务复杂性，减少调用方必须同时掌握的规则；拆包、删除适配器或减少行数不能单独证明改进。实现验收通过真实模块接口，并保留独立反例。

架构 interlock、默认 build 依赖、能力互锁及公开调用链共同验证结构。[方法合同](method-contracts.md)拥有业务保证，[返回值合同](return-value-design.md)拥有结果交付，[验证合同](method-verification-pipeline.md)拥有测试与证据要求。

### 概念归属扫描结论

同一输入在不同信任边界的复核不等于同一事实的重复维护。`transaction.Candidate` 只完成表示准备，尚未取得请求准入；`block.FullBlock` 是完整准入产物；`adjudication.CanonicalResult` 是方法 processor 的不可变移交值。三者不能统一称为“已验证对象”，也不授权跨调用缓存。

| 当前维护者与重复位置 | 可合并证据／处置 | 必须保留的反例或边界 |
| --- | --- | --- |
| methods／feehistory：生成模型、请求窗口绑定与规范结果 | 已使用 canonical processor，在单源阶段复用准备值；保留完整 ratio、reward 和同源 header 校验 | 缺失／null、非规范输入必须按新接受域拒绝，不把模型复用当作兼容修复 |
| methods／block：`FullBlock` 的规范正文与叔块证据 | 已贯通 canonical 处理；同一 typed Block 供 header、payload 与 trie 检查使用 | fullTx=false、reference/header/null、by-number pending 仍分别验证 |
| ethobject／client/values／client：交易与回执的单源模型及最终 typed 值 | 单源验证复用模型，跨来源仅保留规范正文；最终 typed 构造保留明确交付边界 | 独立 TransactionPayload 是调用者输入；TransactionSender 关系检查与 provider／adapter 错误归属保持独立 |
| protocol/fromrpc／client/values／ethadapter：原生计算共同消费选中 ethapi branch，adapter 独立转换 geth 类型 | 核心扩展字段不再受 geth JSON 二次语法约束；adapter 转换仍可独立失败 | `calculation_boundary_test.go` 保留跨分支开放字段反例；原生 ErrMalformedResponse、用户 ErrInvalidRequest、adapter ConversionError 不可混合 |
| adjudication／read：Outcome 内完成校验投影，`resolveValue` 再 Validate／ProjectSources | 保留 coordinator 接纳边界；健康、事件、证据继续消费同一 verdict，不重跑方法解释 | 自定义 resolver、冻结成员身份核对及派生 fault 去重不能省略；Outcome 不是可选能力 |
| adjudication／runtime／read：ReferenceEvidence 建立、stage 接纳和 rewrite 复核 | 规则已集中于 `internal/rpccall/adjudication/reference.go`，保留不同信任边界 | standalone Anchor 与单源业务 Forwarded 不同；失败的部分证据不等于已建立 reference |
| subscription：EpochGate 并发有效性、HeadTracker 串行路径、内容网络前后复核 | 保留各自生命周期，不合并为一个状态 | 请求期间退休需要完成后复核；provider 内容坏与内部 fatal error 不可统一成 stale |
| endpoint／config／runtime／pool：纯身份解析、可变配置规范化、冻结目标装配和成员保存 | 身份算法只有 endpoint 一个 owner；公开配置可被调用者修改，装配重新解析不是第二套算法 | 显示名不等于 canonical endpoint ID；相对 IPC 路径在配置边界冻结，不能借缓存忽略公开字段变更 |
| observe／pool／client：HealthSnapshot、健康记账和 Activity 展示 | 保留被动数据、生产和显示分工，不增加独立连接状态推断 | observed 不表示就绪，Activity 不决定投票资格；有界错误文本与 Sources 的错误值快照用途不同 |
| runtime／broadcast／sourcecapture：写传播、ReceiptWait 的 LastAttempt／LastObservation、外层材料预算 | 保留各阶段；生产写门槛只使用 `Corroboration.Required`，无调用者的 WriteQuorum 副本及其专属测试已删除 | WriteAccepted 不证明入块；后来取消不抹掉已形成观察，不跨 poll 借票；多个内部轮共享同一公开 operation 的材料预算 |

本轮具体响应合同显式收紧来源接受域并改变未知字段交付，不能再将它描述为纯性能等价重构。此前 WSS 与内存保护的验收记录仍按原版本解释；新的行为、所有权及资源声明以本轮实际回归为准。



### 可读性与结构诊断的处置（2026-11-25）

质量审查把可读性与错误、所有权、资源合同一起验收。工具的重复度、函数长度、值复制和魔数报告是审查线索，不是要求合并或拆分的指令。

| 现有结构 | 保留或收敛依据 |
| --- | --- |
| Block / Header | 共用运行时的请求和参考点路径。读取计划负责 hash 和高度绑定，Block 和 Header 分别调用各自的类型投影。 |
| `internal/ethobject/{receipt,log}` | 编码内核与null/array接受域、请求hash/height绑定在同一对象包；全部消费者直接使用该包，没有转发对象树 |
| `projectSourceFaults` | Exchange→Interpretation→Answer是可消费的原因优先级，直接sourceFaultView断言标识本owner产物；不能用errors.As吞掉包装或Join中的独立诊断 |
| Canonical invocation | prepare在reference及业务网络前校验完整互斥执行合同，缺失／混合合同立即拒绝；状态传递typed能力供唯一显式规则入口resolve消费 |
| Logs过滤 | ethobject/log.FreezeFilterQuery 共享已验证 canonical 副本；FilterArgument 拥有 unary wire 构造及 UseNumber/扩展字段，subscription 拥有 stream 过滤且拒绝未知扩展 |
| 请求快照 | 所有注册读取共用一次调用方序列化与 owned JSON 语义；Simulate 在同一准备阶段执行生成模型检查，最终 wire 与 Prepared 同字节，不保留专用快照路线 |
| 工具与fixture错误 | 普通报告接受writer并返回写出错误；rpctest在提交HTTP响应前完成JSON编码。失败沿已有owner返回，取消后清理不误归RPC协议错误；不为静态规则新增统一错误包装层 |
| 预算公式 | content固定开销、Head工作空间和AtomicMemoryBudget分别在原owner检查乘加/累计可表示性；零配置额度仍表示无额度上限，账本不能绕回。局部公式便于验证，预算数值保持，不抽全局算术helper |
| 剩余测试evalOrder | VotingMembers/Sources/Hash返回附属值时不改变同条return中的指针或slice值，三个报告保留；原三个解码return已显式先decode后return，使顺序直观可读 |
| 内容终止的append | releases连同terminalReserve移交terminal所有者，随后清空旧owner；appendAssign报告不构成丢失租约 |
| 调度常量 | pool的128样本窗口、每源并发/节拍和100ms唤醒兜底各有调度用途；同步写入100ms收据轮询是既有行为策略，不随常量整理改变 |

诊断中的hugeParam/rangeValCopy涉及不可变快照、goroutine交付及调用者隔离，不能统一改成指针。测试中的重复来源回调代表不同投票槽；有限循环的defer保持整个fixture生命周期。剩余evalOrder中的VotingMembers/Sources/Hash读取不替换被返回的对象，Panic(uint256)注释是ABI selector含义；这些均保留。三处先返回变量再在同一return表达式Unmarshal的测试改为显式解码顺序，仅作为可读性改进，不宣称原实现已证明有行为错误。

### 原生信封错误的内存所有权

rpcwire 保留错误的精确 data 原文与 presence，ProtocolAnswer 再取得独立快照。原生错误不缓存 decoded 树；DataError 消费者显式调用 ErrorData 时才生成独立兼容视图，保持默认 JSON 数值及部分溢出结果。响应接收只保存业务必需原文和错误能力，不因诊断便利提前解出整棵树。必要字节副本按精确容量分配；这不等价于完整接收／解码成本已经闭合。

ReferenceStageConfig 的 ResponseLimit 只供 runtime 内部构造和测试注入，覆盖初始头、祖先补取及范围端点的 HTTP 正文上限。零值沿原传输默认值；它不代表已取得固定参考租约，也不进入 Client／YAML 配置。
