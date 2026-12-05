# EthGuard Client 内存保护与工作集准入设计

目标合同 v5.0 · 2026-12-03 定版，2026-12-05 完成 R1–R9 实现、本地最终门禁与 R9c 最小独立进程实测；尚未发布新版本。

实际进度以 [项目路线图](project-roadmap.md) 为准。R1–R9 已完成本轮实现与本地验收：唯一公开 `MaxMemoryBytes`、零值普通生命周期观测、`Status().Memory`、17 项常规公共 adapter 测试及 15 场景/18 独立进程实测已接通。全仓普通、两种 coverage 的全仓 race 与其余已列门禁见 [R9c 实测与最终验收](../benchmarks/memory-budget-2026-12-04/README.md)。名义系数仍不代表生产标定，Windows 真实运行、live provider、长 fuzz 与发布各有独立前提。

当前实现使用 runtime 的唯一账本、Small/Dynamic/Heavy 三种工作集声明、准备前整次预留和 Client 共享处理槽。本文按 2026-12-05 当前文件职责统一术语；已完成的阶段验收和历史测量保留各自记录。处理实现减少临时对象不自动改变名义金额，系数调整仍需覆盖相同工作负载与完整生命周期的独立证据。

## 1. 目标与保证边界

### 1.1 三种保证分别表述

1. **输入与接收的硬限制**：受支持路径在受控接收过程中限制单消息大小，并限制库内请求构造、结构深度/数量、队列长度和并发。超限具有明确错误和来源归因。
2. **工作集准入额度**：`MaxMemoryBytes` 限制库内受控工作集的预留总额。金额来自处理档位、请求事实及已审计的重叠，并通过实测校准；这是准入控制，**不是全部实际存活 Go 对象的精确字节硬上界，也不是 RSS 上限**。金额不足必须拒入或有界等待，不能无账执行。
3. **进程资源边界**：调用方已接管结果、调用方输入及自定义代码、运行时/GC 和传输库内部不可直接控制的开销，不因额度归还而消失。宿主可设置 `GOMEMLIMIT` 和进程/容器限制；Go memory limit 是软限制，不保证进程不会 OOM。库不修改宿主设置，也不根据 OS、cgroup、RAM 或 `GOMEMLIMIT` 猜测 Client 份额。

调用方无需预序列化、不增加普通返回结果的 `Release`、不需要理解租约。高级订阅接口沿用既有所有权合同。归还额度代表库已释放或移交引用，不代表 GC 已回收或 RSS 已下降。无限积存已交付结果不受 Client 准入额度约束。

### 1.2 简化不改变的业务合同

冻结来源与分母 `N`、门槛 `Q`、逐源独立准入、冻结顺序的代表源、同源 `Provenance`、早停观察截止点、`eth_call` execution/data 两维、扩展保守省略均保留。`eth_getLogs` 不增加自动分片；普通 ReferenceEvidence 不跨调用缓存。`Corroborated` 仍只表示多源佐证。

不得用实测 B/op 推导峰值，也不预先承诺 3–5 倍放大、95% 压缩或固定 OOM 覆盖率。粗粒度预留只有在覆盖相同工作负载与生命周期时，才可称为更细记账的保守替代。未来缩账和流式化各自需要证据，不假设改一两个释放点就一定安全。

### 1.3 当前概念与唯一所有者

| 概念 | 当前名称与文件入口 | 含义与边界 |
| --- | --- | --- |
| 总额度与模式 | `MaxMemoryBytes`；runtime `memory_plan.go`、`memory_policy.go` | 零值沿普通生命周期观测，正值启用准入；默认计划与显式内部策略都消费同一套声明 |
| 方法形状 | `WorkloadClass`、`RequestFacts`；各方法文件、`methods/workload.go` | 档位仅 Small/Dynamic/Heavy；方法专属事实在方法文件声明，没有专属事实时 hook 为 nil；通用层只合并有界事实 |
| 工作集声明 | `Workset`、`ReceiveLimits` | 形状上限与 fixed/per-member 金额的不可变声明，不授予执行权限；响应 cap 限制接收字节，预留限制声明工作容量 |
| 调用预留 A | `CallReservation`；runtime `call_admission.go` | 同一根依次取得 entry、完整金额、输入与消费权限，持有至交付清理结束；entry 本身不授权输入准备或发网 |
| 常驻预留 R | `ResidentReservation`；runtime `memory_budget.go` | 连接、订阅、跨轮状态的实际持有者；与 A 共用总额，局部转交后仍按真实持有退出 |
| 基线 B 与可选证据额度 E | 同一 `memoryBudget` | B/E 在受控总额中扣除；E 可用量不足只影响留证，A/R 使用同一必需工作容量 |
| 处理许可 D | `processingGate`、`ProcessingScope` | 限制同时进行的重处理段；没有字节额度含义，不跨网络、用户回调或嵌套等待 |
| 来源材料采集 | `sourcecapture.Capture`；`sourcecapture/capture.go`、`controlled.go` | 一次调用的可选原文和字段材料、留存预算与截断事实；`EvidenceCapture` 传递被根授权的同一实例 |
| 结果捕获 | `client.ResultCapture`；`client/result_capture.go` | `WithResult` 创建、一次绑定并发布 `CallResult` 的句柄；与来源材料 Capture 职责不同，读取结果不授予留证或执行权限 |
| 名义用量与实际内存 | `Status().Memory`；runtime `memory_observation.go` | 前者是同一账本的当前/峰值标量，后者由 heap/RSS 实测；观察句柄不能充当准入凭证 |

完整字段诊断属于 A 内的处理与交付工作；来源材料 Capture 使用独立可选 E。`rpc.SourceEvidence` 是材料快照，`CallResult` 是执行结果，二者都不是新的预算 owner。下文公式的局部参数以该段定义为准，不增设运行时账户。

## 2. 保留成果与剩余放大消除

| 部分 | 当前事实 | 下一项约束 |
| --- | --- | --- |
| 单次规范产出 | Block/Logs 已退出旧 Admit + Encode 双执行 | 继续审查方法内部重复全块解析；避免为删除副本改变验证顺序或接受域 |
| 候选共享 | CandidateTable 按摘要分桶，字节确认碰撞，独立 provenance | 同候选只保留一份规范正文；eth_call 成功/revert 路径单独核查，不复制第二套候选表 |
| 默认扩展 | 完整验证后借用原文逐叶读取，路径数、单值及总留存有界；完整 Core 诊断显式 opt-in | 跳过 Core 叶与无法进入有界堆的叶值解码；不因容器本身是 Core 就跳过其中未知扩展 |
| 请求和 wire | FreezeParams 共享；HTTP 有界容量 reader；Address/Hash 长度先检；error 顶层选择性 span 提取 | 覆盖序列化瞬态、信封重复键/未知字段、解析缓冲、错误能力及 typed 交付重叠 |
| 同源依赖 | 身份、参考、Bind/叔块/custom Read 已实际接通独立 cap、累计留存及限次 | R6–R8 已接通双工、订阅及其余入口并逐项验收；新增路径仍须核对真实所有权与退出，不能只援引 native HTTP 证据 |
| 订阅估算 | 旧 256×/64× 仍在使用 | 替代形状限制、真实峰值与终态预留验收后再删除，不凭期望倍数替换 |

压缩响应只能表达已校验的事实摘要与可选正文，不能在 `rpc.Response` 中长期保留 `AnswerResult` 且缺失 Result 再绕过 Validate。复用既有 AnswerSummary/SourceSummary，保留 Exchange.Progress、Cause 的错误能力和真实解释；不可用摘要伪造原始响应。

### 2.1 扩展路径的保守发布规则

字段投票使用本轮冻结的 `N` 和 `Q`。对启用字段投影的读取，无交换或准入错误、成功取得且通过 JSON 安全校验的 `result` 可以投票。合格的 Core 异议源也可以投字段票，投票资格不以归入获胜 Core 簇为条件。启用的方法以原有 projector 注册清单为准。Forwarded、RPC 错误回答及未绑定 projector 的方法不发布扩展。方法的标准字段表排除 Core 路径。非空对象和数组递归到叶子，空对象、空数组和标量保留为叶子。路径采用 JSON Pointer，值沿用原字段归一与比较规则，显式 `null` 是值，缺失不投票。只有主裁决成功且方法 projector 认可的路径才进入 `Extensions`。

每源按转义后 JSON Pointer 的 UTF-8 字节升序考虑非标准路径。超过单值或单路径限制的条目跳过并标记截断。其余条目按此顺序加入，首次触及路径数或总字节上限时停止并标记截断。遍历与选择的临时空间须受对应处理档位的形状限制与工作集预留覆盖，不能先复制并排序整树再套用 `extCap`。例如两条均可容纳的路径 `/p`、`/q` 在上限只留一条时，固定保留 `/p`。

对每条已观察到的扩展路径 `p`，按冻结成员表统计 `T(p)`。每个未能确定该路径字段票且仍可能提供合格观察的成员计一次，包含提取截断、早停冻结时尚未入账或未派发，以及因本地额度拒绝而未能观察字段的成员。已有显式字段票、已完整确认路径缺失或已确认不具字段投票资格的成员不计入 `T(p)`。只保存源级截断标记时，对该源未完整记录的每条待发布路径均按可能有票处理。

- `T(p) = 0` 时，Majority 和 Unanimity 均要求恰有一个字段值达到 `Q`。没有值达门槛或多个值达门槛均省略该路径。对 `A、A、B` 三源 Core，若第一、第三源都给出 `p=x`，第二源完整观察到缺失，且 `Q=2`，则发布 `p=x`。
- `T(p) > 0` 时，Majority 仅在领先值显式获 `k >= Q` 票、且 `k2 + T(p) < Q` 时允许发布。`k2` 为最强已知竞争值的票数，无已知竞争值时取 `0`。这同时覆盖尚未出现的竞争值。Unanimity 省略该路径。
- 只要存在未完成的字段观察或提取截断，就在附属诊断中标记不完整，即使某条扩展仍可安全发布。扩展省略或截断不改变 Core 裁决。同一组已完成观察与未知来源集使用固定规则，结果与这些观察的到达顺序无关。

