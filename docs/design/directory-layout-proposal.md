# EthGuard 目录调整提案与落地对照

2026-12-02，目录调整已落地到当前工作树。本文记录从基线 `3c76239` 的 27 个内部目录到 12 个入口的映射及验收依据。当前实现与调用链见[代码库拓扑](codebase-topology.md)。

## 当前目录

```text
ethguard/
├── client.go · rpc.go · result.go · subscription.go · doc.go  原生 Go SDK
├── ethadapter/                 geth 兼容入口
├── ethapi/                     公开 Ethereum RPC 模型和生成审计产物
├── rpc/                        公开请求、响应、裁决和证据类型
├── config/                     配置与加载
├── observe/prometheus/         observe 提供观测接口，子包导出 Prometheus 指标
├── rpctest/                    SDK 使用者可导入的测试节点
├── cmd/                        livecanary、nativesmoke、rpcsample、shapeprobe、soak、specbundle、specdiff、specsync、wsscapture
├── examples/                   basic、migration、subscription
├── internal/
│   ├── chainpath/              在已验证的父子路径上选共同参考块，读取和订阅共用
│   ├── client/                 原生客户端生命周期、参数、公开结果和错误交付
│   │   └── values/             原始或已准入的 RPC 值 → Go 业务值，供公开解码、查询和订阅使用
│   ├── diagnostics/            运维采样、探测、回放、报告
│   │   └── chainlist/ · livecanary/ · rpcsample/ · shapeprobe/
│   ├── ethobject/              检查来源对象、重算并核对声明、绑定请求
│   │   ├── accesslist/ · block/ · feehistory/ · header/ · log/ · receipt/ · syncing/ · transaction/
│   │   └── hexcompat/ · wiremask/       RPC 拼写兼容、参与比较的字段
│   ├── jsonsafe/               JSON 资源及结构检查，共用响应体字节上限
│   ├── protocol/               协议类型、RLP 布局、交易哈希、区块内容承诺
│   │   ├── transaction.go · header.go · receipt.go · commitments.go · trie.go · bloom.go
│   │   ├── types.gen.go · codec.gen.go · protocol.audit.json
│   │   ├── fromrpc/            已检查的 ethapi 值 → 协议计算输入
│   │   ├── gen/                离线协议生成器与生成器测试
│   │   ├── rlp/                字节串与列表编解码
│   │   ├── spec/               固定执行协议来源、清单、许可证、官方向量
│   │   └── testdata/           实现测试和基准使用的参考向量
│   ├── rpccall/                一次 RPC 调用的方法规则、读取和广播裁决
│   │   ├── methods/            方法目录、请求准备与准入规则
│   │   ├── read/               准备、参考点阶段、来源收集与读取编排
│   │   ├── adjudication/       冻结成员与支持规则，读和订阅的裁决
│   │   ├── broadcast/          解释发送响应，裁决交易哈希的传播结果
│   │   └── sourcecapture/      按单次调用的预算保留来源原文
│   ├── rpcschema/              Ethereum JSON-RPC 有效 schema、勘误装配与模型生成清单
│   │   ├── spec/               固定 execution-apis 来源包、勘误文件、版本、向量
│   │   ├── builder/            由 OpenRPC 材料构建固定来源包
│   │   ├── conformance/        向量符合性、规范差异与迁移检查
│   │   ├── gen/                生成公开 ethapi 模型和审计产物
│   │   ├── response/           生成具体形态；手写未知 token 计量、两遍复制、Pointer 与精确来源合并
│   │   ├── typedresponse/      已安全视图到公开类型的生成桥接
│   │   ├── sync/               准备和校验下一版候选来源
│   │   └── codec/              JSON 数值、十六进制标量和确定性编码
│   ├── runtime/                客户端执行装配、参考点取数、广播和回执轮询
│   ├── sources/                配置的上游来源、调度与实际 I/O
│   │   ├── endpoint/           规范地址、来源身份与传输类型
│   │   ├── pool/               固定成员、健康与发送调度
│   │   └── transport/          传输接口
│   │       ├── http/ · ipc/
│   │       ├── jsonrpc/        rpcwire/ 信封，streamrpc/ 双工会话
│   │       └── wss/            adapters/native/ 生产实现，adapters/coder/ 候选及互操作测试
│   ├── subscription/           连续订阅、路径变化和内容交付
│   │   └── bridge/             geth 适配器交付登记与关闭协作
│   └── verification/           跨包依赖、发布和行为验收
│       ├── facade/ · integration/ · anvil/
│       └── testkit/            复用夹具、传输合同和差分 oracle
├── docs/                       design/、decisions.md、benchmarks/、samples/ 等
├── scripts/                    构建、检查、发布、基准
└── .github/                    CI、发布工作流与仓库配置
```

