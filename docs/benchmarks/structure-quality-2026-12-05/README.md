# 核心包职责整理与质量复核

2026-12-05。基线 `cd173ee2`，本轮只调整五个核心包的文件职责、修正过时导航及增强具体复制隔离断言；不改变包边界、公开签名、资源公式或生命周期。

## 结构结果

| 包 | 生产文件数（前→后，含doc） | 形成的阅读入口 |
| --- | --- | --- |
| internal/runtime | 30→22 | 装配、策略/金额、账本/租约/常驻、调用凭证、观察、订阅/适配、交易会话 |
| internal/rpccall/adjudication | 31→18 | 请求扫描/编码、执行计划/参考、调用上下文、裁决算法、字段聚合/扩展 |
| internal/subscription | 24→20 | 局部预算、能力合同、资源轮次、流生命周期、来源/恢复、普通与受控内容拉取 |
| rpc | 20→10 | 请求/参考、响应/来源、决策/写入、证据、错误、纯值；Clone随类型 |
| internal/rpcschema/codec | 12→4 | hex、decimal、JSON与包说明 |

共117→74个生产文件。数量只是结果，完整算法与有独立职责的小文件保留。当前职责导航统一在 [代码库拓扑](../../design/codebase-topology.md)，不另建平行架构合同。

## 行为保护与质量复核

先核对14项关键不变量的实际断言，再按两个批次移动声明；执行者互相只读审查，并由主控独立核对。证据覆盖entry前置、取消与授予竞争、重复释放、Close不代退、固定B/E保留、observe不授能力、连接旧代次实际退休、队列先取后退、交付关闭屏障、D回调范围、Sync轮次、资源拒绝与业务事实、溢出及双工部分失败回滚。

五包共1,226个生产顶层声明，按Go词法token忽略注释/空白/import后形成多重集合，与基线完全一致；包级导入集合一致。文件计数以完成R4–R9的实际基线为准，旧结构调查中的runtime/subscription数量不再适用。原const/var分组保留，未发现init/build/embed/generate指令或有外部副作用的初始化受文件顺序影响。该核对证明声明内容未改变，不能单独替代生命周期测试或作为整个实现无缺陷的证明。

前置核查未发现阻塞机械整理的缺口，未增加重复生命周期测试。交叉审查随后确认一个具体测试弱点：Decision.Clone嵌套extension/residual/conflict的Value原测试只替换切片，无法直接验证底层字节隔离；本轮改为原位修改字节，保留全部现有断言。生产Clone实现原本正确。故障注入验证单独归档，不改变生产源码：正确实现配增强测试1次PASS；三个独立字节共享故障配旧测试均PASS（漏检），配增强测试均按预期FAIL且命中对应断言。7个实验符合预期，不能把这些预期失败混成产品失败。

## 验收记录

首批普通验证仅失败在Status枚举检查仍读取旧types.go；改为读取类型现归属decision.go后通过，枚举集合与String约束不变。原失败记录保留。其余首批受影响包普通通过，rpc/codec/runtime race通过。第二批裁决/订阅及其消费者普通通过，裁决/订阅整包race通过。实际应用三行Clone增强后，rpc整包race也通过。最终门禁及独立进程测量均通过，详见下表。

日志和输入manifest均写仓库外；Go命令串行，每轮前后核验输入身份。历史R9c报告和原始失败证据不改写。

## 保留边界

本轮属于结构整理和具体测试增强，未宣称全实现正确性证明、生产峰值硬界或完整生产标定。零值观察与正值准入保持；动态owner退休后固定B/E仍可保留。六流×三源同步突发entry拒绝仍是既有真实边界，按流慢消费成功不能替代任意突发保证。准入只约束库内受控工作集；调用方输入、自定义回调自身分配、交付后持有和额外Clone不归同一配额，退款不等于GC或RSS立即下降。Sync进程峰值、真实Windows pipe/live provider/Anvil、长fuzz、生产系数与正式发布仍独立。