验收用例为五个冻结成员、`Q=3`、三个成员显式支持同一扩展、两个成员因早停未完成。该路径的 `T(p)=2`、`k2=0`，允许发布已获三票的值，同时附带字段观察不完整标记。若只有两张显式支持票，则省略该扩展。


### 2.2 响应中间表示的独立约束

接收 cap 只限制原文字节；短数字密集数组、长共同前缀路径或反复解码，都可能让中间对象远大于正文。A 的名义预留和 D 的并发限制不能替代表示层约束。每个响应处理入口还必须明确：何时验证全部输入、何时分配对象、最大同时存活集合、最终谁拥有结果。

当前 `jsonsafe.Parse` 先完成语法、重复键、深度、对象键数和正文大小校验，再提供借用的 `Value`。字段诊断通过 `Members`/`Elements` 同步遍历，不构建完整 `map[string]any`/`[]any` 树。对象键验证仍有受结构上限约束的集合和字符串；借用视图不代表整条处理链零分配，也不能作为交付物保留原始大正文。

畸形 JSON 也只通过标准库扫描语法，不再为报告错误先通过 `Decoder.Token` 展开大字符串。正文大小检查最先执行，非空畸形输入的语法错误优先于重复键、深度或键数错误；空白输入仍为 EOF，额外顶层数据仍可匹配 `ErrTrailingData`。不保留旧 token 遍历的错误先后次序。

默认扩展在构造路径前检查路径长度，在解码前排除 Core 叶和无法进入 Paths+1 有界堆的路径；最终按转义后路径排序并检查总留存。字符串先用原文推导编码长度下界，只有可能满足单值额度才调用标准库解码，再检查精确编码长度。原文扫描保留完整验证，进入解码的 wire 字符串受允许值额度约六倍的前检界约束；非法 UTF-8 替换可把解码文字扩到宽松的十八倍界，实际临时缓冲仍可能重叠。这些是字节表示的保守界，不是 allocator 或 RSS 硬界。数字保留原拼写，字符串沿用标准库替换和转义行为，空对象/数组仍为叶子。

完整字段聚合沿同一借用遍历，先核对累计路径、叶子和剩余值额度，随后才编码并追加候选/来源。超大字符串可在解码前以已证明的最小编码长度拒绝，`FieldAggregationLimitError.Next` 此时表示下界；错误类别与叶子、值、来源引用的检查顺序保持。整份输入验证先于局部额度拒绝，畸形来源不留下部分字段票。输出值使用独立编码，借用视图不能逃逸到结果。

官方字段仍由 pinned execution-apis 生成模型检查。生成解码器对对象只建浅层借用索引，数组逐项验证后追加最终类型值；不按尚未验证的元素数预分配完整 typed 切片。Hash、Address 等固定宽度字段按最大 JSON 转义长度先拒绝不可能的输入。需要保留的 AdditionalProperties、Candidate 原始声明和公开结果保持独立所有权。

Log、Receipt 和 FeeHistory 入场沿同一规则处理数组；FeeHistory 在物化模型前核对请求 count/percentile 维度，最终选中的大小写别名也不能绕过维度限制。完整 JSON 安全检查优先于局部业务判断，维度拒绝优先于后续 feeHistory 标量检查；这些是本轮明确收紧的失败顺序，不保留弱校验兼容入口。

通用 canonical 比较和 CoreObjectFingerprint 同样借用遍历，后者直接写入 hash，不累积整份 canonical 正文。此通用规则仍沿用 encoding/json 的 float64 数值语义，不替代 Ethereum 官方字段的精确数量规则；无扩展时仅验证 JSON，不生成无用指纹。比较键、官方业务值和外部字段集合保持各自职责，本轮没有改变投票规则或引入另一套分层裁决。

这轮处理改进不下调 `FieldAggregationWorksetBytes`、native 默认公式或订阅 256×/64× allowance。差分测试验证语义，分配基准验证指定 payload 的临时分配变化；二者都不能单独证明完整调用峰值或生产参数安全。


## 3. 方法声明、一次准入与根生命周期

### 3.1 少数档位，附带真实请求事实

方法所有者选择处理档位并给出所需事实；runtime 根据统一内部策略推导预留，read/pool 不按 Ethereum 方法名分支。当前只支持三种**处理形态**，`CallMemoryPolicy` 和方法 `ReadPlan` 使用同一档位集合：

| 档位 | 适用形态 | 判定所需事实 |
| --- | --- | --- |
| 小型 | 已有小请求、小响应及低处理成本约束的标量/对象 | 请求长度、完整信封上限、数字/字符串宽度、来源数、入口与交付模式 |
| 动态 | DATA、可变对象或有限嵌套数组 | 响应上限、输入长度/数量、数组维度、依赖数量与累计留存、输出形态 |
| 重型 | 全块、大日志/回执集合及其他高成本处理 | fullTx/rows 等形状、各源完整响应、候选与错误留存、父子工作区和最终 typed 投影 |

单笔交易/回执并不必然小，feeHistory 需要 count×percentile 维度；头查询的实际 wire 可能包含交易 hash 数组。调用级 Cap 覆写须重新选档和推导预留。档位内不容纳的形状必须升级档位或发网前拒绝，不静默沿用较小预留。未知/不支持的入口与方法组合显式拒绝，不能默认分入小型档。

声明只包含会影响受控工作集的事实，如来源数上限、请求/响应 cap、结构数量、依赖与交付模式。具体内部类型由第一个真实闭环确定，不先引入通用资源描述语言。档位参数集中维护，新增普通方法不需要发明一套记账生命周期。

### 3.2 在准备前取得整次预留

普通一次读取的顺序固定为：

```text
有界预检与能力检查 → 入口名额/有界等待 → 一次取得完整调用预留
  → Prepare → Reference → PrepareWithReference → FreezeParams
  → Gather / Admit → Finalize / typed 与交付复制 → 清理并整体释放
```

- **有界预检**只读取操作声明、现成长度/数量/标志和配置，保留既有无效请求错误优先级；不执行用户 MarshalJSON、不深拷贝输入、不创建来源材料 Capture 的留存存储、不拨号。既有 `ResultCapture` 句柄的一次绑定及拒入结果元数据可以在有界入口内完成，保持“验证前绑定、只发布一次”的合同；不把来源材料 Capture 或结果复制提前。无法廉价精确分类时，按该入口允许的最大形状预留；仍无法支持则拒绝。不能先序列化再决定是否允许准备。
- **入口名额**同时限制准备中、执行中和库内等待项，等待项只有有限元数据与借用的调用方输入引用。满额立即拒入，不在名额外另建无界等待队列或 goroutine。等待有自身长度/时限与 ctx 取消。队列对调用方已有对象的可达性不等于库能限制调用方对象图大小。
- **owner 登记顺序**：先取得同一账本的有限入口名额，再登记 owner 取消回调，最后等待整次字节预留。只有入口、尚无字节的凭证不能进入输入处理、D 或读取。总调用 deadline 从入口开始，不在挂接或排队后重置；已经可见的等待项保留 caller/owner 先因。owner 尚未挂接时遇到 Close 按入口关闭拒绝，不推测注册前取消历史。清理先停止登记或等已开始的内部取消回调退出，再归还名额；不增加普通根的全局 join。
- **一次预留**覆盖该根调用所有阶段，包括参考、首次链验证、依赖、失败材料和交付。排队者尚无准备副本；获准者不再持准备份额等待业务升级。参考结果未定的参数按可能最终形状的最大值预留，FreezeParams 后只校验，不追加额度、不重新入队。
- **参考与同源依赖**使用父调用已取得的预留，不递归申请另一个调用预算。内部参考不经快车道重新入队；独立 Anchor 按自己的根调用准入。阶段失败保留当时实际形成的 Reference/Prepared，不补造未发生的证据。
- **形状超限**在相应分配/接收之前拒绝；预检和实际结果不符属于受控拒绝，不能悄悄扩租约。传输 ceiling、方法 Cap 和 JSON 结构约束是不同限制，分别保留原因。

native 根作用域由 `internal/client` execution 拥有，必须覆盖 Runtime.Read 之前的参数转换和之后的 typed/结果快照复制。adapter 的前置转换、后置投影须纳入同一有效作用域或具备明确受控入口；只保护 Runtime.Read 不能宣称公开入口完成。

**用户代码边界已定**：自定义 MarshalJSON/其他用户回调执行期间的任意分配、阻塞和它产生的原始返回存储属于调用方代码责任，库不能在其返回之前控制。调用仍先过并发/预留门；返回后先检查大小，再做库内可控转换与复制。不默认禁止 marshaler，也不要求用户预序列化。若当前编码器会在调用方结果返回后先做无界库内复制才可检查，该通用入口仍是未支持组合，须先改受控接缝或明确拒绝，不能把库内无界复制也归给用户。

### 3.3 唯一所有者与实际退出

普通读取仅有“等待、已获准、清理、已释放”的额度生命周期。正常路径不逐源 Shrink，不按每次 slice cap 转账；候选命中仍应及时丢弃重复正文，但预留到整次调用结束才归还。

**结果成立、发送取消、归还预留是三件事**。结果成立时冻结本轮 Core、代表证据、Extensions 的观察集；晚到响应可完成健康/清理事实，不能回流裁决。发送取消后必须等待已启动源任务、依赖与受控交付任务实际退出，释放临时引用或移交对象，完成 typed/CallResult/结果捕获的防御复制。随后在最终提交点检查调用方 ctx，按 §5.2 交付并整体释放。Close 唤醒等待者并推动清理，不能直接把仍在使用的额度清零。

Client.Close 保持既有完成范围：停止接入、取消 owner 生命周期，等待 pool 和已附着订阅交付；不额外等待所有普通根调用完成 typed/finish。普通根继续持有预留，直至自己的最终清理结束。同步 Recorder/Logger 和用户 MarshalJSON 可能在根内执行，不能用全根 WaitGroup 等待制造回调调用 Close 后等自己的循环。关闭归零的验收条件是 Close 已完成且实际根/受控任务均已退出，不是仅观察 Close 返回；必须另测 Close 已返回但根尚未结束时额度没有提前归还。用户代码任意阻塞仍遵循 §3.2 的保证边界。

