# 注册读取方法的运行计划

由方法登记表生成，勿手动编辑。

`@` 后是从零开始的参数位置；`none` 表示该栏没有显式声明，不排除隐含参考或同源核对。`resolver` 是常规裁决方式，`pending` 另列；`canonical` 指规范化的结果表示，不是主链保证。参见[方法与支持规则](../design/method-contracts.md)及[逐方法引用矩阵](moving-tag-matrix.md)。

| 方法 | 锚定 | 区块引用形态 | pending 处理 | resolver | 比较键种类 | 键来源 | result |
| --- | --- | --- | --- | --- | --- | --- | --- |
| eth_chainId | none | none | none | strict | quantity | canonical-bytes | canonical |
| eth_getBlockByHash | none | none | none | strict | method-specific | canonical-bytes | canonical |
| eth_getBlockByNumber | hash@0 | none | local-observation | strict | method-specific | canonical-bytes | canonical |
| eth_getBalance | hash@1 | eip1898 | local-observation | strict | quantity | canonical-bytes | canonical |
| eth_getTransactionReceipt | none | none | none | strict | method-specific | canonical-bytes | canonical |
| eth_getTransactionByHash | none | none | none | strict | method-specific | canonical-bytes | canonical |
| eth_getTransactionByBlockHashAndIndex | none | none | none | strict | method-specific | canonical-bytes | canonical |
| eth_getBlockReceipts | hash@0 | eip1898 | local-reject | strict | method-specific | canonical-bytes | canonical |
| eth_getTransactionCount | hash@1 | eip1898 | local-observation | strict | quantity | canonical-bytes | canonical |
| eth_getBlockTransactionCountByHash | none | none | none | strict | quantity | canonical-bytes | canonical |
| eth_getBlockTransactionCountByNumber | hash@0 | none | local-observation | strict | quantity | canonical-bytes | canonical |
| eth_getStorageAt | hash@2 | eip1898 | local-observation | strict | method-specific | canonical-bytes | canonical |
| eth_getCode | hash@1 | eip1898 | local-observation | strict | method-specific | canonical-bytes | canonical |
| eth_call | hash@1 | eip1898 | local-observation | call-revert | method-specific | none | canonical |
| eth_simulateV1 | hash@1 | eip1898 | local-observation | strict | object | canonical-bytes | canonical |
| eth_estimateGas | hash@1 | eip1898 | local-observation | median | quantity | none | canonical |
| eth_getLogs | height@0.fromBlock,toBlock | none | local-reject | strict | method-specific | canonical-bytes | canonical |
| eth_feeHistory | height@1 | none | local-observation | strict | method-specific | canonical-bytes | canonical |
| eth_gasPrice | none | none | none | median | quantity | none | canonical |
| eth_maxPriorityFeePerGas | none | none | none | median | quantity | none | canonical |
| eth_blobBaseFee | none | none | none | median | quantity | none | canonical |
| eth_blockNumber | none | none | none | strict | quantity | canonical-bytes | canonical |
| eth_createAccessList | hash@1 | eip1898 | local-observation | strict | method-specific | canonical-bytes | canonical |
| net_peerCount | none | none | none | local | quantity | none | canonical |
| eth_syncing | none | none | none | local | object | none | canonical |
| net_version | none | none | none | strict | quantity | canonical-bytes | canonical |
| net_listening | none | none | none | local | object | none | canonical |
