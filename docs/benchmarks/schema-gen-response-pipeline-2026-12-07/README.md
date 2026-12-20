# 生成式响应流水线：完整 Block 试点验收

2026-12-07。完整 Block 准入试点及定向验收完成。已删除全块 `ProjectBlock → ethapi.NewBlock → MarshalNoEscape` 准入链、整批公开交易模型和正文移交的重复复制。**两类约 5 MiB 官方正文的单源、完整调用及调用重叠均观察到累计分配与 HeapAlloc 采样改善；不构成全部场景、生产峰值、RSS 上界或预算系数证明。** 大未知字段场景并无一致改善，故本轮不扩围、不修改额度系数。

业务权威仍是 [响应聚合合同](../../design/response-aggregation.md)、[生成指南](../../maintenance/wire-codegen.md)和[内存保护合同](../../design/client-memory-budget.md)。完整设计、职责表、开发依赖图与下一阶段条件在 `docs/tmp/schema-gen-response-pipeline-proposal.md`；该阶段路径默认忽略，本次 Git 保存另将其完整快照收录到 `measurements.tar.gz` 的 `design/schema-gen-response-pipeline-proposal.md`，便于无会话上下文时取回。

## 实现边界

- `response.CanonicalBlock` 从安全借用 Value 完整检查具体官方形态，按同源字段顺序与表示 policy 写出独占规范字节。精确 pattern 的无转义标量检查不物化大字符串；转义及非匹配 pattern 继续使用原语义。
- 新增同 IR 生成的 `internal/rpcschema/typedresponse/block.gen.go`：从安全子 Value 直接构造单笔 BlockTransaction，复用 typed emitter、reader、selector 和 keepStrings 规则，不生成逐笔中间 JSON、不重开公开 raw 构造器。
- Block owner 保持原检查阶段与失败归因，逐笔完成协议检查后仅收集 signed RLP 供交易 trie 使用；小型 header/body 输入、必要的 consensus backing 和叔块依赖仍保留。
- consuming 移交清空 FullBlock 原持有字段；CanonicalResult owned 入口省去复制，但**保留 `json.Valid`**。裸 RawMessage 的 owned 属性不是安全凭证。公开 getter、最终 typed/geth 交付及修改隔离不变。
- 安全借用视图、已验证官方形态、独占所有权分开证明。公开 raw constructor 保留完整安全门；Header 派生文档和最终 DecodeBlockAdmitted 的既有安全入口未一并删除，不宣称整条链单遍。
- 五份生成资产接入同次生成、audit、CI、release 和隔离 specsync：types、audit、两份 response Go 文件、typedresponse/block.gen.go。底层 response 不反向依赖 ethapi。
- CandidateTable 身份、请求绑定、协议承诺、早停、Extensions 原值与最终来源资格不变。其他对象 owner、独立 Encode、订阅及预算系数未迁移。

## 定向验收

实际工具链 Go 1.26.11，Linux amd64。以下为本轮最终成功检查，不借用上一轮全仓结果：

| 范围 | 实际命令／结果 |
| --- | --- |
| 运行时与直接消费者 | `go test -p 2 ./internal/rpcschema/typedresponse ./internal/rpcschema/codec ./internal/rpcschema/response ./internal/ethobject/block ./internal/rpccall/adjudication ./internal/rpccall/methods ./internal/client/values -count=1 -timeout=90s`，七包通过 |
| 公共模型及编译源调用方 | ethapi、internal/rpcschema 两包全包测试通过；最终生成器全包另行通过，不以选定新测试代替既有生成回归 |
| 生成行为 | `go test ./internal/rpcschema/gen -count=1 -timeout=90s`，最终全包通过；包括新规范写出／输出边界／typed bridge，以及原有约束变异与新增 patterned scalar／array／nullable 根值用例 |
| 隔离候选 | `go test ./internal/rpcschema/sync -run '^TestOfflineFixtureGeneratesAndCompilesIsolatedVersion$' -count=1 -timeout=90s`，通过 |
| 静态检查 | 对 codec、response、typedresponse、gen、sync、block、adjudication、methods、values 九包执行 `go vet`，通过 |
| 五资产新鲜度 | 同生成器输出至仓外临时目录，types、audit、readers、results、typedresponse 五份逐字节 `cmp` 通过 |
| 局部 race | block、adjudication、methods、typedresponse 四包，以 `Test(FullBlock\|CanonicalResult\|CandidateTable\|BlockAdmission\|FullBlockOwnedRoute\|ReadBlockTransaction)` 选取所有权与调用用例，`-race -count=1` 通过 |
| 最后测量 fixture 调整 | 基线／当前分别重新编译，`TestPipelineMeasurementFixturesQuick` 两形状均通过；最终 dense 实际大小偏差小于 5%，正式处理与输出核对均通过 |
| 格式与集成语法 | 相关包 Go 文件 `gofmt -l` 无输出；`bash -n scripts/release_check.sh` 和 CI YAML 解析通过 |