整次预留必须容纳最坏 N 份待处理正文与相异候选。首版用 W=N；网络槽释放不代表正文释放，Client 共享 D 也不减少排队正文数量。错误码、data presence、原始 error.data 及 Cause 能力可能继续持有存储，不能只清 Result 就假定对象已消失。

未来允许增加经过验收的阶段性缩账，但须证明实际最后持有者、底层容量与取消路径。截断语义依据 len；存储容量依据底层持有，不因缩短切片视图而减少。准入用量与实际存活量分别观测。

**最终取消特例**：启用内部工作集准入的读取，即使已形成成功 Decision 或完成 typed 构造，只要最终提交前调用方 ctx 已取消，就按 §5.2 第 1 行清零 typed 业务值、将 Decision.Status 置为 Unknown 并清空 Value；保留 Reference、Prepared 与真实来源/Exchange 事实。读取成功后的其他 typed／派生绑定错误仍遵循返回值合同保留聚合事实的一般规则。此特例不改动尚未启用工作集准入的普通入口行为，结果成立点也不能提前充当最终提交点。

### 3.4 成本审计与目录职责

P / Recv / Decode / Dep / R 是五项**离线审计清单**，不是五个运行时账户或逐方法精确分配公式。每个档位/入口组合记录：分配入口、持有者、输入限制、同时存活集合、交付点和反例。实测校准用于选择工作集估计，边界测试用于验证限制确实在分配前执行。

| 审计项 | 必须覆盖 |
| --- | --- |
| P 准备 | 参数转换、FreezeParams 多个临时返回片与快照、请求编码、无效输入诊断；调用前结果捕获绑定和来源材料 Capture 初始化 |
| Recv 接收 | N 份正文、reader 扩容旧新缓冲、信封必要字段、解析暂存、非 2xx 独立有界诊断、首次链验证 |
| Decode 处理 | 方法校验、规范化、重树/数组、trie/signature 工作区、扩展提取；逐源 custom Read 和 typed 交付不能漏掉 |
| Dep 依赖 | 父对象跨 I/O 存活、子请求完整信封、依赖解码、累计证据；子任务不重复申请父预算 |
| R 留存/交付 | 最坏 N 个候选、协议错误、provenance、扩展合并、公开结果与防御复制；来源材料 Capture 独立封顶 |

R2 历史检查点将三档形状、真实根准入与交付退出贯通 26 个有 native 入口的方法，并完成 27 个注册 read 的内部计划能力；当时尚未开放 generic 根。R8a 随后接通含 net_listening 在内的注册 generic 路径，R9 接通公开配置并补最小进程峰值证据；生产系数仍未标定。read、参考与 typed 使用同一 Client 处理门，网络和用户回调期间释放。方法族盘点保留以下验收约束：

| 方法族 | 必须验证的额外事实 |
| --- | --- |
| ChainID / net_version | quantity/decimal 字符串不自动限制到 64/256 位；完整错误信封也纳入 |
| gasPrice / estimateGas 等 Median | N 份 big.Int、分组和代表副本，estimateGas 另有 CallMsg 准备 |
| balance / nonce / storage / code | 引用准备、DATA bytes/string 重叠、pending/Forwarded 和不同交付表面 |
| count / blockNumber / Local | nullable/raw resolver、参考直接投影、无业务扇出的退出；syncing 对象分支 |
| eth_call | CallMsg、成功和 revert 两维、必需 data/错误副本及代表资格 |
| transaction / TransactionSender | DATA/access/authorization 数量、签名计算、ByHash Bind 头；Sender 不能按 address 大小预留 |
| receipt / blockReceipts / logs | row/topic/data 密度，源内 chunks 累积，依赖头与拼接/typed 重叠 |
| block / header | fullTx 两种形态、叔块最多两个、全部依赖的接收上限、native tx/trie 与 canonical 重叠 |
| feeHistory / accessList / simulate | 嵌套数组维度、输入批量、累计依赖和输出，不借用通用 block 倍数 |

runtime 拥有具体账本、档位推导与调度；client 拥有公开根生命周期；rpccall 拥有方法声明和编排；sources/pool 与 transport 执行限长、取消和 Disposition；subscription 拥有已提交事件与流内所有权。保持现有 12 个一级 internal 目录。transport 不导入 runtime 租约，通用层不解释方法名，不增加薄转发框架或长期平行成员数组。

## 4. 总额、调度与防死锁

### 4.1 一份总额，两类生命周期

调用预留和常驻预留使用同一受控总额，分别记录生命周期；不按任意比例硬切成六个互不借用账户。连接、订阅等常驻 owner 取得有限容量之后在内部管理，调用只做整次取得/释放。以下是总量不变量，不是要求每次内部分配都执行记账：

```text
固定基线 B + 可选证据上限 E + 在途调用预留 A + 常驻预留 R <= MaxMemoryBytes
```

B 包含按已知拓扑/名额计算的控制消息、等待元数据等有限开销；控制消息大小、队列与执行槽都有界，不能只设一个控制槽就宣称内存有界。E 是 sourcecapture 的独立可选上限，由总额扣除，确保开启/填满证据不改变必需业务准入。B/E 都必须在构造期可解释；没有订阅需求时不空置一块按比例切出的订阅池。

必需共享余量按实际预留在调用与常驻之间使用。新增/扩大常驻预留采用非阻塞准入，并保留至少一个必需调用能前进的工作容量；建立依赖拉取的订阅或跨轮操作时，该前进容量还须容纳其一轮最大拉取。已有调用未退出时不抢占其预留，容量不足即拒绝新增 owner。前进容量取所有已注册及新增依赖 owner 的最大单轮需求（至少覆盖基本调用），并保留既有快车道约束；新增/扩容必须在同一准入判定中检验常驻总量与该全局最大值，不能只检查新 owner 自己的一轮。owner 退出后才可降低该需求。前进容量是常驻准入的限制，不是需要跨层交接的另一个账户。

慢订阅只能消耗建流时取得的常驻容量；队列满按订阅合同终止，不借用调用工作容量。重调用不能挪用已预留的常驻容量。构造期检验基线、证据与最小执行容量；建流时进一步检验该流的驻留量与单轮工作量能同时满足。验收反例：扣除 B/E 后总额 100，S1 常驻 40/最大拉取 50，再新增常驻 20/拉取 10 的 S2 必须拒绝，因为 60+50>100；不能按 60+10 判通过，让已建 S1 或已广播的同步写永久无法取得下一轮容量。

**R5 内部账本接口约束**：`CapacityBytes` 仍为唯一总额；显式 `BaselineBytes` / `EvidenceBytes` 在构造时扣除，未使用的 E 不借给业务，动态可调用容量始终从 `C-B-E-R` 推导。根在完整准入后最多一次非阻塞尝试 E，不足可为零，成功后随根最终 Release 释放，不新增证据注册或入口。有限 `MaxResidents` 约束常驻 owner 集合；每个 owner 只保存其 bytes 和 maxRound，新增/Resize 同锁扫描全部 owner 的最大需求，失败保持原状态。Resize 可以在引用实际丢弃后减 bytes，但不能降低该 owner 已登记的 maxRound；其退出后才可降低全局需求。容量变更唤醒队列，等待金额在新类别容量下已经不可能容纳时明确资源退出。

内部实验的 B 必须显式给出，并通过按目标构建实际类型大小与配置拓扑/名额计算的结构下限检查；该下限覆盖已知 owner 壳、source 表项、entry、queue、D 槽和 resident 表项。它仅能排除明显不足，不包含所有 map/runtime/allocator 开销、context/channel、源字符串和控制消息 backing，也不是实际堆上界。上述额外容量仍须有审计说明与实测校准，结构下限不能自动成为生产 B。R5 的内部归属能力验收不能替代 R6/R7 消费者接线或 R9/V2 生产参数门禁。

### 4.2 有限快车道与共享重处理槽

- 入口名额与工作容量均为小型请求留有限余量；重请求不能占满全部名额再让小请求在名额外等待。快车道算入同一总额，不豁免预算。小型判定看完整预留（含 N 与请求事实），不能只看响应 len 或方法名。
- 调度允许可满足的小型请求绕过暂时不可满足的重请求；各等待队列有界，有取消/自身期限和确定的退出原因。内部参考直接使用父预留；不承诺在持续高负载或网络阻塞下所有轻读均有固定延迟。普通/重请求有独立进展机会，调度公平性由饥饿反例验收，具体份额待标定。
- **R4 内部调度机制**：按完整调用金额划分小型和普通两类，各有有限入口和等待名额、类内 FIFO。普通调用的累计预留不能占用小型保留余量；小型在没有普通等待者时可以借用共享工作容量。普通队列出现等待者后，新增小型只能使用其保留余量，已经获准的借用由原调用实际退出后归还。因此小型可绕过暂时放不下的普通队首，普通也不会因持续新增的小型借用而饥饿。无法装入其类别最大容量的调用直接拒绝。公开正值计划已有确定性的名义默认值：入口/等待各8、fast各2、等待期限1s；参数仍需真实负载标定。全零内部实验调度参数保留已有 FIFO 模式。公平性针对已经接纳、未取消且前序工作会退出的等待项，不承诺名额已满的调用可在名额外等待。
- 重解码/校验/规范化/typed 投影使用 **Client 共享 D**。D 是叶子执行许可，仅包住实际重处理段，不跨网络 I/O，不在持有 D 时申请其他字节额度或再次等待 D。公开正值计划采用 D=2，内部 D=1 反例验证父子进展与回调隔离；这一默认值不代表生产最优标定。
- 父处理需要同源依赖时先退出 D，再发子请求；父仍存活的对象继续由父调用预留覆盖。轻子路径只有确实形状有界才可不取 D，重子路径独立取得 D。D=1 的父子反例必须通过。不能将父在等待中保留的工作区误计成“全 Client 只有 D 份”；它们仍可能随在途调用数增长。现有 processorRoute/Bind 和 AdmitBlock 内部可以发依赖请求，custom logs Read 也可逐源重处理；不能仅在 admitSlot 外套 D，须在真实纯处理与依赖调用边界切开并验证。
- 来源网络槽在父接收完成后归还，再发同源依赖。收包期间不得等待 D；D 等待者持有的正文已包含在整次预留中。
- 控制操作不等待调用工作预算或 D；依赖既有独立推进槽、有限消息/队列及写入/退出期限，必要时按连接合同中止。

