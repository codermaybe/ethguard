package runtime

import (
	"context"
	"encoding/json"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
	"testing"
	"time"
)

// Original tip answers remain in the response trail; fetched ancestors are
// separate dependency records and never replace a source's original answer.
func TestCommonPathRoundsReachTheRawCaptureTrail(t *testing.T) {
	raw100, hash100 := equivHeader(t, 100, "0x1")
	raw101, hash101 := equivHeader(t, 101, hash100)
	raw102, _ := equivHeader(t, 102, hash101)
	nodes := equivFleet(t, rpctest.Value(raw100), rpctest.Value(raw102))
	for _, node := range nodes {
		node.Return(methods.MethodGetBalance, "0x64")
		node.Handle("eth_getBlockByHash", func(c rpctest.Call) (any, error) {
			var hash string
			_ = json.Unmarshal(c.Params[0], &hash)
			if hash == hash101 {
				return raw101, nil
			}
			return raw100, nil
		})
	}
	p := tracePool(t, nodes)
	bundle, err := Build(Inputs{Pool: p, Recorder: observe.Nop, CollectTimeout: 2 * time.Second, Corroboration: mustCorroboration(t, rpc.CorroborationMajority, 2)})
	if err != nil {
		t.Fatal(err)
	}
	capture := sourcecapture.New(sourcecapture.Config{BudgetBytes: 1 << 20})
	ctx := sourcecapture.WithCapture(context.Background(), capture)
	request := rpc.Request{Method: methods.MethodGetBalance, Params: []any{"0x1", "latest"}}
	decision, err := executeRuntimeRead(bundle.aggregator, bundle.plans, ctx, request, testReceiveLimits())
	if err != nil || decision.Reference == nil || decision.Reference.Hash != hash100 {
		t.Fatalf("decision=%+v err=%v", decision, err)
	}
	tips := map[string]bool{}
	ancestors := 0
	for _, record := range capture.Snapshot().Raw {
		if record.Stage == "response" && record.Method == anchorMethodName {
			tips[string(record.Value)] = true
		}
		if record.Stage == "dependency" && record.Method == "eth_getBlockByHash" && record.Error == "" {
			ancestors++
		}
	}
	if !tips[string(raw100)] || !tips[string(raw102)] || ancestors == 0 {
		t.Fatalf("tips=%v ancestors=%d", tips, ancestors)
	}
}
