# WSS Wire Contract（自有 WebSocket 底层契约）

状态：2026-11-30消息写结果采用Failed／Skipped／Complete三态，物理写门内封锁失败后的后继写；2026-11-28共享双工状态机归入streamrpc；通知信封校验归入rpcwire、连接终止原因按共享核首次登记定序；2026-11-23 NewHead接入有界通知资源合同；2026-11-21 unary两层响应出口已实施；现有 wire 范围起于 2026-11-03。自有实现的握手、帧、连接与
adapter 文件已存在；本文不再保留完成阶段的逐提交计划，也不据此宣称所有验收门
或依赖清理均已完成。

本文件拥有 WSS wire、物理连接生命周期和实现范围；共享双工状态机由
`internal/sources/transport/jsonrpc/streamrpc` 实现，合同归 [transport-contract.md](transport-contract.md)。JSON-RPC 语义由
`internal/sources/transport/jsonrpc/rpcwire` 独占。订阅聚合由 [subscription-contract.md](subscription-contract.md)
拥有；真实 provider 的 dated observations 与未观察项由
[wss-provider-evidence.md](wss-provider-evidence.md) 拥有，不能反向扩大兼容性承诺。

当前实现决策、目录归属与调试历程见 [WSS README](../../internal/sources/transport/wss/README.md)。下文保留此前第三方候选的评估与复现记录。

## 0. 边界总纲

- **实现 request/response raw-call 与 opt-in notification stream。** 一条长连接、一个
  reader、一个 pending 表、一个写锁；请求 ID demux；订阅使用独立的有界队列和
  subscription ID 绑定。订阅生命周期、聚合和错误边界见
  [subscription-contract.md](subscription-contract.md)。不支持 batch、自动重连或重放。
- **不自下而上重写传输。** 连接建立与字节流使用 Go 标准库（`net`、`crypto/tls`、
  `net/http`、`bufio`）；帧协议与调用生命周期由项目自有代码实现。
- **响应事实归属。** unary Port使用`Call(...) rpc.Response`，保留Exchange及Answer；
  RPC信封仍由rpcwire解释，方法准入及quorum仍由上层负责。中立关闭和大小上限哨兵保持。
  只有关联到当前请求的完整消息才能形成该请求的回答；未知ID和通知不能冒充它。
  取消时保留已经关联的回答，最终错误仍由context决定；等待响应或发送前取消不影响其他调用，实际写中故障按下文终止连接。
- **依赖规则。** 自有生产 wire 层只依赖 Go 标准库与项目内部包
  （`internal/jsonsafe`、`internal/sources/transport`、`internal/sources/transport/jsonrpc/streamrpc` 与自研 `internal/sources/transport/wss/adapters/native`），
  不得导入或链接第三方 WebSocket 库。`dependencies_test.go` 约束 WSS 包的
  import/link 边界。根包 `gorilla_interop_test.go` 是测试 peer，`adapters/coder/gorilla_message_contract_test.go` 与 `adapters/coder/coder_message_contract_test.go` 分别提供固定版本的测试专用 MessageConn；coder 目录为纯测试包，都不改变生产拨号。
  默认构建不链接 `ethclient` 的既有架构门不变。**范围区别**：`go.mod` 仍列有 gorilla，
  不能把“自有 WSS 不链接 gorilla”写成“整个模块已移除 gorilla”；全模块依赖
  去留不是本次文档整理的行为决定。

固定 Gorilla／coder 的共同 MessageConn 验收不等于 wire 等价。共享套件 `internal/verification/testkit/wsscontract/{wire,backend_interop,consumer}.go` 观察原始库与消息适配器的拒绝层、后续读写和错误哨兵，覆盖 TLS、未请求协商、控制帧、畸形分片与限界；`adapters/native/experiment_contract_test.go` 注册自研私有行，`adapters/coder/three_wire_matrix_test.go` 注册外部实现行。矩阵中的已知差异不能被当作允许生产切换的等价证明。`adapters/coder/backend_experiment_test.go` 调用共享套件执行回环 TLS／认证／代理及显式开启的真实端点实验；回环是 harness 证据，只有显式授权端点的 opt-in 运行属于 provider 观察。生产实现或依赖规则切换须另行决策。

## 1. 分层与文件

