# 代码库拓扑与模块所有权

当前工作树的 `internal/` 有 12 个一级目录。下表是日常找实现的入口，具体响应形态与未知字段合同见 [响应聚合合同](response-aggregation.md)，历史路径对照见[目录迁移对照表](directory-layout-proposal.md)。

## 1. 模块地图

| `internal/` 一级入口 | 从这里查什么 |
| --- | --- |
| [chainpath](../../internal/chainpath) | 在已验证的父子路径上选择共同参考块，读取和订阅共用。 |
| [client](../../internal/client) | 客户端生命周期、调用者输入、结果与错误交付。`values` 将原始或已准入的 RPC 值投影为公开 Go 值，供公开解码与读取使用。 |
| [diagnostics](../../internal/diagnostics) | 采样、离线回放、形态探测及 canary 报告。 |
| [ethobject](../../internal/ethobject) | 校验来源声明，核对交易哈希与区块承诺，把响应绑定到请求。 |
| [jsonsafe](../../internal/jsonsafe) | JSON 结构、资源预算与共享响应体字节上限。 |
| [protocol](../../internal/protocol) | 协议类型、RLP、哈希与内容承诺。`fromrpc` 将已检查的 `ethapi` 值转换为协议计算输入。`spec` 存固定材料，`gen` 离线生成 Go 与审计产物。 |
| [rpccall](../../internal/rpccall) | `methods` 装配方法规则，`read` 编排一次读取，`adjudication` 提供读取与订阅使用的冻结支持规则和裁决。`broadcast` 解释发送响应并裁决交易传播。`sourcecapture` 独立保存显式审计原文。 |
| [rpcschema](../../internal/rpcschema) | 装配固定 execution-apis 来源与勘误，生成公开 `ethapi` 和内部具体响应 reader／projection；`response` 同时拥有未知原值的计量、复制、Pointer 编码与精确版本来源合并，维护升级工具与共享 `codec`。 |
| [runtime](../../internal/runtime) | 装配来源与执行计划，驱动参考点取数、广播 I/O、同步回执轮询。 |
| [sources](../../internal/sources) | `endpoint` 规范化来源身份，`pool` 调度固定成员，`transport` 执行 HTTP、WSS 和 IPC 收发。 |
| [subscription](../../internal/subscription) | 跟踪连续路径，证明并交付订阅内容。`bridge` 协调适配器交付登记与关闭。 |
| [verification](../../internal/verification) | 跨包依赖、公开门面与集成验收，`testkit` 保存共享夹具和差分 oracle。 |

| Module | 拥有的知识与入口 | 不应拥有 |
| --- | --- | --- |
| `ethadapter.Client` | 公开 geth 类型转换、精确业务签名与观察。仅在启用审计回调时复制审计数据。完整块消费公开 uncle Provenance；通过内置桥接的固定预算和关闭登记将原生订阅转交 geth channel | 网络、投票、订阅执行实现或独立执行 owner |
| root `ethguard.Client` | 公开构造、方法签名、结果与订阅类型，委托给原生客户端实现 | 执行编排、捕获状态机和来源能力 |
| `internal/client` | 原生客户端生命周期、typed 输入转换与结果投影、结果与证据捕获、订阅交付登记、诊断快照。对必然超限的合约输入和区块号提前返回错误，此时尚未形成读取决策。 | 具体传输、读取阶段和裁决算法 |
| `internal/runtime` | 唯一生产装配入口，持有连接池、方法计划和参考点执行；提供读取、广播、回执等待及原始采样。原始和类型化交易共用广播入口，通过大小检查后只复制一次，验证和发送使用同一份字节快照。 | 公开调用签名、生命周期上下文、结果捕获、ethapi typed 投影与 geth 类型转换 |
| `internal/sources/pool` | 固定成员、source 生命周期、健康、调度、fan-out，消费 Transport Port | Ethereum 字段含义、裁决公式 |
| `internal/rpccall/read` | 编排读取、参考点、收集与证据装配。默认参数填入后检查请求负载，方法或参考点实际改写参数时才复查。 | 具体 transport、字段语义、schema 解释 |
| `rpc` | 公开 Request、Response、Observation、Decision、来源摘要与 evidence 数据合同，以及纯值辅助函数 | 执行编排、裁决算法、内部执行包依赖 |
| `internal/rpccall/adjudication` | 统一 `ReadEngine`、`ProcessedSlot`、`SlotObservation`、`ReadPlan`、冻结的 `Basis`、`Outcome` 与读取裁决；资源事实查询仅借用 transport Port 的能力 sentinel | 网络连接、对象字段语义、methods／read／pool／runtime 反依赖 |
| `internal/rpccall/broadcast` | 解释逐源发送响应，按冻结支持规则与本地交易哈希裁决传播结果 | 发送 I/O、回执获取与轮询 |
| `internal/rpccall/methods` | 请求语义、admission、比较键、encoder 与 reference 需求的装配、catalog | transport 生命周期、另一套 quorum 循环 |
| `internal/chainpath` | 仅依赖标准库的父子路径与固定多数共同参考选择算法 | pool、methods、read、runtime、ethapi、geth 或网络知识 |
| `ethapi`／`internal/rpcschema/codec` | 公开 schema 生成业务模型／共享数值和 JSON 原语 | 传输、投票、执行策略 |
| `internal/rpcschema` | 固定参考 bundle／显式标准勘误的统一读取与身份检查 | 按来源或调用动态改写 schema、响应兼容或方法注册 |
| `internal/ethobject/{header,block,transaction,receipt,log,accesslist,feehistory,syncing}` | 唯一对象树：结构、显式投影、规范编码、内容承诺与请求绑定；查询和订阅共用相应内核，可消费 rpc 数据合同 | adjudication、methods、read、pool、runtime、subscription、facade 反依赖及投票 |
| `internal/rpcschema/response` | 共享生成的固定槽 reader、完整 validator／selector、官方投影、未知成员遍历及前缀界；手写模块拥有未知 token 的计量、两遍提取复制、Pointer 编码和精确版本来源合并 | 执行层、`ethapi`、diagnostics 或测试实现依赖；协议验证、方法绑定、来源资格和字段投票 |
| `internal/protocol`／`internal/protocol/rlp` | 固定官方来源生成的私有协议值／编码及经审计的 RLP、hash、bloom、MPT、签名恢复原语 | RPC 模型、网络、fork 选择、执行有效性与 geth 依赖 |
| `internal/protocol/fromrpc` | 将已检查的交易、头、回执与提款映射成 `protocol` 值，检查计算所需的数值范围 | JSON 解码、请求绑定、投票 |
| `internal/protocol/spec`／`internal/protocol/gen` | 固定来源、许可证、选择与兼容 Manifest；离线 AST 提取、协议编码生成及覆盖审计 | 请求期解释、动态来源升级、公开 RPC 模型 |
| `internal/rpcschema/gen` | 从同一 IR 生成 ethapi、response 及 audit；证明分支与未知边界稳定性 | 运行期 schema 解释、provider 修复或方法绑定 |
| `internal/ethobject/hexcompat` | 仅为调用者构造的 Transaction 输入提供按已选分支的有限拼写便利 | 来源响应处理、任意未知字段解释、schema 校验、业务派生或承诺 |
| `internal/client/values` | 原始或已准入的 RPC 值到公开 Go 类型的投影，供公开解码与读取使用 | source collection、投票、网络取数 |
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

