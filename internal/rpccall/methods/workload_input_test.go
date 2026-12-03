package methods

import (
	"errors"
	"math"
	"math/big"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

func workloadInputLimits() adjudication.RequestLimits {
	return adjudication.RequestLimits{MaxBytes: 1 << 20, MaxItems: 4096, MaxDepth: 32, MaxDependencies: 64}
}
func TestWorkloadInputMethodFactsAndAuxiliaryBudget(t *testing.T) {
	limits := workloadInputLimits()
	facts, err := CheckWorkloadInput(MethodGetBlockByHash, []any{"0xabc", true}, limits)
	if err != nil || !facts.FullTransactions || facts.Dependencies != 2 {
		t.Fatalf("full block facts: %+v %v", facts, err)
	}
	facts, err = CheckWorkloadInput(MethodFeeHistory, []any{uint64(4), (*big.Int)(nil), []float64{10, 50, 90}}, limits)
	if err != nil || facts.Dependencies != 4 || facts.Items < 20 {
		t.Fatalf("fee facts: %+v %v", facts, err)
	}
	if _, err = CheckWorkloadInput(MethodFeeHistory, []any{uint64(math.MaxUint64), nil, []float64{1, 2}}, limits); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("fee multiplication not checked: %v", err)
	}
	facts, err = CheckWorkloadInput(MethodGetLogs, []any{map[string]any{"fromBlock": "0x1", "toBlock": "0x4"}}, limits)
	if err != nil || facts.Dependencies != 8 {
		t.Fatalf("range facts: %+v %v", facts, err)
	}
	limits.MaxBytes = 512
	params := []any{"0xabc", "0x1"}
	if _, err = CheckWorkloadInput(MethodGetTransactionByBlockHashAndIndex, params, limits, strings.Repeat("x", 1024)); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("auxiliary escaped common cap: %v", err)
	}
	// Typed native payloads are inspected before generated marshal/clone paths.
	data := ethapi.Data("0x" + strings.Repeat("00", 1024))
	if _, err = CheckWorkloadInput(MethodCall, []any{ethapi.CallMsg{Input: &data}, (*big.Int)(nil)}, limits); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("native call shape escaped preclone check: %v", err)
	}
	huge := new(big.Int).Lsh(big.NewInt(1), 4096)
	if _, err = CheckWorkloadInput(MethodGetBalance, []any{ethapi.Address("0x1"), huge}, limits); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("native block number converted before bound: %v", err)
	}
}
func TestWorkloadInputStrictZeroDependencyLimit(t *testing.T) {
	limits := workloadInputLimits()
	limits.MaxDependencies = 0
	if _, err := CheckWorkloadInput(MethodGetBlockByHash, []any{"0xabc", false}, limits); err != nil {
		t.Fatalf("dependency-free block shape rejected: %v", err)
	}
	if _, err := CheckWorkloadInput(MethodGetBlockByHash, []any{"0xabc", true}, limits); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("zero deps became unlimited: %v", err)
	}
	limits.MaxItems = 0
	if _, err := CheckWorkloadInput(MethodGasPrice, nil, limits); err != nil {
		t.Fatalf("zero-item noargs rejected: %v", err)
	}
	if _, err := CheckWorkloadInput(MethodGetBalance, []any{"0x1"}, limits); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("zero items admitted parameter: %v", err)
	}
}
