package read

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

// Exercise the built-in plans through the wire, admission and resolution. The
// full-body flag must mean the frozen JSON value, not its original Go type or
// the value a custom marshaler would return on a second call.
func TestPreparedBlockAdmissionUsesFrozenSemanticParams(t *testing.T) {
	for _, method := range []string{methods.MethodGetBlockByNumber, methods.MethodGetBlockByHash} {
		t.Run(method, func(t *testing.T) {
			for _, flag := range []struct {
				name string
				make func() any
			}{
				{"bool", func() any { return true }},
				{"pointer-bool", func() any {
					value := true
					return &value
				}},
				{"named-bool", func() any { return frozenFullBlockFlag(true) }},
				{"changing-marshaler", func() any { return &firstTrueMarshaler{} }},
			} {
				t.Run(flag.name, func(t *testing.T) {
					for _, response := range []string{"valid", "missing-size", "header-only", "hash-only-body", "wrong-root", "wrong-wire-hash", "wrong-request-hash"} {
						if response == "wrong-request-hash" && method != methods.MethodGetBlockByHash {
							continue
						}
						t.Run(response, func(t *testing.T) {
							raw, hash := frozenAdmissionBlock(t, response)
							ref := "0x1"
							if method == methods.MethodGetBlockByHash {
								ref = hash.Hex()
								if response == "wrong-request-hash" {
									ref = common.HexToHash("0x99").Hex()
								}
							}
							full := flag.make()
							agg, plan := frozenAdmissionAggregator(t, method, raw)
							decision, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: method, Params: []any{ref, full}}, plan, false, receiveLimitsForTests())
							if custom, ok := full.(*firstTrueMarshaler); ok && custom.calls != 1 {
								t.Fatalf("marshaler ran %d times, want exactly one", custom.calls)
							}
							if response == "valid" {
								if err != nil || decision.Status != rpc.Corroborated || len(decision.Value) == 0 {
									t.Fatalf("valid full block rejected: status %v, value %s, err %v", decision.Status, decision.Value, err)
								}
								if _, err := ethapi.NewBlock(decision.Value); err != nil {
									t.Fatalf("committed valid block is incomplete: %v", err)
								}
							} else if !errors.Is(err, rpc.ErrMalformedResponse) || decision.Status != rpc.Unknown || len(decision.Value) != 0 {
								t.Fatalf("unsafe full block admitted: status %v, value %s, err %v", decision.Status, decision.Value, err)
							}
							if decision.Prepared == nil {
								t.Fatal("prepared request was not recorded")
							}
							var params []json.RawMessage
							if err := json.Unmarshal(decision.Prepared.Params, &params); err != nil {
								t.Fatal(err)
							}
							if len(params) != 2 || string(params[1]) != "true" {
								t.Fatalf("prepared params = %s, want frozen full-body flag true", decision.Prepared.Params)
							}
						})
					}
				})
			}
		})
	}
}

func TestPreparedBlockAdmissionRejectsIncompleteBlockFalse(t *testing.T) {
	for _, method := range []string{methods.MethodGetBlockByNumber, methods.MethodGetBlockByHash} {
		t.Run(method, func(t *testing.T) {
			raw, hash := frozenAdmissionBlock(t, "valid-header")
			ref := "0x1"
			if method == methods.MethodGetBlockByHash {
				ref = hash.Hex()
			}
			agg, plan := frozenAdmissionAggregator(t, method, raw)
			decision, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: method, Params: []any{ref, false}}, plan, false, receiveLimitsForTests())
			if !errors.Is(err, rpc.ErrMalformedResponse) || decision.Status != rpc.Unknown || len(decision.Value) != 0 || len(decision.SourceFaults) != 2 || !errors.Is(decision.SourceFaults[0].Err, rpc.ErrMalformedResponse) || !errors.Is(decision.SourceFaults[1].Err, rpc.ErrMalformedResponse) {
				t.Fatalf("incomplete block rejection: status %v, value %s, sources %+v, err %v", decision.Status, decision.Value, decision.SourceFaults, err)
			}
		})
	}
}

func TestPreparedAdmissionPreservesFeeHistoryNumericCount(t *testing.T) {
	const method = methods.MethodFeeHistory
	raw := json.RawMessage(`{"oldestBlock":"0x1","baseFeePerGas":["0x1","0x2"],"gasUsedRatio":[0.5]}`)
	agg, plan := frozenAdmissionAggregator(t, method, raw)
	decision, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: method, Params: []any{uint64(1), "0x1", []float64{}}}, plan, false, receiveLimitsForTests())
	if err != nil || decision.Status != rpc.Corroborated || len(decision.Value) == 0 {
		t.Fatalf("numeric fee-history count rejected: status %v, value %s, err %v", decision.Status, decision.Value, err)
	}
}