根包的五个 Go 文件提供薄门面：`client.go` 提供构造、生命周期入口和诊断查询，`rpc.go` 声明读写和原始 RPC 方法，`subscription.go` 声明流接口，`result.go` 聚合结果与错误类型，`doc.go` 提供包说明。`internal/client` 的 `Client` 直接持有自身字段（无 `owner` 嵌套），单次业务读写与锚点查询经 `executeOperation` 绑定生命周期和结果捕获。订阅独立登记、启动和关闭，诊断采样只绑定调用上下文。

`ethguard.Open` 委托给 `internal/client`。该包转换公开配置、绑定调用生命周期并组装 `CallResult`；静态配置规范化由 `config.Normalize` 拥有，`internal/runtime.Compose` 调用它后装配执行图。根包仅直接导出纯解码器与订阅类型／默认策略，不承接执行装配。实现白盒测试留在其归属包，公开入口和仓库级契约分别由 `internal/verification/facade` 和 `internal/verification` 验证。根目录不放置测试或测量 Go 文件；`TestRootGoFilesAreFacadeFiles` 对全部根 Go 文件核对上述五文件清单，根包无直接测试的原因由测试库存互锁记录。

| 操作 | 从哪里读代码 |
| --- | --- |
| `BalanceAt` 等常规读取 | [state_reads.go](../../internal/client/state_reads.go) 等公开方法经 `executeOperation` 绑定生命周期与 capture，再以 `callTyped` 调用 `Runtime.ReadStrict`。运行时从 `internal/rpccall/methods` 装配 `ReadPlan`，由 read 执行参考点建立、收集、准入和裁决。Client 消费决定中的规范值并完成 typed 投影。 |
| `Anchor*` 和按移动 tag 查询 Block／Header | 独立锚定经 [anchor.go](../../internal/client/anchor.go) 调用运行时参考点服务。Block／Header 走同一已注册的读取计划，在同一次调用内建立参考点、按 hash 请求并绑定响应。 |
| 交易写入 | [internal/runtime/write.go](../../internal/runtime/write.go) 编排广播和同步回执等待。`internal/ethobject/transaction` 校验签名交易并计算哈希，`internal/sources/pool` 调度发送，[broadcast](../../internal/rpccall/broadcast) 裁决传播结果。同步轮询复用注册的回执计划，向 Client 提交规范回执、最近尝试和最近观察。Client 负责公开回执投影。 |
| NewHead、Logs、Receipts 订阅 | [subscription.go](../../subscription.go) 提供公开入口，[`internal/client`](../../internal/client/subscription.go) 绑定进度回调及固定成员能力。`internal/subscription` 驱动路径和内容交付，`ethadapter` 将交付转换为 geth channel。 |
| `Status`、`Sources`、`Sample` | [status.go](../../internal/client/status.go) 将 `internal/subscription` 的进度快照与已存的来源健康值组合成公开报告。订阅状态历史、停滞判断和日志 worker 随订阅实现维护。`Sources` 和显式发起原始请求的 `Sample` 位于 [diagnostics.go](../../internal/client/diagnostics.go)。 |

`internal/client` 的读取实现按业务归组。`state_reads.go`拥有身份、账户状态与节点状态；`block_reads.go`拥有block、header与height；`transaction_reads.go`拥有交易、receipt与log查询；`contract_execution.go`拥有call、revert、gas、fee与access-list；`simulate.go`拥有模拟。`read_helpers.go`只集中共享typed读与输入校验。原生`ethguard.Client`直接交付业务值与`CallResult`；外围`ethadapter.Client`消费这些公开入口并转换geth类型，两个面共享同一执行所有者。Block 与 Header 共用运行时的参考点和取数流程，在 client 中投影为公开值。TransactionReceipt 与同步写入返回的回执也由 client 投影；runtime 轮询只处理已准入的规范正文及 null 缺失语义。架构互锁禁止 runtime 导入 ethapi 或 client 树。回执的 hash 和高度绑定由已注册计划及对象准入负责。

公开SDK只保留原生`ethguard.Client`和兼容`ethadapter.Client`两个执行面，配合ethapi业务模型、rpc数据合同、config、observe及订阅稳定类型。ethadapter 消费 root／ethapi／rpc 公开合同，并使用 `internal/subscription/bridge` 登记交付和上报进度。其依赖受架构互锁限制；根与internal原生执行图不链接ethadapter、ethclient或bind/v2。47项精确签名、channel桥及关闭登记边界均已本地验收。`rpc`不暴露执行计划、resolver或裁决实现。原公开的来源池、读取编排、RPC 方法和投影执行包已移入各自internal owner，无旧路径alias或forwarder；Client.Pool()已退出，诊断首选无I/O的Status，Sources提供健康值快照，Sample显式采集原始响应，均不暴露pool/source执行能力。根包保留订阅入口、类型 alias 和默认策略构造。Head／Logs／Receipts 状态机和状态记录属于 `internal/subscription`。

`internal/diagnostics` 集中 livecanary、shapeprobe、rpcsample、chainlist 与 fieldinventory，连同各自活动 fixture 一起归属。fieldinventory 只服务离线报告和测试覆盖，不能反向成为运行期字段分类规则。采集和离线回放共用rpcsample的批次格式。诊断消费核心，核心生产包禁止导入整个 diagnostics 树；命令、rpctest、testkit和公开验证各留在原有边界。归档decisions与samples保留其历史provenance，不随代码路径迁移改写记录。

