# 2026-09-26 mainnet 响应形状探查（shapeprobe 归档）

[shapeprobe](../../../cmd/shapeprobe/) 从 4 个公开主网端点采集读取响应。预查询 `eth_blockNumber` 的最低高度 `0x18da226`（26059302）用于固定 `eth_feeHistory` 与 `eth_getLogs` 的请求，不保证重跑时得到相同响应。

[观察报告](report.md)说明采集与复现范围。[批次信息](batch.json)和[索引](index.json)用于定位[逐端点记录](records/)及摘要。「现有归一化未接受」只描述采集当时的观察，不是当前兼容性结论或测试预期。不同类型的证据见[验证与采集](../../maintenance/method-verification-pipeline.md)。