覆盖包括五类交易、递归 unknown、精确数字／转义／近似 pattern、keepStrings、数组与 union 语义、借用隔离、错误阶段优先级、owned 的非法输入与修改隔离；通用 schema 的 typed validator 与私有 pattern helper 保持声明及引用闭合，含嵌套字段和独立值根。Canonical 在计量完成且分配正文前检查最终 MaxBodyBytes，覆盖 Unicode／非法 UTF-8 规范写出增长及最终边界；输入安全事实不替代输出字节界。最终通用生成修复后再次生成，并与测量时五份 pin 资产逐字节比较一致；该修复不改变已测运行时代码。

本轮未执行全仓测试／全仓 race、live provider、生产 L2、Anvil 实跑、真实 Windows 或长 fuzz；不能将定向门禁写成这些环境通过。

## 测量方法与身份

基线来自开始本轮时的实际工作树临时快照，不是用 HEAD 替代用户已有修改。两侧使用相同的三份 measurement 源文件，独立编译、独立进程，串行测量。归档保存源码与二进制身份摘要；scoped-source 清单只覆盖列明的相关包和模块文件，不冒充全仓指纹，也不包含完整基线源码或二进制。

固定 `GOMAXPROCS=2`、`GOGC=100`、`GOMEMLIMIT=off`、`MaxMemoryBytes=0`。fixture、签名、oracle、provider 子进程准备及一次预热排除在测量窗口之外；输出编码与摘要核对在窗口结束后。返回结果持有至核对结束，未在窗口中强制 GC。CPU 只计客户端进程，包含本进程采样开销，不计 provider 子进程。public 测量到实际退休，保留名义额度、在途计数及 provider barrier 记录；capture/audit 关闭，无订阅队列。

最终载荷：

| 形状 | 交易数 | raw 字节 | canonical 字节 |
| --- | ---: | ---: | ---: |
| 大 calldata | 4 | 5,242,522 | 5,242,487 |
| 高密度小交易 | 8,837 | 5,240,101 | 5,240,066 |

均为签名合成载荷，不是主网捕获或执行有效性证明。异值候选通过官方 size 字段制造不同完整候选，不改协议承诺。大 unknown 实验另用小官方正文和约 5 MiB 原始未知值，不充当高密度官方正文。

先完成 64 KiB 缩小输入，再对每个最终完整场景各测一次。初始 dense 估算只产生 3.70 MiB／6,551 笔交易，已隔离为初始规模实验；修正为约 5 MiB 后单独重编两侧并测量。calldata 生成不变，未重跑其既有正式样本取优。归档保留两批测量源码、所有 74 个成功进程记录；最终摘要选择 27 对／54 个进程，其中 17 对完整规模、10 对缩小输入，旧 dense 的 10 对不混入最终统计。

所有最终配对的输入摘要、header 摘要、canonical 身份／长度、结果成败及冲突／资源错误数一致；public 退出后在途工作、roots、局部活动、entries 与 waiters 均清零。Extensions 的原 token 摘要与来源资格由各进程自检。代表源及完成源数允许按既有早停改变，**不要求两版本来源完成数量一致**。

## 完整规模结果

每格为“基线 → 当前”。分配、HeapAlloc 和 GC live 单位 MiB；CPU 为本进程 user+system 毫秒。**分配是整个测量区间累计值，overlap 区间包含两个调用，不是单次 B/op。** “完成源”按每个调用列出；未完成来源仍可能产生在途工作，所以不能据此机械归一化为等量单源性能。

