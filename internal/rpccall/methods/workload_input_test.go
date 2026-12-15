package methods

import (
	"errors"
	"math"
	"math/big"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func TestMethodRequestFacts(t *testing.T) {
	facts, err := blockRequestFacts(rpc.Request{Params: []any{"0xabc", true}})
	if err != nil || !facts.FullTransactions || facts.Dependencies != 2 {
		t.Fatalf("full block facts: %+v %v", facts, err)
	}
	facts, err = feeHistoryRequestFacts(rpc.Request{Params: []any{uint64(4), (*big.Int)(nil), []float64{10, 50, 90}}})
	if err != nil || facts.Dependencies != 4 || facts.Items < 20 {
		t.Fatalf("fee facts: %+v %v", facts, err)
	}
	if _, err = feeHistoryRequestFacts(rpc.Request{Params: []any{uint64(math.MaxUint64), nil, []float64{1, 2}}}); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("fee multiplication not checked: %v", err)
	}
	facts, err = logsRequestFacts(rpc.Request{Params: []any{map[string]any{"fromBlock": "0x1", "toBlock": "0x4"}}})
	if err != nil || facts.Dependencies != 8 {
		t.Fatalf("range facts: %+v %v", facts, err)
	}
}
