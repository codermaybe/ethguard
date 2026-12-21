# 发布与验证门禁

发布一个版本，交付的是**指定提交构建并核验过的同一组文件**。本机检查、远端 CI、候选构建、GitHub Release 和发布后观察分别回答不同问题。判断某一版本是否发布，查该版本的 [release 工作流](../../.github/workflows/release.yml)、tag 指向、Release 可见性和下载摘要，不沿用上个版本的通过记录。

## 选择检查入口

在仓库根目录用 Bash 4+ 调用脚本。Linux 入口由 [ci_check.sh](../../scripts/ci_check.sh) 实现；[ci.yml](../../.github/workflows/ci.yml) 决定哪些阶段在远端实际运行。

| 目的 | 命令 | 检查范围 |
| --- | --- | --- |
| 快速检查 | `bash scripts/quality_check.sh` 或 `bash scripts/ci_check.sh quality` | gofmt、tidy、公开模型与审计文件、响应读取与投影生成物、协议生成与 Python 规则测试、vet、带 `anvil` 标签编译；不启动链 |
| 本地推送前检查 | `bash scripts/ci_check.sh` | 与 Linux push 相同的配置、GoReleaser snapshot、质量、覆盖率、race、verification、build、link-time、lint 和漏洞检查；质量阶段还执行 Windows/amd64 交叉 build/vet，不模拟 Windows 运行时或真实 named pipe |
| 单独诊断 | `bash scripts/ci_check.sh STAGE` | `release-config`、`release-assets`、`quality`、`coverage`、`verification`、`build`、`linktime`、`lint`、`govulncheck`、`race`，或 `release` |
| 发布前质量检查 | `bash scripts/release_check.sh` 或 `bash scripts/ci_check.sh release` | quality、lint、build、不带覆盖率的全仓 race、govulncheck；这些阶段分别在普通 push 的对应 job 中执行；不重复 CI coverage，不构建发布资产 |
| 比较公开 API | `bash scripts/release_api_diff.sh PREVIOUS_TAG` | 在 `release-evidence/` 写入两版整模块导出和差异，含删除的包；使用当前模块指定的工具链。差异供审阅，下载、加载、导出或报告失败则阻塞 |
| 试构建 | `bash scripts/release_build.sh` 或 `bash scripts/ci_check.sh release-assets` | Linux amd64 上构建 snapshot、验摘要、运行六个本机 `-h` 并复验；拒绝覆盖 `dist/`，成功后删除新建目录，失败保留 |
| 交接产物 | `bash scripts/release_build.sh --keep-artifacts` / `bash scripts/release_build.sh --verify-artifacts` | 前者构建并保留；后者只读核对 `dist/` 中预期文件、清单成员和 SHA-256，不执行二进制、不需要 GoReleaser |

**准备环境。** Go 版本取自 [go.mod](../../go.mod)。quality 用 CPython 3.11.x，可用 `ETHGUARD_PYTHON311` 指定。无参、`coverage`、`release` 阶段要求 PATH 上有可执行的 `jq`，因为候选门禁的 Go 测试实际调用 Bash 和 jq。`release-config` 和构建要求 GoReleaser OSS v2.20.0；构建与复验用 `sha256sum`。候选还需 `git`、`gh` 及工作流授权。首次下载工具链、模块、固定工具及查询 `vuln.go.dev` 需要相应网络权限；不等于测试会请求公网 RPC。

## 如何读 CI 结果

`master` push 和 PR 的 Linux `test` job 调用的是 `coverage`，不是无参入口。判断插桩范围以实际参数为准：

| 运行 | Go 测试参数（均设 `ETHGUARD_REQUIRE_COMPLETE=1`） | 在哪里运行 |
| --- | --- | --- |
| 包内覆盖率，同时查 race | `go test -race -covermode=atomic -coverprofile="$coverage_dir/coverage.out" ./...` | CI `coverage`、本地 `coverage` 和无参入口 |
| 跨包覆盖率，**不带 race** | `go test -covermode=atomic -coverpkg=./... -coverprofile="$coverage_dir/coverage-cross.out" ./...` | 同上 |
| 全仓 race，**不带覆盖率** | `go test -race ./...` | 本地无参入口、CI `release-race` 和 `release`；CI `coverage` 不包含这一轮 |

两份 profile 描述不同插桩范围，不能相加。`coverage_dir` 在 CI 中为 `$RUNNER_TEMP`，两份文件作为 `coverage` artifact 保留 7 天；本地使用脚本临时目录，退出清理。手动运行时也请把覆盖率文件和实时日志写到仓库外，避免 `specsync` 复制和校验工作区快照时文件发生变化。测试超时本身不是 data race 报告。

