## BenchmarkMemoryBudgetAggregateFields_bytes-5242880_5-different-extensions-inputs-inuse_space.txt

```text
File: bench.test.exe
Build ID: C:\Users\ADMINI~1\AppData\Local\Temp\go-build3338589732\b001\block.test.exe2026-12-03 15:57:07.318612 +0800 CST
Type: inuse_space
Time: 2026-12-03 15:57:15 CST
Showing nodes accounting for 34.85MB, 98.93% of 35.23MB total
Dropped 41 nodes (cum <= 0.18MB)
      flat  flat%   sum%        cum   cum%
      30MB 85.16% 85.16%       30MB 85.16%  bytes.Clone (inline)
    4.60MB 13.06% 98.22%     4.60MB 13.06%  bytes.growSlice
    0.25MB  0.71% 98.93%     0.38MB  1.07%  encoding/json/v2.makeStructFields
         0     0% 98.93%     4.60MB 13.06%  bytes.(*Buffer).Write
         0     0% 98.93%     4.60MB 13.06%  bytes.(*Buffer).grow
         0     0% 98.93%     4.73MB 13.42%  encoding/json.(*Encoder).Encode
         0     0% 98.93%     5.13MB 14.55%  encoding/json.Marshal (inline)
         0     0% 98.93%     5.13MB 14.55%  encoding/json/v2.Marshal
         0     0% 98.93%     0.25MB  0.71%  encoding/json/v2.makeMethodArshaler.func3
         0     0% 98.93%     0.38MB  1.07%  encoding/json/v2.makeStructArshaler.func1
         0     0% 98.93%     0.25MB  0.71%  encoding/json/v2.makeStructArshaler.func2
         0     0% 98.93%     0.25MB  0.71%  encoding/json/v2.marshalEncode
         0     0% 98.93%     0.25MB  0.71%  github.com/codermaybe/ethguard/internal/ethobject/block.AdmitBlock
         0     0% 98.93%     9.98MB 28.32%  github.com/codermaybe/ethguard/internal/ethobject/block.BenchmarkMemoryBudgetAggregateFields.func1
         0     0% 98.93%       25MB 70.97%  github.com/codermaybe/ethguard/internal/ethobject/block.BenchmarkMemoryBudgetAggregateFields.func1.1
         0     0% 98.93%     4.60MB 13.06%  github.com/codermaybe/ethguard/internal/ethobject/block.Encode
         0     0% 98.93%     4.66MB 13.24%  github.com/codermaybe/ethguard/internal/ethobject/block.encodeBody
         0     0% 98.93%     5.13MB 14.55%  github.com/codermaybe/ethguard/internal/ethobject/block.marshalBlockBenchmarkValue
         0     0% 98.93%     9.98MB 28.32%  github.com/codermaybe/ethguard/internal/ethobject/block.memoryBudgetBlock
         0     0% 98.93%       25MB 70.97%  github.com/codermaybe/ethguard/internal/ethobject/block.memoryBudgetObservations
         0     0% 98.93%     4.73MB 13.42%  github.com/codermaybe/ethguard/internal/rpcschema/codec.MarshalNoEscape
         0     0% 98.93%     0.19MB  0.53%  runtime.main
         0     0% 98.93%     0.44MB  1.25%  sync.(*Once).Do (partial-inline)
         0     0% 98.93%     0.44MB  1.25%  sync.(*Once).doSlow
         0     0% 98.93%    34.98MB 99.29%  testing.(*B).run1.func1
         0     0% 98.93%    35.04MB 99.47%  testing.(*B).runN
```

## BenchmarkMemoryBudgetAggregateFields_bytes-5242880_5-different-extensions-retained-inuse_space.txt

