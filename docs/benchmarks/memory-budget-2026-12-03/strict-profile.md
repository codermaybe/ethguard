## BenchmarkMemoryBudgetStrictCanonical_bytes-5242880_5-same-core-inputs-inuse_space.txt

```text
File: bench.test.exe
Build ID: C:\Users\ADMINI~1\AppData\Local\Temp\go-build3973682564\b001\block.test.exe2026-12-03 15:58:04.3821739 +0800 CST
Type: inuse_space
Time: 2026-12-03 15:58:07 CST
Showing nodes accounting for 57.61MB, 99.02% of 58.18MB total
Dropped 46 nodes (cum <= 0.29MB)
      flat  flat%   sum%        cum   cum%
      30MB 51.57% 51.57%       30MB 51.57%  bytes.Clone (inline)
   23.01MB 39.55% 91.11%    23.01MB 39.55%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.NewCanonicalResult
    4.60MB  7.91% 99.02%     4.60MB  7.91%  bytes.growSlice
         0     0% 99.02%     4.60MB  7.91%  bytes.(*Buffer).Write
         0     0% 99.02%     4.60MB  7.91%  bytes.(*Buffer).grow
         0     0% 99.02%     4.79MB  8.24%  encoding/json.(*Encoder).Encode
         0     0% 99.02%        5MB  8.59%  encoding/json.Marshal (inline)
         0     0% 99.02%        5MB  8.59%  encoding/json/v2.Marshal
         0     0% 99.02%    57.93MB 99.57%  github.com/codermaybe/ethguard/internal/ethobject/block.BenchmarkMemoryBudgetStrictCanonical.func1
         0     0% 99.02%     4.60MB  7.91%  github.com/codermaybe/ethguard/internal/ethobject/block.Encode
         0     0% 99.02%     4.79MB  8.24%  github.com/codermaybe/ethguard/internal/ethobject/block.encodeBody
         0     0% 99.02%        5MB  8.59%  github.com/codermaybe/ethguard/internal/ethobject/block.marshalBlockBenchmarkValue
         0     0% 99.02%     9.92MB 17.05%  github.com/codermaybe/ethguard/internal/ethobject/block.memoryBudgetBlock
         0     0% 99.02%       25MB 42.97%  github.com/codermaybe/ethguard/internal/ethobject/block.memoryBudgetObservations
         0     0% 99.02%     4.79MB  8.24%  github.com/codermaybe/ethguard/internal/rpcschema/codec.MarshalNoEscape
         0     0% 99.02%    57.93MB 99.57%  testing.(*B).run1.func1
         0     0% 99.02%    57.99MB 99.68%  testing.(*B).runN
```

## BenchmarkMemoryBudgetStrictCanonical_bytes-5242880_5-same-core-retained-inuse_space.txt

```text
File: bench.test.exe
Build ID: C:\Users\ADMINI~1\AppData\Local\Temp\go-build3973682564\b001\block.test.exe2026-12-03 15:58:04.3821739 +0800 CST
Type: inuse_space
Time: 2026-12-03 15:58:07 CST
Showing nodes accounting for 62.21MB, 99.09% of 62.78MB total
Dropped 46 nodes (cum <= 0.31MB)
      flat  flat%   sum%        cum   cum%
      30MB 47.79% 47.79%       30MB 47.79%  bytes.Clone (inline)
   23.01MB 36.65% 84.44%    23.01MB 36.65%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.NewCanonicalResult
    4.60MB  7.33% 91.77%     4.60MB  7.33%  bytes.growSlice
    4.60MB  7.33% 99.09%     4.60MB  7.33%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.CommitCanonical (inline)
         0     0% 99.09%     4.60MB  7.33%  bytes.(*Buffer).Write
         0     0% 99.09%     4.60MB  7.33%  bytes.(*Buffer).grow
         0     0% 99.09%     4.79MB  7.63%  encoding/json.(*Encoder).Encode
         0     0% 99.09%        5MB  7.96%  encoding/json.Marshal (inline)
         0     0% 99.09%        5MB  7.96%  encoding/json/v2.Marshal
         0     0% 99.09%    62.53MB 99.60%  github.com/codermaybe/ethguard/internal/ethobject/block.BenchmarkMemoryBudgetStrictCanonical.func1
         0     0% 99.09%     4.60MB  7.33%  github.com/codermaybe/ethguard/internal/ethobject/block.Encode
         0     0% 99.09%     4.79MB  7.63%  github.com/codermaybe/ethguard/internal/ethobject/block.encodeBody
         0     0% 99.09%        5MB  7.96%  github.com/codermaybe/ethguard/internal/ethobject/block.marshalBlockBenchmarkValue
         0     0% 99.09%     9.92MB 15.80%  github.com/codermaybe/ethguard/internal/ethobject/block.memoryBudgetBlock
         0     0% 99.09%       25MB 39.82%  github.com/codermaybe/ethguard/internal/ethobject/block.memoryBudgetObservations
         0     0% 99.09%     4.60MB  7.33%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.adjudicationCore
         0     0% 99.09%     4.60MB  7.33%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.canonicalStrict.ResolveCanonicalCorroborated (inline)
         0     0% 99.09%     4.60MB  7.33%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.canonicalStrict.canonicalCore
         0     0% 99.09%     4.60MB  7.33%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.commitProcessed
         0     0% 99.09%     4.79MB  7.63%  github.com/codermaybe/ethguard/internal/rpcschema/codec.MarshalNoEscape
         0     0% 99.09%    62.53MB 99.60%  testing.(*B).run1.func1
         0     0% 99.09%    62.59MB 99.70%  testing.(*B).runN
```

