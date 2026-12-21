package methods

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func TestMethodRequestFacts(t *testing.T) {
	freeze := func(params []any) rpc.Request {
		t.Helper()
		frozen, err := freezeRequestForTest(rpc.Request{Params: params})
		if err != nil {
			t.Fatal(err)
		}
		return frozen.Request()
	}
	facts, err := blockRequestFacts(freeze([]any{"0xabc", true}))
	if err != nil || !facts.FullTransactions || facts.Dependencies != 2 {
		t.Fatalf("full block facts: %+v %v", facts, err)
	}
	facts, err = feeHistoryRequestFacts(freeze([]any{uint64(4), (*big.Int)(nil), []float64{10, 50, 90}}))
	if err != nil || facts.Dependencies != 4 || facts.Items != 20 {
		t.Fatalf("fee facts: %+v %v", facts, err)
	}
	if _, err = feeHistoryRequestFacts(freeze([]any{uint64(math.MaxUint64), nil, []float64{1, 2}})); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("fee multiplication not checked: %v", err)
	}
	facts, err = logsRequestFacts(freeze([]any{map[string]any{"fromBlock": "0x1", "toBlock": "0x4"}}))
	if err != nil || facts.Dependencies != 8 {
		t.Fatalf("range facts: %+v %v", facts, err)
	}
}

func TestLogsRequestFactsOverflow(t *testing.T) {
	for _, tt := range []struct {
		name, from, to string
		dependencies   uint64
		overflow       bool
	}{
		{"inclusive span overflow", "0x0", "0xffffffffffffffff", 0, true},
		{"dependency multiplication overflow", "0x0", "0x7fffffffffffffff", 0, true},
		{"largest bounded span", "0x1", "0x7fffffffffffffff", math.MaxUint64 - 1, false},
		{"maximum height one block", "0xffffffffffffffff", "0xffffffffffffffff", 2, false},
		{"uppercase prefix and leading zeros", "0X01", "0X04", 8, false},
		{"genesis tag counts every block", "EaRLiest", "0x4", 10, false},
		{"genesis tag cannot bypass overflow", "earliest", "0xffffffffffffffff", 0, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			frozen, err := freezeRequestForTest(rpc.Request{Method: MethodGetLogs, Params: []any{map[string]any{"fromBlock": tt.from, "toBlock": tt.to}}})
			if err != nil {
				t.Fatal(err)
			}
			facts, err := logsRequestFacts(frozen.Request())
			if tt.overflow {
				if !errors.Is(err, rpc.ErrMemoryBudget) {
					t.Fatalf("overflow lost resource refusal: %+v %v", facts, err)
				}
			} else if err != nil || facts.Dependencies != tt.dependencies {
				t.Fatalf("facts=%+v error=%v; want dependencies=%d", facts, err, tt.dependencies)
			}
		})
	}
}

type frozenMethodJSONInput struct {
	value string
	calls int
}

func (v *frozenMethodJSONInput) MarshalJSON() ([]byte, error) {
	v.calls++
	return []byte(v.value), nil
}

func TestFrozenLogsFilterRepresentations(t *testing.T) {
	type filter struct {
		From string `json:"fromBlock"`
		To   string `json:"toBlock"`
	}
	type namedFilter map[string]string
	callback := &frozenMethodJSONInput{value: `{"fromBlock":"0X01","toBlock":"0X04"}`}
	inputs := []any{
		filter{"0X01", "0X04"},
		map[string]any{"fromBlock": "0X01", "toBlock": "0X04"},
		namedFilter{"fromBlock": "0X01", "toBlock": "0X04"},
		json.RawMessage(callback.value),
		callback,
	}
	plan := registeredPlan(t, MethodGetLogs)
	raw := json.RawMessage("[" + logEntry("0x0000000000000000000000000000000000000001", "0x", "0x2", "false", `"blockTimestamp":"0x652f0c1e"`) + "]")
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	var want json.RawMessage
	for _, input := range inputs {
		frozen, err := freezeRequestForTest(rpc.Request{Method: MethodGetLogs, Params: []any{input}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := frozen.PrepareMethod(t.Context(), plan); err != nil {
			t.Fatalf("filter %T: %v", input, err)
		}
		facts, err := plan.RequestFacts(frozen.Request())
		if err != nil || facts.Dependencies != 8 {
			t.Fatalf("filter %T facts=%+v error=%v", input, facts, err)
		}
		result, err := processLogs(t.Context(), frozen.Request(), view, nil)
		if err != nil {
			t.Fatalf("filter %T: %v", input, err)
		}
		if want == nil {
			want = result.Value()
		} else if !bytes.Equal(want, result.Value()) {
			t.Fatalf("filter %T changed canonical logs: %s vs %s", input, result.Value(), want)
		}
	}
	if callback.calls != 1 {
		t.Fatalf("filter marshaled %d times", callback.calls)
	}
	for _, input := range []any{nil, []any{}, "filter", true} {
		if _, err := validatePlanRequest(plan, t.Context(), rpc.Request{Method: MethodGetLogs, Params: []any{input}}); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("non-object filter %T accepted: %v", input, err)
		}
	}
}

func TestFrozenFeeHistoryPercentileRepresentations(t *testing.T) {
	type percentiles []float64
	callback := &frozenMethodJSONInput{value: `[10,50]`}
	inputs := []any{
		[]float64{10, 50},
		[]any{json.Number("10"), json.Number("50")},
		percentiles{10, 50},
		[2]float64{10, 50},
		json.RawMessage(callback.value),
		callback,
	}
	plan := registeredPlan(t, MethodFeeHistory)
	view, err := jsonsafe.Parse(json.RawMessage(`{"oldestBlock":"0x1","baseFeePerGas":["0x1","0x2"],"gasUsedRatio":[0.5],"reward":[["0x3","0x4"]]}`))
	if err != nil {
		t.Fatal(err)
	}
	var want json.RawMessage
	for _, input := range inputs {
		frozen, err := freezeRequestForTest(rpc.Request{Method: MethodFeeHistory, Params: []any{uint64(1), "latest", input}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := frozen.PrepareMethod(t.Context(), plan); err != nil {
			t.Fatalf("percentiles %T: %v", input, err)
		}
		facts, err := plan.RequestFacts(frozen.Request())
		if err != nil || facts.Items != 4 || facts.Dependencies != 1 {
			t.Fatalf("percentiles %T facts=%+v error=%v", input, facts, err)
		}
		result, err := processFeeHistory(t.Context(), frozen.Request(), view, nil)
		if err != nil {
			t.Fatalf("percentiles %T: %v", input, err)
		}
		if want == nil {
			want = result.Value()
		} else if !bytes.Equal(want, result.Value()) {
			t.Fatalf("percentiles %T changed canonical history: %s vs %s", input, result.Value(), want)
		}
	}
	if callback.calls != 1 {
		t.Fatalf("percentiles marshaled %d times", callback.calls)
	}
}
