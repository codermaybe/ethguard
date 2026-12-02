# WSS

## 当前决策

EthGuard 生产使用自研 WSS。它是面向 Ethereum JSON-RPC 的窄领域客户端，目标是在一条长连接上稳定交付完整的文本消息，让并发 RPC 和订阅共线，并在连接故障时保留可验证的回答、取消和关闭事实。支持范围以现有 wire 合同为准。通用 WebSocket API、压缩协商、JSON-RPC batch 和自动重放均在范围之外。 [WSS wire 合同](../../../docs/design/wss-wire-contract.md)

| 实现 | 当前角色 | 决策依据 |
| --- | --- | --- |
| 自研 | 生产实现，也是日常回归的主线 | 已在 TLS 回环验证单连接同时承载在途请求和订阅。握手接受范围、帧限界、写失败封锁和取消收束都由项目掌握。 |
| coder/websocket v1.8.15 | 固定版本对照，保留将来重评的可能 | 应用层适配能处理 text-only、重定向和部分取消差异。入站 mask、close reason、帧头限界和分片截断则取决于库内处理。实验补丁验证了局部修复的可行性，当前生产构建仍没有符合合同的已发布候选。代理实测可供将来评估部署需求。 |
| Gorilla 固定提交 `d67f41855da4` | 独立互操作对端和行为对照，退出本轮生产候选 | 同一消息合同的部分场景通过。固定版会接受未请求的未知扩展和子协议，活跃写取消也需要额外适配。现有证据不足以为其另立生产接入路线。 |

第三方库的帧级接受范围、内部控制写和错误反馈随各自实现而定。固定版本的对照测试和补丁复现可以保留。日常开发和发布以自研合同与本地回归为准，上游评审、合入和发布属于独立事项。若将来重评 coder，依据是实际部署需求、可固定版本和完整的项目合同验证。 [依赖规则](wire_dependencies.md) · [上游评审材料](../../../docs/design/coder-upstream-review.md)

## 目录与归属

| 位置 | 职责 |
| --- | --- |
| [wss.go](wss.go)、[capability.go](capability.go) | WSS 入口与装配。拨号取得一条连接，再交给共享双工核。 |
| [adapters/native](adapters/native) | 自研握手、帧、物理连接及对应白盒测试。`native.DialRaw` 和原始连接类型归此包，采集工具直接使用该入口。 |
| [../jsonrpc/streamrpc](../jsonrpc/streamrpc) | WSS 与 IPC 共用的双工 RPC 实现，负责请求 ID、pending、订阅通知、清理和失败分发。适配点是现有的 `MessageConn`。 |
| [coder 对照与外部实现矩阵](adapters/coder)、[Gorilla 对端](gorilla_interop_test.go) | coder 目录是纯测试包，通过现有入口运行固定版本对照、候选实验与互操作矩阵；Gorilla 独立对端保留根包。 |
| [testdata](testdata) | coder 的隔离补丁、库内回归和独立评审包，是可重建的实验输入。 |

`wss` 根包只负责生产入口、能力与 `streamrpc` 装配；生产始终使用 `adapters/native`，不提供第三方后端选择。自研白盒入口留在 native 包内，不为实验扩充生产 API。共享双工实现继续归 `streamrpc`，coder 补丁仍留在根包 `testdata/`。

共同实验套件位于 [internal/verification/testkit/wsscontract](../../testkit/wsscontract) 的 `wire.go`、`backend_interop.go` 和 `consumer.go`；自研私有行由 `adapters/native/experiment_contract_test.go` 注册，外部实现行由 `adapters/coder/three_wire_matrix_test.go` 注册，完整三方矩阵须同时运行两包。

## 调试历程

### 1. 先稳定 WSS 与 IPC 共用的消息合同

原先的写入布尔值表示本地至少写出了一些字节，同时被用来推断连接可否复用和取消建流后如何清理。第三方整消息写接口无法提供同样的字节进度。共享核收敛成 `WriteSkipped`、`WriteComplete`、`WriteFailed`，分别表达无损写前取消、完整消息本地写完、写失败且连接须退役。失败路径保留已经关联的回答，未知订阅 ID 仍按已发送事实决定是否退役，连接断开后的重建由 pool 和订阅 owner 负责。 [共享消息接口](../jsonrpc/streamrpc/streamrpc.go) · [写结果回归](../jsonrpc/streamrpc/write_outcome_test.go)