| 形状 | 路线 | 完成源 | 累计分配 | HeapAlloc 采样最大 | GC live 采样最大 | CPU ms |
| --- | --- | --- | ---: | ---: | ---: | ---: |
| calldata | source/1 | 单源 | 73.63 → 18.39 | 52.41 → 21.10 | 29.15 → 13.50 | 272.5 → 135.3 |
| calldata | public/1 | 1 → 1 | 115.15 → 49.90 | 65.23 → 26.40 | 32.98 → 13.60 | 440.6 → 319.1 |
| calldata | public/3 | 3 → 2 | 299.19 → 111.32 | 77.88 → 63.76 | 39.28 → 34.52 | 1130.4 → 572.6 |
| calldata | 异值 public/3 | 3 → 3 | 290.44 → 125.12 | 97.85 → 48.05 | 51.16 → 24.52 | 1095.5 → 750.9 |
| calldata | overlap/public/3 | 2,2 → 3,3 | 443.23 → 255.84 | 151.91 → 86.35 | 78.09 → 48.70 | 1558.0 → 1471.8 |
| calldata | overlap 异值 public/3 | 3,3 → 3,3 | 555.89 → 245.67 | 175.72 → 108.08 | 88.72 → 58.56 | 2039.2 → 1382.3 |
| dense | source/1 | 单源 | 132.81 → 69.92 | 62.16 → 21.69 | 32.28 → 11.46 | 535.9 → 359.3 |
| dense | public/1 | 1 → 1 | 197.61 → 124.63 | 62.26 → 22.21 | 32.37 → 11.58 | 826.2 → 637.4 |
| dense | public/3 | 2 → 3 | 391.21 → 321.32 | 85.63 → 41.58 | 43.35 → 21.69 | 1538.2 → 1666.9 |
| dense | 异值 public/3 | 3 → 3 | 518.68 → 298.83 | 85.61 → 41.66 | 43.46 → 21.70 | 2110.8 → 1545.4 |
| dense | overlap/public/3 | 3,2 → 2,3 | 922.72 → 558.32 | 158.33 → 90.48 | 86.28 → 47.08 | 3976.4 → 2753.4 |
| dense | overlap 异值 public/3 | 3,3 → 3,3 | 1023.03 → 587.21 | 158.69 → 90.16 | 88.93 → 50.60 | 3888.5 → 2915.0 |
| 大 unknown | source/1 | 单源 | 0.18 → 0.13 | 5.57 → 5.50 | 5.39 → 5.37 | 41.1 → 45.1 |
| 大 unknown | public/1 | 1 → 1 | 26.44 → 26.38 | 18.81 → 22.79 | 10.52 → 12.47 | 115.7 → 119.3 |
| 大 unknown | public/3 | 2 → 3 | 73.90 → 79.27 | 50.28 → 47.63 | 34.55 → 31.55 | 262.2 → 357.9 |
| calldata | 最终 typed 构造 | — | 5.08 → 5.09 | 10.46 → 10.45 | 5.38 → 10.37 | 42.8 → 45.7 |
| dense | 最终 typed 构造 | — | 22.39 → 22.39 | 14.31 → 14.27 | 7.51 → 7.64 | 104.9 → 103.9 |

读法与局限：

- 等量单源及 public/1 支持准入表示缩减的收益结论；实际 early-stop/public/3 保留真实调度，不能将完成源不同的百分比当成等量工作加速。dense/public/3 的 CPU 增长伴随完成源从 2 增至 3，不据这一条认定单源变慢。
- 两类官方正文的 overlap 观察到分配、HeapAlloc 与 GC live 采样同步下降；这支持保留当前 Block 切片，不证明其他 workload 也会下降。
- 大 unknown/public/1 分配几乎不变，HeapAlloc 与 GC live 采样上升；public/3 分配与 CPU 也上升但完成源不同。不能以少量官方正文分配减少宣称完整 External 生命周期改善。
- 最终 typed 构造并未优化，分配基本不变。GC live 是最近完成 GC 的 live 估计，受周期位置影响；例如 calldata typed 采样从 5.38 增至 10.37 MiB，不是发现新固定 backing，也不能和 HeapAlloc 峰值相加。
- HeapAlloc、HeapInuse、GC live、RSS 均为采样，不是精确峰值；单进程样本不提供置信区间。完整 RSS、暂停、allocs、实际来源关系及在途状态见 JSON，不能把名义工作集额度当成实测存活字节。

## 缓冲策略选择

同一生成 writer，三个缩小工作负载，各 100 次。正式生产只保留“先计量、精确分配”；估容策略只在测试中比较，没有运行时配置或双轨。