图中 `·` 分隔同级文件或目录。`rpccall/` 与 `sources/` 用目录组织现有 Go 包。`protocol/` 和 `rpcschema/` 的根目录本身承载业务实现。`internal/` 从 27 个直接子目录收敛为图中的 12 个。

## 设计复核

协议与规范审查者核对了 `protocol/fromrpc` 的依赖方向、两条生成链和订阅调用 `client/values` 的路径。执行与来源审查者核对了发送响应解释、传播裁决、回执轮询，以及读取和订阅共用的裁定规则。两位审查者分别确认包含 `rpccall/broadcast` 的 12 入口目录树。基线的 27 个 `internal/` 直接子目录已逐项与下表核对。

## 原目录去向

下表路径相对 `internal/`，保留目录迁移时的历史去向，涉及拆分的文件单独标明。原 `projection` 当时迁入的 `rpccall/fieldprojection` 已退出；当前未知字段实现统一归 `rpcschema/response`，生产资格由 `rpccall/read` 决定。

| 原目录 | 目标 | 迁移说明 |
| --- | --- | --- |
| `aggregator` | `rpccall/read` | 读取阶段编排 |
| `client` | `client` | 接收 `typed.TransactionPayload` 的调用者输入适配 |
| `diag` | `diagnostics` | 诊断命令继续从 `cmd/` 调用 |
| `endpoint` | `sources/endpoint` | 标准库纯解析 |
| `ethcodec` | `rpcschema/codec` | 生成器和方法侧共用，包保持可独立导入 |
| `ethobject` | `ethobject`、`protocol/fromrpc` | 移出 `calculation` 的协议输入映射，RPC 拼写、请求绑定留在对象包 |
| `ethprotocol` | `protocol` | 根承载生成与手写实现，`rlp/` 随迁 |
| `executionapi` | `rpcschema` | 有效 schema 和清单 |
| `jsonsafe` | `jsonsafe` | 保管内存检查和传输共用的 `MaxBodyBytes` |
| `limits` | `jsonsafe` | 迁入唯一响应体大小常量，更新传输与采样消费者 |
| `methods` | `rpccall/methods`、`rpccall/broadcast` | 发送响应解释进 `broadcast`，写方法描述留在目录中 |
| `pool` | `sources/pool` | 来源调度 |
| `projection` | `rpccall/fieldprojection` | 运行时扩展证据与诊断字段分类 |
| `protocolgen` | `protocol/gen` | 离线生成 |
| `protocolspec` | `protocol/spec` | 固定官方材料 |
| `reference` | `chainpath` | 读与订阅共用的纯路径算法 |
| `rpcengine` | `rpccall/adjudication`、`rpccall/broadcast` | `write.go` 中传播裁决随写入迁移 |
| `runtime` | `runtime` | 唯一生产装配，负责 I/O 顺序、参考点的获取和回执等待 |
| `sourcecapture` | `rpccall/sourcecapture` | 调用级原始材料和预算 |
| `spec` | `rpcschema/spec`、`rpcschema/builder`、`rpcschema/conformance` | 区分固定资料、构建工具与符合性验证 |
| `specsync` | `rpcschema/sync` | 候选规范升级 |
| `subscription` | `subscription` | 原生流与适配器交付桥 |
| `testkit` | `verification/testkit` | 检查 `cmd/nativesmoke` 显式使用 geth oracle 的例外 |
| `transport` | `sources/transport` | HTTP、WSS、IPC 及共用信封与会话 |
| `typed` | `client/values`、`client` | 投影与解码放 `values`，重新接纳调用者自建交易的入口放 `client` |
| `verification` | `verification` | 架构、发布与端到端验收 |
| `wiregen` | `rpcschema/gen` | 生成目标在公开包 `ethapi/` |

## 从问题进入目录

| 要审计的问题 | 从哪里开始，沿什么方向找依据 |
| --- | --- |
| 一笔查询交易声明的 hash 可信吗？ | `ethobject/transaction` 核对声明和请求 → `protocol/fromrpc` 构造算法输入 → `protocol/transaction.go` 与 `rlp/` 计算字节和哈希。字段布局依据在 `protocol/spec`，提取规则在 `protocol/gen`。 |
| JSON-RPC 字段为什么允许 null？ | `rpcschema/spec` 固定原件与勘误 → `rpcschema` 装配有效定义 → `rpcschema/gen` → `ethapi` 的公开构造器。查某个方法怎样接受来源响应，再进 `ethobject` 或 `rpccall/methods`。 |
| 为什么发出的交易算作广播成功，回执又从哪里来？ | `runtime` 调度发送 → `sources/pool` → `rpccall/broadcast` 裁决发送响应。随后 `runtime` 用同一个回执读取入口重新发起 `rpccall/read`。 |
| latest 查询和 newHeads 如何选出共同块？ | 单次查询的驱动在 `runtime`，连续跟踪在 `subscription`。双方把验证好的路径交给 `chainpath` 选共同参考。 |
| 为什么一个额外字段只出现在证据里？ | `rpcschema/response` 按生成具体形态提取完整未知原值并精确合并，`rpccall/read` 决定最终来源资格，`rpccall/sourcecapture` 管独立可保留原文，`client/values` 把受保护的业务值交给调用者。 |
| 来源究竟传了什么、用哪种连接？ | `sources/endpoint` 找目标身份，`sources/pool` 找选源和调度，`sources/transport` 找实际收发。`diagnostics/rpcsample` 提供采样回放。 |