严格顺序是：取得入口/完整调用预留 → 有界网络接收并归还网络槽 → D 内纯处理。依赖重复网络/处理阶段，禁止持有叶子 D 等待网络或子任务。业务结论和退款仍按 §3.3 分离。

## 5. 子系统合同

### 5.1 传输限长与双工所有权

**HTTP** 的有效接收上限是方法本地 Cap 与传输 ceiling 中较小者。本地更小或相等时来源为 local_method_cap；传输严格更小时为 wire_limit。受控 reader 读取至 cap+1 即判超限，不解释截断前缀，超限/取消关闭 body；透明解压后的字节也受限。非 2xx 状态诊断保持独立的固定有界策略和真实 HTTP 故障归因，不能因方法 cap 改写成健康中性。

所有请求都必须覆盖，包括首次 eth_chainId 验证、参考初始头/祖先/范围端点、业务请求、Bind/叔块及其他依赖。能力检查在 clientForCall/拨号/链验证之前执行。拿到完整对象后再检查长度不能替代接收上限。方法只声明标量 ResponseLimit，pool 执行并保留 Disposition。

**WSS/IPC** 使用连接级完整消息上限与读取期限。Cap(req) 必须不大于 MaxConnFrame；不支持的配置在发网前拒绝，不把合法单调用响应变成整连接故障。连接基线预留包含分片、assembled 扩容、分派与下一帧的实际重叠；完整分片期限从首片开始，不能每片刷新规避期限。

首版不做 C+H/Recv 跨账本置换。选择一个统一的交付存储规则：合规消息交给 waiter 前具有受控容量；底层容量超过该规则时至多做一次有界紧缩复制。档位预留包含最坏交付容量与解包，连接预留覆盖旧帧/分派工作区，复制重叠预先覆盖。具体阈值通过实现和测量确定，不能仅凭 len 计占用；移交后连接不得复用仍被接收者引用的缓冲。

在 streamrpc 的同一个锁内决定 pending 摘除与投递：提交先赢，waiter 即负责缓冲清理，即使随后发现取消；取消先赢，调用不等迟到帧，连接负责丢弃迟到消息。合法帧超过某 pending 的本地 Cap 时只拒绝该调用、健康中性；超过 MaxConnFrame、协议违规或完整消息超时按连接故障中止，沿用 wire 归因。共享连接故障仍可能影响其他调用，若产品要求故障隔离需独立连接。

R6a/b 的内部实现要求 Duplex 的消息上限、期限、pending 数/字节和常驻金额全部显式给出。固定 fleet 在 Build 返回前全部取得 R，Source 仅以窄 release 钩持有它；旧 reader 实际退出前不重拨，晚到 dial 也纳入关闭清理。streamrpc Done 等 reader 与 terminal fanout 完成，并丢弃读 backing/高水位容器；活动根仍独立持有 A。交付选择真正的 cap==len 存储，超本地 cap 时先拒绝、不解包或紧缩。物理已知缓冲的保守检查为 3L 加 pending、固定 reader backing 与结构壳：旧 assembled 的容量不能按长度计。此检查不含全部 JSON demux、map/allocator 等开销，额外 allowance 和峰值仍须审计标定；不自动生成生产额度。

通知不消耗某个 RPC 的调用预留：绑定前受 PendingBytes 与消息数约束，绑定后受该流的常驻预留和 NotificationPolicy 约束。提交前非阻塞检查，失败仅终止对应 setup/流；readLoop 不等消费者。必要复制的旧帧和目标事件由连接/流预留同时覆盖，取消/提交失败回收未提交对象。绑定前后转交保留唯一所有者及现有通知合同。

### 5.2 最终返回值、错误优先级与裁决保护合同

裁决保护覆盖**全部本地资源拒绝**（包括入口准入、准备/参考阶段的形状拒绝，以及单源触发本地 `Cap(req)`）。**健康中性的精确定义**：来源成功计数增量 = **0** 且 来源失败计数增量 = **0**（不刷新成功 RTT，不增加连续失败或冷却熔断计数），自动重试次数 = **0**。

| 场景（按最终交付前的错误优先级从高到低） | `Decision.Status` | `Decision.Value` | `Adjudication.Reason` | `errors.Is` 匹配 | 附带事实与健康变化 |
| --- | --- | --- | --- | --- | --- |
| **1. 调用方取消 / `ctx` 超时**（`ctx.Err() != nil`，含排队中取消） | `Unknown` | `nil` | 沿用既有取消/未形成裁决语义 | `context.Canceled` / `context.DeadlineExceeded` | 保留已建立的 `Reference` 和已冻结的 `Prepared`，保留已确认的来源事实。未尝试与本地取消源健康中性（0/0） |
| **2. 发前本地准入拒绝或队列自身超时**（`ctx.Err() == nil`，入口名额已满、请求形状超限、队列满/超时、或整次调用预留无法满足） | `Unknown` | `nil` | `ReasonResourceLimit` | `ErrMemoryBudget` | 0 业务扇出。保留当时已建立的 `Reference` 和已冻结的 `Prepared`。冻结前拒入时 `Prepared` 为零值。0 自动重试，本次业务来源健康中性（0/0） |
| **3. 按当前模式与方法规则已确定失败的冲突**（例如 Unanimity 已准入的回答分裂，或 Majority 即使补齐因本地拒绝而未知的票也无法达到门槛，且现有方法规则判为冲突） | `Unknown` | `nil` | `ReasonConflictingCandidates` | `rpc.ErrConflict` | 真实冲突高于本地 `Cap` 遗漏；保留各候选与来源摘要，本地超 `Cap` 源记入遗漏且健康中性（0/0） |
| **4. 本地拒绝造成裁决不完整**（本地拒绝挡住了仍可能改变方法结论或受保护交付值的观察，例如 Majority 达不到门槛但未知票仍可能补足，或 Unanimity 存在尚无法评估的一致性） | `Unknown` | `nil` | `ReasonResourceLimit` | `ErrMemoryBudget`（单源超 `Cap` 同时可匹配 `ErrBodyTooLarge` 且标记 `local_method_cap`） | 保留已形成的有效票、来源故障与冻结分母 `N`；触发 `local_method_cap` 的源 0 重试、健康中性（0/0） |
| **5. 存在局部本地拒绝，仍按适用的方法与裁决模式形成可交付结果** | 沿用方法合同。满足佐证条件为 `Corroborated`，仅一名支持者的已接受结果及 Median / Local 为 `Selected` | 方法选定的值 | `ReasonAccepted` | `nil` | 本地拒绝源记为本地排除（0 重试、健康中性 0/0），已准入异值按原方法合同记录，冻结分母仍为 `N` |

单一维度先按本方法的规范比较键计票。没有候选归 `NoCandidate`，只有一个不同候选且低于 `Q` 归 `InsufficientSupport`，有多个不同候选且无法接受归 `ConflictingCandidates`。Majority 以 `Q` 接受获胜候选，Unanimity 另要求已准入回答无异值。已知异值足以确定冲突时走第 3 行。若因本地拒绝而未知的观察仍可能使达到门槛的同值结果变成冲突，则即使已准入回答一致也走第 4 行，当前票数达到 `Q` 不足以走第 5 行。五源 `A、B、本地拒绝、上游失败、上游失败` 且 `Q=3` 时，补齐未知票也无法使任何候选达到 `Q`，按第 3 行保留最终冲突。早停形成结果后，业务读仍在最终投影和实际清理完成后才提交返回。提交点检查一次调用方 `ctx`。若此时已经结束，执行第 1 行。提交后才到达的取消不改变已提交结果。

“仍可能改变方法结论”包含失败类别的变化，不能只检查未知票能否凑足 `Q`。同为 `N=5,Q=3`，`A、本地拒绝、上游失败、上游失败、上游失败` 虽不可能获足三票，本地未知观察仍可使 `InsufficientSupport` 变成冲突，因此走第 4 行；零候选加本地未知也不能直接认定 `NoCandidate` 或 `ErrAllSourcesDown`。本地资源未知须由有效响应事实及资源 cause 即时派生，不能将包含能力错误、早停取消的全部 `LocalExcluded` 都当资源票；HTTP 故障、协议错误和已确定的方法拒绝仍沿各自合同处理，不缩减 `N`。

**Median / Local / pending 的资源稳定性**（不套用固定多数公式）：Median 沿现有整数 normalizer 合同处理有符号整数。将已准入的 `K` 个样本升序排列，`L` 个真实本地资源未知可有零至 `L` 个最终合法样本，值不作额外范围假设。`L > 0` 且 `K <= L` 时无法保证选值；否则可能的 lower median 被已知索引 `floor((K-L-1)/2)` 与 `floor((K+L-1)/2)` 夹住。只有两端数值相同才可保留 Selected；代表及输出拼写仍来自真实已准入材料，terminal local 不制造代表。零候选加 local 返回资源错误，无 local 保留旧规则。

Local 和 pending 按冻结顺序首个可用来源选择；在该来源之前已遇到的本地资源拒绝仍可能改变被选业务观察，走第 4 行。已经选中来源之后的 local 不改变选择，沿原规则交付 Selected。前序 local 的反事实保护不等于赋予它实际代表材料。保持原处理范围：不为检查后序错误而额外 normalize/encode，内部失败优先仅消费实际处理或已记录的事实；canonical pending 保留既有配对/身份校验，不重新执行处理器。普通非资源编码失败继续按原终止规则处理。

五源单一比较维度的验收用例均取 `Q=3`（以下两组在 Majority 下均可交付 A）：

- `A、A、A、A、本地超 Cap` 的 Unanimity 按第 4 行返回 `ErrMemoryBudget`，因为第五源仍可能返回异值。
- `A、A、A、B、本地超 Cap` 的 Unanimity 按第 3 行返回 `ErrConflict`。相同观察在 Majority 按第 5 行交付 `Corroborated(A)`，保留 B 的异议和第五源的本地拒绝。