## 冻结输入与本地提交

- `c592d130`：runtime、rpc、codec 按职责归并；Status 测试读取路径同步。
- `cc95963b`：adjudication、subscription 按职责归并；删除空 import 块。
- `ff4716b1`：三处嵌套字节复制隔离断言增强。

最终验收运行于 `ff4716b1907d7c235c3755f94af5c8940c14295e` 上的冻结工作区，含当时已更新但未提交的导航文档。主控 `path + NUL + raw + NUL` 指纹为 `4f96159866a6e7ecac2989a49a246e02c83a538a95495a46cfacfeee4e83e195`，共 1833 份 tracked/nonignored 输入；repo.bundle 排除。每个门禁开始及结束均核对一致。测试期间整个仓库冻结，含 ignored docs/tmp；日志全部写仓库外。

验收结束后仅完成文档、导航和证据归档；最终报告提交不能冒充运行时原始指纹。两份输入清单算法不同：主控使用原始字节聚合，测量 runner 对逐文件 SHA256 的排序 JSON 求摘要。Go、测试、fixture、模块、脚本在最终验收后保持原字节，由归档校验记录另行确认。

## 本轮最终门禁

Linux/amd64，Go 1.26.11、Python 3.11.18、golangci-lint 2.15.0。Go 命令串行，GOMAXPROCS=2、GOGC=100、GOMEMLIMIT=off、GOWORK=off、主控门禁 GOFLAGS=-p=1；全仓普通与两轮race使用 -parallel=1 -count=1，Verification 单独 -count=2 -shuffle=on。Anvil只编译，不执行用例。独立测量 runner 显式清空 GOFLAGS，并在编译命令中指定 -p=1，进程仍逐一运行。完整命令、环境、耗时和逐轮日志保存在 acceptance-summary.json / acceptance-evidence.tar.xz。

| 门禁 | 结果 | 耗时 |
| --- | --- | ---: |
| 默认/anvil lint | 0 issues | 75.277s |
| 全仓普通 | 通过 | 269.139s |
| 全仓 race，包内 coverage | 75.5% statements | 851.641s |
| 全仓 race，跨包 coverage | 84.0% statements | 1071.925s |
| Verification race ×2，shuffled | 通过 | 103.696s |
| 全仓 vet | 通过 | 6.727s |
| 全仓 build | 通过 | 11.086s |
| Anvil compile-only | 通过，未启动链 | 23.811s |
| 格式/模块/生成/Python/shell | 通过 | 65.039s |
| native 依赖与独立 geth oracle | 通过 | 0.415s |
| Windows amd64 交叉 build/vet | 通过，未执行真实 pipe | 27.819s |
| 15 场景 / 18 独立进程 | 全部通过 | 93.648s |

普通：65 个实际测试包，12,834 个测试/子测试通过事件，6 skip，0 fail。

包内 coverage race：65 个实际测试包，12,834 个测试/子测试通过事件，6 skip，0 fail。

跨包 coverage race：65 个实际测试包，12,834 个测试/子测试通过事件，6 skip，0 fail。

Verification：551 个唯一测试/子测试，共 1102 个通过事件；重复次数分布见 JSON。父/子测试事件不是独立用例数，coverage 也不是所有权正确性的证明。

三轮全仓的六个 skip 为显式 runner 的 TestMemoryMeasurement、四个未配置的 live provider 测试、native owned connect-proxy 不支持分支。独立测量在下文已执行；其余运行环境不在本轮验收范围。发布候选检查已在三轮全仓中实际执行，没有缺 jq 跳过。本轮未重新宣称漏洞扫描或发布配置验收，依赖版本未变化，历史结果仍见 R9c 报告。

## 独立进程复验

15 场景、18 独立进程全部通过，共 241 次记录操作：187 success、8 conflict、35 resource-rejection、8 canceled、3 other-error。冲突、拒绝、取消和其他错误分别满足场景预期，不计为成功。