### 2. 用三方对照分辨库行为和项目合同

自研、固定 Gorilla 和 coder 分别经过原生库与消息适配器的对照，覆盖 TLS、未请求协商、mask、分片、控制帧、UTF-8、限界及错误哨兵。共同消息合同通过的场景说明适配点可用。帧级差异解释了为什么完整消息接口无法补齐所有边界。原版 coder 接受服务端 masked 帧，把非法 UTF-8 close reason 当作正常关闭并原样回送，遇到只有超限帧头的输入会继续等正文。固定 Gorilla 对照既证明常规请求互通，也暴露了未知扩展和子协议的接受差异。 [三方矩阵](adapters/coder/three_wire_matrix_test.go) · [差异记录](../../../docs/design/wss-wire-contract.md#外部后端验收的规则分层)

### 3. 独立对照 Geth 的封装方式

仓库锁定的 Geth v1.17.10 把底层 WebSocket 藏在 `rpc` 包的 codec 内，RPC 调度、订阅与重连归 `rpc.Client`。客户端拨号选项仍接收 Gorilla 的具体类型。本地 TLS 验证了它的特定策略，包括接受 binary JSON-RPC、建流取消后忽略晚到的 ID，以及断线后下一次调用重连。由此确认 EthGuard 可以在整消息处隔离底层实现，同时保留自己的回答、清理和重放合同。 [Geth RPC 客户端](https://github.com/ethereum/go-ethereum/blob/v1.17.10/rpc/client.go) · [Geth WebSocket codec](https://github.com/ethereum/go-ethereum/blob/v1.17.10/rpc/websocket.go)

### 4. 用反例验证 coder 的修复边界

先重现原生写返回成功时取消回调已经关闭 socket，再发现自动 Pong 的 mask key 生成失败后，后继业务写仍可到达同一对端。隔离补丁在现有帧写门内封锁后继写，放门后关闭连接；取消胜出时只等物理关闭完成，完整清理随后释放资源。候选控制写回归和四份独立上游评审包均通过定向 race。评审材料尚未投稿。

组合候选仍有另一条直接影响 RPC 回答的反例。合法 JSON-RPC 文本放在 `FIN=0` 的帧内，在最终分片到达前断链，coder 测试适配器会给调用方交付 `Completed + Result`，自研则返回连接关闭且没有 `Answer`。这条路径对应上游 #578 与修复提案 #579。复现时可用同一条响应分别以完成帧和未完成帧送出，检查调用结果和回答归属。 [补丁及回归记录](../../../docs/design/coder-upstream-review.md) · [上游截断问题 #578](https://github.com/coder/websocket/issues/578) · [修复提案 #579](https://github.com/coder/websocket/pull/579)

### 5. 单独验证真实接入和断链恢复

授权端点的观察从初次接入、交替重拨和 60 秒配对连接，推进到 180 秒的 owner 路径。最终九条会话覆盖自研直连、coder 候选直连和 coder 候选环境代理，每条收到 15 个 head，空闲后及窗口结束时的同连接 RPC 都成功。窗口内没有自然断连，旧的端点 2 重拨超时仍未归因。回环切断真实 socket 则验证了在途调用失败、随后由已有 owner 建立新 Epoch，来源和证据分母保持原样。 [端点与恢复证据](../../../docs/design/wss-provider-evidence.md)

### 6. 把验证收回到自研主线

本地 TLS 上验证了一个慢 RPC 尚未收到响应时，同连接上的快 RPC 和订阅通知可以先交付。另一次冷启动复核在 `Source` 缓存检查与拨号锁之间复现了重复拨号，归 pool 单独修复。自研 wire 现在拒绝重复 `Sec-WebSocket-Accept`，并检查全部扩展／子协议响应头值；握手的同一绝对预算覆盖 DNS、TCP、TLS 与 Upgrade。帧层拒绝非最短长度编码；continuation 声明长度超出消息剩余额度时，在读取正文和分配 payload 前拒绝，不再等待正文。高频验证以确定性帧样本、本地 TLS、取消与恢复的 race 回归为主，现有定时 fuzz 和按需运行的第三方矩阵提供补充；这些局部合同不扩大既有外部源观察。 [拨号路径](../../pool/source.go) · [自研帧与握手测试](adapters/native/websocket_frame_test.go) · [定时 fuzz](../../../.github/workflows/ci.yml)
