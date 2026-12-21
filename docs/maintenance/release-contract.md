# 发布与验证门禁

推送前在仓库根目录运行 `bash scripts/ci_check.sh pre-push`。它与 [CI](../../.github/workflows/ci.yml) 的三个 Linux job 共用[同一入口](../../scripts/ci_check.sh)。Windows 运行时、发布演练和公网观察分别看对应工作流，不由这条命令代替。

## 环境与命令

在 Linux amd64 准备 Bash 4+、Git、Go、支持 `-race` 的 C 编译器、CPython 3.11.x、curl、tar、xz 和 GNU coreutils。Go 补丁版本取自 [go.mod](../../go.mod)，Python 可用 `ETHGUARD_PYTHON311` 指定。首次使用或工具升级时执行：

```sh
bash scripts/ci_tools.sh
bash scripts/ci_check.sh pre-push
```

[工具入口](../../scripts/ci_tools.sh)复用 `PATH` 中可用的 `jq`、ShellCheck **0.11.0** 和 GoReleaser **2.20.0**。缺失时在 Linux amd64 下载并校验固定版本；也可只装一项，如 `bash scripts/ci_tools.sh goreleaser`。其他架构请将工具放入 `PATH`；快照的本机试运行仍要求 Linux amd64。

脚本自动使用 `${XDG_CACHE_HOME:-$HOME/.cache}/ethguard/bin`；直接运行需要这些工具的 `go test` 时也请把它加入 `PATH`。Go 工具按编译器、系统、架构和工具版本缓存。只读工作流按 job 隔离工具缓存，写权限的 publish 不恢复构建或工具缓存。首次下载和查询漏洞库需要网络，常规测试不要求连接公网 RPC。

下表参数接在 `bash scripts/ci_check.sh` 后。无参等同 `pre-push`。

| 参数 | 范围 |
| --- | --- |
| `dev [PACKAGE...]` | 检查格式，对指定包执行 vet 和一次 race。没指定包时选取本地改动的 Go 包和直接消费者（含测试导入）；模块文件变化选全仓。基线为与上游的共同祖先，无上游时用 `origin/master`，都没有时用 `HEAD`。非 Go 输入变化请显式指定包 |
| `pre-push` | 依次运行 `check`、`analysis`、`test`；不根据改动裁剪 |
| `full` | 在 `pre-push` 基础上加 `snapshot` 和 `coverage`，不发布、不运行百万次变异 |
| `check` | gofmt、tidy、ShellCheck、actionlint、GoReleaser 配置、模型和协议生成物、Python 规则测试、默认及 Windows/amd64 build 和 vet、`anvil` 标签编译（不启动链）、fuzz 目标发现 |
| `analysis` | [golangci-lint](../../.golangci.yml) 默认和 `anvil` 配置、govulncheck。结果取决于查询时的漏洞库 |
| `test` | 全仓一次纯 race，不插桩覆盖率；`^TestVerification` 另跑两遍；对取消、迟到响应、关闭和并发接纳等小场景用 `-race -cpu=1,2 -count=3` 定向施压 |

`master` push 和 PR 的第四个 job `windows` 在真实 Windows 做 build、vet 和双工传输、IPC（含 named pipe）、`ethadapter` 的 race 测试。交叉编译只能提前暴露部分问题。必需状态检查应选择上述四项，不能要求只在特定路径或定时触发的工作流。

**定位失败。** 普通测试用 `-cpu=2`，压力测试用 `-cpu=1,2`；不限制编译、静态分析或构建的 CPU 数。门禁启用 `ETHGUARD_REQUIRE_COMPLETE=1`，必需工具缺失按失败处理，平台、授权和按需测量的跳过规则不变。用 `ETHGUARD_SHUFFLE_SEED=日志中的数字 bash scripts/ci_check.sh test` 重放测试顺序；它不固定 goroutine 调度。可用 `bash scripts/ci_check.sh dev ./internal/verification/facade` 缩小范围。不要用重试成功覆盖首次失败。

## 周检、按需报告与试构建

[维护工作流](../../.github/workflows/maintenance.yml)每周一 UTC 04:00 或手动运行。各项也可用相同的本地入口：

