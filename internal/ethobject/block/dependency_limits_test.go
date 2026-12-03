package block

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

func blockWithUncles(t *testing.T, count int) (json.RawMessage, rpc.Request, []json.RawMessage) {
	t.Helper()
	heads := make([]*types.Header, count)
	rows := make([]json.RawMessage, count)
	hashes := make([]common.Hash, count)
	for i := range heads {
		heads[i] = &types.Header{UncleHash: types.EmptyUncleHash, Difficulty: big.NewInt(1), Number: big.NewInt(6), GasLimit: 1000000, Time: uint64(10 + i)}
		rows[i] = marshalBlockBenchmarkValue(t, heads[i])
		hashes[i] = heads[i].Hash()
	}
	head := &types.Header{UncleHash: types.CalcUncleHash(heads), TxHash: types.EmptyTxsHash, Difficulty: big.NewInt(1), Number: big.NewInt(8), GasLimit: 1000000, Time: 12}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(marshalBlockBenchmarkValue(t, head), &fields); err != nil {
		t.Fatal(err)
	}
	fields["size"] = json.RawMessage(`"0x200"`)
	fields["transactions"] = json.RawMessage(`[]`)
	fields["uncles"] = marshalBlockBenchmarkValue(t, hashes)
	return marshalBlockBenchmarkValue(t, fields), rpc.Request{Params: []any{head.Hash().Hex(), true}}, rows
}

func TestUncleCountBoundBeforeDependencyDispatch(t *testing.T) {
	for _, count := range []int{0, 1, MaxUncles, MaxUncles + 1, 64} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			raw, req, rows := blockWithUncles(t, count)
			calls := 0
			full, err := AdmitBlock(t.Context(), req, raw, true, func(ctx context.Context, method string, params []any) (json.RawMessage, error) {
				if ctx != t.Context() || method != "eth_getUncleByBlockHashAndIndex" || len(params) != 2 || params[0] != req.Params[0] || params[1] != fmt.Sprintf("0x%x", calls) {
					t.Fatalf("dependency lost source/request/context binding: %s %v", method, params)
				}
				row := rows[calls]
				calls++
				return row, nil
			})
			if count > MaxUncles {
				if !errors.Is(err, rpc.ErrMalformedResponse) || errors.Is(err, rpc.ErrMemoryBudget) || !strings.Contains(err.Error(), "uncle count") || calls != 0 || full != nil {
					t.Fatalf("oversized list: calls=%d full=%v err=%v", calls, full, err)
				}
				return
			}
			if err != nil || calls != count {
				t.Fatalf("legal list: calls=%d err=%v", calls, err)
			}
			if count == 0 {
				if full.UncleEvidence() != nil {
					t.Fatal("empty list invented dependency evidence")
				}
			} else if want := marshalBlockBenchmarkValue(t, rows); !bytes.Equal(full.UncleEvidence(), want) || len(full.UncleEvidence()) > MaxUncleEvidenceBytes {
				t.Fatal("same-source evidence changed or exceeded the limit")
			}
		})
	}
}

func TestUncleHeaderByteLimitBeforeDecodeAndNextDispatch(t *testing.T) {
	raw, req, rows := blockWithUncles(t, MaxUncles)
	for _, size := range []int{MaxHeaderBytes, MaxHeaderBytes + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			padded := append(bytes.Clone(rows[0]), bytes.Repeat([]byte{' '}, size-len(rows[0]))...)
			calls := 0
			full, err := AdmitBlock(t.Context(), req, raw, true, func(context.Context, string, []any) (json.RawMessage, error) {
				calls++
				if calls == 1 {
					return padded, nil
				}
				return rows[1], nil
			})
			if size > MaxHeaderBytes {
				if calls != 1 || full != nil || !errors.Is(err, rpc.ErrMemoryBudget) || errors.Is(err, rpc.ErrMalformedResponse) || !strings.Contains(err.Error(), "local_method_cap") || !strings.Contains(err.Error(), "header exceeds") {
					t.Fatalf("oversized header: calls=%d err=%v", calls, err)
				}
			} else if err != nil || calls != MaxUncles || len(full.UncleEvidence()) > MaxUncleEvidenceBytes {
				t.Fatalf("exact-size header: calls=%d err=%v", calls, err)
			}
		})
	}
	calls := 0
	_, err := AdmitBlock(t.Context(), req, raw, true, func(context.Context, string, []any) (json.RawMessage, error) {
		calls++
		return bytes.Repeat([]byte{'x'}, MaxHeaderBytes+1), nil
	})
	if calls != 1 || !errors.Is(err, rpc.ErrMemoryBudget) || errors.Is(err, rpc.ErrMalformedResponse) || !strings.Contains(err.Error(), "local_method_cap") || !strings.Contains(err.Error(), "header exceeds") {
		t.Fatalf("oversized malformed bytes reached decoding: calls=%d err=%v", calls, err)
	}
}

