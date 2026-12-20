# WSS：实现与复现入口

生产入口 [wss.go](wss.go) 使用 [native](adapters/native/) 握手、分帧和读写物理连接，把完整消息交给 WSS / IPC 共用的 [streamrpc](../jsonrpc/streamrpc/)。业务订阅不是 WebSocket 帧的一部分。查行为见[传输合同](../../../../docs/design/transport-contract.md)和[订阅](../../../../docs/design/subscription-contract.md)。

## 按问题选择验证入口

| 问题 | 入口 |
| --- | --- |
| TLS、Upgrade、分片、掩码、超限、控制写 | [native 测试与 fuzz](adapters/native/)，[同连接 TLS](tls_contract_test.go) |
| 并发 RPC、推送、取消与关闭 | [连接用例](wss_contract_test.go)、[通知用例](notification_test.go)、[共享写入处置](../jsonrpc/streamrpc/write_outcome_test.go) |
| 不同库在何处拒绝、之后能否继续收发 | [共享矩阵](../../../verification/testkit/wsscontract/)、[独立 Gorilla 对端](gorilla_interop_test.go)、[外部实现行](adapters/coder/three_wire_matrix_test.go) |
| 拨号、空闲和断线重建 | [后端实验](adapters/coder/backend_experiment_test.go)；区分本机切断 socket 后由真实订阅恢复、人工重拨和[授权端点观察](../../../../docs/archive/wss-provider-evidence.md) |

仓库根目录的定向入口：

```sh
wss=./internal/sources/transport/wss
go test "$wss/adapters/native" "$wss/adapters/coder" -run='TestThreeWire'
go test -race "$wss/adapters/coder" -run='TestBackendPoolAndSubscriptionOwnerRecoverSocketCut'
go test "$wss/adapters/native" -run='^$' -fuzz='^FuzzFrameStream$' -fuzztime=10s
```

三方矩阵需要两个包，单跑 coder 不含自研行。写帧往返目标为 `FuzzWriteFrameRoundTrip`。回环测试不需要外部端点；真实长连接实验仅在获授权后设置 `ETHGUARD_WSS_SOAK_LIVE=1` 与 `ETHGUARD_WSS_ENDPOINTS`，时间窗口用 `ETHGUARD_WSS_SOAK_DURATION` 指定。记录匿名结果，不发布 URL、查询参数、凭据或可能携带它们的原始错误。无法确定超时阶段时保持未知。

## 固定版本与补丁副本

[Gorilla 与 coder 是测试依赖](wire_dependencies.md)，不提供生产后端选择。比对时关注影响真实消费者的反例：未请求的协商、入站掩码、错误 close reason、无正文的超限帧头，以及未收到最终分片便断链时是否误交付了回答。补丁副本不能当作已发布版本。

复现 [coder 评审](../../../../docs/archive/coder-upstream-review.md)中的组合实验时，复制固定 `v1.8.15` 到可写临时目录。对副本用 `patch -p1` 应用 [testdata](testdata/) 中 `coder-v1.8.15-` 前缀的 `mask`、`close-reason`、`limits`、`write`、`parse-regressions` 补丁；控制写失败增补另含 `control-failure` 和 `control-failure-regressions`。`upstream-*.patch` 各自针对原版，不与组合补丁叠加。

使用临时 modfile 和配套 sum 文件，`replace github.com/coder/websocket` 指向副本绝对路径，不修改模块缓存或项目依赖。令 `modfile` 指向该临时文件，从仓库根目录选择候选用例：

```sh
go test -race -modfile="$modfile" -tags=coder_candidate ./internal/sources/transport/wss/adapters/coder \
  -run='TestCoderCandidate|TestCoderControl|TestMessageConn|TestBackendPoolAndSubscriptionOwner'
```

副本内的回归目标为 `TestCandidateParse*` 和 `TestCandidateWriteFailure*`。记录原版差异的测试不是补丁版的通过标准。