公共 `gethcompat` 构造与单源 Simulate seam 退出。`internal/verification/testkit/gethoracle` 仅供测试和显式诊断使用，`internal/verification/testkit/protocoloracle` 仅将独立 geth 编码的测试材料转换为原生协议值；两者都不是生产 runtime。native 执行图不得依赖任何 geth 包。迁移边界见 [兼容政策](go-ethereum-compatibility-policy.md)。

完整块的对象 owner 同时供方法准入、订阅内容证明和 direct raw 解码使用。`block.AdmitBlock` 保留通过完整 shape 编码与承诺检查的 `FullBlock`；方法复用保留的规范值与叔块证据，订阅按需从规范块解析交易，不再经方法 catalog 绕行或对原文执行第二次 Encode。未知字段在来源官方准入后提取，同源叔块调用仍保留独立来源证据。`block.DecodeWithEvidence` 共用该对象的 header/body 投影与生成构造，保留 direct raw 的 header/hash、payload、空非空根及叔块证据检查；它不证明完整交易 trie。`client/values` 只做公开值交付、NotFound 与错误映射，已准入的 Block 仍仅检查生成形态，不重新要求已从 Value 剔除的叔块 bodies。

目录必须隐藏实际行为并拥有清楚的 seam；不为视觉分组创建浅层 forwarding package。`internal/rpccall/methods` 保持一个生产模块，不因文件数增加就拆成名词包。

独立 `Anchor*` 通过运行时参考点服务查询，要求 `Corroborated` 证据。移动 tag 的 Block／Header 查询和其他业务读通过已注册计划进入共享 `ReferenceStage`，单源可使用 `Forwarded` 参考点。建立失败时，读取决策保留该次调用已经形成的参考证据。

`internal/subscription` 是三种订阅的唯一执行 owner，root 提供公开入口及类型，`internal/client` 负责与 Client 生命周期接合。该 owner 通过注入能力编排，不拥有连接实现；固定成员快照回调保持查询/策略验证与成员获取的既有顺序，`Source` 由调用方提供，明确声明有界订阅与返回完整响应的同源 `Call`。Logs与Receipts的私有`contentSubscription[E]`共用区块头变更的接收与预算交接、typed FIFO、版本提交、请求登记、租约、窗口审计和关闭完成屏障。区块头在入队前经 `header.Prepare` 验证，跟踪器直接使用此次校验得到的高度、哈希和父哈希。队列只持有公开 Header 值，内容订阅构造自己的协议头时复核哈希；泛型参数仅表示交付值。各方法保留具体内容准备、过滤、证明、重试和公开事件。Receipts 使用 `ReadEngine` 和 `SlotObservation` 在固定成员上裁定，直接保留 `Source.Call` 的响应证据；Logs／Receipts 订阅均由 Head 路径及完整区块／收据证明驱动，不复用 `eth_getLogs` Pull。旧收据channel、事件Aggregator、Pull探测及累计票据预算已从工作区移除，最终方法验收状态见路线图。

Head主锁串行拥有来源 SourceEpoch／attempt 代次的准入与退休、路径状态和停止；每个runSource唯一拥有inner及锁外退订，生产机会耗尽与wg实际退出分开。reapWork只等待实际工作再释放工作资源，owner watcher独立保护未消费队列，并由各订阅Close单独等待。锁方向为Head→queue/gate/budget、content→budget；网络、等待和Estimate位于主锁外，不引入Head/content嵌套锁。`Client.Close` 封闭内置桥接的登记、取消 owner、关闭 pool，并等待已登记的适配器完成交付。登记锁外执行停止与等待。直接创建的原生流仍以自身Close作为完成屏障。NextWithBudget先取得接收方额度再释放原生租约，Terminated／TerminalError独立发布稳定生产终态；Close仅短暂获取读取锁等待移交结束，清理等待在锁外完成。

订阅内存控制由 `internal/subscription/memory.go` 保留单订阅局部 `AtomicMemoryBudget`（上限来自 `Policy.MemoryBytes`）、`PayloadArena`/`PayloadLease`、`estimateTransferBytes` 与 `RetainedNodes`。局部预算的字节变化经 `RuntimeHooks.OnBytesChanged` 同步至 `runtime.TrackSubscriptionBytes`，供 `Status().Memory.SubscriptionBytes` 汇报；全局订阅数量与订阅取数并发由 `internal/runtime/lanes.go` 的 `subSem`（默认 16）和 `LaneSubFetch`（默认 4）控制。

未知字段由 `rpcschema/response` 在单源处理阶段按 `jsonsafe` 整文档安全界与 `ReceiveLimits` 计量并复制成独立样本；read 在终局来源资格确定后才调用同一模块合并精确原值与来源列表。交付副本保持独立。`sourcecapture.Capture` 独立拥有显式原始审计材料的留存上限，client 的 `ResultCapture` 拥有一次结果发布。

当前运行时并发与内存治理采用静态并发车道与解码门控：`internal/runtime/lanes.go` 维护 5 条静态并发信号量车道 `Limiter`（`LaneLight=64`、`LaneHeavy=8`、`LaneSync=32`、`LaneReceiptPoll=8`、`LaneSubFetch=4`）以及 `subSem=16`；`internal/runtime/decode_gate.go` 维护 `decodeGate`（`min(max(GOMAXPROCS, 1), 2)` 槽位），用于限制 Heavy 档位并发 JSON 解码。`Config.MaxMemoryBytes` 为 0 时使用默认槽位；为正值时按 `maxMemoryBytes/32MiB` 与 `maxMemoryBytes/16MiB` 分别缩放 `heavySlots`（下限 1）和 `maxSubs`（下限 1），`Open` 接受任意正值。`internal/runtime/memory_status.go` 的 `MemorySnapshot` 提供 8 个实时字段：`LimitBytes`、`InFlightLight`、`InFlightHeavy`、`WaitingCalls`、`ActiveSyncWrites`、`ActiveSubscriptions`、`SubscriptionBytes`、`RejectedCalls`。`defaultReceiveLimits` 按 `WorkloadSmall`/`WorkloadDynamic`/`WorkloadHeavy` 提供静态响应上限（64KiB / 1MiB / 8MiB）及 `MaxRequestBytes=2MiB`。

### 包内职责导航

文件按实际业务职责组织，保持上述包边界与单一执行 owner。

