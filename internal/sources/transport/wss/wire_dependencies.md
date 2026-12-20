# WebSocket 依赖边界

[WebSocket 传输](../../../../docs/design/transport-contract.md)的物理连接层只处理可信建连、协议分帧与物理读写。直接依赖限于 Go 标准库和以下项目包；具体导入与链接检查见 [dependencies_test.go](dependencies_test.go)。

| 项目包 | 提供的能力 |
| --- | --- |
| [internal/jsonsafe](../../../jsonsafe/) | 共享消息大小上界 |
| [internal/sources/transport](../) | 传输接口、限额和跨协议错误分类 |
| [jsonrpc/streamrpc](../jsonrpc/streamrpc/) | 双工连接上的 RPC 与通知生命周期 |
| [wss/adapters/native](adapters/native/) | WebSocket 握手、帧和连接 |

生产文件检查覆盖子包，排除测试及 `testdata`。WSS 不依赖来源池、方法、裁决或客户端；共享双工层也不反向依赖 WSS 或 IPC。`go list -deps . ./adapters/native`（本目录）检查的是实际生产链接图，不能经间接依赖引入 geth RPC 客户端、Gorilla 或 coder。更广的分层见[执行流程与模块职责](../../../../docs/design/README.md)。

[go.mod](../../../../go.mod) 仍包含第三方 WebSocket 库：[Gorilla 对端](gorilla_interop_test.go)与 [coder 目录](adapters/coder/)只参与测试和互操作实验；[补丁](testdata/)不参与编译。采集工具 [wsscapture](../../../../cmd/wsscapture/) 使用自研原始连接。模块清单、测试链接和生产链接不可互相替代。