func TestUncleEvidenceAcceptsExactCapacityBound(t *testing.T) {
	raw, req, rows := blockWithUncles(t, MaxUncles)
	for i, row := range rows {
		prefix := string(row[:len(row)-1]) + `,"vendor":"`
		suffix := `"}`
		rows[i] = json.RawMessage(prefix + strings.Repeat("a", MaxHeaderBytes-len(prefix)-len(suffix)) + suffix)
	}
	calls := 0
	full, err := AdmitBlock(t.Context(), req, raw, true, func(context.Context, string, []any) (json.RawMessage, error) {
		row := rows[calls]
		calls++
		return row, nil
	})
	if err != nil || calls != MaxUncles {
		t.Fatalf("exact evidence limit rejected: calls=%d error=%v", calls, err)
	}
	evidence := full.UncleEvidence()
	want := marshalBlockBenchmarkValue(t, rows)
	if !bytes.Equal(evidence, want) || len(evidence) != MaxUncleEvidenceBytes || cap(evidence) != MaxUncleEvidenceBytes || cap(full.uncles) != MaxUncleEvidenceBytes {
		t.Fatalf("evidence capacity escaped its constant bound: len=%d cap=%d stored=%d", len(evidence), cap(evidence), cap(full.uncles))
	}
}

func TestUncleEvidenceBoundsEscapingAndAccumulation(t *testing.T) {
	for _, test := range []struct {
		name         string
		chars, calls int
	}{
		{"first response expansion", MaxHeaderBytes / 2, 1},
		{"cumulative expansion", MaxHeaderBytes / 4, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw, req, rows := blockWithUncles(t, MaxUncles)
			for i, row := range rows {
				rows[i] = json.RawMessage(string(row[:len(row)-1]) + `,"vendor":"` + strings.Repeat("<", test.chars) + `"}`)
				if len(rows[i]) > MaxHeaderBytes {
					t.Fatal("fixture must pass the raw header limit")
				}
			}
			calls := 0
			full, err := AdmitBlock(t.Context(), req, raw, true, func(context.Context, string, []any) (json.RawMessage, error) {
				row := rows[calls]
				calls++
				return row, nil
			})
			if calls != test.calls || full != nil || !errors.Is(err, rpc.ErrMemoryBudget) || errors.Is(err, rpc.ErrMalformedResponse) || !strings.Contains(err.Error(), "local_method_cap") || !strings.Contains(err.Error(), "uncle evidence exceeds") {
				t.Fatalf("evidence overflow: calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestUncleFailureAndCancellationStopFurtherDispatch(t *testing.T) {
	for _, mode := range []string{"cancel before", "cancel after first", "caller error", "null", "bad hash"} {
		t.Run(mode, func(t *testing.T) {
			raw, req, rows := blockWithUncles(t, MaxUncles)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if mode == "cancel before" {
				cancel()
			}
			calls := 0
			dependencyErr := errors.New("dependency failed")
			full, err := AdmitBlock(ctx, req, raw, true, func(context.Context, string, []any) (json.RawMessage, error) {
				calls++
				switch mode {
				case "cancel after first":
					cancel()
					return rows[0], nil
				case "caller error":
					return nil, dependencyErr
				case "null":
					return json.RawMessage("null"), nil
				case "bad hash":
					return rows[1], nil
				default:
					t.Fatal("cancelled context dispatched a dependency")
					return nil, nil
				}
			})
			wantCalls := 1
			if mode == "cancel before" {
				wantCalls = 0
			}
			if err == nil || full != nil || calls != wantCalls {
				t.Fatalf("failure did not stop dependencies: calls=%d err=%v", calls, err)
			}
			if strings.HasPrefix(mode, "cancel") && !errors.Is(err, context.Canceled) {
				t.Fatalf("lost cancellation: %v", err)
			}
			if mode == "caller error" && !errors.Is(err, dependencyErr) {
				t.Fatalf("lost dependency error: %v", err)
			}
		})
	}
}
