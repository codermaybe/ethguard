# WSS Provider Evidence

状态：三轮截至 2026-11-01 的 presence 观察保留如下；2026-11-30 新增自实现／coder 接入对照，见 §4。**provider-backed 四态 golden 证据门仍未满足，显式 `error.data:null` 未观察到。** 本文是 dated evidence，不是当前完整兼容性清单。0056.2 已批准 raw presence 生产保真，0064 已接入统一 Source；这些决定不关闭本证据门。HTTP live canary 不提供 WSS 传输证据。

## 1. 采集方法与保留范围

- 网络：Ethereum mainnet，成功连接的 provider 逐条校验 `eth_chainId == 0x1`。
- 工具：opt-in `cmd/wsscapture`，不进入默认测试/CI。首轮为 Go 1.25.3、
  `github.com/gorilla/websocket v1.5.3`；capture 记录 commit、GOOS/GOARCH、
  provider class `public-unauthenticated`。这是当时的工具环境，不是当前 wire 依赖声明。
- 无需凭据的公开 WSS gateway；首轮匿名编号 p01–p06。具体 host/provider 映射、
  完整 frame 与 capture index 保存在仓库外，不在此发布 endpoint；编号不证明独立性。
- 每个 probe 新建连接；主请求后在同一连接尝试一次 `eth_chainId` follow-up。
  只读、不广播交易、不做负载测试、不刻意诱发限流、超大响应或迟到响应。
- 五个基础 probe：`chain-id`、`unknown-method`、`revert-with-reason`
  （USDC `transfer` 超余额）、`revert-without-reason`（WETH `transfer` 超余额）、
  `invalid-params`（非法地址的 `eth_getBalance`）。后两轮增加
  `block-hash-position`：把 EIP-1898 object 放在 `eth_getBlockByNumber` 的 block 位置，
  观察拒绝 envelope，不据此承诺该方法支持这种参数。
- 工具只持久化 `scheme://host`，丢弃 userinfo/path/query；request/response/error
  文本（含主请求和 follow-up 的 close reason）脱敏并二次扫描。capture 目录不得提交入库。

```text
ETHGUARD_WSS_ENDPOINTS=<comma-separated endpoints> \
  go run ./cmd/wsscapture -out /tmp/ethguard-wss-evidence-<date> \
  -endpoint-env ETHGUARD_WSS_ENDPOINTS -timeout 15s -chain 1

go run ./cmd/wsscapture -replay /tmp/ethguard-wss-evidence-<date>
```

## 2. 三轮观察与离线回放

| 日期/轮次 | 主请求记录与 chain checks | protocol error presence | `eth_call` policy checks |
| --- | --- | --- | --- |
| 2026-10-31 首轮：6 provider × 5 probe | 30 条，6 个 chain check | 24 帧：missing=13、null=0、empty-hex=1、value=10 | 12 |
| 2026-10-31 复测：8 endpoint × 6 probe | 48 条；2 endpoint 拨号失败，6 个 chain check | 30 帧：missing=16、null=0、empty-hex=1、value=13 | 12 |
| 2026-11-01 补采：3 provider × 6 probe | 18 条，3 个 chain check | 15 帧：missing=10、null=0、empty-hex=0、value=5 | 6 |

三轮分别回放，不跨轮合并为更多独立 source。补采复用了既有公开 endpoint，
参数为 `-timeout 10s -pause 750ms`，仓库外路径为
`/tmp/ethguard-wss-unified-evidence-20261101`。其余 capture 的完整路径/映射见
仓库外 index；本文不是可独立下载核验的 attestation。

### 2.1 首轮 presence 明细

| 形态 | 数量 | probe / provider |
| --- | --- | --- |
| missing | 13 | unknown-method：p01–p05；revert-without-reason：p01/p02/p04/p05/p06；invalid-params：p02/p03/p05 |
| null | 0 | 未观察到 |
| empty-hex | 1 | p03 的 revert-without-reason：`"data":"0x"` |
| value | 10 | 6 provider 的 revert-with-reason；p01/p04/p06 的 invalid-params 字符串 data；p06 的 unknown-method 结构化对象 data |

