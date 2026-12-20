# 执行协议的固定材料

这里保存[原生协议生成与原语验证](../../../docs/maintenance/protocol-generation.md)共用的来源，不是 RPC schema。普通 Go 构建使用已提交的 Go 产物，无需 Python、下载或解释这些文件。

| 材料 | 审阅时核对 |
| --- | --- |
| [SOURCE.json](SOURCE.json) | EELS `b4520550591e1fdac0d18424f10c7d34e9cb3887`、EIP/ERC、ethereum/tests、ethereum-rlp 0.1.6、ethereum-types 0.4.1 的版本、原始 URL／归档成员、SHA-256 和相应许可证。原文与 fixtures 不作本地修订。 |
| [archives/](archives/) | 发布归档，以及以 `.txt` 保存的上游 `uv.lock` 和 `pyproject.toml`。核对 EELS 锁定的依赖及参考执行使用的 wheel，不把它们加入生产依赖。 |
| [manifest.json](manifest.json) | 选择的协议根、Go 表示、历史存在性和范围政策。协议声明顺序、envelope 与签名表达式另从原文提取。 |
| [reviewed.json](reviewed.json) | 人工审定的中间表示摘要，含 RLP、整数、字节和 frozen 模块的源码与 AST 身份。普通生成不会重新批准它。 |
| [vectors/](vectors/) | 固定测试材料和独立执行的 [official-python.json](vectors/official-python.json)，不是用生成的 Go 代码回填的期望值。 |

## 参考执行环境

普通 `go run ./internal/protocol/gen --check` 只核对来源、审定、向量身份和产物。重建 `official-python.json` 才需要在仓库根目录运行 `python internal/protocol/gen/oracle_vectors.py`。使用 CPython 3.11.x；当前 `oracle_runtime` 固定为 PyCryptodome 3.23.0 的 Windows amd64 wheel。仅在需要恢复该环境时给此命令加 `--download-runtime`，它核对归档和本地解包内容。不要用系统安装的替代库冒充固定环境。

[原语参考环境](../testdata/requirements.txt)另有用途，不是这个命令的依赖安装清单。来源更新、两组向量重建和再生成入口见[协议维护指南](../../../docs/maintenance/protocol-generation.md)。