| 场景 | 进程数 | HeapAlloc 峰 MiB | RSS 峰 MiB | 操作 p95 ms |
| --- | ---: | ---: | ---: | ---: |
| `block-native-n1-k1-observe-same` | 2 | 86.03–86.91 | 117.82–119.23 | 1457.49–1522.25 |
| `block-adapter-n3-k1-enforce-same` | 1 | 150.12 | 194.36 | 3167.20 |
| `block-native-n3-k2-enforce-distinct` | 1 | 246.63 | 292.31 | 4015.28 |
| `block-adapter-n5-k2-observe-distinct` | 1 | 333.37 | 414.45 | 6684.98 |
| `subscriptions-n3-observe` | 1 | 7.44 | 30.03 | 0.04 |
| `subscriptions-n3-enforce` | 2 | 6.74–6.80 | 29.50–29.57 | 0.09–0.15 |
| `http-n1-k4-observe-slow` | 1 | 2.64 | 25.17 | 262.01 |
| `http-n3-k24-enforce-admission` | 2 | 3.05–3.07 | 25.20–25.28 | 117.60–118.05 |
| `http-n5-k1-enforce-slow` | 1 | 2.90 | 25.12 | 121.44 |
| `http-n5-k12-observe-cancel` | 1 | 3.55 | 25.06 | 304.19 |
| `ws-n1-observe-fragmented` | 1 | 6.84 | 27.77 | 27.35 |
| `ws-n1-enforce-fragmented` | 1 | 6.65 | 27.16 | 28.70 |
| `ws-n1-observe-long-error` | 1 | 5.68 | 26.89 | 52.01 |
| `ws-n1-enforce-long-error` | 1 | 4.91 | 25.41 | 20.88 |
| `ws-n1-observe-long-path` | 1 | 3.33 | 24.90 | 20.95 |

MiB=2^20 bytes。峰值包含同进程 fixture、服务端、消费者和采样器，不是 Client 独占成本；2ms 目标采样可能漏掉短峰。少量操作的 p95 只作描述，订阅消费暂停不含在已就绪 Next 的耗时中，不能当端到端延迟。完整 heap/inuse/RSS、B/E/A/R、参数、业务分类、时间线和输入 hash 在 measurement-summary.json、measurement-inputs.json 与 measurements.tar.gz。

本轮继续采用同一组有限场景及公开零观察/正值准入合同。订阅是逐流三源通知、最终六流同时待消费；R9c 的六流×三源同步突发 entry 拒绝仍是已知真实边界，不因本次通过而消失。准入压力允许预期的 entry 拒绝；动态持有者真正退休后固定 B/E 保留。名义预留不是物理堆/RSS硬界，多数成功场景的 64GiB 名义额度也不是产品建议。场景定义和先前失败的上下文见 [R9c 报告](../memory-budget-2026-12-04/README.md)。

可从仓库根复现测量（输出目录须为空，Go 命令与其他测试串行）：

```bash
GOTMPDIR=/tmp/ethguard-go-tmp GOCACHE=/tmp/ethguard-go-cache \
  python3 -B scripts/memory-budget-measure.py --output /tmp/ethguard-structure-fresh-run
```

## 证据文件

- acceptance-summary.json：逐门禁命令/环境/结果、事件计数、声明等价和 Clone 反例摘要。
- acceptance-evidence.tar.xz：原始日志/coverage、各批输入清单、声明映射/检查源程序、关键行为矩阵与交叉审查；保留首批旧路径失败和三次预期故障失败。原始审查文字保留当时的状态与行号，最终结论以本报告及摘要为准。
- measurement-summary.json、measurement-inputs.json、measurements.tar.gz：本轮全部原始场景，不含测试二进制；二进制 hash 保留。
- post-verification-docs.json：最终验收后仅文档/证据变更及 Go/测试/fixture/module/scripts 输入不变的核对。
- SHA256SUMS：独立产物校验摘要。