- `verification` 在 `internal/verification/integration` 对 `^TestVerification` 使用 `-race -count=2 -shuffle=on`。`build` 覆盖全模块。`linktime` 核对原生依赖图不链接 geth 或 `ethadapter`，另检查内部 geth 对照及传输测试。
- `release-config` 检查 GoReleaser 配置、脚本语法和 Actions（actionlint v1.7.12）。[lint](../../scripts/lint.sh) 以 golangci-lint v2.15.0 按[仓内规则](../../.golangci.yml) 扫描默认和 `anvil` 两种构建，包括测试和生成代码；`GOLANGCI_LINT` 指定的版本不符会失败。[govulncheck](../../scripts/govulncheck.sh) 固定 v1.9.0，判断当前调用图的可达风险，不担保所有传递依赖无漏洞。
- `quality` 先执行 `GOOS=windows GOARCH=amd64 go build ./...` 和 `go vet ./...`，因此 Windows 测试文件的编译/静态分析错误会在 Linux push 前暴露；Windows runner 仍独立执行 build、vet、双工传输、IPC 与 `ethadapter` race，以及真实 named pipe 测试。交叉检查不能替代 Windows 运行时验证。
- `release-race` 调用和发布候选相同的 `run_race_suite`；普通 push 不会再把无覆盖率 race 留到手动 release 才执行。
- `release-assets` 在普通 push、PR 和本地无参入口中调用与发布工作流相同的 `release_build.sh`，验证 GoReleaser snapshot、18 个二进制、SHA-256 和 Linux amd64 `-h` smoke。它不创建 tag、不发布 Release；正式发布仍只允许手动 dispatch。
- 定时 CI 额外执行 12 个非 race fuzz 目标，覆盖 JSON、响应解码、WebSocket 读写帧、IPC 消息边界、对象编码和 wire 规范化；发现的 corpus 随任务归档 14 天。fuzz 是阻塞项，deadcode 只报告。定时和发布 fuzz 均按每目标 `-fuzztime=1000000x -parallel=2 -timeout=10m` 计数，反例、引擎错误和超时均需处理。

## 授权、候选与公开发布

维护者在 `master` 手动 dispatch `release.yml`，输入未占用的 `vMAJOR.MINOR.PATCH`，可带 `-` 预发布标识，不接受构建元数据或数字标识前导零。dispatch 即授权验证通过后发布该 SHA；不预先打 tag，推送分支或 tag 都不启动发布。

**候选阶段只有读权限。** [候选检查](../../scripts/release_candidate.sh) 要求 checkout 干净、无 `dist/` 和 `release-evidence/`、HEAD 与 dispatch SHA 及检查时的远端 `master` 一致，该 SHA 有成功的 `master` push CI，目标 tag 和 Release（含草稿）未占用。读取远端或检查工作区失败不能按「不存在」处理。

候选执行发布质量检查、与上一非草稿 Release 的 [API 比较](../../scripts/release_api_diff.sh)（首次发布注明无基线）、`jsonsafe` 的 `FuzzValidate` 与 `rpcschema/codec` 的 `FuzzNormalize` 两项 **race fuzz**，以及[构建与 smoke](../../scripts/release_build.sh)。[构建配置](../../.goreleaser.yaml) 生成 `soak`、`rpcsample`、`shapeprobe`、`specbundle`、`specdiff`、`specsync` 各自的 `linux_amd64`、`linux_arm64`、`darwin_arm64` 文件。运行帮助仅覆盖 Linux amd64。

`release-candidate-<run_id>-<attempt>` 保留 14 天，包含带权限的 `payload.tar`、manifest、API 报告、notes、检查日志及校验和。manifest 绑定版本、提交、前版、run 和 payload 摘要。失败也可能上传部分诊断；有 artifact 不代表候选合格。

**只有 publish 能写远端。** 它下载同一轮候选，复核 SHA、版本、run、证据及 payload，不重新编译。创建 annotated tag 与草稿后，上传并回下载核对 **18 个二进制和 `checksums.sha256`**。所有版本（包括 `-beta.N`）统一公开为普通 GitHub Release 并标为 Latest，再核对 Latest 的 tag、非草稿和非预发布状态。Latest 不代表 API 稳定；升级前请审阅 API 报告和[入口覆盖](method-transport-coverage.md)。

**Go 模块索引独立于 GitHub Latest。** 发布后工作流按确切 tag 请求 Go 公共代理，[pkg.go.dev](https://pkg.go.dev/about#adding-a-package) 异步收录。请求失败只告警，可用 `GOPROXY=https://proxy.golang.org go list -m github.com/codermaybe/ethguard@v0.0.1-beta.6` 重试（替换为实际 tag）。`-beta.N` 在 Go 中仍是预发布版本；[Go 的 `@latest`](https://go.dev/ref/mod#version-queries) 优先选择无预发布后缀的版本，没有时才选择最高预发布版本。

## 失败时先查远端状态

- 未创建 tag：保留诊断，检查权限、SHA、CI 和版本占用，修复后从目标 `master` 重新发起。
- 已创建 tag：即使只有 tag 或草稿，模块代理也可能已缓存。不要移动、删除、覆盖 tag 或替换已交付文件。记录实际远端状态，修复版使用新版本号。
- 已公开：工作流另以同一 SHA 和 tag 调用 [live canary](live-canary-contract.md)。观察失败可使工作流失败，不撤销已发布版本；工作流成功也不必然表示观察通过。区分 publish 与 canary 的结果。
