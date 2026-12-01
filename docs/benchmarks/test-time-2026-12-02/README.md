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
| 真实 WSS owner | owned/coder 各完成1000次真实 TCP 切断/恢复，同一 pool/Source/owner 贯穿全部窗口；首尾验证慢消费隔离，中间逐轮确认 head 后切断真实 socket；pending 业务不重播、same-socket unary 不触发重拨；关闭后的未释放通知、字节、在途请求均为0。默认3轮及显式4轮仍逐轮覆盖 pending 与慢消费。 |

千轮主体 owned 12.00s、coder 12.29s，包 race elapsed 25.349s；每后端1001次连接、1002次head、1000个自然终止。因重订阅可先命中旧socket，观测到2000次订阅尝试及最终epoch=2000；断言恢复的是下一物理连接，而非错误要求epoch连续。连接期间资源采样均为13个goroutine，关闭后4个。GC后堆包含增长中的dial/terminal证据，不能据此声称heap平台或无泄漏；精确资源断言使用通知所有权及inflight计数。此结果不替代两小时或外部provider长跑。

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

## 代表性 fixture 的重复计算

保留每块240笔交易、720条logs、原链与fork各20块及全部重组/并发/预算断言。复用各分支已签名payload及其共识承诺；各块仍生成独立header、交易对象、receipt/log maps和位置字段。新增变异与并发消费者断言，防止跨块共享可变对象。签名次数从42×240降为2×240。

缩小microbench为1块、12笔交易、36条logs，race、300ms；只比较fixture构造，不冒充完整订阅性能：

| 构造路径 | ms/op | B/op | allocs/op |
|---|---:|---:|---:|
| 修改前 | 9.061 | 552111 | 4807 |
| 修改后，包含template构造 | 7.758 | 493536 | 4177 |
| 修改后，复用template | 5.847 | 362822 | 3083 |

复用路径microbench降低约35.5%。最后一次完整代表性测试通过：logs 145.84s、receipts 163.66s、父测试315.27s、包316.339s。该运行与其他验收并行，首次全仓同例264.92s；完整用例没有观测到提速，不能将microbench收益外推。主要开销仍是每轮真实内容验证，虚拟时钟不会消除CPU运算。fixture内容及所有权定向race 6.049s通过；最后调用者补集13.134s通过。

```sh
go test -race ./internal/subscription \
  -run '^TestDefaultsRepresentativeContinuousAndTwentyBlockReorg$' \
  -count=1 -timeout=8m
go test -race ./internal/subscription \
  -skip '^TestDefaultsRepresentativeContinuousAndTwentyBlockReorg$' \
  -count=1 -timeout=30s
```

两段覆盖整个subscription包，但分别含race收尾，不能相加后声称一次完整包elapsed。完整包复跑不要使用本轮首次全仓的5m总期限；此CPU-heavy用例自身即可超过5m。

## 最终验收结果与限制

恢复 CPU 空闲窗口后执行：

```sh
export GOCACHE=/tmp/ethguard-go-cache GOTMPDIR=/tmp/ethguard-go-tmp
ETHGUARD_REQUIRE_COMPLETE=1 go test -race -json -count=1 -p=1 -timeout=5m ./... > full-race-final.json
```

该次完整调用退出1：63包pass、14包无测试/skip、1包失败，invocation wall 825s。subscription 在总期限300s处超时；不是全仓通过。其最慢代表性测试已完成264.92s，随后卡在 `TestContentCloseJoinsInFlightTransferAndPreservesCauseOnly` 的 `synctest.Wait`：Close等待的mutex不是durable blocking，Wait无法建立静止点。

修复只改测试事件顺序：在Close取消切点释放目的预算预留；Close返回后先断言双方预算归零，再独立join Next，不用真实负等待，也不在mutex等待期间调用Wait。`-race -count=20 -cpu=1,2,4,8`，80次、1.084s通过。用临时overlay移除生产Close的transfer join，两种分支在0.017s内稳定失败，残留source预算分别436/100 bytes；生产实现未改。

| 检查 | 已观测结果 |
|---|---|
| ethapi完整包race，无-skip | 74.742s；official父测试50.21s，logs protected parity 17.97s；包含21MB no-topics及全部官方向量。 |
| integration完整包race | 81.409s；取消两种顺序0.21s，原root evidence 0.15s，虚拟receipt总期限2.52s。 |
| subscription修复后分段全覆盖 | 完整规模代表性测试父项315.27s、定向包316.339s；其余调用者补集13.134s通过。不是一次完整包elapsed，未缩减240tx/720logs/20-block reorg规模。 |
| 验证专项 | `ETHGUARD_REQUIRE_COMPLETE=1 go test -race ./internal/verification/integration -run '^TestVerification' -count=2 -shuffle=on -timeout=2m`，95.909s通过；shuffle种子1796144790884624346。 |
| 关键取消/生命周期重复 | 已完成`-race -count=5 -cpu=1,2,4,8`，每例20次；integration/subscription包分别4.413s/7.777s。 |
| 真实WSS千轮 | 同一Source/owner，owned/coder各1000次cut；包25.349s通过；另4轮原密集故障模式和32轮受控模式均通过。 |
| 增量lint，最后代码汇合后 | golangci-lint 2.15.0，默认及anvil各0 issues；`--new-from-rev=2e0763bfca --concurrency 1`，保留原规则与tests。这是增量诊断，不是全仓既有告警清零。 |
| 协议生成新鲜度 | Python 3.11.18，11 roots / 6 signing expressions / 2 sidecar layouts，检查通过。 |
| Python协议单测 | 首次78项中77通过；1项因PATH的Go1.25.3与`GOTOOLCHAIN=local`拒绝模块Go1.26.11。将实际Go1.26.11 bin置于PATH后，仅重跑该失败项，1.933s通过。未绕过版本门禁。 |
| 既有已完成门禁 | gofmt、go mod tidy -diff、go vet、go build、anvil仅编译、wire类型及审计生成逐字节一致；govulncheck v1.9.0为0可达漏洞、8个仅required-module公告。 |
| 已知限制 | 既有全仓lint有40项失败，不重复确认、不修无关告警；未启动真实Anvil链、外部provider或Windows named pipe。 |

历史重点包约462s/233s/108s与上述执行的并发参数/环境不同，不能计算严格包加速比。相同Go/架构和同命令的定向前后对照见前两节。全仓race已执行过一次，失败根因修复后只补跑受影响用例和调用者；没有再消耗一次全仓调用，也不声称最终树有一次单命令全仓全绿记录。

32轮旧真实夹具曾在40s外部期限处失败：每轮故意失败的unary会使生产adaptive pace反复乘1.5，成功频度不足以回落。长期模式不改生产限流，而将中间故障改为已交付head后的物理TCP切断；首尾保留业务与慢消费窗口。默认/4轮密集模式不变；报告明确区分故障密度，千轮不等于千次pending业务故障。

完整JSON、stderr及故障注入证据保留于 `/tmp/ethguard-time-audit/`：`full-race-final.json`、`defaults-representative-final.json`、`subscription-fixture-callers-final.json`、`verification-gate-final.json`、`wss-soak-1000.json`、`close-join-mutation.txt`。构建使用 `/tmp` 缓存，避免项目所在FUSE构建缓存open/stat阻塞；构建等待与测试elapsed分开解释。

复跑时协议单测必须让PATH中的 `go` 本身为模块所需版本；只依赖自动toolchain切换不足以满足单测里的 `GOTOOLCHAIN=local`。千轮本机命令见“定向复跑”；真实外部provider与Windows合同仍由对应环境执行。