| 工作负载 | 策略 | ns/op | B/op | 输出容量 |
| --- | --- | ---: | ---: | ---: |
| 大 DATA | exact | 639,888 | 76,684 | 67,498 |
| 大 DATA | bounded-estimate-tighten | 433,395 | 157,532 | 90,112 |
| 密集小对象 | exact | 1,539,184 | 243,325 | 63,142 |
| 密集小对象 | bounded-estimate-tighten | 995,222 | 172,294 | 63,334 |
| 大 unknown／小 Core | exact | 367,743 | 2,304 | 1,319 |
| 大 unknown／小 Core | bounded-estimate-tighten | 263,953 | 67,488 | 1,319 |

估容减少遍历，在这些样本更快；但大 DATA 扩容和大 unknown 后紧缩带来额外 backing，后者最终容量相同仍累计分配更多。密集小对象确有相反分配权衡，不宣称 exact 在所有维度最优。本轮内存目标下保持可审核的精确容量，后续只凭真实 profile 决定是否重新选择，不用新增通用索引换取“单遍”。

## 可复核材料与复跑入口

- `measurement-summary.json`：最终 27 个配对，保留完整两侧记录。
- `measurements.tar.gz`：两批原始日志、三份 measurement 源码、缓冲微基准输出、最终检查日志、工具链环境、二进制与相关源码身份清单；不包含测试二进制、完整源码快照或第三方依赖。
- `SHA256SUMS`：上述两个资产的摘要。

在各自基线／当前源码树放入归档中同一批三份 measurement 测试文件后，使用同工具链分别编译；不要把新行为回归 `pipeline_test.go` 复制进旧基线。实例命令：

```sh
GOTOOLCHAIN=local go test -c -o /tmp/block-pipeline.test ./internal/ethobject/block
GOMAXPROCS=2 GOGC=100 GOMEMLIMIT=off \
  ETHGUARD_RESPONSE_MEASURE=1 ETHGUARD_RESPONSE_BYTES=5242880 \
  ETHGUARD_RESPONSE_SHAPE=dense ETHGUARD_RESPONSE_LAYER=public \
  ETHGUARD_RESPONSE_MEMBERS=3 ETHGUARD_RESPONSE_SCENARIO=overlap \
  /tmp/block-pipeline.test -test.run '^TestPipelineMeasuredScenario$' \
  -test.count=1 -test.v -test.timeout=30s

go test ./internal/rpcschema/response -run '^TestCanonicalBuffer' \
  -bench '^BenchmarkCanonicalBlockBuffers$' -benchtime=100x -count=1 -benchmem
```

layer 为 source／typed／public；scenario 为 same、candidates、variants、unknown、overlap、overlap-candidates，重叠及异值多源使用 public/3。未在最终矩阵运行的组合不是已验证能力。

## 阶段结论

保留完整 Block 试点：官方正文主导的两种密度已得到语义等价和分配／采样工作集共同改善的证据。**不据此自动迁移 receipt、transaction、logs、组合读取或订阅，不调整预算系数。** 大 unknown／最终 typed 尾部的非统一表现、真实早停差异及单次采样局限仍存在。下一阶段必须按独立 owner 的实际 profile、受信任交付边界与完整生命周期证据重新放行，而非把本轮收益外推。未重写 jsonsafe 扫描器，也未以 unchecked raw 入口取消既有安全责任。

## 后续局部优化：借用视图字符串边界（2026-12-08）

本节是后续小输入实验，不替换上文 5 MiB 验收或改写其原始归档。基线是本轮实际起始工作树，保留订阅内存控制等已有修改；不是以干净 HEAD 偷换基线。原始成对输出、检查命令、源码／二进制摘要及用于 overlay 的原版 `value.go` 见 [独立证据](traversal-followup-2026-12-08.txt)。

当前状态：下述扫描器实现仍是本轮已写入工作树、未提交且未通过整体放行的实验，不是后续必须保留的生产结论。下一轮先按[自顶向下执行计划](../../tmp/top-down-quality-execution-plan.md)处理基线，默认撤回本轮自己的生产扫描器实验，保留边界测试与历史测量，再从整体流程审查开始。本轮没有在收口时继续修改运行时代码。