**Majority 早停完整条件（覆盖方法全部受保护维度）**：
- 严格多数（`Q` 票）仅锁定 Core；**只有当该方法声明的全部受保护维度（例如 `eth_call` 的 `execution` 与 `revert data` 两维，`docs/design/method-contracts.md:49`）以及代表源/同源 `Provenance`（按冻结顺序派发时前 `Q` 源一致即可固定）全部稳定不再受剩余来源改变时，才允许触发 `ErrDecisionComplete` 早停**；
- `eth_call` 的 execution 按规范化成功 DATA 或 revert 类别独立计票。只有获胜 revert 簇中携带 concrete data 的来源对 data 维度计票，包括空 DATA `0x`。`missing` 和 `null` 在 data 维度弃权。只有同一 concrete data 达到原冻结 `Q` 时才把该值交付。Unanimity 还要求 concrete data 无分裂。不能发布具体 data 时，通常只删除该字段并保留已形成的 execution 裁决。启用工作集准入时，若因本地拒绝遗漏的观察仍可改变受保护 data 的发布或取值，先执行第 4 行。首版在 data 未达到 `Q` 或代表源仍可能变化时等满该轮，不以 execution 达门槛触发早停。其他方法也只有在可以证明其全部受保护维度和代表证据已稳定时才早停。
- **`eth_call` 代表源资格**。交付具体 data 时，从该 data 簇按冻结顺序选首个支持源。省略 data 但存在具体值时，从票数领先的具体 data 簇选首个支持源，同票按规范 data 比较键升序决定簇，按方法合同移除该源 data 的交付证据。没有具体值时，从获胜 execution 簇选首个支持源。同源 `Provenance` 跟随该代表。早停须确认所有顺序在代表之前的成员均已入账或已确定失去该代表资格。例中 `N=5, Q=3`，第 1 源 `revert(missing)`、第 2 源未知、第 3–5 源 `revert(x)`。第 2 源仍可能成为 `x` 的首个支持源，须等待其结果。
- 代表源只从本轮真实、已准入的材料中选取。已终态本地拒绝的来源，本轮已确定没有可交付材料，不能仅因冻结顺序靠前而继续阻挡代表选择；它的反事实未知票仍按前述规则保护 Core/data 结论，不凭空生成支持者或 provenance。仍在途、未入账的来源则可能真正交付材料，须继续满足代表前序完成条件。因此 `本地拒绝、A、A、A、上游失败` 的 Majority 可交付稳定的 A；若第一源仍在途，则不能仅凭后三张票提前固定代表。
- 对已佐证的 revert execution，先按第 1–3 行处理取消、发前拒入及已确定的整项冲突。再评估仅由本地拒绝导致的未知观察。上游失败及 data 为 `missing` / `null` 的有效观察均不补票。Majority 尚无 `Q` 票 data 时，若某具体值的已知票数加上仍可能支持它的本地未知票达到 `Q`，按第 4 行返回 `Unknown`、空 `Value` 与 `ErrMemoryBudget`。也从零票检查能否形成全新值。若已获 `Q` 票，其他票不能推翻这项多数。Unanimity 依本方法规则检查未知票能否阻止或促成 data 发布。已知 data 分裂依原合同省略 data，整项冲突仍由 execution 合同判定。本规则用于执行跨源 revert-data 投影的路径。裁决仍成立时，按原调用表面的语义投影 revert。
- `N=5, Q=3` 的 Majority 验收使用 `revert(x)、revert(x)、revert(missing)、上游失败、本地超 Cap`，按第 4 行返回资源错误并保留已形成的 execution 证据。将第五源替换为上游失败时，交付已佐证的 revert 并省略 data。若保留第五源的本地拒绝，把第三源替换为 `revert(x)`，交付已达门槛的 data。
- 早停后按 §3.3 的结果成立点冻结观察集，并用 §2.1 统计未知字段票。验收用例中前三源锁定 Core，其中两源提供 `/p=x`、一源确认缺失。第四源的观察在观察冻结后、取消送达前到达。本轮仍只有两张字段票，`Q=3` 时省略 `/p`。

**`ErrBodyTooLarge` 限制来源区分**：
- 必须保留触发限制的来源枚举（`local_method_cap` vs `wire_limit`）：仅 `local_method_cap`（及 `ErrMemoryBudget`）在 `pool.retryableReadResponse`、`pool.CallSource`、`pool.shouldRecordFailure`、`accountEmission`、`read.attemptClassifier`、`invocation.finalizeHealth` 六处边界适用 0 重试与健康中性（成功=0、失败=0）；上游先返回 HTTP 5xx 或协议级超 `MaxConnFrame` / 畸形帧保留真实上游/传输故障归因。

### 5.3 订阅子系统（`internal/subscription`）

- **分区拆分**：
  - **拉取与解码工作**（获取区块/日志/回执与校验）归入**调用分区**，复用同一整次工作集预留与 Client 共享重处理槽。每次拉取在入队前从订阅生命周期 `ctx` 派生拉取 `ctx`。正在恢复的拉取经由本项恢复 `ctx` 继承期限。`RequestTimeout > 0` 时，准入等待与获准后的拉取共用同一截止时间。`RequestTimeout == 0` 时继承父 `ctx` 的取消与截止时间，无额外的单次拉取时限。拉取 `ctx` 结束时立即移除等待项并退出，排队中遇到 `Close` 或 `Unsubscribe` 也走同一取消路径。
  - **常驻状态**（事件构造前已取得的提交预留、已提交未消费 FIFO 队列、Head 路径 DAG、窗口审计、终态错误交付预留）归入**常驻分区**，继续严格遵守 `docs/design/subscription-contract.md:148`（已提交 FIFO、最后交付位置、`NextWithBudget` 交接与可独立观察的终态）。
- **出队原因提交点**。在同一次队列状态转换中完成等待项移除及原因记录。若同一提交点已有多个原因，按订阅生命周期取消、父恢复期限、单次 `RequestTimeout`、队列自身拒入或超时的顺序取首个适用原因。生产端使用已提交的原因，后续单次超时不重分类。若订阅终态已由关闭或另一生产结果先行确立，沿用已提交终态。
- **拉取等待失败**。仅单次 `RequestTimeout` 到期且订阅及本项恢复的父 `ctx` 均有效时，移除等待项并将该次拉取按既有请求超时处理。该次无网络请求，计入所属恢复尝试的既有限制、恢复期限和 `RetryDelay`。尚有其他候选工作或恢复机会时保持流活动，从原未提交位置继续。原恢复策略判定恢复终止时才冻结生产终态。队列自身超时、队列满或不可满足的预留在拉取 `ctx` 仍有效时按 `ErrMemoryBudget` 终止该生产流，0 自动重试。父恢复期限先结束时走原恢复终止路径。主动 `Close` 或 `Unsubscribe` 走正常关闭路径，退出等待并保留已经形成的真实终态原因。
- **事件构造与提交**。调用预留覆盖拉取、校验及其暂存对象。生产端在分配独立事件存储或将拉取产物留存到待提交事件前，按可计算的容量上界非阻塞取得常驻预留，覆盖事件和元数据。原对象和新副本重叠期间分别由原调用预留和常驻预留覆盖。可移交的原对象在提交后归常驻所有者；调用预留仍到本轮清理完成才整体归还，不按对象做实时缩账。同一事件需要多次拉取时，逐次把仍需留存的产物移交至已经取得的常驻预留，释放已完成拉取的整次预留，然后申请下一次拉取。入队完整事件、推进已提交位置和版本以及将预留转换为 FIFO 额度属于同一次提交。预留失败时用建流时的终态预留冻结失败原因及最后提交点。构造失败、取消或提交失败时丢弃未提交对象并归还相应额度，已提交位置保持原值。
- **终态交付**。`Terminated` 和 `TerminalError()` 可立即观察生产终态。`Next` 在生产失败时先交付已提交的 FIFO，最后一次性交付带原因及审计的终态。主动关闭沿既有合同释放未消费对象。`Close` 等实际任务退出。
- **控制清理的归属**。订阅创建前从其常驻容量非阻塞取得每源有限控制工作区，覆盖已知订阅 ID 留存及有界 `eth_unsubscribe` 的编码、接收、解包。setup 失败后的已知 ID 补偿共用此所有者；到真实清理返回才归还。其 cap/容量来自同一准备声明，不能仅保留已释放的 setup 凭证，也不能在生命周期取消后无账执行。setup、业务拉取及一般解码仍归调用工作区；未知 ID 的已发送 setup 沿原合同退连接。
- **消费移交**：`NextWithBudget` 先向目的预算非阻塞预留，成功后才出队、推进已交付位置并归还原账本额度。目的拒绝时事件仍在原 FIFO，已交付位置保持原值，可重试。Head 的失败审计若单独移交，其 release 由接收方持有。Logs/Receipts 在拒绝时保留完整事件及审计。消费者对自身获得的 release 负责，即使原生流已关闭。
- **Head 的内部资源接缝**。runtime 提供显式 `Resources → PreparedRound → Round`，订阅包不反向依赖 runtime，也不通过 context 携带预算凭证。建流先持有限 setup entry，再登记状态/桥接并取得来源快照；常驻准入成功时在启动 producer 前归还该 entry。数据轮保留原 `256×response + 16KiB` 工作下限并加入 Heavy 完整工作集，控制轮用 Small 同式准备；每源常驻控制额为完整控制轮加有界订阅 ID。cleanup 的最坏请求信封按 `6×IDBytes + 84` 检查。普通零策略保留既有入口顺序与取消语义。
- **Head 投影与实际退休**。发布前为新增 typed Appended backing 取得局部常驻额度；Next 在原 payload/path/event 所有权仍有效时完成纯投影，之后才移交并退款。不得在出队时再要求一份完整事件额度，否则恰好满额的已提交 FIFO 无法排空。全局流 R 仅在生产任务实际退出且局部持有清零后归还，两个条件同锁判断，回调在锁外执行。
- **Logs/Receipts 组合建流**。原始 filter 在同一 setup entry 取得完整 A 后、D 内检查并编译；退出 D 后，一次取得 Head 与内容容量之和的 R，成功才交接 setup。两份局部预算均实际退休且持有清零后才退组合 R。Header、fetch、resolve 的 checked 声明由订阅包唯一计算，runtime 复用并加完整 Heavy 工作集；setup 与 resident.maxRound 覆盖全部轮次最大值，Head 消息 cap 大于内容 cap 时仍覆盖 Header 转换。
- **内容跨轮交接**。Logs 的 block/同源依赖证明产物先转 R，退出整轮 A 后再进入 receipt 轮，两个轮次共用原请求期限。Receipts 各候选先取得 R 再退出 worker A；协调者另取 resolve A/D，且在复制获选 typed 结果之前取得其独立 R。网络和同源依赖不持 D，不递归获取 A。规范结果超出声明上限为本地资源错误，不归因于 provider 畸形。局部 R 的容量判断与取消原因同锁提交，先前生命周期/父/请求取消不会升级成资源失败；已经提交的 Resource 不被晚取消或 epoch 改写。
- **退出 `256× / 64×` 的放行条件**：仅在替代档位形状限制、工作集估计及峰值回归与终态预留均通过回归验收后才退出旧常数；常驻队列与 DAG 的 `~1×–2× cap` 仍作为待实测校准的估算口径。

