package methods

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/core/types"
)

func TestFeeHistoryReferenceUsesExactDecimalTolerance(t *testing.T) {
	for _, tc := range []struct {
		name        string
		used, limit uint64
		ratio       string
		match       bool
	}{
		{"high precision", 30, 100, "0.30000000000000001", true},
		{"upper equality", 50, 100, "0.500000000001", true},
		{"upper inside", 50, 100, "0.500000000000999999999999999999", true},
		{"upper outside", 50, 100, "0.500000000001000000000000000001", false},
		{"lower equality", 50, 100, "0.499999999999", true},
		{"lower inside", 50, 100, "0.499999999999000000000000000001", true},
		{"lower outside", 50, 100, "0.499999999998999999999999999999", false},
		{"repeating fraction inside", 1, 3, "0.3333333333343333333333333333333333333", true},
		{"repeating fraction outside", 1, 3, "0.3333333333343333333333333333333333334", false},
		{"uint64 fraction", ^uint64(0) - 1, ^uint64(0), "0.99999999999899999995", true},
		{"uint64 fraction outside", ^uint64(0) - 1, ^uint64(0), "0.99999999999899999994", false},
		{"one lower equality", ^uint64(0), ^uint64(0), "0.999999999999", true},
		{"zero", 0, 100, "0", true},
		{"negative zero", 0, 100, "-0e999999999999999999999999", true},
		{"zero upper equality", 0, 100, "1e-12", true},
		{"zero upper outside", 0, 100, "1.00000000000000000001e-12", false},
		{"zero limit", 0, 0, "1e-12", true},
		{"zero limit retains zero target", 50, 0, "0", true},
		{"zero limit outside", 0, 0, "1.00000000000000000001e-12", false},
		{"underflow", 0, 100, "1e-1000000", true},
		{"unbounded negative exponent", 0, 100, "1e-999999999999999999999999", true},
		{"tiny at header tolerance", 1, 1_000_000_000_000, "1e-999999999999999999999999", true},
		{"tiny above header tolerance", 1, 999_999_999_999, "1e-999999999999999999999999", false},
		{"tiny below header tolerance", 1, 1_000_000_000_001, "1e-999999999999999999999999", true},
		{"positive minimum lower bound", 18_446_744, 18_446_743_999_999_999_999, "1e-33", false},
		{"cutoff below lower bound", 18_446_744, 18_446_743_999_999_999_999, "1e-32", false},
		{"above lower bound", 18_446_744, 18_446_743_999_999_999_999, "6e-32", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			head := &types.Header{Number: big.NewInt(1), UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash, Difficulty: new(big.Int), GasLimit: tc.limit, GasUsed: tc.used, BaseFee: big.NewInt(10)}
			header, err := head.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			header = validHeaderFixture(t, header)
			calls := 0
			call := func(_ context.Context, method string, params []any) (json.RawMessage, error) {
				calls++
				if method != MethodGetBlockByHash || params[0] != head.Hash().Hex() {
					t.Fatalf("unexpected dependency: %s %v", method, params)
				}
				return header, nil
			}
			req := rpc.Request{Method: MethodFeeHistory, Params: []any{"0x1", "0x1", []float64{}}}
			raw := json.RawMessage(fmt.Sprintf(`{"oldestBlock":"0x1","baseFeePerGas":["0xa","0xb"],"gasUsedRatio":[%s]}`, tc.ratio))
			// Every case is schema-admissible; only header binding decides
			// whether the exact number lies in the tolerated interval.
			if _, err := processCanonicalRawForTest(t.Context(), processFeeHistory, req, raw, call); err != nil {
				t.Fatalf("schema admitted decimal was rejected: %v", err)
			}
			ref := &rpc.ReferenceEvidence{Height: 1, Hash: head.Hash().Hex()}
			err = bindRawForTest(bindFeeHistory, t.Context(), req, ref, raw, call)
			if tc.match && err != nil || !tc.match && !errors.Is(err, rpc.ErrAnchorMismatch) {
				t.Fatalf("match=%t: %v", tc.match, err)
			}
			if calls != 1 {
				t.Fatalf("got %d dependency calls, want 1", calls)
			}
		})
	}
}

func TestFeeHistoryExactRatiosPreserveRequestValidationOrder(t *testing.T) {
	for _, tc := range []struct {
		name, count, ratio string
		want               error
		message            string
	}{
		{"invalid request before out of range decimal", "bad", "1.00000000000000000001", rpc.ErrInvalidRequest, "blockCount must be positive"},
		{"count before high precision binding", "0x2", "0.50000000000100000000001", rpc.ErrMalformedResponse, "gasUsedRatio length 1 does not match requested block count 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := rpc.Request{Method: MethodFeeHistory, Params: []any{tc.count, "0x1", []float64{}}}
			raw := json.RawMessage(fmt.Sprintf(`{"oldestBlock":"0x1","baseFeePerGas":["0xa","0xb"],"gasUsedRatio":[%s]}`, tc.ratio))
			call := func(context.Context, string, []any) (json.RawMessage, error) {
				t.Fatal("request failure issued a dependency")
				return nil, nil
			}
			_, err := processCanonicalRawForTest(t.Context(), processFeeHistory, req, raw, call)
			if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("wrong request failure stage: %v", err)
			}
		})
	}
}

func TestFeeHistoryExactReferencePreservesFailureOrder(t *testing.T) {
	raw1, hash1 := bindingHeader(t, 1, "0x0")
	raw2, hash2 := bindingHeader(t, 2, hash1)
	headers := map[string]json.RawMessage{hash1: raw1, hash2: raw2}
	ref := &rpc.ReferenceEvidence{Height: 2, Hash: hash2}
	req := rpc.Request{Method: MethodFeeHistory, Params: []any{"0x2", "0x2", []float64{}}}
	for _, tc := range []struct {
		name, oldest, fees, ratios, failure string
		wantCalls                           []string
	}{
		{"range before walk", "0x2", `["0xa","0xc","0xb"]`, `[0.6,0.6]`, "does not end at frozen reference", nil},
		{"base fee before same-header ratio", "0x1", `["0xc","0xc","0xb"]`, `[0.6,0.6]`, "base fee disagrees with path at 2", []string{hash2}},
		{"newer ratio before older fee", "0x1", `["0xc","0xa","0xb"]`, `[0.6,0.50000000000100000000001]`, "gas ratio disagrees with path at 2", []string{hash2}},
		{"older fee after exact threshold", "0x1", `["0xc","0xa","0xb"]`, `[0.6,0.500000000001]`, "base fee disagrees with path at 1", []string{hash2, hash1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			call := func(_ context.Context, _ string, params []any) (json.RawMessage, error) {
				hash := params[0].(string)
				calls = append(calls, hash)
				return headers[hash], nil
			}
			raw := json.RawMessage(fmt.Sprintf(`{"oldestBlock":%q,"baseFeePerGas":%s,"gasUsedRatio":%s}`, tc.oldest, tc.fees, tc.ratios))
			err := bindRawForTest(bindFeeHistory, t.Context(), req, ref, raw, call)
			if !errors.Is(err, rpc.ErrAnchorMismatch) || !strings.Contains(err.Error(), tc.failure) || !reflect.DeepEqual(calls, tc.wantCalls) {
				t.Fatalf("order changed: err=%v calls=%v", err, calls)
			}
		})
	}
}
