# WSS wire 层依赖清单

本清单冻结 `internal/sources/transport/wss` 及其子包的依赖边界；根包 `dependencies_test.go` 是它的
可执行形式，递归扫描生产源码（覆盖 native 及未来子包，排除 `testdata`）。规则来源：[wss-wire-contract.md](../../../docs/design/wss-wire-contract.md)
§0 与 §1。状态：2026-11-30 三态 MessageConn 与固定 Gorilla／coder 测试适配器；共享双工核已分离，测试适配器／对端和生产依赖分别记录。

## 1. 允许的项目内部依赖（生产文件）

| 包 | 用途 |
| --- | --- |
| `internal/jsonsafe` | 入站消息上限（`MaxBodyBytes`），与 HTTP 层共用同一数字 |
| `internal/sources/transport/jsonrpc/streamrpc` | 共享请求关联、通知预算、订阅建立及优雅关闭／故障终止 |
| `internal/sources/transport` | Port 表面（`Transport`/`Dialer`）与中立哨兵（`ErrConnectionClosed`、`ErrBodyTooLarge`） |
| `internal/sources/transport/wss/adapters/native` | 根包唯一生产 wire 实现；自研握手、帧和物理连接 |

除此之外的任何项目内部包（internal/rpccall/adjudication、internal/rpccall/read、internal/rpccall/methods、internal/rpccall/fieldprojection、
internal/runtime、internal/chainpath、internal/client/values、internal/sources/pool 等）都禁止导入；该规则同时由根目录
`TestArchitectureDependencyInterlock` 的 WSS 条目锁定。

## 2. 允许的标准库依赖（wire 层文件）

`adapters/native` 的握手与帧文件只使用 Go 标准库；`adapters/native/websocket_connection.go` 另引用中立
`internal/sources/transport` 哨兵和 `streamrpc.WriteOutcome`，向共享核报告关闭、大小超限及写处置，不依赖具体 RPC 状态。下表是当前实际使用的集合；新增标准库导入必须先
修订本清单（同一业务意图提交内），保持清单与代码同步：

| 层 | 标准库集合（当前实际） |
| --- | --- |
| 握手 | `bufio`、`context`、`crypto/rand`、`crypto/sha1`、`crypto/tls`、`encoding/base64`、`errors`、`fmt`、`net`、`net/http`、`net/url`、`os`、`strings`、`time` |
| 帧编解码 | `bufio`、`crypto/rand`、`encoding/binary`、`errors`、`fmt`、`io`、`unicode/utf8` |
| 连接生命周期 | `context`、`encoding/binary`、`errors`、`fmt`、`net`、`sync`、`time` |

adapter 文件 `wss.go` 使用 `context`、`fmt`、`net/url`、`time`。

`streamrpc` 生产文件仅允许标准库、`internal/sources/transport/jsonrpc/rpcwire`、`internal/sources/transport` 与 `rpc`；
禁止导入 WSS、IPC 或上层执行模块，根架构互锁同步约束。

## 3. 第三方 WebSocket 库

- 生产代码（非 `_test.go`）禁止导入任何第三方 WebSocket 库，包括但不限于：
  `gorilla/websocket`、`nhooyr.io/websocket`（`coder/websocket`）、
  `golang.org/x/net/websocket`、`fasthttp` 的 upgrade 实现。无过渡期例外。
  根包 `gorilla_interop_test.go` 使用 Gorilla 作为独立对端；`adapters/coder/` 中固定版本的 MessageConn 适配器及候选实验均为 `_test.go`，该目录禁止任何生产 `.go` 文件，不进入生产依赖图。共享测试合同归 `internal/verification/testkit/wsscontract`，native 白盒入口由 native 的 `_test.go` 私有注册，不扩充生产 API。
- 测试对端使用自有实现：native 包内测试的 raw hijack server + 同包帧编解码，以及
  `internal/verification/testkit/wstest` 和 `internal/verification/testkit/wsscontract`（仅测试可导入，架构互锁禁止生产包引用）。
- `cmd/wsscapture` 经 `native.DialRaw` 使用同一自有 wire 层；原始连接类型归 `adapters/native`。
- go.mod 直接列出 Gorilla 与 coder v1.8.15，供测试适配器及互操作实验使用；不能把生产 wire 不链接第三方 WS 写成整个模块已移除依赖。默认生产与 WSS 依赖图按下文 interlock 校验。

## 4. 链接级边界

- 在 `internal/sources/transport/wss` 目录执行 `go list -deps . ./adapters/native`，不得包含 `go-ethereum/rpc`、
  `go-ethereum/ethclient`；
- 默认构建（根包依赖图）不链接 `ethclient` 或 `wss/adapters/coder`（既有
  `TestDefaultBuildExcludesEthclient` 与根架构互锁继续生效）；
- WSS 生产链接约束：`go list -deps ./internal/sources/transport/jsonrpc/streamrpc ./internal/sources/transport/wss ./internal/sources/transport/wss/adapters/native ./cmd/wsscapture`
  不包含 `gorilla/websocket` 或 `coder/websocket`。根包依赖图可能通过 geth 的其他算法包间接携带 gorilla，
  仅允许该既有来源；不得误写成整个默认构建图零 gorilla。两类边界分别由
  `TestWireLayerLinkGraph` 与 `TestDefaultBuildExcludesEthclient` 锁定。