### 5.4 可选证据、完整诊断与交付

- sourcecapture 使用 §4.1 的有限可选额度 E，单调用再受其已有策略限制。先满足必需业务准入，再非阻塞尝试留证；不足可截断至零并记录 Truncated/丢弃数，不失败业务。E 覆盖留存及交付复制；同一配置下关闭、开启、填满来源材料 Capture 的必需业务准入与裁决应一致。
- **根证据授权**。内部显式策略已支持已接线 native 读取的 WithResult/WithSourceEvidence。完整 A 后至多一次准备 E，`sourcecapture.Capture` 的确切指针绑定本根；consumeCall 显式传入 ReceiveLimits，read 在构造 invocation 前复核，bounded reference 再核对 context、声明和 invocation。外来 Capture 及长期策略预填的 `EvidenceCapture` 不构成额度凭证，拒绝时不向它写材料。E 为零或已满时只建固定零留存壳，保留原 Limit，逻辑 Record 仅计一次 Dropped/Truncated，不改业务。
- **内部证据金额**。唯一 checked 公式由 sourcecapture 提供。native 的三代声明使用 records=256、itemCap=64KiB、metaCap=4KiB、retained=min(BudgetBytes,records×(itemCap+6×metaCap))、scan=min(retained,itemCap)。SR/SF 为两类记录壳大小，shells=records×(SR+SF)+2×records×max(SR,SF)，单根证据工作额为 `2×(3×retained+shells)+64×scan+64KiB`。内置 adapter 的四代声明通过同一 `ControlledWorksetBytesForGenerations` 多计一代正文与交付壳。三代 payload、固定 Capture backing 和两代交付壳在 native 根退出前共存；两类数组只在首次实际留存时分配，容量各为256，有效总数不超过256。2倍分配、64倍解析和64KiB暂存是显式实验 allowance，仍须 R9/V2 标定，不能当作实际堆或 RSS 上界。
- **完整 Core 诊断已接入内部显式策略**。`FullCoreDiagnostics` 必须与各已配置档位的 `FieldAggregationLimits` 一致；五项分别限制累计路径构造字节、叶子次数、编码值字节、来源引用追加数及最终投影字节。全零表示没有声明，部分声明、整数/backing 溢出和超过共享 JSON 正文上限的投影声明在构造期拒绝。没有公开诊断调参字段。
- adjudication 拥有唯一 `FieldAggregationWorksetBytes`，根一次完整 A、fast 分类、基本调用下限及订阅最大单轮均消费同一金额；raw 基数取响应与累计留存上限的较大者，不在执行途中升级。金额继续保守覆盖原始正文、验证/叶值解码、中间路径、map/候选/source backing、规范化及交付复制；逐叶改造没有降低该声明。系数仍是待标定的实验 allowance，不是 heap/RSS 硬界。
- `AggregateFieldsWithLimits` 与原入口共享唯一算法。路径转义/拼接、叶子 marshal/map 和 source append 均先检查；identical 快路追加仍计数。最终 Core 在 projector 前检查，包含 reference 提前返回及错误路径。运行期本地耗尽终止成功交付为 Unknown/ReasonResourceLimit，保留 N/Q、Prepared、Reference 和真实来源事实，不增加 provider 故障；投影失败撤销顶层投票关系，保留已形成的独立 Reference 证据。默认有限扩展的截断仍可保业务成功。
- **受控交付顺序**。WithResult 的完整复制属于根交付；必要来源材料 Snapshot 和结果捕获独立副本完成后释放 D，再做一次最终取消检查，最后 publishOwned 只转移所有权。即使业务体已经取消，也在原 A/E 仍持有时用 WithoutCancel 借同一 D 完成必要复制，不申请新 A/E 或继续业务。取消同时清零业务返回值和两份 Decision 的 Value/Status/Reason，保留已经形成的事实。受控复制仅直接识别 RevertError 并隔离其可变数据，不调用未知错误的 As/Is/Unwrap/Error。清除私有来源材料 Capture 引用后才退款，Close 不代退。普通 Clone/交付保持既有行为；调用前句柄创建和调用后 Result() 再次复制属于调用方使用已交付结果。
- 留证复制在已有或短 D 段内执行；错误文本和任意回调在 D 外。依赖 Outside 返回后复用原 scope，网络失败不等于恢复 D 失败；可选记录等待 D 时取消只记 Drop，不改业务错误或健康。完整 Core 与来源材料 Capture 的各自限额和验收不能互相替代。
- 早停冻结裁决证据；sourcecapture 是实际发生的原始轨迹，允许在其限额内记录取消期间的迟到材料，但不得回流本轮裁决。阶段旁路钩子随来源材料 Capture 接入收口，不新建第二条业务流程。
- 交付给调用方的结果退出 Client 预留；库内交付前复制与仍被持有的原体必须有归属。普通调用不新增 Release。

### 5.5 其余读取入口的内部接线

R8a 已验收 Generic、Anchor、RawSample 三种显式 entry；凭证在同一账本锁内检查 owner、live、完整 bytes、kind、单次消费及来源材料 Capture 的同一性。Generic 使用注册计划对应的 Small/Dynamic/Heavy 及完整请求、接收和留存声明；未知或写方法保原 ErrInvalidRequest，受控超长方法在查表、保留及错误格式化前拒绝。`AggregateWithLimits` 仍沿唯一非 strict 聚合算法，不改变 Forwarded、pending 或 median 语义。

独立 Anchor 使用完整 Small；原 tag 在 A/D 内先以 9 字节界检查，再 lowercase。`ReferenceForTagBounded` 先校验来源材料 Capture/caps，再建立 basis，显式保留 StandaloneAnchor purpose、参考及祖先的实际 ceiling。失败交付部分 Reference；最终 Reference/结果捕获复制在原 A/E/D 内完成，取消清业务返回值但保事实。

Raw Sample 固定使用完整 Heavy，不新增档位或临时加款。唯一 checked 最低声明以 P/J/d 为请求界、R/I 为业务/身份 ceiling、N 为完整配置源数，计算 Prep=4(d+1)P+256(d+1)J、PerMember=4(P+96)+3(R+1)+3(I+1)+8(R+I)+R+Emission/Observation/两份 RPCError 壳，Minimum=2(Prep+N×PerMember+64KiB)。不足在 entry/Freeze/网络前拒绝；系数仍为实验 allowance，不是 heap/RSS 定理。方法 JSON 转义宽度与参数共同占 P，检查与实际 Freeze 使用同一扣减后的界；参数 J/d 不变。

Sample 不查业务计划、不建立 reference/adjudication、不绑定或消费 WithResult、不准备来源材料 Capture/E。原 Collect 默认资格、latest-tip/cooldown、源顺序和完整 error.data 保留。收集结束后，必要 Response.Clone 使用仍持有的 A 与同一 D，取消后的部分 observations 仍交付；实际退出才归还。

### 5.6 单轮广播的内部接线

SendRawTransaction/SendTransaction 使用独立 Broadcast entry，固定完整 Heavy 及 eth_sendRawTransaction；凭证同锁检查 owner、live、kind、完整额、单次消费及来源材料 Capture 的同一性。唯一 checked 最低额筛查在 entry 前完成，声明不足即拒绝，不临时扩大 A。令 P 为完整 JSON-RPC 请求字节界、R/I 为业务/身份响应界、N 为固定源数；当前最大 uint64 ID 的固定信封占 93 字节，保守 H=96，要求 P≥98 且 J≥1，原始签名交易 T=floor((P−96)/2)。真实 raw 长度必须先于 clone/hash/hex 检查，不能以先前检查过的小输入授权后来的大输入。

最低额为 `2×(Preparation+N×PerMember+2×sizeof(WriteDecision))`，其中 Preparation=256T+8P+64KiB，PerMember=4P+3(R+1)+3(I+1)+12(R+I)+Metadata；Metadata 包含一份 Emission、四份 SourceAnswer/RPCError/CandidateGroup、八份 SourceRef 及 256 字节。全部乘加 checked，256/12/2 与 64KiB 仍是实验 allowance，不是实际 heap/RSS 上界。可选材料 E 独立沿唯一证据金额计入。

完整 A/E 后，用户 BinaryTransaction.MarshalBinary 在 D 外恰一次；产物借给 runtime，界定后才取得唯一 raw 副本。受控编码失败使用固定有界 InvalidRequest 文字，普通文案保持。网络在 D 外；收集返回并 join 后，解释、裁决、材料留存和独立交付仍归原 A 与 WithoutCancel 同 D。任意错误 As/Is/Unwrap/ErrorCode/Error 及 Response.Err 的相关 hook 在 D 外，材料文字回库先限界。最终取消优先返回错误，但保已形成的 WriteAccepted/WriteUnconfirmed 与真实发送事实。

pool 广播上限仅允许 0/0 或双正且不超过共享正文 ceiling；非零先预检全固定 basis，再发送完整一轮，保持无 freshness 过滤、无早停、无自动重试及 Sources option 每次应用的快照语义。Forwarded 本地 cap 终止本次发送，不换下一来源。发前准入失败交付 WriteUnknown 与固定 N/Q/Reason，未计算哈希时 SubmittedHash/Hash 为空。