- `fuzz-list` 根据实际测试二进制逐项核对[目标](../../scripts/fuzz.sh)，找不到即失败。常规 `test` 执行 seed 和已提交的反例；`fuzz-smoke` 对每项试跑 100 次；周检 `fuzz` 对 12 项各运行 `1000000x`、并行度 2、超时 10 分钟。失败 corpus 保留 14 天，确认后将反例纳入回归。
- `coverage` 生成一份不带 race 的跨包覆盖率（`-coverpkg=./... -covermode=atomic`）。远端保留 7 天；本地默认只打印总数，可设置仓库外的 `RUNNER_TEMP` 保留 `coverage-cross.out`。不要把实时输出写入工作树，避免干扰工作区快照测试。
- `stress` 将 `test` 中的小场景提高到每种 CPU 配置 10 遍，不重复整套大规模重组测试。两处都先核对每个目标是否能在 race 测试二进制中找到，缺项直接失败。
- `inventory` 只供手动盘点；无直接测试文件不等于没有跨包验证。`deadcode` 可手动执行，周检也保留 14 天报告。当前构建图未使用的 SDK 符号可能有外部消费者，不据此阻断合并。

[发布演练](../../.github/workflows/snapshot.yml)在 `master` push、影响命令或构建配置的 PR 及手动触发时执行 `snapshot`。它使用[发布构建脚本](../../scripts/release_build.sh)，拒绝覆盖已有 `dist/`，成功清理本次输出，失败保留现场。`bash scripts/release_build.sh --keep-artifacts` 保留构建结果；`--verify-artifacts` 仅用 Go 标准库读取同一份 YAML 里的构建矩阵，只读核验 `dist/assets/`，不下载模块、不执行下载物、不要求 GoReleaser。

## 从候选到公开发布

维护者在 `master` 手动触发 [release.yml](../../.github/workflows/release.yml)，输入未占用的 `vMAJOR.MINOR.PATCH`，可带预发布后缀，不接受构建元数据或数字标识前导零。手动触发即授权验证通过后发布该 SHA。不要先打 tag。

1. **prepare 只读。** [候选检查](../../scripts/release_candidate.sh)要求工作树干净、无 `dist/`，HEAD、dispatch SHA 和检查时远端 `master` 一致。同 SHA 的最新一次 `master` push CI 必须已完成且成功，旧的成功不能覆盖更新的失败、取消或进行中状态。检查 tag 和可见 Release 未占用；查询失败不等于不存在。
2. 不重跑常规 CI。与上一非草稿 Release 比较[整模块公开 API](../../scripts/release_api_diff.sh)，报告写入 Summary；首次发布无基线。可本地运行 `bash scripts/release_api_diff.sh PREVIOUS_TAG`。差异供审阅，下载、加载或比较失败会阻断。`release-fuzz` 仅对 `jsonsafe` 和 `rpcschema/codec` 的重点目标运行带 race 的百万次变异，不重复包内单测。
3. 按 [GoReleaser 配置](../../.goreleaser.yaml)构建，运行 Linux amd64 各命令的 `-h`，核对文件集合和 SHA-256。候选 artifact 仅含 18 个二进制及 `checksums.sha256`，保留 14 天。只核对清单中的文件不够：文件和清单项一起缺失也必须失败。
4. **只有 publish 有写权限。** 按 prepare 的 artifact ID 下载，复核传输摘要、提交、版本和完整资产，不重建或执行候选程序。创建 annotated tag 前以写权限复查包括草稿在内的版本占用。未填 tag 的草稿不占版本，也不作为 API 比较或发布说明的基线。从提交历史生成说明，创建草稿并[核对上传结果](../../scripts/release_upload.sh)：名称、上传状态与服务端 SHA-256 摘要必须全部匹配。
5. 所有版本（含 `-beta.N`）均公开为普通 GitHub Release 并核对 Latest。Latest 不代表 API 稳定；升级前请审阅 API 报告和[入口覆盖](method-transport-coverage.md)。Go 的 [`@latest`](https://go.dev/ref/mod#version-queries) 仍优先稳定版本。公共代理索引请求失败只告警，可用 `GOPROXY=https://proxy.golang.org go list -m github.com/codermaybe/ethguard@实际版本` 重试。

## 失败时先查远端状态

- 未创建 tag：检查权限、SHA、CI 和版本占用，修复后从目标 `master` 重新发起。
- 已创建 tag：即使只有 tag 或草稿，模块代理也可能已缓存。不要移动、删除、覆盖 tag 或替换已交付文件。记录实际远端状态，修复版使用新版本号。
- 已公开：工作流另以同一 SHA 和 tag 调用 [live canary](live-canary-contract.md)。观察失败不撤销发布；报告交付也不一定代表观察通过。分别查看 publish 与 canary 的结果。