| 包 | 从哪里读职责 |
| --- | --- |
| `runtime` | `runtime.go`/`composition.go` 装配；`lanes.go` 维护静态并发车道、订阅准入与接收上限；`decode_gate.go` 管理 Heavy 档位的解码并发；`memory_status.go` 提供内存状态快照；`reference_service.go`/`reference_stage.go` 提供有界参考点服务；`operations.go` 提供读取、`write.go` 编排广播与同步回执轮询、`raw_sample.go` 提供原始采样。 |
| `rpccall/adjudication` | `engine.go` 定义统一的 `ReadEngine`、`ProcessedSlot`、`SlotObservation` 及可选 `SlotInterner`；`read_plan.go` 声明 `ReadPlan` 的执行引擎、请求校验、参考处理和资源要求；`frozen_request.go`/`request_encoder.go` 冻结与编码请求；`reference.go` 集中参考需求与重写；冻结的 `Basis` 保存成员与规则；各引擎消费已处理的槽位并返回 `Outcome`。未知字段的提取与精确合并由下层 `rpcschema/response` 拥有。 |
| `rpccall/read` | `aggregator.go` 接收已选计划与本次调用的限制；`invocation.go` 持有单一 `invocationState` 并编排 Prepare/Observe/Finalize 三阶段；`member_slot.go` 持有单一 `processed` 槽位与 `decodePermit`；`receive_limits.go`/`reference_stage.go`/`stream_read.go`/`phases.go`/`evidence.go` 分别负责接收上限、参考阶段 seam、流式读取、阶段辅助与证据投影。 |
| `client` | `client.go` 直接持有 `Client` 字段，无 `owner` 嵌套；`execution.go` 提供统一的 `executeOperation` 生命周期入口；`state_reads.go`/`block_reads.go`/`transaction_reads.go`/`contract_execution.go`/`simulate.go`/`anchor.go`/`write.go`/`call.go`/`subscription.go`/`status.go`/`diagnostics.go` 按业务分组实现公开入口。 |
| `subscription` | `memory.go` 拥有单订阅 `AtomicMemoryBudget`、`PayloadArena`/`PayloadLease` 与 `estimateTransferBytes`，经 `RuntimeHooks` 向 `runtime` 同步字节统计；Head 的生命周期、来源尝试和恢复分别在 `newhead_subscription.go`/`head_sources.go`/`head_recovery.go`；Logs/Receipts 的生命周期与内容拉取分别在 `*_subscription.go`/`*_fetch.go`；`block_content.go` 拥有两种内容流共享的交易取数和完整区块承诺证明；`logs_content.go`/`receipts_content.go` 保留各自交付投影；`content_subscription.go`/`source.go`/`status.go` 负责共享内容流、来源能力与状态。 |
| `rpc` | `request.go`/`reference.go` 为请求与参考，`response.go`/`sources.go` 为响应与来源事实，`decision.go`/`write.go` 为裁决合同，`evidence.go` 为字段和来源材料，`errors.go`/`values.go` 为错误与纯值。各类型的 Clone 跟随类型；包文档统一说明错误共享与可变数据复制合同。 |
| `rpcschema/gen`／`response` | `response.go` 编译共享形态并证明边界；`emit_response.go` 生成 reader／validator／selector，`emit_response_walk.go` 生成投影、未知遍历与前缀界，`emit_typed_response.go` 连接公开类型。所有产物来自同一 IR。response 的手写 `extensions.go` 直接调用同包 `WalkUnknown`，拥有计量、两遍复制、Pointer 与精确合并，不再经过执行层浅包。 |
| `rpcschema/codec` | `hex.go` 拥有严格十六进制原语及调用者输入所需便利；`decimal.go` 拥有精确十进制数值及 ratio；`json.go` 拥有 JSON 字符串、相等和编解码。来源响应不在检查前使用宽松转换。 |

`methods` 的一 RPC 方法一文件、协议原语与平台 build-tag 文件继续保留。

### 响应事实与裁定的模块归属（2026-11-21，已验收）

公开诊断首选无网络I/O的`Client.Status()`，包含来源健康和有界订阅摘要。底层诊断还提供`Client.Sources()` 的 `SourceSnapshot{Source rpc.SourceRef, Health observe.HealthSnapshot}` 值快照与 `Client.Sample(ctx, method, params...)` 原始采样进入。`HealthSnapshot` 的定义属于 `observe`，pool 只生产该数据。`Sample` 复用 client lifecycle、单次参数冻结及 Collect 的来源顺序、资格检查、健康状态和冷却策略，使用单次调用的总context边界，无期限时应用内部有限默认；完整返回 `rpc.Observation.Response` 与 Attempted/Source，Evidence 为空，不做 reference、admit 或裁决，也不经过限额 capture。收集错误与已有 observation 一同返回；响应可变字节由调用方独占。soak 的 deep-dive 保持第二轮真实请求与 Normalize 聚类。公开 API 不暴露 pool/source 执行句柄；pool 唯一生产工厂为 `NewWithMembers`。

本轮响应结果模型采用通信交换与回答含义两个事实域。`rpc`拥有可交付的中立Response及裁定事实；`internal/sources/transport/{http,wss,ipc}`产生实际通信事实，`internal/sources/transport/jsonrpc/rpcwire`拥有信封及请求关联；`internal/rpccall/methods`及对象模块解释方法内容；`internal/sources/pool`负责调度与健康，`internal/rpccall/read`编排并消费解释结果，runtime 组合执行操作，root 负责公开交付。Decision与operation不成为新的网络层。

逐源数据使用同一个`rpc.Response`：`pool.Emission`附加Source、Attempted、RTT和同源准入evidence，`rpc.Observation`继续携带它，不复制平面的value/error三元组。`Answer.Interpretation`记录方法准入、完成验证、拒绝、局部候选排除或内部失败；它不重写Exchange，也不删除原Answer.Kind与载荷。候选高度不适用属于局部排除，不能伪造来源未回答。错误投影和候选资格读取集中在Response；下游不从error反向重建协议答案。

内部读取采用 `ReadEngine.Process → SlotObservation → Evaluate → invocationState.resolveValue`。`Evaluate` 可基于保存的候选多次判断能否早停。`resolveValue` 在终局调用一次 `Judge`，以引擎调用前的来源事实校验输出及冻结成员，按原槽位顺序投影摘要和故障。回放等独立入口通过 `adjudication.Resolve` 共用校验和投影。Outcome 拥有方法判断与来源关系，SlotObservation 保存通信、协议事实与不透明的已处理值。公开 SourceSummary 投影 Exchange、Answer 摘要与 Relation，不保留另一份完整 result。健康与事件只消费保存的判断，不再次 Normalize 或运行方法处理；canonical、普通 checked 与 call-revert 都使用同一观察合同。

