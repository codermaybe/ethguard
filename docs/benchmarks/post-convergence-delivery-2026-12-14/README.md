# 大区块交付与未读订阅对照

日期：2026-12-14。基线为 `5418cf64`，对照为收口后的当前工作区。基线快照中 354 个非测试 Go 及 module 文件与该提交核对一致。此次只补测量工具与证据，未更改生产逻辑、资源参数或公开接口。

## 测量口径

- Linux/amd64，Go 1.26.11，`GOMAXPROCS=5`、`GOGC=100`、`GOMEMLIMIT=off`。六个场景各五对进程，旧版和当前版串行交替，共 60 次；负载最全的一组额外反向排序五对，共 10 次。
- 同一 5 MiB 区块，64 笔签名交易，按已知 hash 读取。一个 Client 三个并发调用，每次两个来源都必须准入，每批次恰好六个业务请求、零参考请求、零身份重探测。两版用相同测试夹具；回环 WebSocket 上游的内存不计入客户端进程。
- 先跑完公开 native `BlockByHash` 再按场景并行执行公开 `ethadapter.ToGethBlock`，转换前检查 Heavy 及等待计数为零。这是刻意同步三次转换的测试，不是对 adapter Client 直调、审计回调或生产调度的测量。区块无叔块；转换也验证交易根。
- Head 场景在测量窗口前让同一个 Client 确认两条事件已入队，直到批次返回仍未消费。订阅创建、事件生产与进程热身不计入计时。客户端关闭后资源计数归零。
- 原始证据场景独立启用 `WithSourceEvidence`，每次调用预算 512 KiB，不启用 `WithResult`。两个来源各保留 64 KiB 前缀，逐一比对字节摘要并验证截断标记。每次报告 131,214 B 证据（含元数据），每批 393,216 B 原文、12 个丢弃记录和 3 个标记截断的调用。Head 场景报告 39,634 B 受跟踪订阅留存。

## 前后对照

中位数，基线 → 当前。分配是每次成功读取的累计分配；HeapAlloc、RSS、时间是整个三次调用批次的客户端进程量。大约每 2 ms 采样一次，采样最大值不是硬上界。

| 场景 | 累计分配 MiB/次 | 分配次数/次 | HeapAlloc 峰值 MiB | RSS 峰值 MiB | 批次耗时 ms | CPU ms |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| native | 98.27 → 98.28 | 57,799 → 57,824 | 90.80 → 87.36 | 111.78 → 108.38 | 752 → 762 | 1,867 → 1,875 |
| native + 原始证据 | 98.52 → 98.52 | 57,834 → 57,835 | 81.83 → 85.26 | 110.52 → 109.25 | 744 → 757 | 1,832 → 1,866 |
| native + 未读 Head | 98.27 → 98.27 | 57,797 → 57,822 | 84.83 → 87.17 | 107.45 → 111.67 | 743 → 761 | 1,843 → 1,862 |
| geth | 106.11 → 106.11 | 61,183 → 61,166 | 85.90 → 87.28 | 113.40 → 110.34 | 800 → 775 | 1,956 → 1,998 |
| geth + 未读 Head | 106.09 → 106.10 | 61,169 → 61,142 | 81.90 → 86.30 | 113.19 → 111.46 | 776 → 756 | 1,905 → 1,877 |
| geth + 未读 Head + 原始证据（10 对合并） | 106.34 → 106.36 | 61,173 → 61,204 | 84.91 → 87.62 | 110.65 → 112.99 | 766 → 794 | 1,897 → 1,976 |

输入 SHA-256 为 `7cef0d1bde667f44542f5b692d7ee4ab0b77d50685b43fd7767bc4d778b9934e`，官方正文 SHA-256 为 `b45f56b516bab41786ab93dc5ce210a4c7d447f11e7ef8c9383be6544c3f7a1e`，所有正式样本一致。两版等量工作下累计分配基本持平。当前版 geth 转换阶段约额外分配 7.83 MiB/次；native 路径单独启用证据约增加 0.24 MiB/次。

组合场景原顺序耗时 741 → 796 ms，反向顺序 806 → 789 ms，不能据此认定稳定提速或回退。合并样本在强制 GC 后，持有三个 geth 对象以及裁决和证据、尚未关闭 Head 时，客户端整个堆中位数均为 23.91 MiB；放弃输出并关闭 Client 后约 0.53 MiB。后者是堆检查点，不是 RSS。没有据此调整限额；本轮不包含大内容订阅、真实 provider 或生产容量标定。

## 验证范围

最终源码的 5 MiB 组合场景、原有 HTTP hash-only 三源场景及 memorybench 包测试通过。5 MiB 场景在 race 插桩下的两次尝试各触发额外传输重试，未满足六次请求的等量门槛；用同构的 256 KiB 组合场景补验，定向 `-race` 三次通过。race 数据未计入表中；未重跑全仓或协议生成门禁。

## 复现

在两棵树使用相同的 delivery 测量文件及 fixture，分别运行 `go test -c -o <binary> ./internal/verification/memorybench`。然后在当前工作区运行：

```sh
GOGC=100 GOMEMLIMIT=off python3 scripts/admission-memory-measure.py \
  --baseline-binary /tmp/baseline.test --current-binary /tmp/current.test \
  --output /tmp/delivery-results --repeat 5 --shapes fullblock-delivery \
  --modes native native-evidence native-head geth geth-head geth-head-evidence
```

[正式原始数据](measurements.json)和[反向排序原始数据](order-check.json)随报告保存。反向排序的 runner 标签随实参交换，其中 `baseline` 代表当前版，`current` 代表基线；汇总表已经按实际版本还原。各进程日志留在本机 `/tmp/ethguard-delivery.RKtMO5/`。
