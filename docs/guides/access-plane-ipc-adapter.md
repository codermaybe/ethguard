# 接入配置、来源身份与 IPC

端点配置决定**哪些来源可以参与**，不证明它们现在可达、属于预期的链，或背后是不同运营者。构造 API 与关闭责任见[使用与诊断](developer-experience.md#construction-and-ownership)。

## 声明来源

Go 的 `ethguard.Config` 用 `Endpoints` 提供地址，或用 `Upstreams` 提供具名条目，不能同时指定两组。`ethguard.LoadConfig` 读取单份静态 YAML；未知字段、额外文档（包括空文档）均拒绝。示例：

```yaml
chain_id: 1
upstreams:
  - id: external
    endpoint: https://rpc-a.example
  - endpoint: wss://rpc-b.example
  - endpoint: /var/run/geth.ipc
```

- 每项必需 `endpoint`。`transport` 可省略；显式非空时必须与地址推导出的传输一致。`id` 只是诊断名，不是票据。显式名称须唯一且非空；Go 空字符串表示省略，YAML 显式空或 null 拒绝。自动名称 `rpc-1`、`rpc-2`… 跳过所有显式占用项。
- `chain_id` 为期望链，省略或为 0 不检查，不能由对端自报推导用户意图。非零时在实际使用来源时核对 `eth_chainId`。检查失败不能当成通过；链不符的成员不能供数。成功记录按来源复用，**重拨不等于重新验证**，链 ID 相同也不证明链历史一致。
- 可选 `max_memory_bytes` 用无符号整数（`uint64`），不接受负数、浮点、引号字符串、null 或溢出。它调整客户端并发准入，不是进程内存上限，见[内存与并发](../design/client-memory-budget.md)。日志和观察者在 Go 中配置。

没有来源或出现归一后重复的端点都报错，不静默合并。一个来源采用 `Forwarded`；多个不同来源采用 `Majority`，需要多数的读取不能因掉线、限流或身份失败缩小分母。具体方法的保证见[方法业务](../design/method-contracts.md)。[订阅](../design/subscription-contract.md)使用构造时声明支持有界订阅的来源子集，不通过试拨或实时健康决定成员。

## 拨号目标和去重身份不同

| 地址 | 推导 | 身份与限制 |
| --- | --- | --- |
| `http://`、`https://` | `native-http` | 网络 URL 须有 host；比较时统一 scheme、host 大小写，去默认端口及单独的根 `/`，保留非默认端口、具体路径和查询。 |
| `ws://`、`wss://` | `wss` | 同样的 URL 规则。不同协议不会被视作同一地址。 |
| `/run/geth.ipc`、`./geth.ipc`、`../run/geth.ipc` | `ipc` | 显式文件路径；`?`、`#`、`%`、空白按字面处理。 |
| `ipc:///run/geth.ipc` | `ipc` | 绝对路径 URI；按百分号转义解码，拒绝 authority、查询、片段及非法转义。 |
| `\\.\pipe\geth`、`//./pipe/geth` | `ipc` | Windows 本地命名管道；也可加 `ipc://` 前缀。名称非空，比较时统一斜杠和大小写。 |

`geth.ipc`、`localhost:8545/path`、`http:/node` 和未知协议不会被猜成 IPC。相对路径在**加载配置或构造客户端时**相对进程工作目录解析，不相对 YAML 文件；此后改变工作目录不影响已冻结的绝对目标。清理路径不要求 socket 已存在，也不解析符号链接。URI 形式的比较键不代替拨号文件名。

网络 URL 的 `#fragment` 不进入请求目标，也不区分成员。例如 `HTTPS://Node:443/#a` 与 `https://node#b` 重复，两个不同 `id` 不能使它们获得两票。反过来，别名、不同路径、同节点的 IPC 与 WSS 都可能绕过纯拼写去重。要求独立故障域时，应由部署方选择来源。

## IPC 交付什么

Unix 连接本地 socket，Windows 连接 named pipe（`go-winio`）；能解析地址不等于本平台支持，无法拨号时返回错误。取消可中断建连，未交付的连接由拨号方释放；成功交付后不受原拨号 context 控制。

节点需支持连续的 JSON 对象流，而非长度前缀或批量响应。消息边界、收发限额、短写、通知与故障范围见[共享传输](../design/transport-contract.md)。

配置示例见 [sample.yaml](../../config/sample.yaml)；各平台和传输的验证范围见[覆盖说明](../maintenance/method-transport-coverage.md)。