`rpc/response.go`拥有两层事实及其合法性检查，`rpc/sources.go`拥有公开来源摘要，`rpc/decision.go`与`rpc/write.go`拥有可交付的裁定及写入数据。`internal/rpccall/adjudication/outcome.go` 拥有逐源判断与摘要投影，`internal/rpccall/adjudication/corroboration.go`拥有支持门槛、候选排名投影及共同裁定规则，`internal/rpccall/broadcast/write.go`拥有传播裁定及本地交易hash绑定。`internal/client/call_result.go`、`internal/runtime/write.go`与`internal/client/result_capture.go`分别拥有操作结果、同步等待和复制交付；根包只公开相应入口与类型。公开数据合同不导入执行引擎；内部算法直接消费这些合同，不保留旧路径的别名或转发入口。

用户确认无兼容负担，允许直接替换旧接口和结果表示；全部消费者与测试在同一专题迁移，旧出口与临时转换必须删除后才能验收。文件继续按实际业务职责组织，不建立浅层分组包或平行V2实现。详细执行合同在现有module-simplification总纲及ethguard模块记录中维护；整体迁移已通过全仓验收，订阅生命周期专题保持独立。

### 方法自治组织

全部注册读方法采用同一组织：每个方法文件拥有自己的 RPC 名称、公开业务接口映射、ReadPlan／只读 MethodDescriptor，以及方法特定的准备、业务校验与请求绑定。公开 Go 签名仍在 root／ethadapter；一个底层 RPC 策略可服务多个公开入口，不为目录整齐复制策略。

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
    Subscription --> Sources[注入 Source 能力]
    Subscription --> Objects
    Subscription --> RPC
    Subscription --> Engine
    Subscription --> Port
    Runtime --> Pool[internal/sources/pool]
    Runtime --> Read[internal/rpccall/read]
    Runtime --> Methods[internal/rpccall/methods]
    Read --> Shape[internal/rpcschema/response]
    Runtime --> Reference[internal/chainpath]
    Runtime --> Objects
    Runtime --> Engine[internal/rpccall/adjudication]
    Runtime --> Broadcast[internal/rpccall/broadcast]
    Broadcast --> Engine
    Runtime --> Adapters
    Read --> Engine
    Read --> Pool
    Read --> Stage[ReferenceStage seam]
    Runtime -. 实现 .-> Stage
    Methods --> Engine
    Engine --> Shape
    Objects --> Shape
    Models --> Shape
    Shape --> Codec
    Shape --> JSON[internal/jsonsafe]
    Shape --> RPC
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

箭头表示依赖能力或契约。`internal/chainpath`仅拥有已验证路径上的固定多数选择算法，不导入项目包、不采集网络响应。runtime 的 `ReferenceStage`／`ReferenceService` 通过 pool 收集完整区块头，交给对象模块验证承诺，再使用纯路径算法选择当前可支持的最高共同块。`ReadPlan`声明请求的参考需求、按来源执行的 Read／Bind 和结果投影；read 在同一调用的冻结 Basis 内编排，记录参考及依赖证据，不嵌套另一轮顶层 Aggregate。

构造入口统一按固定配置源数选定规则：0 源拒绝、1 源 Forwarded／Floor=0、2+ 不同源 Majority／Floor=2。业务 reference 与独立 Anchor 共用建立算法，由 adjudication 按用途与冻结 Basis 判定可用性；单源业务允许诚实 Forwarded pin，独立 Anchor 仍要求 Corroborated。Open/OpenContext 消费共享`ethguard.Config`，Adapter复用同一执行所有者。

硬规则：

1. 消费者定义所需接口。Transport Port 提供通信能力，纯路径算法消费已验证路径值，Runtime 装配方法引擎。
2. Adapter 负责协议、传输形状和生命周期，不做 admit、quorum、conflict。
3. `rpc` 保留公开数据、协议合同与纯值函数。`internal/rpccall/adjudication` 定义 `ReadEngine`、`ReadPlan`、`Outcome` 与规范处理类型。方法文件通过 `ReadPlan` 声明引擎，`read` 按显式计划执行单源处理和裁决，具体形态由 schema 与对象模块解释。
4. pool 不解释 Ethereum 方法参数；read 不解释字段表；生产不导入 verification／testkit。
5. 只有一个 Composition Root 和一个原生 typed 实现。ethadapter 转换公开 geth 类型及 NotFound sentinel，通过内置桥接登记 channel 交付；原生客户端负责执行、重试、JSON 接受和证据。Core以审计补全的ethapi模型接受业务对象，原生错误归 rpc 数据合同，普通标量编解码不依赖 geth。对象、typed 与订阅内容检查统一消费原生协议投影；RLP 使用仓库内 Go 实现，核心直接导入及完整原生编译图均禁止所有 geth 包；协议层不得反向依赖 RPC 或执行层。
6. 对象结构、编码与请求绑定只属于 internal/ethobject 单树；对象允许依赖 rpc 数据合同，禁止反向导入 adjudication、methods、read、pool、projection、runtime 或 root facade。标量原语属于 rpcschema/codec，离线生成器属于 rpcschema/gen；生产不得导入 testkit 的 encoder coverage helper。
7. 订阅仅由 internal/subscription 执行，允许消费 adjudication 及中立 transport port；禁止导入 root、pool、runtime、methods 或具体 transport。白盒测试随 owner，公开入口验收归 `internal/verification/facade`，仓库级契约归 `internal/verification`。
8. 生产当前装配 native HTTP／WSS／IPC；endpoint 纯解析拥有传输推导与身份，config 统一规范化，runtime 消费已冻结目标并选择 dialer，pool 保存构造期有界订阅能力。IPC复用共享双工核，平台拨号与消息边界属于传输模块。SDK 不暴露 HTTP adapter 开关或 dialer 注入。geth 的具体 client／rpc 仅用于现有静态 interlock 允许的测试和显式诊断，历史观察保持原 provenance。
9. 核心生产包禁止导入整个 `internal/diagnostics` 树，包括未来新增子包。interlock 按包边界排除 cmd、examples、rpctest、diagnostics、testkit、verification 消费树，其余生产包默认受保护；新增核心 helper 不需逐包登记。诊断目录迁移保留原始 fixture 内容与历史 provenance。

