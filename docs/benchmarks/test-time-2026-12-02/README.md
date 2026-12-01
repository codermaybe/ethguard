# 测试时间与生命周期验收

## 范围与计时口径

工具链：Go 1.26.11，linux/amd64。普通 `go test -race -json` 只执行 fuzz 种子；百万次变异仍由 CI 的显式 `-fuzz … -fuzztime=1000000x` 触发。

历史全仓 race 的 subscription 约 462s、ethapi 约 233s、integration 约 108s 是任务提供的基线，不是本报告重新测得的同机对照。没有重跑这些已知慢基线。开始时工作区已有相关测试优化，本轮保留并在用户授权后一并交付；下面的“本轮前测”是该工作区的定向测量，不冒充原始提交的包耗时。

## 审计清单（按历史包耗时排序）

| 组 | 保护的合同 | 时间来源 | 改造与保留证据 |
|---|---|---|---|
| subscription | FIFO、重组撤回、来源代际、审计期限、预算和 Close 所有权 | 负断言定时器、重试与恢复窗口；非网络计算 | fake Source 全程置于 synctest；先到达登记、退休、静止点，再立即检查未发生。deadline−1ns 与 deadline 两侧都有断言。保留独立 mutex 关闭顺序和 bridge 的真实调度完成屏障。 |
| ethapi | 全部官方成功向量、原 schema、effective schema、声明字段、独立 protected encoder、canonical 幂等 | JSON/schema/overlay 和重复 corpus 构造；21MB no-topics 向量仍有真实 CPU 成本 | 按方法复用已解析 schema，跨测试缓存只读 bundle/corpus，选择 fixture 时复制可变 bytes。只移除 projection 已完成后的同一输入重复校验；不删向量，不把双错误当 parity 成功。 |
| verification/integration | 公共 raw/typed 同步写、真实裁决、取消证据、receipt 轮次 | 真实 HTTP、显式 receipt/parent 期限和 ticker | 新增可控 transport 经真实 pool/runtime/aggregator 路径固定取消顺序；总回执期限使用虚拟时间，保留原公共 HTTP 入口与真实传输合同。 |
| pool/runtime | 请求门控、退避、关闭等待、采样器生命周期 | 存在 30–250ms Sleep、50–200ms 负等待及清理轮询 | 已列为后续低优先级等待；本次不机械缩短生产期限，不将真实传输失败合同替换为 fake。 |
| HTTP/geth oracle/native handshake | body 完成、取消、TCP/TLS/握手及错误映射 | 真实传输与部分延迟注入 | 保留代表性真实 HTTP/TCP/TLS/IPC 合同；已有 delayed-response synctest 继续保护受控 RoundTripper 期限。Windows named pipe 需 Windows CI，Linux 结果不能替代。 |
| WSS owner soak | 连接复用、断连后 owner 重拨、慢消费者隔离、释放责任 | 必须经过真实 socket、内核与 GC | opt-in 多轮真实 TCP，逐轮输出未释放通知数/字节、在途请求和 GC 后堆/goroutine；不把进程级资源观测误当精确队列长度或无泄漏证明。 |

全仓扫描发现 127 处测试文件内的 `time.Sleep`/`time.After` 调用位置；其中包含虚拟时间、阳性完成 watchdog 与真实负等待，不能把这个数当成待删除 Sleep 数。另行审查了 ticker/timer、`Hang`、退避、长循环、fixture 与真实 I/O 入口。成功路径立即完成的 watchdog 没有固定等待成本。

## 确定性取消反例

`TestSyncWriteCancellationEvidenceOrder` 固定两个事件序列：

1. 少数来源依赖答复已完成，保留 Header；随后放行两票依赖，多数决定取消少数 admission。
2. 少数来源依赖只有 ExchangeStarted；多数决定先取消，没有 Answer/原文。

