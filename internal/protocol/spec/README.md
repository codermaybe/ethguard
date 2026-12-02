# 官方协议来源与审定材料

本目录服务于[协议生成合同](../../../docs/design/protocol-generation.md)。生产使用生成的 Go 定义和 codec；本目录保留生成、复审和独立验证需要的固定官方来源。

- `SOURCE.json` 固定官方仓库 commit、发布版本、精确下载地址和文件 SHA-256；`eels/`、`eips/`、`rlp/`、`types/` 保存选定原文与相应许可证。
- `manifest.json` 选择协议根，并独立声明 Go 命名、表示和接受域兼容规则。字段顺序、交易 envelope 和签名表达式从官方原文提取。
- `reviewed.json` 固定人工审定的完整 IR 摘要。IR 包含完整 RLP、整数、字节和 frozen 模块的源码及 AST 指纹；更新来源身份不能代替语义复审。这些依赖经人工审定，不宣称其全部 Python 语义已自动翻译。
- `archives/` 保存依赖发布归档，用于核对来源身份及重建离线参考执行环境；不是生产运行依赖。
- `vectors/` 保存固定官方材料和官方 Python 参考执行结果。向量生成工具身份随产物记录，结构向量不证明交易的执行有效性。

### 上游依赖清单与参考执行环境

`archives/{eels,rlp,types}/` 中的 `.txt` 文件逐字节保留上游的 `uv.lock` 和 `pyproject.toml`，供离线复核。`SOURCE.json` 记录原始 URL 或发行归档成员、SHA-256 和本地路径。升级快照时，生成器测试会对照 EELS 锁文件核验四份 `from_lock` 归档及参考执行使用的 PyCryptodome wheel 的版本、URL 和哈希。

EthGuard 维护参考向量使用的六个 Python 包由 [`requirements.txt`](../testdata/requirements.txt) 显式固定。升级其中的包时需核对受影响的来源并运行对应的向量生成器。普通 Go 构建使用已生成的 Go 代码。

生成工具链固定 **Python 3.11 minor**，接受 3.11.x，拒绝其他 minor。普通构建和运行不需要 Python。在仓库根目录运行：

```text
python internal/protocol/gen/generate.py
python internal/protocol/gen/generate.py --check
python -m unittest discover -s internal/protocol/gen -p "test_*.py"
```

默认入口重建 Go 和审计产物，`--check` 只读验证一致性；两者均不会覆盖既有 `reviewed.json`。来源升级需显式复审提取规则、可信原语和兼容策略，再更新审定摘要、重生向量与产物并执行合同门禁。

官方原文和固定 fixtures 的唯一 owner 是本目录及 SOURCE.json。原语 testdata 不再保存第二套 EELS/RLP/EIP/ERC 源码。修改来源后，必须重新审定支持的语义并实际重建参考向量；只更新 SOURCE/reviewed 不会刷新向量身份。普通 generate --check 完全离线；参考执行维护使用 `python internal/protocol/gen/oracle_vectors.py`，只有显式 --download-runtime 才恢复缺少的固定参考 wheel。