func TestPreparedAdmissionPreservesNumericTransactionIndex(t *testing.T) {
	const method = methods.MethodGetTransactionByBlockHashAndIndex
	key, err := crypto.HexToECDSA("0000000000000000000000000000000000000000000000000000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	to := common.HexToAddress("0x2")
	tx, err := types.SignNewTx(key, types.LatestSignerForChainID(big.NewInt(1)), &types.LegacyTx{
		To: &to, Gas: 21000, GasPrice: big.NewInt(1), Value: big.NewInt(1),
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(tx)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	blockHash := common.HexToHash("0x3").Hex()
	body["from"] = crypto.PubkeyToAddress(key.PublicKey).Hex()
	body["blockHash"] = blockHash
	body["blockNumber"] = "0x1"
	body["blockTimestamp"] = "0x1"
	for _, index := range []struct {
		name  string
		param any
		value uint64
	}{
		{"uint", uint(1), 1},
		{"uint64-above-float-precision", uint64(1<<53 + 1), 1<<53 + 1},
		{"json-number-max-uint64", json.Number("18446744073709551615"), ^uint64(0)},
	} {
		t.Run(index.name, func(t *testing.T) {
			for _, mismatch := range []bool{false, true} {
				name, returnedIndex := "matching", index.value
				if mismatch {
					name, returnedIndex = "mismatching", index.value^1
				}
				t.Run(name, func(t *testing.T) {
					body["transactionIndex"] = hexutil.EncodeUint64(returnedIndex)
					raw, err := json.Marshal(body)
					if err != nil {
						t.Fatal(err)
					}
					agg, plan := frozenAdmissionAggregator(t, method, raw)
					decision, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: method, Params: []any{blockHash, index.param}}, plan, false, receiveLimitsForTests())
					if mismatch {
						if !errors.Is(err, rpc.ErrMalformedResponse) || len(decision.Value) != 0 {
							t.Fatalf("wrong index admitted: value %s, err %v", decision.Value, err)
						}
					} else if err != nil || decision.Status != rpc.Corroborated || len(decision.Value) == 0 {
						t.Fatalf("numeric transaction index rejected: status %v, value %s, err %v", decision.Status, decision.Value, err)
					} else {
						var result struct {
							TransactionIndex string `json:"transactionIndex"`
						}
						if err := json.Unmarshal(decision.Value, &result); err != nil {
							t.Fatal(err)
						}
						if result.TransactionIndex != hexutil.EncodeUint64(index.value) {
							t.Fatalf("transaction index lost precision: got %s, want %s", result.TransactionIndex, hexutil.EncodeUint64(index.value))
						}
					}
				})
			}
		})
	}
}

func frozenAdmissionAggregator(t *testing.T, method string, raw json.RawMessage) (*Aggregator, adjudication.ReadPlan) {
	t.Helper()
	nodes, p := probeNodes(t, "0x1", 2)
	for _, node := range nodes {
		node.ReturnRaw(method, raw)
		if method == methods.MethodGetBlockByNumber {
			node.ReturnRaw(methods.MethodGetBlockByHash, raw)
		}
	}
	_, hash := frozenAdmissionBlock(t, "valid")
	stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: hash.Hex(), Height: 1, Status: rpc.Corroborated}}
	plan := planFor(t, method)
	// This fixture tests frozen admission parameters; full reference bindings
	// are verified against complete chains in runtime/integration tests.
	plan.Bind = nil
	return New(p, mustMajorityRule(t), WithReferenceStage(stage)), plan
}

func frozenAdmissionBlock(t *testing.T, variant string) (json.RawMessage, common.Hash) {
	t.Helper()
	header := &types.Header{
		ParentHash:  common.HexToHash("0x1"),
		UncleHash:   types.EmptyUncleHash,
		Root:        common.HexToHash("0x2"),
		TxHash:      types.EmptyTxsHash,
		ReceiptHash: types.EmptyReceiptsHash,
		Difficulty:  new(big.Int),
		Number:      big.NewInt(1),
		GasLimit:    1,
		Time:        1,
	}
	if variant == "wrong-root" {
		header.TxHash = common.HexToHash("0x3")
	}
	raw, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	for key, value := range body {
		if string(value) == "null" {
			delete(body, key)
		}
	}
	body["transactions"] = json.RawMessage(`[]`)
	body["uncles"] = json.RawMessage(`[]`)
	// This fixture serves a complete empty block. Its source-local size is the
	// actual RLP block size, not a default added by the production encoder.
	body["size"], err = json.Marshal(hexutil.EncodeUint64(types.NewBlockWithHeader(header).Size()))
	if err != nil {
		t.Fatal(err)
	}
	switch variant {
	case "missing-size":
		delete(body, "size")
	case "valid-header":
		delete(body, "transactions")
		delete(body, "uncles")
		delete(body, "size")
	case "header-only":
		body = map[string]json.RawMessage{"number": body["number"], "hash": body["hash"]}
	case "hash-only-body":
		body["transactions"] = json.RawMessage(`["` + common.HexToHash("0x4").Hex() + `"]`)
	case "wrong-wire-hash":
		body["hash"] = json.RawMessage(`"` + common.HexToHash("0x5").Hex() + `"`)
	}
	raw, err = json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return raw, header.Hash()
}

type frozenFullBlockFlag bool

type firstTrueMarshaler struct {
	calls int
}

func (m *firstTrueMarshaler) MarshalJSON() ([]byte, error) {
	m.calls++
	if m.calls == 1 {
		return []byte("true"), nil
	}
	return []byte("false"), nil
}