无 reason 的 revert 不等于 missing：同一类 probe 在 p03 是 `0x`，其余 provider
省略 data。invalid-params 的 data 可为字符串、对象或 missing；不能将某一拼写
升级为通用 provider 契约。六个 provider 的带 reason revert 均保留 `Error(string)`
bytes，只是该样本内结论。code（如 `-32601`、`-32003`）和 message 的 dialect
差异不进入比较键或 Decision。

### 2.2 连接与失败细节

- 首轮 p02 在 unknown-method 和 invalid-params 后 `1006` 异常关闭，后续同连接
  chain-id 失败；其他 provider 在这些 probe 后仍能完成 follow-up。
- 同日复测的两个 dial-error 为 HTTP 401 和约 15 秒握手 i/o timeout，未进入
  JSON-RPC；没有观察到握手 429、read limit、调用级响应超时或迟到响应。
  新增 block-hash-position 的拒绝 data 为 missing 或字符串，无 null；未观察到
  新 close code，也未重复首轮的 `1006`。
- 2026-11-01 的 18 个 follow-up 中 15 个成功；p02 在 unknown-method、invalid-params、
  block-hash-position 后为 `1006 unexpected EOF`。这是 `follow_up.close_code`，
  不是主请求顶层 `close_code`；只查顶层字段或 replay presence 摘要不能断言无断连。
  本轮未观察到握手 429、RPC 限流、read limit、响应超时或迟到响应。
- 每 probe 新连接，不观察持久会话的普遍可靠性。capture 客户端与 raw WSS adapter
  均不自动重连；provider 断连不授权 presence 工具改变连接生命周期或引入 replay。
  连接与 pending 归属见 [wss-wire-contract.md](wss-wire-contract.md)。

### 2.3 回放能证明什么

`cmd/wsscapture -replay` 不联网，逐错误帧经 `rpcwire.DecodeResponse` 检查
jsonrpc/ID/result/error envelope，再核对 `rpc.ErrorDataPresence` 与
`aggregator.ObservationRPCError` 的 `RPCError.DataPresence`。表中的错误帧均通过
当时的回放；missing 不改写为 null，null 也不改写为 missing。

当时的 `eth_call` 回放使用真实 `methods.CallPolicy`（历史构造器名，当前已由编译计划替代），以两个相同捕获错误构造两源观察：
`Decision.Status=Corroborated`、support=2；missing 的 data 维度弃权，`0x` 与具体
bytes 的 data 维度返回原值，missing/`0x`/value 不跨形态合并比较键；
`Decision.Value` 只按既有 rule 4e 处理。**复制同一捕获做两源离线回放只检查政策路径，
不证明真实 source 独立性或真实多源交叉验证。** 未新增比较键、弃权规则或生产语义。

## 3. 未关闭的证据门

| 项 | 实际证据与限制 |
| --- | --- |
| `error.data:null` | 三轮均为 0；不能用合成样本或进程内四态测试补为真实 provider null |
| WSS 握手 429 / RPC 限流 | 未观察；每 endpoint 仅 5–6 probe，不制造负载；已观察 HTTP 401 与握手 timeout 不等于 429 |
| read limit | 未触发；不向公开端点制造超过 adapter 上限的 frame |
| response timeout | 未触发；成功进入主请求的读取均在有界 deadline 内完成；与握手 timeout 分开 |
| late response on old connection | 未观察，未制造取消后旧响应条件 |
| auto-reconnect | capture/raw adapter 不实现；provider 侧“重连”不是本轮可观察项 |
| 其他方法形状 | blobBaseFee、syncing object、EIP-1898、feeHistory 舍入等仍由方法卡片登记，不能用本 presence 样本关闭 |

原阶段名 W4 的 **provider-backed 四态 golden 出口仍未满足**：进程内证据能证明
adapter 保留 missing/null/`0x`/具体 data，真实 frame 目前只证明 missing/`0x`/value。
2026-11-01 没有 `0x` 不推翻前两轮已有观察；没有 null 也不表示 provider 永远不返回
null。0056.2/0064 的生产决定不受该 golden 门阻塞，生产批准也不豁免真实证据门。
原 geth adapter 的 unknown 限制不能套给 raw WSS 解码。

