package methods

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

func bindingHeader(t *testing.T, height uint64, parent string) (json.RawMessage, string) {
	t.Helper()
	h := &types.Header{Number: new(big.Int).SetUint64(height), ParentHash: common.HexToHash(parent), UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash, Difficulty: new(big.Int), GasLimit: 100, GasUsed: 50, BaseFee: big.NewInt(10)}
	raw, err := h.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return validHeaderFixture(t, raw), h.Hash().Hex()
}

func TestFrozenLogsRangeReadsEveryBlockWithoutNarrowing(t *testing.T) {
	raw1, h1 := bindingHeader(t, 1, "0x0")
	raw2, h2 := bindingHeader(t, 2, h1)
	raw3, h3 := bindingHeader(t, 3, h2)
	headers := map[string]json.RawMessage{h1: raw1, h2: raw2, h3: raw3}
	heights := map[string]uint64{h1: 1, h2: 2, h3: 3}
	var requested []string
	call := func(_ context.Context, method string, params []any) (json.RawMessage, error) {
		if method == "eth_getBlockByHash" {
			return headers[params[0].(string)], nil
		}
		if method != "eth_getLogs" {
			t.Fatalf("unexpected method %s", method)
		}
		filter := params[0].(map[string]any)
		if _, ok := filter["fromBlock"]; ok {
			t.Fatal("sent provider-local height range")
		}
		hash := filter["blockHash"].(string)
		requested = append(requested, hash)
		if hash == h2 {
			return json.RawMessage(`[]`), nil
		}
		return json.Marshal([]any{map[string]any{"address": common.Address{}.Hex(), "topics": []string{}, "data": "0x", "blockNumber": fmt.Sprintf("0x%x", heights[hash]), "blockHash": hash, "transactionHash": common.HexToHash("0x7").Hex(), "transactionIndex": "0x0", "logIndex": "0x0", "removed": false}})
	}
	req := rpc.Request{Method: MethodGetLogs, Params: []any{map[string]any{"fromBlock": "0x1", "toBlock": "0x3"}}}
	raw, err := readLogsOnReference(t.Context(), req, &rpc.ReferenceEvidence{Height: 3, Hash: h3}, call)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(requested, []string{h3, h2, h1}) {
		t.Fatalf("range changed: %v", requested)
	}
	var rows []struct {
		BlockHash string `json:"blockHash"`
	}
	if json.Unmarshal(raw, &rows) != nil || len(rows) != 2 || rows[0].BlockHash != h1 || rows[1].BlockHash != h3 {
		t.Fatalf("bad range order/content: %s", raw)
	}
	// A supplier cannot substitute an unrelated but otherwise valid header.
	headers[h2] = raw1
	if _, err := readLogsOnReference(t.Context(), req, &rpc.ReferenceEvidence{Height: 3, Hash: h3}, call); !errors.Is(err, rpc.ErrAnchorMismatch) {
		t.Fatalf("accepted foreign path: %v", err)
	}
}

func TestInclusionBindingHasConstantHistoricalCostAndHonestAbsence(t *testing.T) {
	rawOld, oldHash := bindingHeader(t, 1, "0x0")
	rawTip, tipHash := bindingHeader(t, 10000000, "0x2")
	ref := &rpc.ReferenceEvidence{Height: 10000000, Hash: tipHash}
	var requested []string
	call := func(_ context.Context, method string, params []any) (json.RawMessage, error) {
		if method != "eth_getBlockByNumber" {
			t.Fatalf("unexpected history walk: %s", method)
		}
		height := params[0].(string)
		requested = append(requested, height)
		if height == "0x1" {
			return rawOld, nil
		}
		return rawTip, nil
	}
	mined := json.RawMessage(fmt.Sprintf(`{"blockNumber":"0x1","blockHash":%q}`, oldHash))
	if err := bindRawForTest(bindInclusion, t.Context(), rpc.Request{}, ref, mined, call); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(requested, []string{"0x1"}) {
		t.Fatalf("historical query expands with head age: %v", requested)
	}
	if err := bindRawForTest(bindInclusion, t.Context(), rpc.Request{}, ref, json.RawMessage(`null`), call); err != nil {
		t.Fatal(err)
	}
	if requested[1] != "0x989680" {
		t.Fatalf("absence lost observation context: %v", requested)
	}
	bad := func(context.Context, string, []any) (json.RawMessage, error) { return rawOld, nil }
	if err := bindRawForTest(bindInclusion, t.Context(), rpc.Request{}, ref, json.RawMessage(`null`), bad); !errors.Is(err, rpc.ErrAnchorMismatch) {
		t.Fatalf("accepted unrelated absence context: %v", err)
	}
}