两种序列均断言 `Exchange`、`Answer`、原 receipt 的解释状态、固定三成员/两票裁决、无新增 Fault、最终 dependency 证据。完整答复和随后取消不是互斥状态；旧断言错误地要求所有 canceled dependency 都为空。修复只在测试证据断言：保留取消来源归属检查，非空 Header 仍校验完整解码及声明 hash。生产取消逻辑未改。

一次复现：只用 Go overlay 将 dependency 判断恢复为旧的“必须空 bytes”，运行 completed-before-cancel 子测试，`-race -cpu=1 -count=1` 在 1.800s 内失败：

```text
--- FAIL: TestSyncWriteCancellationEvidenceOrder/dependency-completed-before-cancel=true
write_order_test.go:166: unexpected canceled raw evidence: {Stage:dependency Method:eth_getBlockByNumber Source:{Name:node-c URL:http://node-2.test ID:http://node-2.test} Value:[123 ...] ...}
```

复跑反例（隔离临时副本，不改工作树）：

```sh
python3 - <<'PY'
import json, pathlib, tempfile
root = pathlib.Path.cwd()
source = root / 'internal/verification/integration/write_sync_test.go'
text = source.read_text()
old = '''if item.Method == methods.MethodGetBlockByNumber || item.Method == methods.MethodGetBlockByHash {
					if len(item.Value) != 0 {
						// A complete answer may precede cancellation of its
						// admission. Validate retained bytes just as on success.
						assertSyncHeaderEvidence(t, item.Value)
					}'''
new = '''if (item.Method == methods.MethodGetBlockByNumber || item.Method == methods.MethodGetBlockByHash) && len(item.Value) == 0 {'''
assert text.count(old) == 1
path = pathlib.Path(tempfile.mkdtemp(prefix='ethguard-cancel-'))
copy = path / 'write_sync_test.go'
copy.write_text(text.replace(old, new))
overlay = path / 'overlay.json'
overlay.write_text(json.dumps({'Replace': {str(source): str(copy)}}))
print(overlay)
PY
# 将输出路径替换为下列 OVERLAY：此命令应失败在 unexpected canceled raw evidence。
go test -race -overlay OVERLAY ./internal/verification/integration \
  -run '^TestSyncWriteCancellationEvidenceOrder$/dependency-completed-before-cancel=true$' \
  -count=1 -cpu=1 -timeout=15s
```

## 新增长期性质

| 场景 | 可重放规模与关键断言 |
|---|---|
| head reconnect/TTL/reorg | 12 个窗口，528h 虚拟时间、37 次 FIFO 交付；旧 generation 无法提交且 Release 一次；慢消费仍保留往返 reorg；历史节点/预算平台；每代 Unsubscribe 一次；Close 后不重启、不交付，预算归零。保留峰值 26,473 bytes。 |
| logs timeout/retry/Close | 8 个窗口、744h 虚拟时间；timeout 与 retry 的前1ns/到点边界；超时 slot 回收、成功与超时审计归属、历史 proof 平台；末尾请求忽略取消延迟退出，Close 必须等待，迟到成功不得交付，双方预算归零。保留峰值 18,504 bytes。 |
| receipt 总期限 | nil/zero 默认20s、显式期限、较早 parent；广播可占用一小时虚拟时间但不消耗 receipt 预算；保留 NotFound 轮次，超时错误不混入历史业务结论。 |
| 真实 WSS owner | owned/coder 各完成4次真实 TCP 切断/恢复；同 socket unary 不触发重拨；慢消费者真实积压2条通知并因 backpressure 终止，不影响 owner/unary；关闭后的未释放通知、字节、在途请求均为0。逐轮 GC 指标是观测，不设环境敏感的固定 heap/goroutine 门槛。 |

真实 WSS 短验收主体 1.11s，包含 race 收尾 2.133s。连接期间两个后端各13个 goroutine；关闭后4个；堆观测详见测试输出的 `backend_soak.resources`。此短跑证明事件与释放合同，不代表已运行两小时或外部 provider 长跑。

## 定向复跑