| 层 | 文件（`internal/sources/transport/wss/`） | 职责 |
| --- | --- | --- |
| 握手 | `adapters/native/websocket_handshake.go` | HTTP Upgrade、ws/wss 拨号、TLS、101 校验、Sec-WebSocket-Accept、deadline/取消 |
| 帧编解码 | `adapters/native/websocket_frame.go` | 帧头、mask、opcode/RSV、fragmentation、UTF-8、close code、双重限制 |
| 连接与生命周期 | `adapters/native/websocket_connection.go` | 单 reader、控制帧自处理、写串行化、read limit 分类、关闭语义；原始拨号入口 `native.DialRaw` |
| adapter 绑定 | `wss.go` | 拨号与 shared streamrpc 薄装配；无独立 RPC 状态 |
| 共享双工核 | `../jsonrpc/streamrpc/{transport,notification,subscription}.go` | pending demux、通知预算／租约、setup 清理、graceful／abort |

分层保持独立；不以阶段编号、migration 文件或临时并行 wire 栈代替职责划分。

## 2. 支持范围（明确支持）

### 2.1 握手层

- `ws` → 明文 TCP；`wss` → `crypto/tls`（系统根证书、校验服务器证书与
  server name；`InsecureSkipVerify` 恒为 false）。其他 scheme 拨号前拒绝。
- 客户端 HTTP Upgrade 请求：`GET {path}{query} HTTP/1.1`、`Host`、
  `Upgrade: websocket`、`Connection: Upgrade`、`Sec-WebSocket-Key`（每连接
  随机 16 字节）、`Sec-WebSocket-Version: 13`。不请求子协议，不请求扩展。
- 响应校验 fail closed：101 Switching Protocols 之外的状态码（含 3xx 重定向）
  一律拒绝；`Upgrade`/`Connection` 头错误拒绝；`Sec-WebSocket-Accept` 必须
  恰好一个值且精确匹配 `base64(SHA1(key + GUID))`，重复同值或异值均拒绝
  （RFC6455 §11.3.3）。遍历全部 `Sec-WebSocket-Extensions` 与
  `Sec-WebSocket-Protocol` 响应头值，任一非空值均拒绝，不接受未请求的协商。
- opening response 的状态行、全部 header 与结束空行合计最多 64KiB；在 HTTP 解析分配前限制读取，超限关闭连接。该门仅约束握手，不扣后续 message 的读额度；握手后已预读的帧字节仍按原顺序交给同一连接。它是 wire 输入上界，不是任意 `ResidentBytes` 配置的实际堆上界。
- 握手 timeout 默认 10s（现 adapter 值）；与 context 较早的 deadline 共同确定
  一个绝对截止点，覆盖 DNS、TCP 拨号、TLS、Upgrade 请求写入与响应读取，各阶段
  不重置预算。context 取消中止握手；TLS 证书错误仍归类为握手失败。
- 拨号 context 只约束握手阶段；成功返回前解除其取消回调。返回后取消
  拨号 context（包括 Pool 清理单次拨号的派生 context）不得关闭已交付的
  共享连接；握手期间取消仍关闭底层 socket，中止 TCP/TLS/Upgrade I/O。

### 2.2 帧层（RFC6455）

- 基本帧头 2 字节；7-bit / 16-bit / 64-bit payload length 必须采用最短编码；
  64-bit 长度最高位必须为 0 且不得超出读上限（溢出即 fail closed）。
- 客户端出站帧必须 mask（随机 4 字节 key，每帧重新生成）；入站帧必须未
  mask（RFC6455 §5.1：server→client 不得 mask，收到 masked 帧按协议错误
  关闭）。
- opcode：text(0x1)、binary(0x2)、continuation(0x0)、close(0x8)、ping(0x9)、
  pong(0xA)；未知 opcode 与 RSV1/2/3 非零（无扩展协商）拒绝。
- fragmented message：FIN=0 的 data 帧后接 continuation 序列；control 帧
  不允许分片且 payload ≤ 125 字节。
- text 消息（含跨分片重组后的完整消息）交付前统一验证 UTF-8，失败按协议错误关闭（close code 1007）。当前不承诺收到坏分片时提前拒绝；重组仍受完整 message 的 byte 与消息期限上限约束。
- close 帧：2 字节 code + UTF-8 reason；code 校验合法接收集合
  （1000–1003、1007–1011、1012–1014、3000–4999；1004/1005/1006/1015 及
  其他 1016–2999 非法）。截断 close 帧按协议错误分类。
- 双重限制：单帧 payload 受读上限约束，重组后的完整 message 同样受读上限
  约束；continuation 声明长度超出当前消息剩余额度时，在读取正文与分配 payload
  前拒绝；控制帧不扣消息额度。超限立即失败并终止连接，不保留截断前缀，
  不把截断字节交给 `rpcwire`。