本记录不关闭 T11/freshness，不证明长期兼容性或 provider 独立性，不生成 golden，
不改变默认 HTTP、pool 成员、生产裁决或写路径。后续只能以新的真实采集更新观察，
保留未观察项；不对公开 endpoint 制造负载，不用合成 capture 填缺口。

## 4. 自实现与 coder 接入对照（2026-11-30）

使用 opt-in 实验（现入口 `internal/sources/transport/wss/adapters/coder/backend_experiment_test.go`，共享实现 `internal/verification/testkit/wsscontract/backend_interop.go`），源码基于本地三态合同提交 `3c0e0a8` 加本轮未提交测试；coder 固定 `v1.8.15`。三个端点由维护者明确授权，按输入顺序匿名编号；不发布路径、查询或凭据。此记录是本机观察，不是不可变 CI attestation。Gorilla 本轮只参加回环矩阵，不参加这些真实端点实验。

每后端／路由／端点最多两条连接、三次 `eth_chainId` 和一次 `newHeads` 建立；阶段超时与被动通知窗均为 3s。不广播、不压测、不重放。直连显式绕过代理；coder 代理组使用环境选定的代理。最后的新连接是关闭旧 owner 后的人工重拨，不是 transport 自动恢复，也没有证明 provider 异常断连后的恢复。

| 路由／后端 | 首次 TLS＋Upgrade、chain ID、订阅建立及同连接 RPC | 3s 通知窗 | 人工重拨 |
| --- | --- | --- | --- |
| 直连／自实现 | 三端点均成功，chain ID 为 1 | 三端点均未见 head；不能推断不支持 | 端点 1、3 成功；端点 2 握手 deadline |
| 直连／coder | 三端点均成功，chain ID 为 1 | 端点 2 观察到一条 head；端点 1、3 窗口为空 | 三端点均成功 |
| 环境代理／coder | 三端点均成功，chain ID 为 1 | 端点 1 观察到一条 head；端点 2、3 窗口为空 | 三端点均成功 |
| 环境代理／自实现 | 现行拨号不支持，未执行 | 未覆盖 | 未覆盖 |

已建连接在本地 Close 后的调用均报告关闭。外部测试命令整体 **FAIL**：直连自实现端点 2 的人工重拨超时，未重跑消除该观察；其他分组结果如表。一次顺序运行不足以将差异归因于后端，也不足以比较长期稳定性。环境代理组结果只证明该配置本次可用，不能推广到其他代理。

真实私有认证／mTLS 输入缺失，未覆盖。回环真实 TLS、缺认证 401／带合成认证成功、coder CONNECT 隧道及同连接 RPC／订阅仅验证实验工具，不能补成 provider 认证证据。大多数通知窗为空，代表性通知持续交付证据仍不足。此实验不采集 presence 四态，不关闭 §3 的 golden 门，也不授权实现切换。

## 5. 隔离 coder 候选的配对与持续交付观察