func TestFeeHistoryBindsCommittedFieldsToFrozenPath(t *testing.T) {
	raw1, h1 := bindingHeader(t, 1, "0x0")
	raw2, h2 := bindingHeader(t, 2, h1)
	headers := map[string]json.RawMessage{h1: raw1, h2: raw2}
	call := func(_ context.Context, method string, params []any) (json.RawMessage, error) {
		return headers[params[0].(string)], nil
	}
	req := rpc.Request{Method: MethodFeeHistory, Params: []any{"0x2", "0x2", []float64{}}}
	ref := &rpc.ReferenceEvidence{Height: 2, Hash: h2}
	good := json.RawMessage(`{"oldestBlock":"0x1","baseFeePerGas":["0xa","0xa","0xb"],"gasUsedRatio":[0.5,0.5]}`)
	if _, err := processCanonicalRawForTest(t.Context(), processFeeHistory, req, good, call); err != nil {
		t.Fatal(err)
	}
	if err := bindRawForTest(bindFeeHistory, t.Context(), req, ref, good, call); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"oldestBlock":"0x1","baseFeePerGas":["0xa","0xc","0xb"],"gasUsedRatio":[0.5,0.5]}`,
		`{"oldestBlock":"0x1","baseFeePerGas":["0xa","0xa","0xb"],"gasUsedRatio":[0.5,0.6]}`,
	} {
		if _, err := processCanonicalRawForTest(t.Context(), processFeeHistory, req, json.RawMessage(bad), call); err != nil {
			t.Fatal(err)
		}
		if err := bindRawForTest(bindFeeHistory, t.Context(), req, ref, json.RawMessage(bad), call); !errors.Is(err, rpc.ErrAnchorMismatch) {
			t.Fatalf("unbound history accepted: %v", err)
		}
	}
}

func TestBlockReceiptReferenceBindsHeightAndHash(t *testing.T) {
	ref := &rpc.ReferenceEvidence{Height: 2, Hash: common.HexToHash("0x2").Hex()}
	value := json.RawMessage(fmt.Sprintf(`[{"blockNumber":"0x1","blockHash":%q}]`, ref.Hash))
	if err := bindRawForTest(bindReferenceReceipts, t.Context(), rpc.Request{}, ref, value, nil); !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("wrong height admitted: %v", err)
	}
}

func validHeaderFixture(t *testing.T, raw json.RawMessage) json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for key, value := range fields {
		if string(value) == "null" {
			delete(fields, key)
		}
	}
	out, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func bindingAlias(raw json.RawMessage, name, value string, first bool) json.RawMessage {
	raw = bytes.TrimSpace(raw)
	member := fmt.Sprintf("%q:%s", name, value)
	if first {
		return json.RawMessage("{" + member + "," + string(raw[1:]))
	}
	return json.RawMessage(string(raw[:len(raw)-1]) + "," + member + "}")
}

func TestFeeHistoryBindingRejectsOfficialMismatchDespiteAliases(t *testing.T) {
	raw1, h1 := bindingHeader(t, 1, "0x0")
	raw2, h2 := bindingHeader(t, 2, h1)
	headers := map[string]json.RawMessage{h1: raw1, h2: raw2}
	plan := compiledPlan(t, MethodFeeHistory)
	req := rpc.Request{Method: MethodFeeHistory, Params: []any{"0x2", "0x2", []float64{}}}
	ref := &rpc.ReferenceEvidence{Height: 2, Hash: h2}
	good := json.RawMessage(`{"oldestBlock":"0x1","baseFeePerGas":["0xa","0xa","0xb"],"gasUsedRatio":[0.5,0.5]}`)
	for _, field := range []struct{ name, alias, bad, valid string }{
		{"baseFeePerGas", "BaseFeePerGas", `["0xc","0xc","0xb"]`, `["0xa","0xa","0xb"]`},
		{"gasUsedRatio", "GasUsedRatio", `[0.1,0.2]`, `[0.5,0.5]`},
	} {
		for _, first := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/first=%t", field.name, first), func(t *testing.T) {
				official := injectField(t, good, field.name, field.bad)
				raw := bindingAlias(official, field.alias, field.valid, first)
				call := func(_ context.Context, method string, params []any) (json.RawMessage, error) {
					if method != "eth_getBlockByHash" {
						t.Fatalf("unexpected dependency: %s", method)
					}
					return headers[params[0].(string)], nil
				}
				want, err := processCanonicalRawForTest(t.Context(), plan.Canonical.Process, req, official, call)
				if err != nil {
					t.Fatal(err)
				}
				got, err := processCanonicalRawForTest(t.Context(), plan.Canonical.Process, req, raw, call)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got.Value(), want.Value()) {
					t.Fatalf("alias changed official candidate: %s", got.Value())
				}
				if err := bindRawForTest(plan.Bind, t.Context(), req, ref, raw, call); !errors.Is(err, rpc.ErrAnchorMismatch) {
					t.Fatalf("alias masked official path mismatch: %v", err)
				}
			})
		}
	}
}

func TestFeeHistoryBindingUsesOfficialFields(t *testing.T) {
	raw1, h1 := bindingHeader(t, 1, "0x0")
	raw2, h2 := bindingHeader(t, 2, h1)
	headers := map[string]json.RawMessage{h1: raw1, h2: raw2}
	plan := compiledPlan(t, MethodFeeHistory)
	req := rpc.Request{Method: MethodFeeHistory, Params: []any{"0x2", "0x2", []float64{}}}
	ref := &rpc.ReferenceEvidence{Height: 2, Hash: h2}
	good := json.RawMessage(`{"oldestBlock":"0x1","baseFeePerGas":["0xa","0xa","0xb"],"gasUsedRatio":[0.5,0.5]}`)
	want, err := processCanonicalRawForTest(t.Context(), plan.Canonical.Process, req, good, nil)
	if err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, raw json.RawMessage) {
		t.Helper()
		var requested []string
		call := func(_ context.Context, method string, params []any) (json.RawMessage, error) {
			if method != "eth_getBlockByHash" {
				t.Fatalf("unexpected dependency: %s", method)
			}
			hash := params[0].(string)
			requested = append(requested, hash)
			return headers[hash], nil
		}
		got, err := processCanonicalRawForTest(t.Context(), plan.Canonical.Process, req, raw, call)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Value(), want.Value()) {
			t.Fatalf("alias changed official candidate: %s", got.Value())
		}
		if err := bindRawForTest(plan.Bind, t.Context(), req, ref, raw, call); err != nil {
			t.Fatalf("official history did not bind: %v", err)
		}
		if !reflect.DeepEqual(requested, []string{h2, h1}) {
			t.Fatalf("binding used a different path: %v", requested)
		}
	}
	for _, field := range []struct {
		name   string
		values []string
	}{
		{"OldestBlock", []string{`null`, `[]`, `"0x0"`, `false`}},
		{"BaseFeePerGas", []string{`null`, `[]`, `["0xc","0xc","0xd"]`, `false`}},
		{"GasUsedRatio", []string{`null`, `[]`, `[0.1,0.2]`, `{}`}},
	} {
		for _, value := range field.values {
			for _, first := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/first=%t", field.name, value, first), func(t *testing.T) {
					check(t, bindingAlias(good, field.name, value, first))
				})
			}
		}
	}
	t.Run("escaped official names", func(t *testing.T) {
		raw := strings.NewReplacer(`"oldestBlock"`, `"\u006fldestBlock"`, `"baseFeePerGas"`, `"\u0062aseFeePerGas"`, `"gasUsedRatio"`, `"\u0067asUsedRatio"`).Replace(string(good))
		check(t, json.RawMessage(raw))
	})
	t.Run("different official range", func(t *testing.T) {
		raw := injectField(t, good, "oldestBlock", `"0x0"`)
		if _, err := processCanonicalRawForTest(t.Context(), plan.Canonical.Process, req, raw, nil); err != nil {
			t.Fatal(err)
		}
		call := func(context.Context, string, []any) (json.RawMessage, error) {
			t.Fatal("range mismatch issued a dependency")
			return nil, nil
		}
		if err := bindRawForTest(plan.Bind, t.Context(), req, ref, raw, call); !errors.Is(err, rpc.ErrAnchorMismatch) {
			t.Fatalf("accepted a different official range: %v", err)
		}
	})
}

func TestFeeHistoryBindingRejectsMalformedDimensions(t *testing.T) {
	ref := &rpc.ReferenceEvidence{Height: 2, Hash: common.HexToHash("0x2").Hex()}
	for _, tc := range []struct {
		name, fees, ratios string
	}{
		{"empty fees", `[]`, `[0.5,0.5]`},
		{"short fees", `["0xa"]`, `[0.5,0.5]`},
		{"missing forecast", `["0xa","0xa"]`, `[0.5,0.5]`},
		{"long fees", `["0xa","0xa","0xb","0xc"]`, `[0.5,0.5]`},
		{"empty history", `["0xa"]`, `[]`},
		{"null fees", `null`, `[0.5,0.5]`},
		{"null ratios", `["0xa"]`, `null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := json.RawMessage(fmt.Sprintf(`{"oldestBlock":"0x1","baseFeePerGas":%s,"gasUsedRatio":%s}`, tc.fees, tc.ratios))
			calls := 0
			call := func(context.Context, string, []any) (json.RawMessage, error) {
				calls++
				return nil, errors.New("unexpected dependency")
			}
			if err := bindRawForTest(bindFeeHistory, t.Context(), rpc.Request{}, ref, raw, call); !errors.Is(err, rpc.ErrMalformedResponse) {
				t.Fatalf("invalid dimensions were not malformed: %v", err)
			}
			if calls != 0 {
				t.Fatalf("invalid dimensions made %d dependency calls", calls)
			}
		})
	}
}