## 3. 单次读取与阶段所有权

一次读取由 `read` 的 invocation state 使用冻结 `Basis` 协调；reference 与业务轮共享该调用的冻结成员和规则，不嵌套顶层 Aggregate。成员故障、gate 或准入拒绝均不缩小分母。

```mermaid
flowchart TD
    Input[调用方 Go 值] --> Admission[有界预检与整次准入]
    Admission --> Snapshot[一次受控序列化与完整 JSON 安全检查]
    Snapshot --> Prepare[冻结语义请求／默认值／方法校验与受控准备／pending 检查]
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

`read` 为所有注册读取提供共同阶段顺序，`jsonsafe` 负责整份 JSON 的安全检查，生成层定义具体形态，`ethobject` 检查对象一致性与请求绑定，`ReadEngine` 的评估和裁决消费已记录的逐源事实。

**请求入口：先冻结表示，再解释语义。** Runtime 取得并发车道后，读取阶段有界预检和序列化调用方参数。用户 `MarshalJSON` 或 `MarshalText` 对每个值只调用一次，产物检查通过后纳入库内快照。完整快照在语义解码和 reference I/O 前通过 JSON 安全检查。解码以 `json.Number` 保留数字表示，等价 Go 表示进入同一 JSON 路径，nil 参数列表与空数组分别保留。

`FrozenRequest` 持有有界编码后的参数槽及一次 `UseNumber` 解码得到的语义值。`ValidateRequest` 从同一 `RequestView` 读取语义及现有 JSON 槽，只返回校验错误。`PrepareParam` 可以为一个声明的参数槽产生库内 JSON。Simulate 在此校验请求，并仅在地址拼写或交易类型需要规范化时替换 payload 槽。声明的可选参考默认值在推导 reference 前按解码后的 null／缺失物化，`eth_createAccessList`、`eth_estimateGas` 和 `eth_simulateV1` 使用 latest。必填参考、pending、显式 hash／高度和 requireCanonical 按方法合同处理。

冻结前的有界扫描接受调用者原生值、命名类型、struct、map、RawMessage 和用户序列化回调。冻结后的语义树只含 null、bool、string、`json.Number`、数组与 string-key 对象；wire 槽中的 RawMessage 不属于语义树。方法校验、工作量事实与 fullTx 选择消费这份语义，但冻结不保证方法形状合法：日志 filter 仍须是对象，FeeHistory 的 percentiles 仍须是 null 或有序的 `[0,100]` 数字数组。对象模块的独立原生入口保留自己的接受域。

离线 `ResolveObservations` 在来源循环外按独立 JSON 安全域限额冻结一次请求，所有来源共用这份语义。冻结失败直接返回调用输入错误，不产生来源裁决。它不查方法计划、不插入默认值、不建立 reference，也不把内容回放提升为完整业务执行。已有 FrozenRequest 并完成方法准备的调用者直接执行 `Process → Resolve`，不再次冻结。

**参考与发送：按声明替换参数槽。** reference 只在本 invocation 的冻结 Basis 上建立，失败时结束读取。默认值、方法准备和 reference 重写只编码发生变化的库内参数槽，其他槽沿用首次冻结的字节。默认值和方法准备的结果先通过预算检查才执行 reference I/O。最终参数槽组装为同一份 wire 和 `Decision.Prepared` 快照，pending、freshness 和来源准入读取与之对应的语义值。

**接收与解释：信封不是方法结果。** transport 保持自己的 ID、result/error、正文限长及历史信封兼容合同；不以方法 JSON 检查静默改写信封接受域。只有成功 result 能进入成功处理器；只有声明支持错误语义的方法才解释 RPC error。参与该语义的错误正文也先过完整 JSON 安全检查。完整文档的非法后缀、decoded 重复 key、超深／超多值／超限正文必须在 null、NotFound、空数组、分支选择及任何依赖查询之前拒绝，未知子树不能豁免。

`jsonsafe` 统一正文大小、深度、每对象 key 和整文档 value 上限；字符串解码遵循 `encoding/json` 既有 UTF-8／转义语义，不另造一套解码规则。成员名按解码后的精确字符串匹配，重复检查先于投影；大小写别名是未知 key，不能替代官方字段。只有 JSON 的四种空白可围绕 null；非法空白和超限空白不能变成合法缺失值。合法 null 的业务含义由方法决定，不在共享 parser 中统一成成功或失败。

同一未修改正文只在其信任入口执行一次完整安全扫描，并以不可伪造原始字节的 `jsonsafe.Value` 视图或已检查的类型值向下传递。来源处理槽把同一个视图交给 canonical／checked 方法处理、reference 绑定和未知字段提取；只有这些消费者结束后才释放原文。Strict、Median、Local 和 eth_call 的增量评估、最终裁决只读保存的比较值、规范正文与来源事实，不重新执行方法处理。`*Checked` 入口只消费该视图，禁止用 raw 字节加一个可信布尔值绕过检查。独立 raw 解码与离线 ResolveObservations 仍各有输入安全门；离线回放调用同一 ReadEngine.Process。typed 投影优先使用生成的 nullable 结果构造器，一次完成完整安全与形态检查后再处理 null；不在每个 helper 上先 Validate、再交另一个 raw parser。投影／编码／拼接确实产生新字节时才建立新安全边界，不把相同 raw 在多个层次重新包装为“新输入”。

**对象与材料：校验对象，不修复来源。** 先验证原始具体官方形态，再作协议计算、声明一致性和请求绑定；required、nullable 与类型分支不能由零值或别名补齐。交易 raw 解码必须复用 owner 的 payload hash、protected legacy chainId 和包含上下文检查，不以“能重建 hash”代替完整准入，也不扩张为 sender recovery 或 inclusion proof。规范 Value、来源证据与未知字段分别存储，只有前者参加既有官方比较。

未知 value 的原始 token 不能进入会 compact／重编码它的通用 JSON encoder。范围日志等组合读取先验证各子结果及同源绑定，计量后按最终顺序直接拼接借用的完整行 token。组合正文的唯一完整安全门在 read 单源准入的 `jsonsafe.Parse`，通过后才进入 `Process`、绑定和扩展提取；生产者不再完整扫描组合文档。每个子结果合格不代表总字节／总 value 数合格。拼接前的增量输出长度检查仍负责避免已知超限的分配；借用视图保持原数组存活，因此另限累计原文留存。前者是组合文档安全拒绝，后者是健康中性的本地存储预算拒绝。仅允许重建数组标点和外围空白，不改写未知 value 内部空白、键序、数值或转义。

同源依赖返回真实 `rpc.Response`，包括重试等待取消前已经观察到的进度、HTTP 状态和回答。组合失败没有完整结果时，pool 只转交互斥的 `Exchange + AnswerSummary`；read 把它移交既有成员槽的无正文事实，不伪造 `[]`／`null`，也不把最后一块当成范围结果。单块 JSON／官方形态和路径失败由方法记录解释，本地接收、次数和留存拒绝由其额度所有者记录；健康直接消费这些事实。失败来源不进入 `Process`，也不影响其他成员继续满足固定分母的门槛。

**raw 与 admitted typed 入口有不同前提。** 公开 raw 解码和订阅原始事件没有上游准入证明，必须走完整安全与对象检查；null 判断不能提前返回。内部 `*Admitted` 投影只消费对应成功方法提交的 `Decision.Value`，仍检查最终字节安全和公开形态，不重跑已经完成的协议计算，不得用于任意 raw 字节。规范编码、范围拼接和 typed 构造各自生成新字节时，都不能继承旧正文的大小保证。

**失败与生命周期。** 非法请求在发网前返回。来源正文、对象或绑定失败记录来源 fault，并保留该成员在冻结分母中。库内资源拒绝保持健康中性。主裁决失败时 Value 与 Extensions 为空，合法 null、revert 与 typed 投影错误按返回值合同保留已形成事实。早停冻结支持与扩展资格，剩余 I/O 完成清理与健康结算。Runtime 在读操作返回时释放并发车道，Client 投影结果并向 capture 发布。

新增或修改方法时，由对应模块说明默认值、null、pending、具体形态、对象与请求绑定、规范值、未知 token、资源界和错误出口。验收至少覆盖等价 Go 表示、一次回调、非法完整文档、合法及非法 null、分支 required／nullable、错误绑定、固定分母、组合结果上限和 raw／admitted 调用链。

`AdmissionCaller` 是 invocation/source 级依赖，由读取协调器注入，供单源处理阶段执行有界同源依赖调用。

投票 fan-out 在全部请求结束时冻结 context 的终止类别与原因，分别保留 `Err` 和 `Cause`。聚合出口将两者映射为 collection error：自定义原因不替代 `context.Canceled`，调用方 deadline 保留 `context.DeadlineExceeded`；内部采集 deadline 仍是轮次故障。多数完成取消以 `ErrDecisionComplete` 区分，不作为未完成来源的健康失败。Client 生命周期入口只补充先发生的 owner-close 归属，不把调用方先发生的取消改判为关闭。

### Reference 声明

`ReferenceSpec` 的 `Kind` 表达 none／hash-at／height-at／height-fields-at，`ImplicitTag`声明无显式区块参数但依赖时间观察的请求；`Positions` 是字符串参数位置，`ParamPos` 与 `Fields` 是对象高度字段，`EIP1898` 表示同一位置的对象形态。requirement 和 rewrite 来自同一声明，不再独立猜测。level 来自请求；safe/finalized 不复用 latest evidence。字段缺省、mixed tags、显式 pin、pending 和 requireCanonical 的逐方法行为见 [引用矩阵](moving-tag-matrix.md)。

`ReferenceService` 授权独立查询、规范化移动 tag 并冻结新 Basis；`ReferenceStage` 解析同一 Basis、设置调用私有接收上限、捕获每轮材料，并在原始 deadline 内依次建立范围两端。`StrictHeadEstablishment` 驱动完整头采集、验证和父路径补取，再调用纯路径算法；它在记录整轮结论前按原始 Basis 执行唯一的具体建立用途检查，stage 不再重复检查或重写 Tag。Standalone 只接受 Corroborated；业务 Forwarded 要求 singleton／Floor=0、Accepted／Basis=1／Required=1、完整匹配的 Participants 和 Support、无 Reject 和合法 hash，创世高度 0 有效。每次调用建立自己的参考，明确高度与 safe/finalized 层级不变。可注入 `read.ReferenceStage` 的消费端仍拒绝 nil 成功证据和二次 attach，`PrepareWithReference` 仍独立检查声明、Tag 与 Basis。业务 `ReadPlan.Read` 与 `Bind` 保留路径和对象绑定：日志按完整冻结路径逐块按 hash 读取，feeHistory 校验窗口头承诺，交易和回执校验来源报告的包含块。失败保留已有两端证据及固定分母；`eth_blockNumber` 直接投影参考高度，不另发业务取数。

### ReadEngine 统一裁决接口

方法编译声明经 `ReadPlan.Engine` 选择 Strict、Median、Local、CallRevert 或 Forward 算法，统一使用 `adjudication.ReadEngine`。`read` 的 `invocationState` 持有此引擎，`memberSlot` 只持有一个 `ProcessedSlot`。需要跨槽位去重规范正文的引擎实现可选的 `SlotInterner` 接口，由 `CandidateTable` 共享不可变规范正文。
| 类别 | 现行能力与语义 |
| --- | --- |
| Strict | 按引擎声明的规范比较值聚类，评估和终局共用已处理观察 |
| Block 方法 | 引擎单次处理验证对象及请求绑定，以规范字节聚类。`Bind` 校验已建立参考的高度与 hash。Runtime 建立参考时要求完整头自洽 |
| CallRevert | execution 与 data 独立裁决，共享 Outcome 内核；data 弃权不冒充 Reject；provider 文案只是上下文 |
| Median／Local | 强制返回逐源Outcome；普通解析与编码，Selected 封顶；构造规则与字段观察均不赋予 agreement |
| Forward／pending-local | 强制返回逐源Outcome；只判断实际处理的来源，后续来源保持未评估，不推导跨源一致 |

SDK 成员与 Corroboration 在构造时确定，read／runtime 接收值配置；不再有共享可变配置、Set／Snapshot 或可选 snapOK 分支。每次 invocation 仍在请求前冻结成员身份和规则副本到 Basis。生产 Strict／CallRevert 与唯一 canonical 入口消费该规则；独立引擎调用保留自身构造规则；reference 也消费统一引擎。Required 由冻结的 Basis／Corroboration 形成。`invocationState.resolveValue` 核对并交付冻结成员上的最终裁决，保留有效裁决的 Required 和 Basis。详见决策 0074。

配置只保留现行能力。旧 AnchorCacheTTL 字段及迁移专用校验已删除；YAML 未知字段仍由通用配置解析拒绝，reference 每次调用重新建立。原始材料捕获必须提供明确预算，不保留过渡默认值。见决策 0075。

`spec_inventory.go` 的新鲜工厂直接声明 `ReadPlan`。`runtime` 装配时一次验证名称唯一、声明组合、引擎与工作量；重复名称明确拒绝。独立 `PlanFor` 只实例化按名命中的工厂，不缓存计划。`ReadPlan.ValidateExecution` 拥有组合与执行合同校验，直接构造的外来计划在执行入口仍需独立验证，不能因注册校验而跳过。可变声明切片与参数准备描述符不跨客户端或工具调用共享。`runtime` 只查一次登记表，用同一份计划决定方法准入、资源限制和实际执行。`MethodRule` 从引擎与计划投影实际规则。所有引擎返回 `Outcome`。Block 对象处理一次验证 head 身份、full/header/null、请求绑定及 body 承诺。

### 统一读取执行管线

读取执行使用单一 `ReadEngine` 管线。`Process` 在单源槽位中消费冻结语义请求、经检查的 `jsonsafe.Value` 及同源 `AdmissionCaller`，产出不透明的 `ProcessedSlot`。观察槽同时保留来源通信和处理事实。`Evaluate` 增量评估已保存的 `[]SlotObservation`，`Judge` 在观察截止后给出最终判断。裁决包核对输入、判断和候选分组，复用校验索引生成 `Outcome` 的交付视图。公开 `Call` 在入口拒绝未注册方法。

- `NewCanonicalEngine` 包装 `CanonicalProcessor` 并实现 `ReadEngine` 与 `SlotInterner`，供区块、日志、feeHistory、交易与收据等方法使用。
- Strict、Median、Local、CallRevert 和 Forward 直接实现 `ReadEngine`。
- 比较键诊断由 `Client.Normalize` 和诊断工具使用。typed 数量投影读取 `Decision.Value` 并使用公开标量构造器。
- 每可用来源执行一次 `Process`；失败来源保留槽位且无结果，内部合同错误导致整轮失败，不归罪 provider。
- Transaction 通过请求校验和 `Candidate.AdmitByHash/AdmitInBlock` 交付已绑定的规范值。BlockReceipts 复用逐条 receipt 准入已验证的规范字节，整列表由前置 `jsonsafe` 安全门保护。

### 读取内存所有权与诊断

read 的长期成员状态仅由冻结顺序的 `[]memberSlot` 拥有。收包后在单个处理槽内完成 JSON 安全、方法处理、参考绑定及未知原值提取；默认路径随后释放原体。adjudication 的 CandidateTable 按 SHA-256 与长度选桶、按字节相等去重，仅共享规范正文；逐源证据保持原来源。公开交付复制获选正文，临时裁决／event 投影视图不再另持平行状态。默认规范/eth_call 路线在校验、绑定及材料提取后，将通信与解释事实记录在既有槽位观察中，并释放不再需要的完整响应；裁决直接消费 `SlotObservation`，不维护额外的摘要／比较键模型或平行完整响应。

主流程分 Prepare、Observe、Finalize 三个所有权阶段。Prepare 冻结参数、校验请求、建立参考并提交最终参数。`invocationState` 独占阶段移交的参考证据，拒绝重复建立，交付时复制，失败时仍能查看部分证据。Observe 对投票请求逐项接收和准入，对转发或对称收集的批量结果复用同一个单源准入函数。Finalize 根据冻结的观察集合裁决并投影。早停须保证代表源此前的成员已完成，随后冻结观察，剩余 I/O 用于清理与健康结算。规范处理通过后记录 `InterpretationValidated`。

`jsonsafe` 对整份文档先执行语法、重复 key 和资源检查，包括 `MaxValues=1<<20`。`rpcschema/response` 的手写提取模块直接消费同包生成的 `WalkUnknown`，在第一个未知成员停下，保留完整原始 value token；只生成该成员的 JSON Pointer，不展开其内部对象或数组。提取先计量 E/P/V，再精确分配并取得原值所有权。最终 read 按经校验的正式 Outcome 筛选已完成、已裁决且最终 Supported 的样本，response 以 Path、摘要和完整字节去重，交付同路径的所有原文版本与来源。read 先清空 resolver 注入的 Extensions；合法 Selected／Forwarded 仅按实际资格贡献，迟到来源不能加入。未知值不投票、不按旧条数／字节上限截断；失败官方裁决不交付扩展。只有显式审计捕获按自己的预算保存原文，离线 fieldinventory 不参与生产分类。

并发与接收边界由 `runtime` 的 `Limiter`、`decodeGate` 与 `defaultReceiveLimits` 统一控制：读取按方法 `WorkloadClass`（`Small`/`Dynamic`/`Heavy`）在对应车道获取并发槽位并推导静态 `ReceiveLimits`（64KiB / 1MiB / 8MiB，请求上限 2MiB）；Heavy 档位 JSON 解码进入共享 `decodeGate`（`min(max(GOMAXPROCS, 1), 2)` 槽位），同源依赖网络调用期间释放解码槽位，返回后按原 ctx 重新获取。

有界接口均为单一路径：`read.Aggregator.ExecutePlan(ctx, req, plan, requireCorroboration, limits)`、`read.ReferenceStage.Establish(ctx, basis, request, limits)` 与 `runtime.ReferenceService.Establish(ctx, tag, limits)` 直接接收 `ReceiveLimits`，不保留无界/有界双入口。`sourcecapture.Capture` 独立管理显式原始审计材料的留存上限。

`Client.Close` 标记关闭、取消 owner 生命周期、关闭 `Limiter` 与 `pool`，并等待已登记的适配器订阅交付 worker 完成；普通调用在自身清理结束后归还车道槽位。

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
| adjudication／runtime／read：ReferenceEvidence 用途与消费校验 | 规则集中于 `internal/rpccall/adjudication/reference.go`；runtime 仅在 StrictHeadEstablishment 检查一次具体建立用途，read／rewrite 保留外来输入边界 | standalone Anchor 与单源业务 Forwarded 不同；失败的部分证据不等于已建立 reference；声明、Basis、Tag 和路径绑定不能因内建实现已检查而删除 |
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

参考轮的初始头、祖先补取和范围端点共用每次调用的 `ReceiveLimits.ReferenceCeiling()`，身份探测使用独立上限。`ReferenceStageConfig` 只装配共享来源池、超时和记录器。