- malformed 帧（坏头、坏 mask 位、坏 opcode、坏 continuation、control 分片、
  非最短长度编码、64-bit 高位非零）按协议错误发送 close 1002；UTF-8 错误发送
  close 1007。`ErrFrameTooLarge` 直接 abort 连接，不承诺发送 close 1009。

### 2.3 连接与生命周期层

连接与生命周期语义由本节和 `transport-contract.md` 共同拥有：

- 一个 reader goroutine 拥有全部入站解析；ping 自动回 pong、close 自动回
  close，不占用业务 pending 表与业务 request ID。
- request ID demux、等待响应时取消只移除自身 pending、等待写锁时取消不发
  帧、写失败终止连接、读失败/read limit 失败全部 pending、Close 拒绝新调用
  但不取消在途 unary 调用、旧响应不交付新调用、不自动重放。`Close()` 本身
  不等待在途调用返回；socket 在最后一个 pending 完成/取消后释放，读写故障
  仍可立即 abort（`streamrpc.Transport` 的 `Close`、`drainCloseIfSettled`、`abort`）。
- 物理 `Conn.WriteMessage` 以 `WriteOutcome` 报告本次写的处置，不推断远端接收。短写无 error 转为 `io.ErrShortWrite`，不重放；业务或控制写失败均在持有同一写门时锁存，后继写不能赶在共享核 abort 前进入底层。无 deadline 的 context 取消也能打断实际写，取消回调在释放门前收束。三态、非法搭配与订阅错误合同见 [Transport 共享双工连接合同](transport-contract.md#共享双工连接合同)。
- 首次在锁内将连接置为closed的终止流程拥有失败分发权。abort关闭socket触发的
  后续读错误不得再次接管分发，不能使pending与通知流观察到不同的终止原因。
  只有closing、尚有pending的优雅Close仍允许真实读写故障abort；主动Unsubscribe
  继续按通知合同覆盖排空并释放未读事件。
- Close 清空未绑定订阅的 notification 缓存及淘汰顺序；进入 closing 或 closed 后，
  reader 不再缓存或分发 notification。在途 unary 响应仍正常交付，最后一个调用
  完成或取消后才释放 socket；不得因等待在途响应而重建 notification 缓存。
- read limit 超限的 pending 失败同时保留 `transport.ErrBodyTooLarge` 与
  `transport.ErrConnectionClosed` 两个哨兵（物理 Conn 分类，共享核保持错误链）。
- ChainID admission 失败后坏连接被丢弃、下一次独立调用才允许惰性重拨：
  pool 侧语义不变，adapter 只负责让失败可分类。
- health、basis、fault 与 write outcome 语义不变；WSS 与 HTTP 的错误解释
  统一规则不变。

### 2.4 通知队列、绑定前缓存与所有权

transport.NotificationPolicy 表达 Messages、Bytes、MaxMessageBytes 及可选 Reserve 回调；BoundedSubscriber 将策略透传到实际 WSS 流。NewHead 必须使用该能力，没有无界 fallback；普通 Subscribe 使用有限传输默认值：256 条、8 MiB 字节上限、8 MiB 单通知上限。共享连接的默认 ReadLimit 仍为 32 MiB，组帧与通知解包临时量由该连接上限约束，不能声称被单个 Head 的 MemoryBytes 覆盖。

pool 管理的生产 `newHeads` 建流还要求 transport 实现 `BoundedSubscriptionCaller`，并给建立和清理控制调用固定限额：`eth_subscribe` 响应最多 256 B，保留的 subscription ID 最多 256 B，`eth_unsubscribe` 响应最多 64 B，请求最多 1,620 B。ID 的请求编码按每字节最多六个 JSON 转义字节及固定 84 B JSON-RPC 请求开销计算。能力或限额不受支持时，不会发出 `eth_subscribe`；建立后发现 ID 超限或无法满足有界清理请求时，连接退役。清理仍为尽力而为，使用独立的 5 秒调用 context，并在 `Unsubscribe` 返回前保留 ID 与相应限额。上述控制调用限额独立于通知队列、绑定前缓存和连接 ReadLimit。

每流使用私有有界队列和无缓冲交付 pump。字节记账覆盖 Raw 与 Result 各自的 backing capacity、身份字符串及控制余量；Raw/Result 并非默认零复制重叠。通知持有幂等 Release 租约，接收方完成解码后释放；发送成功不等于原文已经释放。队列条数/字节限制控制尚未交付的通知，已交给接收方的租约继续占相应共享预算，接收方不能无限保存而忘记 Release。

绑定前的未知 subscription ID 尚无确定 owner，仅在存在 eth_subscribe 建立尝试期间缓存。Dialer.PendingMessages 与 PendingBytes 约束整个连接的这类暂存；默认分别为 256 条、8 MiB，不按 ID 各给一份额度。超限使受影响建立尝试明确失败，不静默淘汰后继续宣称流完整。预算失败的尝试即使等待 pump 异步退出，也不能重新持有未知 ID 缓存；同连接仍活跃的建立尝试保留其缓存与交付资格。绑定时先取得目标流准入，再释放连接记账；最后一个活跃建立尝试结束后清空剩余未知 ID。

生产端失败先按 FIFO 交付已经准入的通知，再交付终态。通知数/字节超限可识别为 transport.ErrNotificationBackpressure，单通知过大为 ErrBodyTooLarge，Reserve 失败保留其原因。主动 Unsubscribe、直接流 context 取消和 owner Close 可以覆盖排空状态，丢弃未读原文并等待 pump 退出；owner 仍能找到已经生产失败但未消费完的流。本地清理先于尽力而为的网络 eth_unsubscribe，不等待网络退订超时才释放缓存。

Subscribe 的调用 context 只约束建立；直接 OpenNotificationStream 的 context 拥有流生命周期。两者不混同。调用方已经接收的通知由其 Release 释放，Unsubscribe 不提前归还已交付租约。连接 Close 对在途 unary 的既有规则不变。

建立取消只在完整写入后消费已关联回答做清理：有效订阅 ID 尽力发送 eth_unsubscribe，明确 RPC 拒绝只结束本地建立，缺少可靠 ID 则退役连接。本次写失败直接由共享核退役，即使保留了有效 ID 也不再发送退订；调用方取消时，该建流错误同时匹配取消与 ErrConnectionClosed，不按零字节／部分写区别处理。写前取消或本地编码失败不算本次写导致退役。ExchangeStarted 不证明写入完成；reader 在写返回前已关联的回答仍须保留，abort 错误或之后到达的帧不形成 Answer。绑定前预算失败但 ID 已知，同样先本地清理再尽力退订。

握手拒绝不等待响应正文读完：拒绝连接先关闭socket，再关闭HTTP响应体。升级成功的连接交接先停止握手context的取消回调并清除期限；取消已抢先接管socket时返回取消错误，不交付已关闭的连接。帧写失败保留原始写错误及ErrConnectionClosed；其他pending与订阅消费共享核首次登记的终止原因，不保证该原因来自写侧。

### 2.5 通知信封与失败范围

`rpcwire.DecodeSubscriptionNotification`独占`eth_subscription`通知的协议解释；
共享核只将校验后的结果与完整消息交给通知分发，WSS不另行解释业务result。

- 输入必须为一个完整JSON对象；不接受batch、尾随值或残缺JSON。
  `jsonrpc`必须是解码后值为`2.0`的字符串，等价转义`"2.\u0030"`可接受；
  缺失、null及非字符串版本拒绝。重复版本字段按最后一个原始值检查，
  前一个合法版本不能掩盖最后的null或错误版本。
- 通知没有`id`，`method`为`eth_subscription`；`params`提供非空字符串
  `subscription`及存在的`result`。`result: null`是存在的结果，其业务有效性归
  上层消费者。未知成员和既有`encoding/json`成员匹配行为不新增独立拒绝策略。
- 失败统一包装`rpcwire.ErrMalformedNotification`，不具备provider错误的
  `ProtocolError`、`DataError`或`ErrorDataPresence`能力。WSS结束该连接当时已注册
  的所有通知流（含建立中），
  先按FIFO交付已准入的事件，再交付终态；无效通知不占队列或租约预算。
  已交付事件仍由接收方Release。建立失败按2.4节的活跃setup规则清理pre-bind
  缓存；已知服务端ID经既有Subscribe清理路径尽力发送eth_unsubscribe。
- 通知校验失败本身不abort物理连接或失败普通RPC；已有及后续unary调用继续按
  各自响应完成。2.4节的建立取消和I/O失败终止规则仍适用。reader仍先按ID
  分流：已关联响应交给响应codec，未知ID忽略；此规则
  不因通知codec拒绝携带ID而改变。
- `Raw`保留完整消息字节，`Result`独立于输入帧持有自己的字节；后续读或释放
  输入帧不得覆盖结果。两者的预算和Release合同见2.4节。

## 3. 明确不实现

- 通用 WebSocket API；订阅能力仅限当前 transport/subscription 契约定义的
  `Subscribe`、`Unsubscribe` 和 notification stream；
- JSON-RPC batch；
- compression / permessage-deflate 及任何扩展协商；
- 任意消息类型、并发 reader、事件回调等通用客户端行为；
- 自动重连、自动 replay、未知交易结果恢复（决策 0056.2 与生命周期契约继续
  禁止；pool-owned 下一次独立调用惰性重拨不变）；
- provider-specific close/reconnect 行为适配；
- 主动 keepalive、独立写队列/backpressure、连接代数：须另立设计与验收，
  不因已有订阅有界队列就成为 wire 层的通用能力。

## 4. 持续验收边界

| 边界 | 已有源码入口（测试存在不等于本次已执行） |
| --- | --- |
| 生产 wire 不依赖第三方 WS/geth client、不得反向导入 `internal/rpccall`、`internal/runtime`、`internal/chainpath` 或 `internal/client/values` | `dependencies_test.go` 与架构 interlock |
| Upgrade、TLS、非 101、坏头、超时/取消、重定向/未协商扩展拒绝 | `adapters/native/websocket_handshake_test.go`、`adapters/native/websocket_handshake_ipv6_test.go` |
| RFC6455、malformed、长度/UTF-8/read limit、分片 | `adapters/native/websocket_frame_test.go`、`adapters/native/websocket_frame_fuzz_test.go` |
| 单 reader、控制帧、写串行化与连接失败 | `adapters/native/websocket_connection_test.go`、`adapters/native/write_wedge_test.go` |
| pending demux、取消、Close、不重放、presence 与通知隔离 | `../jsonrpc/streamrpc/{call_contract,lifecycle,message_conn_contract}_test.go`；WSS `wss_contract_test.go`、`lifecycle_test.go`、`notification_test.go` 保留真实连接验证 |
| 通知版本/形状/presence、原文所有权、FIFO终态、unary隔离、建立失败清理 | `internal/sources/transport/jsonrpc/rpcwire/notification_test.go`、`../jsonrpc/streamrpc/notification_protocol_test.go` |
| 通知字节/条数上限、pre-bind总额、租约交接、生产失败后主动释放 | `../jsonrpc/streamrpc/notification_budget_test.go`、`../jsonrpc/streamrpc/notification_pending_test.go`；历史验收不替代各次变更检查 |
| 外部实现互操作 | 根包 `gorilla_interop_test.go`；共享 `internal/verification/testkit/wsscontract` 套件由 `adapters/native/experiment_contract_test.go` 与 `adapters/coder/three_wire_matrix_test.go` 分别注册自研和外部实现行；`adapters/coder/backend_experiment_test.go` 分开执行回环与授权端点；测试 peer 不能充当真实 provider 证据 |

## 5. 不变量清单

1. provider JSON-RPC错误响应实现 `rpc.ProtocolError`、`rpc.DataError`、`rpc.ErrorDataPresence`，
   data 原始字节逐字保留（missing/null/value；`0x` 仍是 present value）。
2. malformed JSON-RPC 响应只失败该调用，帧边界完整时连接继续可用；wire
   协议错误或 read limit 则终止连接，不混同两类失败。
3. 响应等待或发送前取消不损坏健康连接；实际写中错误保守终止。写路径 invocation 失败不重试、不重放。
4. 连接终止后新调用得到 `wss.ErrTransportClosed`；其与中立关闭哨兵的关系
   保持既有 adapter 契约。
5. 不新增第二套 adapter registry；端点推导 `config.TransportWSS` 后由组合根装配，
   显式 transport 必须与 endpoint 一致。pool 下一次独立调用的惰性重拨与根订阅 session 重建各自有 owner，
   都不是 transport 自动 replay。

## 6. 待后续实现阶段评估

TCP／TLS／Upgrade 的共同握手预算、Subscribe setup deadline 所有权、ReceivedAt 的接收／交付含义，以及 direct dial／proxy 范围仍需逐项设计。这些事项的旧探针没有在本轮重跑，不能直接登记为已复现缺陷；畸形通知的失败范围已在2.5节固定并有真实连接回归。source session 重建、逻辑snapshot与最终错误由订阅owner负责，wire不据此增加自动replay。

### 外部后端验收的规则分层

以下分类不修改现行生产承诺；已知不等价项不能通过修改测试期待而自动获得生产豁免。

| 类别 | 本轮关注项 | 处置 |
| --- | --- | --- |
| 协议要求 | server→client 不得 mask；分片／控制帧合法性；文本和 close reason 的 UTF-8 | 必须由库或适配器在交付前执行；消息层无法恢复已丢失的 mask 位 |
| EthGuard 已承诺 | 无重定向／未请求协商；限界与超限退役；关闭与大小哨兵；三态写处置；失败门与已关联 Answer 分离 | 后端必须满足，或先单独批准合同调整，不能用一次真实接入成功覆盖反例 |
| 可单独复评的机制／行为 | 在帧头拒绝还是读满额度后拒绝；拒绝时 close 帧细节；内部锁、回调与缓冲策略 | 帧头即拒绝目前仍属现行承诺；机制可替换，外部差异须列明并单独裁决 |

coder 的掩码检查优先在其 `readLoop` 已取得 header 时补客户端方向拒绝，避免在项目外包一套并行帧解析器。帧头超限则涉及单帧和跨分片消息剩余额度；仅调用 `SetReadLimit` 不能证明拒绝时机一致。上游改动／维护 fork 与本地解析包装的成本必须分开评估；本轮没有引入 fork 或第二套 parser。

### 固定 coder v1.8.15 的局部适配与修复成本

`adapters/coder/coder_message_contract_test.go` 将应用写的取消回调收归 wrapper：保留较短调用 deadline／30s 写上限，对库调用使用 `WithoutCancel`，回调用 `CloseNow` 中断，返回前 stop／join。原生 `Write(ctx)` 的独立竞争用例允许完整 raw write 返回 nil 前取消回调已经关闭 socket；因此仅检查原生返回值不能判定 Complete。

自动 Pong、close 和协议错误回复仍使用 coder 内部 frame mutex 与超时回调。固定版本的真实物理失败测试覆盖 data↔Pong、data↔close／协议错误回复的后继 raw 封锁。本轮又观察到原生 Pong／协议错误回复的内部 5s 取消竞争可在物理 Close 返回前结束原生 Read；该 Read 返回错误，不能直接记作 `MessageConn` 已误报 Complete。close reply 的关闭锁竞争单独记录，不把释放物理关闭 gate 后的完成顺序当成 held-gate 阻塞证明。随后独立复核已确认非物理失败缺口：自动 Pong 的 mask key 生成失败后原生 Read 报错，后继原生业务 Write 仍能将数据交付同一对端（用户报告 `-race` 三次复现）。现有消息适配器收到读错误会 Close，但这不证明在它 Close 前已排队的写不会进入库底层；该缺口继续阻断生产启用。

| 方案 | 修改边界 | 持续成本／风险 |
| --- | --- | --- |
| 上游补 server mask 拒绝 | `read.go/readLoop` 取得 header 后检查客户端方向，覆盖 data/control | 局部检查与回归；等待上游发布，不在本轮声称已修复 |
| 上游补声明长度早拒绝 | 未压缩消息开始／continuation 的累计剩余额度检查，读 body 前失败 | 覆盖边界、unlimited、`SetReadLimit` sentinel 与分片；压缩不可直接套 wire 长度 |
| 维护小 fork | 携带上述局部补丁及控制写失败／取消修复 | 持续合并、安全更新与回归；不是零维护替换 |
| 包裹底层读取并并行解析帧头 | 重建帧长、mask、分片、control 与扩展状态 | 与现有 parser 重复，维护收益不明确；本轮不采用 |

server mask 拒绝是 [RFC 6455 §5.1](https://www.rfc-editor.org/rfc/rfc6455#section-5.1) 的客户端要求，不应降为“常见 provider 不会发送”的兼容性假设。矩阵还区分未知扩展（固定 Gorilla 接受）与缺少协商参数的 `permessage-deflate`（固定 Gorilla 拒绝），不能将单个扩展样本概括为所有扩展均被接受。

扩大矩阵还观察到 coder v1.8.15 对非法 UTF-8 close reason 返回正常关闭码 1000，并将坏 reason 原样回送；它结束连接不等于按协议拒绝。自实现对该样本回送 1007，固定 Gorilla 回送 1002，二者均拒绝坏 reason。coder `close.go/parseClosePayload` 检查状态码但未校验 reason UTF-8；完整消息适配器收到错误时已晚于库内部 close 回复。该缺口需要上游／fork 在解析 close payload 时拒绝，不能只补消息 text 校验或改错误包装。

### coder 生产候选的推进边界（历史评估）

生产默认保持自实现；coder 是唯一继续推进的第三方生产候选，Gorilla 只保留对照矩阵。候选实验不新增生产后端开关，不改变 `MessageConn` 的整消息／三态写结果合同，也不把连接重建或重放下沉到 wire。

候选准入分为两条独立证据线：

- 库内修改：mask 与 close reason 分开准备最小补丁；未压缩消息的声明长度早拒绝单独验证首帧、continuation、额度边界和大小哨兵。应用写和内部 Pong、close、协议错误回复都须验证失败封锁、取消竞争和连接退役。只在现有帧处理／写入路径收敛；若需要库外第二套帧状态或接管整套写调度，停止替换路线。
- 实际接入：端点 2 交替配对拨号，统一预算，记录可证明的 TCP／TLS／Upgrade 阶段；同组授权端点低频观察首条通知、后续交付和空闲后同连接 RPC。可控断链必须穿过现有 pool／订阅 owner，观察新连接和新 Epoch，固定 Source 身份与证据分母不变；不能用人工重拨代替恢复。现行 chain ID 成功检查按 Source 生命周期缓存，不代表每条新连接重新探测；是否改为连接级检查另行评审。真实自然断连单独登记，未出现不算恢复已验证。

服务端 mask、非法 close reason、超限声明无正文以及控制写失败／取消竞争都是切换阻断项；矩阵能稳定重现差异不等于满足候选合同。拒绝的具体 close code、锁和缓冲方式可逐项复评，但必须先证明协议拒绝、错误分类和退役，并列出调用方可见差异。原有端点 2 人工重拨 deadline 保留，不用后续成功抹除。

优先使用携带修复的可固定上游版本。短期 fork 还须明确更新维护者和安全更新责任，实际代理／部署需求须足以覆盖维护成本；隔离源码副本和补丁实验本身不构成 fork 或生产依赖批准。通过本地候选合同和代表性端点复测后，另行审批生产依赖与少量指定来源启用。每条物理连接建立时选定后端；回滚只影响后续新连接，在途请求仍按现有失败语义结算。默认值最后再按可比的握手、退役和订阅恢复数据决定。

### 隔离候选的复现入口

`internal/sources/transport/wss/testdata/coder-v1.8.15-{mask,close-reason,limits,write}.patch` 只修改固定版本已有的 `read.go`、`close.go`、`conn.go` 和 `write.go`；`coder-v1.8.15-parse-regressions.patch` 携带库内解析回归。把已下载的固定版本复制到可写临时目录，对该目录执行 `patch -p1`，再用临时 modfile 的 `replace github.com/coder/websocket => <副本绝对路径>` 接入；不要修改模块缓存或项目的生产依赖配置。

项目侧 `coder_candidate` build tag 启用候选拒绝／写入竞争验收；固定原版的 `TestThreeWire*` 矩阵仍记录原版差异，`TestCoderNativeWriteCanReturnNilAfterContextClosesSocket` 仍是原版缺陷见证，不能对修复副本直接套用这些旧结果期待。候选定向检查选择 `TestCoderCandidate*`、`TestCoderControl*`、共同 `TestMessageConn*` 及 `TestBackendPoolAndSubscriptionOwner*`；库内选择 `TestCandidateParse*`，分别加 `-race` 检查并发路径。

项目侧候选命令在仓库根目录选择 `./internal/sources/transport/wss/adapters/coder`，例如 `go test -race -tags=coder_candidate ./internal/sources/transport/wss/adapters/coder -run='TestCoderCandidate|TestCoderControl|TestMessageConn|TestBackendPoolAndSubscriptionOwner'`。完整原版三方矩阵使用 `go test ./internal/sources/transport/wss/adapters/native ./internal/sources/transport/wss/adapters/coder -run='TestThreeWire'`；仅运行 coder 包只覆盖外部实现行。自研帧 fuzz 使用 `go test ./internal/sources/transport/wss/adapters/native -run=^$ -fuzz=FuzzFrameStream -fuzztime=1000000x -parallel=2 -timeout=10m`，写帧目标为同包 `FuzzWriteFrameRoundTrip`。补丁输入路径仍是 `internal/sources/transport/wss/testdata/`。

真实观察只由 `ETHGUARD_WSS_SOAK_LIVE=1` 显式开启，端点沿用授权的 `ETHGUARD_WSS_ENDPOINTS`。`TestBackendPairedDialLive` 对端点 2 做三对交替拨号，每次握手与 chain ID 共用 5s 预算，关闭后间隔 5s；`TestBackendLongConnectionLive` 对三个端点各保持两条后端连接，默认观察 60s（可用 `ETHGUARD_WSS_SOAK_DURATION` 显式指定），每条仅初始／空闲后／结束各一次 chain ID。输出匿名 `backend_soak` JSON，不输出 URL、原始错误或凭据。自实现的现有错误包装不能总是分辨超时阶段，日志须保留该不确定性，不能拿另一次 socket 的阶段测量替代。

### 本地候选验证结论

四份源码补丁及库内回归补丁已从原版 `v1.8.15` 成功重建独立副本；项目生产配置未接入该副本。候选只修改库现有解析／写入路径，没有库外帧状态，也没有替换写调度。

- 解析：实际 peer 收到 mask 拒绝的 1002、非法 reason 拒绝的 1007，坏数据未交付、坏 reason 未回送；首帧和 continuation 的 header-only 超限均保留大小／关闭哨兵。exact bound、空终帧、zero、unlimited 以及压缩 decoded 限额回归通过。
- 写入：候选把 timeout stop 归属放回单次帧写；取消胜出时等待物理 `rwc.Close()` 返回并传播 context 错误。新 `closeTransportDone` 在所有 buffer／frame 锁清理前关闭，写者只等该信号，不 join 会反向等待帧锁的整段清理。取消／deadline／显式 closer 竞争、成功后旧 timeout、data↔控制写失败封锁及共享 consumer 合同的定向 `-race` 通过；原版缺陷见证保留。
- 恢复：自实现和 coder 都经真实回环 socket 切断、既有 pool.Source 与订阅 owner 恢复；在途调用失败、不重放，新连接交付新 Epoch 的后继 header，证据分母不变。chain ID 成功缓存仍按现有 Source 生命周期，只观察到一次检查，不宣称重连重新探测。

这些是固定补丁副本的本地证据，不是已发布上游版本、fork 维护承诺或生产切换许可。后续 mask key 非物理失败反例表明，上述物理写失败测试不能推广成“任意控制写失败均封锁”；须在库内帧写门释放前锁存失败，并将连接清理留到释放门之后。解析补丁可独立进入上游评审，候选生产启用仍受控制写回归与目标部署路径验证约束。

### 控制写失败封锁的候选增补

`coder-v1.8.15-control-failure.patch` 是四份源码补丁之后的独立候选增补，不折入解析或写取消的上游评审包。它在现有 `writeFrameMu` 内锁存首个 frame 写错误；排队 writer 取得门后先检查该状态，不能触达 raw。首次失败在放门后异步调用既有关闭清理，不在可能仍持有 `msgWriter.writeMu`／`readMu` 时等待完整清理。正常完成 close handshake 的放门后同步清理保持不变，门前取消不污染健康连接。

候选增补显式移除 close-frame 的失败吞没，以及因并发关闭而覆盖原始 frame 错误的处理；这是待上游单独复评的可观察变化。每连接未导出的 `maskRand` 只提供确定性注入点，默认仍用 `crypto/rand.Reader`，不修改全局随机源或公开 API。成功帧不启动清理 goroutine。

配套 `coder-v1.8.15-control-failure-regressions.patch` 的库内 `TestCandidateWriteFailure*` 使用 Go 1.25+ `synctest`：真实自动 Pong 已持门、业务 Write 已排队后令 mask 生成失败，并阻止物理关闭抢先发生；后继 raw 写次数仍为零，随后对端只观察到关闭、没有数据。native 与最小整消息写门 wrapper 均经三次定向 `-race` 通过；该 wrapper 不冒充仓库消息适配器实测。close／protocol reply、stream、compressed、短随机读、物理 frame 阶段和取消不污染的定向回归亦通过。

三份解析及一份写取消的独立源码＋库内回归包位于 `upstream-{mask,close-reason,limits,write-cancel}.patch`，各自在原版 `v1.8.15` 单独应用并通过定向 `-race`。英文问题／PR 草案、锁序、兼容风险和上游现有 issue 的关系见 [coder-upstream-review.md](coder-upstream-review.md)。尚未对上游投稿或取得固定版本，失败封锁通过也不替代版本、部署路径和 fork 责任的生产审批。