```text
File: bench.test.exe
Build ID: C:\Users\ADMINI~1\AppData\Local\Temp\go-build3338589732\b001\block.test.exe2026-12-03 15:57:07.318612 +0800 CST
Type: inuse_space
Time: 2026-12-03 15:57:15 CST
Showing nodes accounting for 42.50MB, 98.98% of 42.93MB total
Dropped 43 nodes (cum <= 0.21MB)
      flat  flat%   sum%        cum   cum%
   37.14MB 86.51% 86.51%    37.14MB 86.51%  bytes.Clone (inline)
    4.60MB 10.72% 97.23%     4.60MB 10.72%  bytes.growSlice
    0.50MB  1.17% 98.39%     7.71MB 17.95%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.collectFieldCandidates
    0.25MB  0.59% 98.98%     0.38MB  0.88%  encoding/json/v2.makeStructFields
         0     0% 98.98%     4.60MB 10.72%  bytes.(*Buffer).Write
         0     0% 98.98%     4.60MB 10.72%  bytes.(*Buffer).grow
         0     0% 98.98%     4.73MB 11.01%  encoding/json.(*Encoder).Encode
         0     0% 98.98%    12.27MB 28.57%  encoding/json.Marshal (inline)
         0     0% 98.98%    12.27MB 28.57%  encoding/json/v2.Marshal
         0     0% 98.98%     0.25MB  0.59%  encoding/json/v2.makeMethodArshaler.func3
         0     0% 98.98%     0.38MB  0.88%  encoding/json/v2.makeStructArshaler.func1
         0     0% 98.98%     0.25MB  0.59%  encoding/json/v2.makeStructArshaler.func2
         0     0% 98.98%     0.25MB  0.59%  encoding/json/v2.marshalEncode
         0     0% 98.98%     0.25MB  0.58%  github.com/codermaybe/ethguard/internal/ethobject/block.AdmitBlock
         0     0% 98.98%     9.98MB 23.24%  github.com/codermaybe/ethguard/internal/ethobject/block.BenchmarkMemoryBudgetAggregateFields.func1
         0     0% 98.98%    32.71MB 76.18%  github.com/codermaybe/ethguard/internal/ethobject/block.BenchmarkMemoryBudgetAggregateFields.func1.1
         0     0% 98.98%     4.60MB 10.72%  github.com/codermaybe/ethguard/internal/ethobject/block.Encode
         0     0% 98.98%     4.66MB 10.86%  github.com/codermaybe/ethguard/internal/ethobject/block.encodeBody
         0     0% 98.98%     5.13MB 11.94%  github.com/codermaybe/ethguard/internal/ethobject/block.marshalBlockBenchmarkValue
         0     0% 98.98%     9.98MB 23.24%  github.com/codermaybe/ethguard/internal/ethobject/block.memoryBudgetBlock
         0     0% 98.98%       25MB 58.23%  github.com/codermaybe/ethguard/internal/ethobject/block.memoryBudgetObservations
         0     0% 98.98%     7.71MB 17.95%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.AggregateFields
         0     0% 98.98%     7.14MB 16.63%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.mustMarshal
         0     0% 98.98%     4.73MB 11.01%  github.com/codermaybe/ethguard/internal/rpcschema/codec.MarshalNoEscape
         0     0% 98.98%     0.44MB  1.02%  sync.(*Once).Do (partial-inline)
         0     0% 98.98%     0.44MB  1.02%  sync.(*Once).doSlow
         0     0% 98.98%    42.68MB 99.42%  testing.(*B).run1.func1
         0     0% 98.98%    42.75MB 99.56%  testing.(*B).runN
```

## operation-alloc-space.txt

```text
File: bench.test.exe
Build ID: C:\Users\ADMINI~1\AppData\Local\Temp\go-build3338589732\b001\block.test.exe2026-12-03 15:57:07.318612 +0800 CST
Type: alloc_space
Time: 2026-12-03 15:57:15 CST
Showing nodes accounting for 221.13MB, 98.57% of 224.34MB total
Dropped 41 nodes (cum <= 1.12MB)
Showing top 20 nodes out of 40
      flat  flat%   sum%        cum   cum%
   84.95MB 37.87% 37.87%    84.95MB 37.87%  encoding/json/jsontext.(*decoderState).fetch
   28.34MB 12.63% 50.50%    81.54MB 36.35%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.collectFieldCandidates
   28.24MB 12.59% 63.09%    28.24MB 12.59%  bytes.Clone (inline)
   27.48MB 12.25% 75.34%    27.48MB 12.25%  encoding/json/v2.makeString
   26.19MB 11.68% 87.01%    26.19MB 11.68%  encoding/json/jsontext.Token.String (inline)
   24.77MB 11.04% 98.05%    24.77MB 11.04%  slices.Grow[go.shape.[]uint8,go.shape.uint8] (inline)
    0.44MB   0.2% 98.25%    31.66MB 14.11%  github.com/codermaybe/ethguard/internal/jsonsafe.walk
    0.31MB  0.14% 98.39%   222.17MB 99.03%  github.com/codermaybe/ethguard/internal/rpccall/adjudication.AggregateFields
    0.13MB 0.058% 98.45%    27.61MB 12.31%  encoding/json/v2.makeStringArshaler.func2
    0.13MB 0.056% 98.50%    31.22MB 13.92%  encoding/json.(*Decoder).Token
    0.09MB  0.04% 98.54%     2.16MB  0.97%  runtime/pprof.writeHeapInternal
    0.06MB 0.028% 98.57%     2.08MB  0.93%  runtime/pprof.writeHeapProto
         0     0% 98.57%   108.60MB 48.41%  encoding/json.(*Decoder).Decode
         0     0% 98.57%    53.08MB 23.66%  encoding/json.Marshal (inline)
         0     0% 98.57%    24.77MB 11.04%  encoding/json/internal/jsonwire.AppendQuote
         0     0% 98.57%     4.90MB  2.18%  encoding/json/jsontext.(*Decoder).ReadToken (inline)
         0     0% 98.57%    80.05MB 35.68%  encoding/json/jsontext.(*Decoder).ReadValue (inline)
         0     0% 98.57%     4.90MB  2.18%  encoding/json/jsontext.(*decoderState).ReadToken
         0     0% 98.57%    80.05MB 35.68%  encoding/json/jsontext.(*decoderState).ReadValue
         0     0% 98.57%       75MB 33.43%  encoding/json/jsontext.(*decoderState).consumeArray
```

## Profile SHA-256

```json
{
  "BenchmarkMemoryBudgetAggregateFields_bytes-5242880_5-different-extensions-inputs.pprof": "f72fad0e1896f4a258aae0012fc435b4fbad0b01698c100952a6b9c01c3775a0",
  "BenchmarkMemoryBudgetAggregateFields_bytes-5242880_5-different-extensions-retained.pprof": "ecfab145a5b3d5a307e42bd1795a6143309744bb25fac891fd449cbd793155f8",
  "heap.pprof": "34a0cb98dff9d2908f75688b88a70b94f8603cf413ccbfb4a38e29e2dc9903fb"
}
```
