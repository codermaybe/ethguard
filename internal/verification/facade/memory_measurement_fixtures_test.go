package ethguard_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/codermaybe/ethguard/ethapi"
	objectblock "github.com/codermaybe/ethguard/internal/ethobject/block"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/trie"
)

type measurementBlock struct {
	raw, core json.RawMessage
	hash      common.Hash
	padding   int
}

// JSON size is exact. Most bytes are signed transaction input; the extension
// only fills the remaining length and is excluded from the comparison Core.
// A changed official size is a source declaration accepted by this object's
// contract, not a claim about a different physical block or Ethereum execution.
func makeMeasurementBlock(t *testing.T, size, declaration int) measurementBlock {
	t.Helper()
	const count = 64
	data := bytes.Repeat([]byte{0xab}, (size-size/16)/(2*count)-1024)
	key, err := crypto.HexToECDSA("deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	if err != nil {
		t.Fatal(err)
	}
	to := common.HexToAddress("0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	txs := make(types.Transactions, count)
	gas := uint64(21000 + 16*len(data))
	for i := range txs {
		txs[i], err = types.SignTx(types.NewTransaction(uint64(i), to, big.NewInt(1), gas, big.NewInt(1), data), types.NewEIP155Signer(big.NewInt(1)), key)
		if err != nil {
			t.Fatal(err)
		}
	}
	head := &types.Header{UncleHash: types.EmptyUncleHash, TxHash: types.DeriveSha(txs, trie.NewStackTrie(nil)), Difficulty: big.NewInt(1), Number: big.NewInt(8), Time: 12, GasLimit: 100000000, GasUsed: uint64(count) * gas}
	fields := adapterSubscriptionHeaderFields(t, head)
	rows := make([]map[string]json.RawMessage, count)
	for i, tx := range txs {
		row := adapterSubscriptionFields(t, tx)
		row["from"] = adapterSubscriptionJSON(t, crypto.PubkeyToAddress(key.PublicKey).Hex())
		row["blockHash"] = adapterSubscriptionJSON(t, head.Hash().Hex())
		row["blockNumber"], row["blockTimestamp"] = json.RawMessage(`"0x8"`), json.RawMessage(`"0xc"`)
		row["transactionIndex"] = adapterSubscriptionJSON(t, fmt.Sprintf("0x%x", i))
		rows[i] = row
	}
	fields["transactions"], fields["uncles"] = adapterSubscriptionJSON(t, rows), json.RawMessage(`[]`)
	declaredSize := types.NewBlockWithHeader(head).WithBody(types.Body{Transactions: txs}).Size() + uint64(declaration)
	fields["size"] = adapterSubscriptionJSON(t, fmt.Sprintf("0x%x", declaredSize))
	fields["measurementExtension"] = json.RawMessage(`""`)
	padding := size - len(adapterSubscriptionJSON(t, fields))
	if padding <= 0 {
		t.Fatalf("signed fixture exceeds %d JSON bytes", size)
	}
	fields["measurementExtension"] = adapterSubscriptionJSON(t, string(bytes.Repeat([]byte{'a'}, padding)))
	raw := adapterSubscriptionJSON(t, fields)
	if len(raw) != size {
		t.Fatalf("fixture JSON=%d, want %d", len(raw), size)
	}
	req := rpc.Request{Method: "eth_getBlockByHash", Params: []any{head.Hash().Hex(), true}}
	full, err := objectblock.AdmitBlock(t.Context(), req, raw, true, nil)
	if err != nil {
		t.Fatalf("signed fixture admission: %v", err)
	}
	delivered, err := full.Transactions()
	if err != nil || len(delivered) != count {
		t.Fatalf("signed fixture transaction delivery=%d: %v", len(delivered), err)
	}
	core, err := objectblock.Encode(raw)
	if err != nil || !bytes.Equal(core, full.Canonical()) {
		t.Fatalf("fixture encode/admission disagreement: %v", err)
	}
	return measurementBlock{raw: raw, core: core, hash: head.Hash(), padding: padding}
}

func objectMeasurementScenario(t *testing.T, name string) (measurementScenario, bool) {
	if scenario, ok := subscriptionMeasurementScenario(t, name); ok {
		return scenario, true
	}
	var n, k int
	var adapter, enforce, distinct bool
	switch name {
	case "block-native-n1-k1-observe-same":
		n, k = 1, 1
	case "block-adapter-n3-k1-enforce-same":
		n, k, adapter, enforce = 3, 1, true, true
	case "block-native-n3-k2-enforce-distinct":
		n, k, enforce, distinct = 3, 2, true, true
	case "block-adapter-n5-k2-observe-distinct":
		n, k, adapter, distinct = 5, 2, true, true
	default:
		return measurementScenario{}, false
	}
	const size, repetitions = 5 << 20, 2
	fixtures := make([]measurementBlock, n)
	parts := make([][]byte, n+1)
	hashes, coreHashes := make([]string, n), make([]string, n)
	for i := range fixtures {
		declaration := 0
		if distinct {
			declaration = i
		}
		fixtures[i] = makeMeasurementBlock(t, size, declaration)
		parts[i] = fixtures[i].raw
		hashes[i], coreHashes[i] = fmt.Sprintf("%x", sha256.Sum256(parts[i])), fmt.Sprintf("%x", sha256.Sum256(fixtures[i].core))
		if i > 0 && (bytes.Equal(fixtures[0].core, fixtures[i].core) == distinct || fixtures[0].hash != fixtures[i].hash) {
			t.Fatal("fixture did not preserve the selected Core/header relation")
		}
	}
	parts[n] = []byte(`"0x1"`)
	nodes := make([]*rpctest.Node, n)
	endpoints := make([]string, n)
	counts := make([]atomic.Int64, n)
	for i := range nodes {
		nodes[i] = rpctest.NewNode(1)
		nodes[i].Handle("eth_getBlockByHash", func(call rpctest.Call) (any, error) {
			// Only a full business request can consume this large fixture. An
			// accidental anchor-only path must not pass as large-body pressure.
			if len(call.Params) != 2 || string(call.Params[1]) != "true" {
				return nil, fmt.Errorf("measurement expected full block request")
			}
			counts[i].Add(1)
			return fixtures[i].raw, nil
		})
		endpoints[i] = nodes[i].URL()
		t.Cleanup(nodes[i].Close)
	}
	capacity := uint64(0)
	if enforce {
		capacity = measurementPositiveLimit
		if adapter && n == 3 {
			capacity = 1 << 30
		}
	}
	core, err := ethguard.Open(ethguard.Config{ChainID: 1, Endpoints: endpoints, MaxMemoryBytes: capacity})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(core.Close)
	client := ethadapter.New(core)
	category, candidate := "success", "same-core"
	if distinct {
		category, candidate = "conflict", "official-size-declaration"
	}
	return measurementScenario{
		Core: core, FixtureSHA256: measurementFixtureHash(parts...),
		Parameters: map[string]any{"n": n, "k": k, "total_operations": k * repetitions, "load": "closed-loop", "adapter": adapter, "enforcing": enforce, "capacity_bytes": capacity, "json_body_bytes": size, "transactions": 64, "candidate_semantics": candidate, "padding_bytes": fixtures[0].padding, "fixture_sha256": hashes, "core_sha256": coreHashes, "expected_outcomes": map[string]int{category: k * repetitions}},
		Run: func(rec *measurementRecorder) {
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			var workers sync.WaitGroup
			failures := make(chan error, k*repetitions)
			for range k {
				workers.Go(func() {
					for range repetitions {
						started := time.Now()
						var gotHash common.Hash
						var txs int
						var callErr error
						var result ethguard.CallResult
						if adapter {
							var value *types.Block
							callCtx, capture := ethguard.WithResult(ctx)
							value, callErr = client.BlockByHash(callCtx, fixtures[0].hash)
							result, _, _ = capture.Result()
							if value != nil {
								gotHash, txs = value.Hash(), len(value.Transactions())
							}
						} else {
							var value *ethapi.Block
							value, result, callErr = core.BlockByHash(ctx, ethapi.Hash(fixtures[0].hash.Hex()))
							if value != nil {
								gotHash = common.HexToHash(string(value.Hash))
								if value.Transactions.FullTransactions != nil {
									txs = len(*value.Transactions.FullTransactions)
								}
							}
						}
						rec.Record(time.Since(started), callErr)
						if distinct {
							validated := 0
							if result.Decision != nil {
								for _, source := range result.Decision.Sources {
									if source.Exchange.Progress == rpc.ExchangeCompleted && source.Answer.Kind == rpc.AnswerResult && source.Answer.Interpretation.State == rpc.InterpretationValidated {
										validated++
									}
								}
							}
							if !errors.Is(callErr, rpc.ErrConflict) || txs != 0 || validated != n {
								failures <- fmt.Errorf("distinct Core: transactions=%d error=%w", txs, callErr)
							}
						} else if callErr != nil || txs != 64 || gotHash != fixtures[0].hash || result.Decision == nil || len(result.Decision.Support) < n/2+1 {
							failures <- fmt.Errorf("large block: hash=%s transactions=%d error=%w", gotHash, txs, callErr)
						}
					}
				})
			}
			workers.Wait()
			close(failures)
			for failure := range failures {
				t.Error(failure)
			}
			for i := range counts {
				t.Logf("full-block source=%d requests=%d maximum=%d distinct=%v", i, counts[i].Load(), k*repetitions, distinct)
				if distinct && counts[i].Load() != int64(k*repetitions) {
					t.Errorf("source %d handled %d full bodies, want %d", i, counts[i].Load(), k*repetitions)
				}
			}
			rec.Checkpoint("business-complete")
		},
		Finish: func() {
			core.Close()
			for _, node := range nodes {
				node.Close() // httptest Close joins all actual handlers.
			}
		},
	}, true
}