写资源裁决先校验结构和来源身份，仅 SourceResourceCause 认定的真实本地未知计 L。L=0 保原终局；winner≥Q 保原 Accepted 或 foreign HashMismatch；groups>1 且 winner+L<Q 为稳定 Conflict；其余含 L 为 ResourceLimit，保 SubmittedHash、领先候选 Hash、N/Q、候选与来源关系。已有 Attempted 即保 WriteUnconfirmed。协议错误包裹 Memory、HTTP 错误、取消、能力错误和内部合同失败不计 L；合法 interpretation-local 仅在 Hash/Rejection 皆空时可无候选。资源主错 Join 原 cause 与固定诊断，不在构造时渲染任意错误文字。Unanimity 的 Q 沿现有 Required/floor，不在本片改为默认 N。

### 5.7 同步写入的跨轮所有权

SendTransactionSync/SendRawTransactionSync 使用独立 TransactionSync 根，一个 entry 覆盖广播及所有回执轮次。Aw 从 Broadcast 的完整 Heavy 取得并过写最低额检查，Ar 从 TransactionReceipt 的实际注册计划取得；两者均沿唯一 worksetBytes 包含完整诊断。根 requested 永久为 max(Aw,Ar)，各轮申请此完整最大额，分类和 entry 不随轮次改变。根本身不能作为网络调用凭证。

唯一 checked 跨轮金额为 `R=3Aw+10Ar+64KiB`。三份写工作集覆盖 runtime/direct 共享事实、结果捕获及后续 adapter audit；十份回执工作集覆盖旧 Attempt/Observation 两位置、当前替换重叠、direct Observation 独立副本、结果捕获两位置、后续 audit 两位置、native typed receipt 和后续 geth 投影。固定量包含 session/round/attempt 壳；R 取得前的 session 壳另外计入 B 的结构下限。这仍是名义 allowance；adapter 转换接线已由 R8c 验收，Sync 系数尚无本轮直接进程峰值测量或生产标定，不能据此宣称 heap/RSS 上界。

初始准入先取得同账本 R，再沿共用 FIFO 获得 maxA，并在同 D 用现有输入检查器验证固定 66 字节 receipt hash 的字节、元素、深度和一项依赖能力。全部早于用户编码、clone/hash 与任何 identity/广播。首广播轮借初始 A，后续轮次使用全新 child token 和排队票；旧 token 的 CheckInput、consume、D、E、Await、Release 均不能影响新轮。回调同步完成网络 join 和处理，把产物交给已有 R 后，私有 finish 才归还 A。子 token 的 Release 只撤销能力，不提前退款或倒改已形成广播事实。

E 由根在初始完整 A 时一次申请，子轮继承同一来源材料 Capture，轮间 A=0 时仍保 entry/E/R。首轮独立 helper 内用户 MarshalBinary 在 D 外恰一次，私有 raw/编码中间产物不跨首轮退款；普通路径保原编码与错误顺序，受控负 timeout 在编码前拒绝。等待期限在广播 Accepted 后起算，同时受原 outer deadline 限制。普通和受控 Sync 复用同一轮询内核。

最终只复制和交付时，idle/primed 根凭真实绑定 R 借同一个 D，不复活旧 child、不再申请 A。取消或 Close 后必要尾部使用 WithoutCancel，保已形成写入及回执事实。仅显式借出的 D 计入在用数，先实际归还 slot 再退款；非法回调遗留 D 时立即返回生命周期错误并保 A 至实际 release，不增加普通根 join，也不承诺覆盖自行逃出同步回调的异步网络。最终先清私有来源材料 Capture/context，再由根归还 entry/E/R。

同步写入等**多轮公开操作**不长期占整轮工作容量：有限跨轮状态按常驻生命周期登记，广播与各收据轮次分别一次预留/整体释放，轮询间隙仅保留 WriteDecision、接受哈希、计时/轮次、LastAttempt/LastObservation 及必要交付重叠。根入口限制覆盖外层操作，轮次继承其入口名额，不递归获取另一份名额造成自等。

广播之前校验跨轮容量及至少一轮广播/收据最大工作集能同时装入总额，并按 §4.1 为后续轮次保留前进能力；失败时广播/查询均为零。各轮仍依据实际可用量有界等待，广播只发一次。发前资源拒绝产生新的 LastAttempt，保留此前 LastObservation 和写入进度，以 ErrMemoryBudget 结束。调用方取消优先。每轮固定成员和票数互不借用，轮次结果移交跨轮状态后释放本轮预留。

LastObservation 只在形成方法观察时替换：Accepted/ConflictingCandidates/InsufficientSupport/GuaranteeNotMet，或来源已形成 Validated/Rejected 方法解释。无 Decision、ReasonInternalFailure、纯收发中断、未形成方法判断的协议失败及发前拒入均保留前次观察。两个位置来自同轮时，最终交付各自独立持有的 Decision，复制纳入跨轮预留。沿用原 NotFound 等轮询规则及 ReceiptWait 合同。

### 5.8 geth 适配层的同 owner 调用

R8c1 已验收全部 unary/Sync 的内部显式策略接线。`internal/client/adapterbridge` 只声明有限合同，root `adapter.go` 薄转发；短命 view 共享唯一 owner，不复制锁、registry 或执行状态。完整金额先于 entry 分类取得，随后按 Prepare（原始 shape、From）→一次 native→Finish（To、报告）执行；纯转换使用同一 D。native 不重开 entry、deadline 或 `ResultCapture`。前置失败仅 AdapterErr 且 `ResultCapture` 未消费；native 真正开始才绑定结果捕获并授予一次 E。最终独立结果捕获/audit 复制、取消提交、publish 后才在 D 外调用 observer，最后退款。同步 observer Close 不回溯已发布结果，也不增加普通根 join。ordinary 保持原转换及结果捕获发布顺序。

令 A0 为真实 native 计划的完整金额（含 Full Core 诊断），P/J 为请求字节/项目上限，`Xfrom=256P+256J`（无参为0）、`Xto=256Bto`、`Xfixed=64KiB`，unary 唯一完整额为 `2A0+Xfrom+Xto+Xfixed`。第二 A0 对应独立 native audit，不包含另归 E 的来源材料。Bto：identity/SyncProgress 为0；Header/Transaction/Receipt/BlockReceipts/FeeHistory/Simulate 为 ResponseLimit；Logs 为 max(ResponseLimit,MaxRetainedResponseBytes)；FullBlock 为 ResponseLimit+32771。Sync 使用 `Aw'=Aw+Xfrom+Xfixed`、`Ar'=Ar+Xto` 后的 maxA 与唯一 `R=3Aw'+10Ar'+64KiB`。所有运算 checked，禁止执行中升级额度。

来源材料沿 §5.4 唯一公式扩展为 g=3/4：`B(g)=R×(SR+SF)+(g−1)R×max(SR,SF)`，`E(g)=2×(gU+B(g))+64J+64KiB`。native 保持3代，adapter为独立 audit 一次申请4代及第三份交付数组；不足仅 drop，不补额。受控复制不调用任意 error hooks。

geth 输入检查先于分配型 getter、Hash、Marshal 和 From。固定依赖的五类交易 payload 与 big.Int abs 采用精确只读布局校验，禁止 Interface、unsafe、linkname、cache值读取或任意图遍历；未知布局拒绝，超限按资源失败。库提供的 typed 编码 token 只在首 Broadcast child 的 A/D 内执行一次并清除捕获，私有 raw 不跨 Sync 轮；任意调用方 BinaryTransaction 保持原 D 外边界。报告采用有限35组 omission catalog 去重。

上述256、3/10与固定 allowance 仍为名义声明。[R9c 实测与最终验收](../benchmarks/memory-budget-2026-12-04/README.md) 提供部分 adapter unary/订阅路径的进程峰值证据；Sync 3/10 跨轮 R 有功能与生命周期测试，但本轮矩阵没有直接测量 Sync 进程峰值，不能解释为 heap/RSS 硬界或生产标定。公开配置与零值观测已接通；原17项真实适配链测试已迁至 root 常规 external tests，以公开 Open/Status 验证。临时 overlay 构造桥及脚本已移除，D=1、可变 E 与 MaxCalls=1 等内部可注入边界保留对应直接测试。

R8c2 已验收 Head/Logs/Receipts 的订阅适配接线。bridge 固定256MiB全局 R 与原生订阅 R 共用 Client 账本。setup 完整 A 为原生 setup/maxRound 加 `256*(MaxP+MaxJ)+64KiB`；永久 maxRound 不含一次性 From 扩量。有限 shape 检查返回实际 P/J，whole R 的私有 input 槽先取得 `256*(actualP+actualJ)` 再执行 From，保留到 work/Prepare/native 真退出且清引用。原生 R 成功后先退 setup A/entry，随后才能启动事件 worker，MaxCalls=1 可前进。

固定桥壳与有限 Basis 文本先 reserve 后创建；whole R 内最多8个 exact local token。受控转换额度为 `16*n+64KiB`（四组各4n），ordinary 保留原 `8*n+4096`。local Process 使用同一 D，等待 D 也属活动持有；Release 先封入口，最后实际 Process 退出才退款。Head 仅在目的确实提供 Process 时启用受控投影；等待 Next、目的 Reserve、网络与用户观察均不占 D。whole R 等所有 local 实际退出。

Bind 登记并启动唯一 coordinator，替代原 adapter 最外层 goroutine；Commit 只提出成功请求，setup work 与 callback 退出、最终取消检查完成后才启动三 worker。成功后的 caller setup context 取消不终止流，Client.Close 经登记的 Stop 关闭。退出依次取消/join worker、关闭 native、排空队列、在 fixed D 准备终态、D 外观察并交付 Err、释放 terminal、清图/退 local，run 返回后退 whole R，再 Complete 关闭 Done 并 detach。setup 失败观察在回滚/Complete/detach 后用固定空记录，可同步 Close；已建立订阅的 observer 仍不得同步 Close/Unsubscribe。

### 5.9 未来验证器