func TestFeeHistoryBindingDoesNotMaskOfficialErrors(t *testing.T) {
	plan := compiledPlan(t, MethodFeeHistory)
	req := rpc.Request{Method: MethodFeeHistory, Params: []any{"0x2", "0x2", []float64{}}}
	good := json.RawMessage(`{"oldestBlock":"0x1","baseFeePerGas":["0xa","0xa","0xb"],"gasUsedRatio":[0.5,0.5]}`)
	for _, tc := range []struct {
		name, bad, alias, valid string
	}{
		{"oldestBlock", `[]`, "OldestBlock", `"0x1"`},
		{"baseFeePerGas", `[]`, "BaseFeePerGas", `["0xa","0xa","0xb"]`},
		{"gasUsedRatio", `{}`, "GasUsedRatio", `[0.5,0.5]`},
	} {
		for _, first := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/first=%t", tc.name, first), func(t *testing.T) {
				raw := bindingAlias(injectField(t, good, tc.name, tc.bad), tc.alias, tc.valid, first)
				call := func(context.Context, string, []any) (json.RawMessage, error) {
					t.Fatal("malformed official field issued a dependency")
					return nil, nil
				}
				if _, err := processCanonicalRawForTest(t.Context(), plan.Canonical.Process, req, raw, call); !errors.Is(err, rpc.ErrMalformedResponse) {
					t.Fatalf("alias masked malformed official field: %v", err)
				}
				if err := bindRawForTest(plan.Bind, t.Context(), req, nil, raw, call); !errors.Is(err, rpc.ErrMalformedResponse) {
					t.Fatalf("direct binding accepted malformed official field: %v", err)
				}
			})
		}
	}
}