## operation-alloc-space.txt

```text
File: bench.test.exe
Build ID: C:\Users\ADMINI~1\AppData\Local\Temp\go-build3973682564\b001\block.test.exe2026-12-03 15:58:04.3821739 +0800 CST
Type: alloc_space
Time: 2026-12-03 15:58:07 CST
Showing nodes accounting for 102.27MB, 98.79% of 103.52MB total
Dropped 12 nodes (cum <= 0.52MB)
Showing top 20 nodes out of 22
      flat  flat%   sum%        cum   cum%
   46.02MB 44.45% 44.45%    96.63MB 93.35%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.clusterCanonical
   23.01MB 22.23% 66.68%    23.01MB 22.23%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.CanonicalResult.Value (inline)
   23.01MB 22.23% 88.90%    27.61MB 26.67%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.rankClusters
    4.60MB  4.45% 93.35%     4.60MB  4.45%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.CommitCanonical (inline)
    4.60MB  4.45% 97.79%     4.60MB  4.45%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.firstRepresentative (inline)
    0.56MB  0.54% 98.34%     0.56MB  0.54%  runtime/pprof.allFrames
    0.32MB  0.31% 98.65%     1.04MB  1.01%  runtime/pprof.(*profileBuilder).emitLocation
    0.09MB 0.086% 98.73%     2.28MB  2.21%  runtime/pprof.writeHeapInternal
    0.06MB  0.06% 98.79%     2.20MB  2.12%  runtime/pprof.writeHeapProto
         0     0% 98.79%     0.83MB   0.8%  compress/gzip.(*Writer).Write
         0     0% 98.79%   103.52MB   100%  github.com/codermaybe/ethguard/internal/ethobject/block.BenchmarkMemoryBudgetStrictCanonical.func1
         0     0% 98.79%     2.28MB  2.21%  github.com/codermaybe/ethguard/internal/ethobject/block.memoryBudgetHeap
         0     0% 98.79%     4.60MB  4.45%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.adjudicationCore
         0     0% 98.79%   101.23MB 97.79%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.canonicalStrict.ResolveCanonicalCorroborated (inline)
         0     0% 98.79%   101.23MB 97.79%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.canonicalStrict.canonicalCore
         0     0% 98.79%     4.60MB  4.45%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.commitProcessed
         0     0% 98.79%     1.61MB  1.55%  runtime/pprof.(*profileBuilder).appendLocsForStack
         0     0% 98.79%     0.53MB  0.51%  runtime/pprof.(*profileBuilder).build
         0     0% 98.79%     2.28MB  2.21%  runtime/pprof.WriteHeapProfile (inline)
         0     0% 98.79%     2.28MB  2.21%  runtime/pprof.writeHeap (inline)
```

## Profile SHA-256

```json
{
  "BenchmarkMemoryBudgetStrictCanonical_bytes-5242880_5-same-core-inputs.pprof": "6335772fb0d04c027e2e325d742372ba38e5c0503515972d74078db39e7505d6",
  "BenchmarkMemoryBudgetStrictCanonical_bytes-5242880_5-same-core-retained.pprof": "2f00f198b4fd3faa7aa3a7a7b320718ae3ac93930d7497e9c1a420d1dea9c704",
  "heap.pprof": "a747b8b3d8e0d7e593caec3aae4f309dbbba0426262082cae7216b9e1f95c770"
}
```