同日追加实验使用相同三个授权端点、直连、自实现与 `v1.8.15` 加四份局部补丁的 coder 隔离副本；补丁和复现入口见 [wire contract](wss-wire-contract.md#隔离候选的复现入口)。项目生产配置未选择候选副本，Gorilla 未参加真实端点实验。命令选择 `TestBackendPairedDialLive` 与 `TestBackendLongConnectionLive`，整体 **PASS**，匿名日志位于本机 `/tmp/ethguard-candidate-live-final.log`；这不是不可变外部 attestation。

### 5.1 端点 2 的三对交替拨号

每次只建立连接并校验 chain ID；握手与 RPC 共用 5s 预算，关闭后间隔 5s。顺序在第二对反转，不重试失败来消除观测。六次均成功：

| 对／先后 | 后端 | 握手 ms | 握手＋chain ID 总计 ms |
| --- | --- | --- | --- |
| 1／1 | 自实现 | 2868 | 3147 |
| 1／2 | coder 候选 | 1515 | 1817 |
| 2／1 | coder 候选 | 1116 | 1407 |
| 2／2 | 自实现 | 4486 | 4826 |
| 3／1 | 自实现 | 3516 | 3854 |
| 3／2 | coder 候选 | 3863 | 4161 |

coder 的实际连接 httptrace 将这三次握手的 TLS 耗时分别记为 51／49／49ms，Upgrade 为 1462／1066／3812ms；TCP 耗时截断到毫秒均为 0，不表示没有 TCP 阶段。自实现使用生产拨号路径，没有阶段计时 hook，成功只证明各阶段完成。旧人工重拨 deadline 本轮未再次出现，不能定位其原始 TCP／TLS／Upgrade 阶段，也不能被此次成功抹除。三对样本不足以比较后端成功率或推断耗时差异的原因。

### 5.2 六条配对连接的 60s 被动观察

三个端点各自同时保持自实现／coder 两条连接；订阅后观察 60s，每条仅初始、空闲至窗口中点、结束各一次 chain ID，无人工重拨或自动恢复。六条连接的握手、订阅和三次 RPC 均成功：

| 端点 | 后端 | head 交付数 | 首条交付耗时 ms |
| --- | --- | --- | --- |
| 1 | 自实现 | 5 | 9522 |
| 1 | coder 候选 | 5 | 9537 |
| 2 | 自实现 | 5 | 8355 |
| 2 | coder 候选 | 5 | 7968 |
| 3 | 自实现 | 5 | 9609 |
| 3 | coder 候选 | 5 | 9741 |

首条和间隔统计是实验 reader 解码后的交付时点，不是 provider 出块时点。所有会话均完整结束窗口后本地关闭，未观察到自然断连。该窗口补充了多次通知和空闲后同连接 RPC 的证据，仍不是小时／天级稳定性证明，也没有提供真实自然断连后的恢复样本。此次未执行代理、私有认证或 mTLS；§4 的旧代理观察仍单独保留。

### 5.3 可控断链与生产决策边界

本地真实 socket 断链回归经既有 `pool.Source` 和订阅 owner：在途调用失败、不重放；新连接重新订阅并交付新 Epoch 后继 header，Source 和证据分母不变。原版与候选定向 `-race` 均通过。现行 chain ID 成功检查按 Source 生命周期缓存，本例重连没有重新探测身份；这不是候选特有行为，也不在本轮悄然修改。

库内补丁可局限于现有解析／写入路径、共同合同和本地恢复通过，足以继续推进上游最小补丁评审；不等于批准 fork 或切换。仍缺长期可比稳定性、真实自然断连后的恢复观察、按实际部署需要的代理／认证证据，以及明确的上游版本或 fork 更新责任。固定原版 wire 差异、§4 的 FAIL 和 §3 的 presence 四态门均不因本次 PASS 自动关闭。

## 6. 控制写非物理失败与上游评审边界

独立复核在上述四补丁隔离候选中让自动 Pong 的 mask key 生成失败一次：原生 Read 返回该错误，后继原生业务 Write 仍成功，同一对端实际收到数据；维护者报告 `-race` 连续三次复现。本轮将该报告视为已确认基线，不重跑以确认。该探针证明库内控制写错误后仍允许后继写；尚未直接证明现有消息适配器收到读错误后 Close 之前，排队写一定抢先进入底层。

生产准入因此继续阻塞，不能用前轮物理写失败封锁通过替代非物理失败回归。修复要求是：自动 Pong 已进入帧写门、后继业务写已排队，mask 生成失败后，写门释放前锁存失败，后继写不得触达底层；物理关闭和 buffer 清理必须遵守既有锁序，不在持有帧门时等待反向取锁的完整清理。Source 级 chain ID 缓存不变。

mask、close reason、长度早拒绝分别准备独立可应用的上游补丁和回归；写取消补丁单独评审“物理关闭先完成、buffer 清理随后完成”的顺序。源码及回归包的准备、定向本地检查不等于上游已受理或已发布；当前尚未向上游发布 issue／PR。生产仍默认自实现，coder 保持唯一第三方候选，Gorilla 仅作对照。

## 7. 延长 owner 观察与控制写增补（2026-12-01）

### 7.1 控制写封锁的本地证据

四补丁候选之后新增独立 failure-fence 补丁，在现有 frame 门内锁存首个写错误，放门后才启动关闭清理。库内确定性测试让自动 Pong 占门、native 业务写已排队，注入 mask key 失败后还暂时阻止物理关闭；后继 raw 写次数为零，随后对端只收到关闭、没有业务数据。`TestCandidateWriteFailure*` 定向 `-race -count=3` 通过，覆盖 native 与最小整消息写门 wrapper；该 wrapper 不等于仓库消息适配器实测。独立非物理失败基线没有重跑确认。

三份解析及写取消各自的独立上游源码＋回归包已在原版 `v1.8.15` 分别应用并通过定向 `-race`；英文草案和范围见 [coder-upstream-review.md](coder-upstream-review.md)。尚未投稿、没有上游受理或固定发布版本。组合候选的取消、控制写、MessageConn 及 owner 恢复定向 `-race`，库原生 Close／Ping 调用方定向 `-race` 和静态检查通过。

### 7.2 三端点的 180s owner 观察

`TestBackendOwnerLongConnectionLive` 使用同组授权端点，同时观察六条直连配对会话和三条 coder 环境代理会话。代理经环境选择，未被 `NO_PROXY` 绕过；自实现不伪造代理支持。每条实际使用 `pool.Source` 与单源 forwarded `NewHead` owner，只做初始、空闲至半窗、结束三次显式 chain ID RPC。chain ID 准入缓存仍按 Source 生命周期；连接重建仍归 owner。每次拨号限于 5s，恢复尝试间隔 5s，不向公开端点制造故障或负载。

| 路由／后端 | 会话数 | 每条观察窗口 | 每条交付 head | 空闲后／结束同连接 RPC | 自然终止 |
| --- | --- | --- | --- | --- | --- |
| 直连／自实现 | 3 | 180s | 15 | 全部成功 | 未观察到 |
| 直连／coder 候选 | 3 | 180s | 15 | 全部成功 | 未观察到 |
| 环境代理／coder 候选 | 3 | 180s | 15 | 全部成功 | 未观察到 |

九条会话均只建立一条物理连接，最后 Epoch 仍为 1，窗口完成后本地关闭；命令整体 **PASS**。没有真实自然断连，因此真实恢复首通知耗时保持“未观察”，不能填 0 或用回环结果代替。旧端点 2 人工重拨 deadline 未归因，继续与 §4 的 FAIL 并列保留；此次成功不推翻旧观察。180s 不是小时／天级稳定性证明。

### 7.3 恢复计时的可证明边界

新增 harness 只由一个 goroutine 读取底层订阅 Err，并原样转发给 owner；Events、预算 Reserve／Release 和 Unsubscribe 所有权不变。恢复耗时从**观察到旧订阅终止**开始，到 owner 交付第一条更高 Epoch 的已验证 header 为止，包含重拨、重新订阅、等待通知及 owner 交付；不是不可观察的 TCP 实际断开瞬间。窗口关闭与边界原因不确定单独登记，`-1` 表示没有恢复样本，不是零耗时。流无错误值而关闭也按真实事实保留，不伪造断开原因。

回环真实 socket cut 后，在途业务调用失败且未重放，owner 恢复到 Epoch 2；本轮定向 race 观察两后端从旧订阅终止至新 Epoch 首通知均为 6ms。这只证明计时与恢复链可工作，不是 provider 延迟。流终止可以只有 channel close 而没有错误值；计时保留该事实，不要求伪造错误原因。

匿名日志在 `/tmp/ethguard-owner-long-live-final.log`；本地恢复与组合候选检查在 `/tmp/ethguard-upstream-integration-final.log`，控制写三次 race 在 `/tmp/ethguard-control-fence-final.log`。真实私有认证输入缺失，mTLS 没有授权部署输入，仍未覆盖；本地 TLS／认证不能填补这些门。当前仍等待可固定候选版本、可观察关闭错误变化的独立评审、实际部署路径和维护责任结论，不批准生产启用或默认切换。