func TestInclusionBindingUsesOfficialFields(t *testing.T) {
	rawOld, oldHash := bindingHeader(t, 1, "0x0")
	rawTip, tipHash := bindingHeader(t, 100, "0x2")
	rawFork, _ := bindingHeader(t, 1, "0x42")
	ref := &rpc.ReferenceEvidence{Height: 100, Hash: tipHash}
	for _, method := range []struct {
		name, fixture, hashField string
	}{
		{MethodGetTransactionByHash, "tx-one", "hash"},
		{MethodGetTransactionReceipt, "receipt-one", "transactionHash"},
	} {
		t.Run(method.name, func(t *testing.T) {
			plan := compiledPlan(t, method.name)
			good := sampleResults(t, "block-receipt-tx", method.fixture)[0]
			if method.name == MethodGetTransactionReceipt {
				good = injectField(t, good, "logs", `[]`)
				good = injectField(t, good, "logsBloom", fmt.Sprintf(`"0x%s"`, strings.Repeat("0", 512)))
			}
			good = injectField(t, good, "blockHash", fmt.Sprintf("%q", oldHash))
			good = injectField(t, good, "blockNumber", `"0x1"`)
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(good, &fields); err != nil {
				t.Fatal(err)
			}
			var hash string
			if err := json.Unmarshal(fields[method.hashField], &hash); err != nil {
				t.Fatal(err)
			}
			req := rpc.Request{Method: method.name, Params: []any{hash}}
			want, err := processCanonicalRawForTest(t.Context(), plan.Canonical.Process, req, good, nil)
			if err != nil {
				t.Fatal(err)
			}
			check := func(t *testing.T, raw json.RawMessage) {
				t.Helper()
				for _, fork := range []bool{false, true} {
					var requested []string
					call := func(_ context.Context, name string, params []any) (json.RawMessage, error) {
						if name != "eth_getBlockByNumber" {
							t.Fatalf("unexpected dependency: %s", name)
						}
						height := params[0].(string)
						requested = append(requested, height)
						if height == "0x1" {
							if fork {
								return rawFork, nil
							}
							return rawOld, nil
						}
						return rawTip, nil
					}
					got, err := processCanonicalRawForTest(t.Context(), plan.Canonical.Process, req, raw, call)
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(got.Value(), want.Value()) {
						t.Fatalf("alias changed official candidate: %s", got.Value())
					}
					err = bindRawForTest(plan.Bind, t.Context(), req, ref, raw, call)
					if (!fork && err != nil) || (fork && !errors.Is(err, rpc.ErrAnchorMismatch)) {
						t.Fatalf("inclusion binding fork=%t: %v", fork, err)
					}
					if !reflect.DeepEqual(requested, []string{"0x1"}) {
						t.Fatalf("alias bypassed historical inclusion: %v", requested)
					}
				}
			}
			for _, field := range []struct {
				name   string
				values []string
			}{
				{"BlockHash", []string{`null`, `[]`, fmt.Sprintf("%q", tipHash), `false`}},
				{"BlockNumber", []string{`null`, `[]`, `"0x64"`, `false`}},
			} {
				for _, value := range field.values {
					for _, first := range []bool{false, true} {
						t.Run(fmt.Sprintf("%s/%s/first=%t", field.name, value, first), func(t *testing.T) {
							check(t, bindingAlias(good, field.name, value, first))
						})
					}
				}
			}
			t.Run("escaped official names", func(t *testing.T) {
				raw := strings.NewReplacer(`"blockHash"`, `"\u0062lockHash"`, `"blockNumber"`, `"\u0062lockNumber"`).Replace(string(good))
				check(t, json.RawMessage(raw))
			})
			for _, field := range []struct{ name, alias, valid string }{
				{"blockHash", "BlockHash", fmt.Sprintf("%q", oldHash)},
				{"blockNumber", "BlockNumber", `"0x1"`},
			} {
				for _, first := range []bool{false, true} {
					t.Run(fmt.Sprintf("malformed %s/first=%t", field.name, first), func(t *testing.T) {
						raw := bindingAlias(injectField(t, good, field.name, `[]`), field.alias, field.valid, first)
						call := func(context.Context, string, []any) (json.RawMessage, error) {
							t.Fatal("malformed official inclusion issued a dependency")
							return nil, nil
						}
						if _, err := processCanonicalRawForTest(t.Context(), plan.Canonical.Process, req, raw, call); !errors.Is(err, rpc.ErrMalformedResponse) {
							t.Fatalf("alias masked malformed official inclusion: %v", err)
						}
						if err := bindRawForTest(plan.Bind, t.Context(), req, ref, raw, call); !errors.Is(err, rpc.ErrMalformedResponse) {
							t.Fatalf("direct binding masked malformed official inclusion: %v", err)
						}
					})
				}
			}
			for _, pending := range []bool{false, true} {
				if pending && method.name != MethodGetTransactionByHash {
					continue
				}
				t.Run(fmt.Sprintf("absence/pending=%t", pending), func(t *testing.T) {
					raw := json.RawMessage(`null`)
					if pending {
						raw = good
						for _, name := range []string{"blockHash", "blockNumber", "transactionIndex", "blockTimestamp"} {
							raw = injectField(t, raw, name, `null`)
						}
						raw = bindingAlias(raw, "BlockHash", fmt.Sprintf("%q", oldHash), false)
						raw = bindingAlias(raw, "BlockNumber", `"0x1"`, false)
					}
					calls := 0
					call := func(_ context.Context, name string, params []any) (json.RawMessage, error) {
						calls++
						if name != "eth_getBlockByNumber" || !reflect.DeepEqual(params, []any{"0x64", false}) {
							t.Fatalf("absence lost frozen context: %s %v", name, params)
						}
						return rawTip, nil
					}
					if _, err := processCanonicalRawForTest(t.Context(), plan.Canonical.Process, req, raw, call); err != nil {
						t.Fatal(err)
					}
					if err := bindRawForTest(plan.Bind, t.Context(), req, ref, raw, call); err != nil {
						t.Fatal(err)
					}
					if calls != 1 {
						t.Fatalf("absence made %d dependency calls", calls)
					}
					bad := func(context.Context, string, []any) (json.RawMessage, error) { return rawOld, nil }
					if err := bindRawForTest(plan.Bind, t.Context(), req, ref, raw, bad); !errors.Is(err, rpc.ErrAnchorMismatch) {
						t.Fatalf("accepted foreign absence context: %v", err)
					}
				})
			}
		})
	}
}