## 迁移范围与验收依据

下表保留各迁移单元的验收依据。公开 SDK 和命令仍从原有入口访问。`ethguard.SourceSnapshot` 的底层类型继续由 `internal/runtime` 定义。调用者自建交易的重新准入在 `internal/client/transaction_input.go`，公开解码由 `internal/client/values` 负责。各项测试和发布检查以对应工作树或提交的实际运行记录为准。

| 顺序 | 工作单元 | 验收依据 |
| --- | --- | --- |
| 0 | 记录公开包导出、Go 包依赖、生成物、样本实际执行数与标签测试基线。基线含官方回执 glob 空跑及更正前缀后缺少匹配 header 的 7 个样本。 | 针对当前提交的 API/别名基线，`go list`、两条生成链及独立向量结果。 |
| 1 | 迁协议实现和 RLP，再归入 `spec` 与 `gen`，随后迁入 `fromrpc`。每次同时更新生成器根路径、`go:generate`、测试数据路径、基准输入清单和 CI。 | 重新生成 Go 与审计产物，检查来源摘要、生成器身份及路径变化。向量以原始 bytes/hash/root 验收，原生依赖图检查零 geth。 |
| 2 | 迁 RPC schema 装配和固定材料，再迁 builder、conformance、sync、gen、codec。更新候选快照复制和再生成路径。 | `go generate ./ethapi`、规范同步的离线测试、构造器及字段比较测试。保留运行时读取 `VERSION` 与 `vectors/SOURCE.json` 的身份核对。 |
| 3 | 按 endpoint、pool、transport 逐包迁入 `sources`。把共同响应体大小常量归入 `jsonsafe`，保持 transport 自有的错误和生命周期。`reference` 改为 `chainpath`。 | 身份、池、读写参考、订阅、HTTP/WSS/IPC 合同和 JSON 大小边界。覆盖 Windows IPC、Unix IPC 和现有候选标签测试。 |
| 4 | 把 `typed` 的调用者交易入口和交付解码分开迁移。逐个迁移 `rpccall` 里的方法装配、读流程、裁决、字段证据与捕获。把发送解释和传播裁决集中到 `broadcast`。 | 读写固定成员和支持数、单源转发、取消、输入与响应错误归属、同步广播回执轮询、公开解码与订阅交付。 |
| 5 | 汇集 `diagnostics`、`verification/testkit`，同步命令、工作流和活跃文档。更新 `docs/design/codebase-topology.md` 的入口图和已退役路径检查。 | `go test ./...`、现有 race、标签与发布检查，公开包 API/CLI 对比，两个生成器重复运行的确定性。审计问题可以从目标树直接定位。 |

### 依赖约束

- `protocol/fromrpc` 可用 `ethapi` 与 `protocol`。核心 `protocol` 的项目内生产依赖只允许必要的纯协议包，例如 `protocol/rlp`。按真实 import 路径核对 `gen` 和开发资料的独立性，防止移动目录放宽原有门禁。
- `ethapi` 导入 `rpcschema/codec`、版本材料和 `jsonsafe`。生产的 mask 和字段分类读取有效 schema。分开检查 RPC 所需的来源数据、离线生成工具和验证材料。
- `rpccall/broadcast` 可消费冻结支持规则。`rpccall/adjudication` 服务读取和订阅。`runtime` 继续装配 I/O 和捕获，公共 `rpc` 定义事实类型。`chainpath`、`sources/endpoint` 各自保持标准库依赖。
- `client/values` 是可单独导入的叶端投影包，可以依赖对象和模型，调用者包括根包、runtime 和 subscription。实现不回指 `client` 或 `runtime`。`ethadapter` 延续公开合同和受限 `subscription/bridge` 入口。
- 保留模块根的 `internal/` 可见性，让公开 `config` 能调用 `sources/endpoint`。保留 `cmd/nativesmoke` 和验证 oracle 的既有例外，同时对原生 SDK 依赖图检查隔离。

### 独立行为改动

前次审查发现的 ChainID 探测接受域、回执回放缺少匹配 header、原始向量嵌入体积、签名奇偶位公式和写入来源关系的重复赋值，各自有独立验收条件。目录迁移按当前可观测结果建立基线。这些问题另开行为或数据提交，分别用跨传输输入、实际回放数量、嵌入清单、签名向量及逐源裁决证据验证。