流程不改：完整 JSON 安全门 → header／具体官方形态 → 规范正文与逐笔协议检查 → reference 绑定及未知原值提取 → 候选裁决 → 公开 typed 交付。规范写出发生在部分协议检查之前，不代表当时已经取得候选支持资格。候选共享、owned 移交和公开隔离继续沿用；没有新增 worker、队列、索引或受信任 raw 入口。

### 实际修改与取舍

`jsonsafe.stringEnd` 只定位已经通过语法检查的字符串 span，不承担验证或解码。首个候选引号改用 `bytes.IndexByte` 定位；紧邻反斜杠时成对回看，区分转义奇偶，首个转义引号之后继续使用线性标量路径。这样避免多次遍历大 DATA／unknown 时反复逐字节搜索，同时不在密集转义中为每个引号调用搜索。

完整语法、重复键、正文／深度／成员／值数上限、UTF-8 替换、官方约束、错误先后、协议承诺及来源资格未放宽。没有消除任何正文 backing，遍历微基准仍为 `0 B/op、0 allocs/op`；不能称为新的内存缩减。

### 串行缩小输入测量

Go 1.26.11、Linux amd64、`GOMAXPROCS=2`。复用现有签名合成 fixture，目标 64 KiB、N1，每项 20 次、三份样本取中位数；两侧使用相同测量源码。测量串行运行，不与本轮测试并发。source 包含完整单源准入，public 包含公开调用及实际退休等待。

| 层／形状 | 基线 ms/op | 当前 ms/op | 耗时变化 |
| --- | ---: | ---: | ---: |
| source／calldata | 1.754 | 0.917 | -47.7% |
| source／dense | 3.953 | 3.797 | -4.0% |
| source／大 unknown、小 Core | 0.780 | 0.444 | -43.1% |
| public／calldata | 16.480 | 16.565 | +0.5% |
| public／dense | 16.314 | 16.385 | +0.4% |
| public／大 unknown、小 Core | 16.340 | 16.645 | +1.9% |

source 的分配与容量基本不变；dense 的微小差值不作为稳定收益。**该实验没有观察到 public 的墙钟加速**，不能把 source 的百分比外推成端到端收益或生产吞吐。公开调用样本的处理、I/O、调度与退休成本未在这里分解归因。

独立字符串遍历微基准中，64 KiB ASCII 中位数 `34.493 → 1.737 µs/op`；这只衡量已验证视图遍历，不包含完整安全门。另一次边界复测中，密集转义引号 `17.586 → 17.732 µs/op`，长末尾反斜杠 `17.382 → 18.822 µs/op`。后者仍有约 8% 的局部代价，不能宣称所有字符串都更快；保留线性复杂度，不为消除这点代价增加更多运行时策略。

### 本次验证与后续优先级

- jsonsafe、codec、response、typedresponse、ethapi、block、values、fieldprojection 八包全包测试通过；read、methods、adjudication、facade 四包的 Block／JSON 安全／绑定／Extensions 相关选定用例通过。
- 新增转义边界用例覆盖奇偶反斜杠、字符串内伪结构符、连续转义引号及 16／32／64 字节附近长度；`ArrayLen`、`Elements`、`Members` 的完整值与后续成员均核对。现有 traversal 差分 fuzz 最终成功运行 2 秒、90,602 次。
- 变更包 `go vet ./internal/jsonsafe` 和两份 Go 文件格式检查通过。初次组合检查在八包及四包测试全部完成后，于更广 vet 阶段触及工具期限；初次 fuzz 冷启动也触及工具期限。不将它们算作成功，分别以单独 vet 与缓存后的 fuzz 成功结果为准。
- 两类公开小输入各在基线／当前独立进程运行一次，fixture、header、canonical 与输出摘要一致；退出后活动工作、活动字节、roots、局部活动、entries 和 waiters 均清零。单次采样不用于宣称 heap／CPU 改善。
- 高密度剩余成本应优先分解生成 reader／selector 的重复访问、字段名与标量构造、协议编码；顶层 map→slots 仅是局部候选，不能替代完整 unknown 的安全责任。
- 最终 `DecodeBlockAdmitted`、External 原值复制与公开修改隔离保留。取消安全门需要明确的不可伪造信任传递，不能因 owned 或内部调用而直接删去；最终 typed 尾部不是本次已优化项。

本轮未重跑完整 5 MiB 矩阵、N3／重叠测量、全仓测试／race 或 live provider；不调整预算系数，不扩围其他 owner。