```sh
# 受控裁决与期限；失败输出包含子测试即事件顺序。
go test -race -json ./internal/verification/integration \
  -run '^(TestSyncWriteCancellationEvidenceOrder|TestSyncWriteVirtualReceiptDeadline|TestSyncWriteRootEvidenceWithoutCapture)$' \
  -count=2 -cpu=1,4 -timeout=40s

# 放大长期边界；无随机事件，固定窗口编号直接复现。
go test -race ./internal/subscription \
  -run '^(TestHeadRepeatedReconnectWindowsKeepFIFOAndReleaseHistory|TestLogsRepeatedTimeoutRetryWindowsAndInFlightCloseReleaseHistory)$' \
  -count=10 -cpu=1,2,4,8 -timeout=30s

# 本机真实连接短跑与显式长期；不需要外部 provider。
ETHGUARD_WSS_SOAK_LOCAL=1 ETHGUARD_WSS_OWNER_SOAK_ROUNDS=4 \
  go test -race ./internal/transport/wss/adapters/coder \
  -run '^TestBackendOwnerSoakLocal$' -count=1 -v
ETHGUARD_WSS_SOAK_LOCAL=1 ETHGUARD_WSS_OWNER_SOAK_ROUNDS=1000 \
  go test -race ./internal/transport/wss/adapters/coder \
  -run '^TestBackendOwnerSoakLocal$' -count=1 -timeout=2h -v

# 全仓：包含所有官方向量及 fuzz 种子，无 -skip、无 -fuzz。
ETHGUARD_REQUIRE_COMPLETE=1 go test -race -json -count=1 -p=2 ./... > race.json
jq -s '[.[] | select((.Action=="pass" or .Action=="fail") and .Test==null)] | sort_by(-.Elapsed)' race.json
```

## 已实测的定向 CPU 对照

| 用例 | 前测 race 秒 | 后测 race 秒 |
|---|---:|---:|
| TestGeneratedConstructorsMatchEffectiveSchemas | 1.45 | 0.02 |
| TestTransactionQueryGeneratedPendingContext | 2.24 | 0.33 |
| migration 首次承担 corpus 构建 | 1.92 | 1.91 |

同 Go/架构的定向运行；首次 corpus 构建没有消失，只是不再重复。小日志采样的 official 父测试前测3.88s，logs parity 0.06s；CPU profile 中 ReadVectors/ParseVector 0.77 CPU-s、executionapi.Read 0.72 CPU-s。21MB no-topics 的 original-source 前测5.31s；定向 QA 为秒级排除了该最大向量，但代码未 skip，最终全仓命令必须包含它。

ethapi 最后定向 race QA 11.591s：728 子测试，包括184个 original-source 与184个 roundtrip、22个 protected parity 向量、95个 simulate 请求及缓存可变 bytes 隔离回归。subscription 最后定向 race QA `-count=2 -cpu=1,4` 为3.380s，覆盖新增长窗口及原所有权 guards。

## 同条件墙钟等待微对照

将 `2e0763bfca` 的 `newhead_integration_test.go` 与 `logs_subscription_test.go` 放入临时 overlay；生产代码相同。前后均使用 Go 1.26.11/linux/amd64、`-race -count=5 -cpu=1,4`，每例10次。构建缓存与临时目录使用 `/tmp`。

| 原有用例 | 前测累计 / 中位数 | 后测累计 / 中位数 |
|---|---:|---:|
| TestHeadAuditClockExpiresOldestFactWithUnreadQueue | 0.61s / 0.06s | 0.11s / 0.01s |
| TestLogsStreamTerminalVisibleBeforeHungSupplierJoin | 0.50s / 0.05s | 0.14s / 0.01s |
| 两例累计 | 1.11s | 0.25s |
| 定向包 elapsed（含 race 收尾） | 2.198s | 1.385s |
| 含构建的 invocation wall | 10.827s | 22.277s |