Proof/ZK 仅保留接缝，不在本批实施。验证器是纯 Verify(anchor, expectedRequest, witness)，不接触网络/账本；输入须有字节与结构上限，输出/错误有界，核对请求和可信 anchor 绑定，计算有界终止，不在返回对象中保留 witness。其工作集使用已有处理档位与 D；不承诺移到 worker 进程仅需更换函数。

## 6. 实施、验收与发布

### 6.1 按可验收切片推进

下表保留实施阶段及放行合同；Step 1b/2 的接线已由 R1–R9 完成，本轮最小实测见报告，生产标定与发布仍独立。

| 阶段 | 交付 | 放行条件 |
| --- | --- | --- |
| Step 0 / 1a | 已交付的放大消除结构继续保留，补真实峰值与回归门禁 | 区分结构完成与性能验收；历史单次 B/op 不作峰值证据 |
| 历史前置片 | Response 压缩表示收口；HTTP local/wire 最小上限；继续削减已证实的重处理放大 | 保持响应/健康/错误语义，针对实际消费者验收 |
| Step 1b 首片 | native ChainID、默认诊断、HTTP、无参考/依赖；runtime 最小档位/预留能力接 client 根生命周期 | 准备前准入、排队取消、完整信封限长、typed 后释放，实际调用计费归零 |
| Step 1b 扩围 | 参考、Local/Median、eth_call、对象与依赖，全资源矩阵 | N 份相异正文、候选一致共享、D=1 父子、依赖接收/取消、两维代表资格与早停均通过 |
| Step 2 | 双工与订阅常驻所有权，来源材料/完整诊断，Anchor/write/sync/Sample/adapter 全入口 | 单次/连接故障隔离、慢消费者与重 RPC、提交取消、跨轮进展、关闭归零 |
| Step 3 | 实测标定、必要时局部流式化、公开语义与发布 | 分列准入用量、Go 存活堆、HeapInuse、RSS、p95、拒绝率与队列延迟；完成覆盖审计 |

Step 1b 阶段当时只允许内部模式下已验收的 HTTP 读取组合；未支持传输、方法、入口或诊断在任何拨号/链验证/参考/业务请求前拒绝。路径扩围须显式登记，不以一个 ChainID 小闭环代表所有 HTTP 读已完成。当时要求全路径闭合前不公开总预算配置；R9b 已在后续接线闭合后公开。

**历史首片检查点 `64e8a9b3`** 仅验收 native ChainID 的整次根预留生命周期和双接收上限接线：覆盖真实 HTTP 单源/多源、排队/取消、typed 后最终提交、同步回调 Close 及实际退出归零。没有生产默认金额，未完成本节的完整 §5.2 矩阵、共享 D 或峰值验收。当时准入前的 operationContext/owner 回调元数据仍可能出现超过获准名额的短暂高水位；该问题已由 R4 的 entry 前置收敛，同时保留原总 deadline。测试范围和接续任务见路线图，不以局部接线替代整个 Step 1b 放行条件。 该检查点之后的资源裁决切片通过 Strict/canonical 与 eth_call 双维资源裁决验收，以及普通来源材料 Capture 完整观察/早停隔离回归；这些不扩大 native ChainID 之外的根准入能力。

**共同验收**：并发两个准备中的调用无额度升级等待环；入口/队列拒入零发网；参考拒绝保留已形成事实；AAAA+local / AAAB+local 的 Majority/Unanimity 与 eth_call 两维严格按 §5.2；HTTP 等头/读 body、重处理等待、依赖挂起和双工提交前后取消均清理；没有 ctx 截止时间时仍具备受控传输退出路径。结果成立不能提前退款，最终实际调用预留归零；Close 后按 §3.3 等待真实清理，再确认全部归属完成释放。

**订阅/跨轮验收**：4 MiB 拉取与 2 MiB 事件需要同时容纳 6 MiB 对应预留；常驻不足不推进提交位置。RequestTimeout=50ms、队列期限 500ms、容量 60ms 恢复时保留既有恢复语义；队列 49ms 提交超时后，50ms 的请求取消不改写原因。同步广播前跨轮状态与查询工作集不共存则零广播；NotFound → 有观察的 InsufficientSupport → 发前拒入时 LastAttempt 属第三轮、LastObservation 属第二轮。轮询间隙可复用归还的工作容量。

**峰值实验**分别改变来源数 N 和并发调用数 K，覆盖相同/相异候选、5 MiB 级完整块、慢响应/慢订阅、恶意大 error/畸形结构/慢分片、取消突发与持续短程压力。记录工具链、fixture、配置、采样方法、重复次数和噪声；不要用强制 GC 后低谷替代运行峰值。基准入口修复旧提交映射，历史测量出处不改写。

### 6.2 已定的公开与兼容约束

唯一核心字段为 `MaxMemoryBytes uint64`，YAML/JSON 名称为 `max_memory_bytes`。零值仅观测名义预留，不启用该总额的硬拒；正值启用工作集准入。已有传输/订阅限制不因零值消失。是否启用有限默认额或改变零值，独立发布决策。

小于基线、可选证据规则和最小执行容量的正值在构造期以 `ErrInvalidRequest` 报错并给出有限最低容量；操作期拒入沿 `ErrMemoryBudget` 合同。正值在复制/规范化配置前检查借入长度下限，规范化后复核完整拓扑。新 YAML 字段只接受可表示的非负整数，拒绝浮点、指数、字符串、null 和溢出。正值 IPC 路径必须独立于工作目录，可先通过独立 `Normalize` 或 `LoadConfig` 冻结相对路径。内部档位、并发 D、入口名额、快车道、队列、连接与证据额度由显式配置和拓扑的确定性规则推导，不公开成一组调参字段，不探测宿主资源。调用级响应 Cap 覆写及已有订阅策略保留，但仍受总额/连接能力检查。

观测明确区分“已预留额度/峰值”和“实际堆/RSS”，不得命名成精确存活内存。能力不支持与资源不足区分为本地配置/能力错误和 §5.2 的资源错误，不用 ErrAllSourcesDown 掩盖本地拒绝。

### 6.3 名义默认参数与标定边界

各档请求/完整响应上限、结构维度、工作集系数、最小/前进容量、名额、D、连接与证据额度已有可审计的名义计划，统一归 runtime 的 memory_plan.go 与相应唯一金额公式。公开正值默认入口/等待各8、fast各2、D=2、等待期限1s、resident名额为双工成员数+16；它们不随宿主 RAM 或 GOMEMLIMIT 改变。形状和容量限制有确定性反例，R9c 有最小运行峰值/负载证据；生产参数标定、长期回归阈值及非零默认总额仍未决定。

R9a/R9b 已验收同一 `memoryBudget` 的 observe/enforce 内核、纯候选公式及公开 Config/Open、普通生命周期接线。观察句柄只记录固定标量，不授 entry、D、网络或局部预算能力；根释放先封入口，已有借用真实退出后才退款。A/R/Eactual 沿原账本字段，Eaccounted 为 max(Edecl,Eactual)，合计不重复加 Eactual。所有金额变动维护合计峰值；Close 不代退活动额，固定 B/E 保留。金额溢出时保守饱和，只有可证明全部持有者退出才恢复当前精度，历史溢出和不完整标记保持。

公开 `Status().Memory` 固定标量快照分别报告 A/R/E 当前与峰值、活动项/owner、entry/等待、固定类别拒绝及真实出队等待时长。`ObservedRoots` 只计观察模式的业务根，`Entries` 只计受控入口，二者不冒称跨模式相同指标。取消或 Close 不计为资源拒绝。

native 唯一纯公式归 read：令 P/J/d 为请求字节/项目/depth+1，R/I/F/Dp 为响应/身份/参考/依赖 cap，T=max(R,retained)，Q=4dP+256dJ；fixed=2(Q+32T+64KiB+真实固定壳)，member=2(4(P+96)+3((R+1)+(I+1)+(F+1)+(Dp+1))+32(T+I+F+Dp)+真实成员壳+16KiB)，header=2Nhttp(32H+16KiB)。完整额为 fixed+N×member+header，全部运算 checked；32×、增长余量及外层2×均为名义 allowance，R9c 的有限实测不足以证明通用硬界或支持下调。默认 plan 复用该公式和既有 raw/write 下限，最低容量为 B+E+连接 fleet R+2×SmallA+1，不预占未请求的 Heavy/Sync/订阅。borrowed 配置检查只读长度，提供复制和规范化之前的下限；公开接线与真实进程峰值证据见 [R9c 实测与最终验收](../benchmarks/memory-budget-2026-12-04/README.md)。默认有限入口在六流×三源同步通知时曾触发拒绝；最终慢消费成功矩阵按流推送，不承诺任意突发并发成功。

普通 HTTP 在原 lazy Clone 时点使用宿主配置，实际 header 上限以独立短 A 持有至 Body.Close/调用尾端；正值采用库自有 64KiB header、4KiB 读写缓冲、2 个 idle 的有限工厂，完整根已含 header，不重复计额。普通 WS/IPC 以真实 32MiB/256 条/8MiB 默认观察连接代次，不授连接 owner 能力或新增重连屏障；call/pump/watcher 可在 Done 之后继续持 R。普通订阅仍无 Resources 能力，Head+内容只记一组合 R，直到两个局部预算及原 watcher 真退；adapter bridge 另记 R 至原终态清理结束。关闭订阅残留观察器只持账本，不反向保留整个 runtime。

### 6.4 后续优化与接续规则

零值观察、正值准入及名义档位已实现；是否启用非零默认总额或改变零值仍留给标定和发布决定。“95% 零配置”仅是体验目标。公开 rpc.Decision 派生切片改方法独立延后。逐源缩账、方法专属对象解码的进一步流式化及独立 worker 按实测需求另立切片。通用字段诊断已使用借用遍历，但不能据此声称全部方法响应都已消除中间表示放大。

已有私有 memoryBudget 在首片中原位收敛，复用成熟的等待/取消/关闭/溢出规则；删去被替代的准备/参考升级机制，不保留平行 V2。执行日志和人员安排放 docs/tmp，长期合同与当前状态只维护本文/路线图；docs/tmp 不进入 bundle。当前文件归属维护在拓扑文档，后续变更在同一实现上继续验证，不保留平行兼容分支。