用例累计约减少77.5%；含构建的墙钟时间没有改善，不能据此宣称总反馈同幅提速。Head 保留 FIFO 版本、ErrAuditTimeout 和 ReasonGateExpired；新增50ms−1ns/50ms两侧检查。Logs 保留完整 head audit、两条 ContentRequestUnfinished、终止先于 supplier join、Close 双预算归零；新增30ms−1ns/30ms两侧检查。

## 验收状态与资源安排

用户要求等待 CPU 空闲窗口后再做剩余总验收。已停止未完成的全仓 race，不再启动编译/测试；不能把部分包结果当作全仓通过。以下结果仅记录已完成命令。

| 检查 | 已观测结果 |
|---|---|
| integration 取消顺序、虚拟总期限、原 root evidence | `-race -count=2 -cpu=1,4`，14.374s，通过；默认期限跨200个轮询间隔，保留 NotFound 历史。 |
| 关键取消/生命周期重复 | integration 与 subscription 的三个关键用例，`-race -count=5 -cpu=1,2,4,8`，各20次；包分别4.413s/7.777s，通过。 |
| gofmt（全部修改 Go 文件）、go mod tidy -diff | 通过。 |
| ethapi 完整包 race（无 -skip） | 中止前已完整通过，98.145s；包括21MB no-topics及全部官方向量。历史约233s不是同机独立空闲对照，不计算严格包加速比。 |
| go vet ./...、go build ./... | 通过。 |
| go test -tags anvil -run '^$' ./... | 通过；仅编译，没有启动真实链。 |
| wire 类型及审计生成新鲜度 | 两项逐字节一致，通过。 |
| protocolgen --check / unittest | 默认 python3 为3.12.3，生成器要求3.11.x，因此拒绝；30项已运行，2个 setUpClass 错误。没有更改生成器门禁来绕过版本约束。 |
| govulncheck v1.9.0 | 0个可达漏洞；8个仅 required module 公告。 |
| 全仓 lint | 既有报告记录40项失败；本轮未为确认既有失败重跑，也未修改无关告警。不能声称完整发布门禁全绿。 |
| 全仓 race、完整包前后计时、验证专项 gate、1000轮真实长跑 | 尚未完成验收；全仓 race 按用户资源安排主动中止，等待空闲窗口。 |

中止时已完成28个有测试包，均为 pass；subscription 与 integration 尚无完整包结论，因此不输出它们的“改造后包耗时”。没有本轮任务启动的 Go、compile、link 或测试进程遗留。完整包 JSON 与定向 JSON 保存在 `/tmp/ethguard-time-audit/`，原始审计数据不混入源码。

构建层曾阻塞于 `/data/devtools` FUSE 上的 Go cache `open/stat`，SIGQUIT 栈指向 `cmd/go/internal/cache`；改用 `GOCACHE=/tmp/ethguard-go-cache GOTMPDIR=/tmp/ethguard-go-tmp` 后定向命令完成。原全仓慢基线、构建等待、实际测试 elapsed 必须分开解释。

空闲窗口建议串行执行，避免与其他项目争抢 CPU：

```sh
export GOCACHE=/tmp/ethguard-go-cache GOTMPDIR=/tmp/ethguard-go-tmp
ETHGUARD_REQUIRE_COMPLETE=1 go test -race -json -count=1 -p=1 ./... > race.json
go test ./internal/verification/integration -run '^TestVerification' -race -count=2 -shuffle=on
# 使用已安装且满足仓库要求的 Python 3.11，不要绕过版本检查。
python3.11 internal/protocolgen/generate.py --check
python3.11 -m unittest discover -s internal/protocolgen -p 'test_*.py'
# 真实1000轮长跑命令见上；外部 provider 与 Windows named pipe另排环境。
```

`-p=1` 是资源友好的建议命令，不与历史 `-p=2` 包耗时混作严格对照。所有代码变更在最后修改后均有定向 race 结果；延期的是总验收，不是未检查的代码交付。
