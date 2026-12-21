package memorybench_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/trie"
)

// The child process owns all HTTP parsing, response construction and fixture
// storage. Go benchmark allocation counters therefore describe the client
// process, not the in-process peer implementation. No request history is kept.
type mcServerConfig struct {
	Routes          map[string]json.RawMessage
	HeadersByHash   map[string]json.RawMessage
	HeadersByNumber map[string]json.RawMessage
	BlocksByHash    map[string]json.RawMessage
	BlocksByNumber  map[string]json.RawMessage
	SourceBlocks    []json.RawMessage
	HeadEvents      []json.RawMessage
}

type mcWireRequest struct {
	ID     json.RawMessage   `json:"id"`
	Method string            `json:"method"`
	Params []json.RawMessage `json:"params"`
}

type mcServer struct {
	Endpoints []string
	t         testing.TB
	control   *http.Client
}

func (s *mcServer) Counts() map[string]uint64 {
	s.t.Helper()
	req, err := http.NewRequestWithContext(s.t.Context(), http.MethodGet, s.Endpoints[0]+"/__memorybench_stats", nil)
	if err != nil {
		s.t.Fatal(err)
	}
	res, err := s.control.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var out map[string]uint64
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		s.t.Fatal(err)
	}
	return out
}

func mcStartServer(t testing.TB, cfg mcServerConfig, n int) *mcServer {
	t.Helper()
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "server.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The test context is canceled before Cleanup; stdin and Cleanup own the
	// child lifetime so it can shut down normally before the timeout fallback.
	cmd := exec.CommandContext(context.WithoutCancel(t.Context()), binary, "-test.run=^TestMemoryBenchServer$", "-test.count=1", "-test.timeout=0")
	cmd.Env = append(os.Environ(), "ETHGUARD_MEMORYBENCH_SERVER="+path, fmt.Sprintf("ETHGUARD_MEMORYBENCH_SERVER_N=%d", n))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("fixture child: %v: %s", err, stderr.String())
			}
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			err := <-done
			t.Errorf("fixture child did not stop; wait: %v: %s", err, stderr.String())
		}
	})
	var ready struct{ Endpoints []string }
	if err := json.NewDecoder(bufio.NewReader(stdout)).Decode(&ready); err != nil {
		t.Fatalf("fixture startup: %v: %s", err, stderr.String())
	}
	if len(ready.Endpoints) != n {
		t.Fatalf("fixture returned %d endpoints, want %d", len(ready.Endpoints), n)
	}
	control := &http.Client{Timeout: 10 * time.Second}
	t.Cleanup(control.CloseIdleConnections)
	return &mcServer{Endpoints: ready.Endpoints, t: t, control: control}
}

func TestMemoryBenchServer(t *testing.T) {
	path := os.Getenv("ETHGUARD_MEMORYBENCH_SERVER")
	if path == "" {
		t.Skip("fixture subprocess only")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg mcServerConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(os.Getenv("ETHGUARD_MEMORYBENCH_SERVER_N"))
	if err != nil || n < 1 {
		t.Fatal("invalid server count")
	}
	var mu sync.Mutex
	counts := make(map[string]uint64)
	if len(cfg.SourceBlocks) != 0 && len(cfg.SourceBlocks) != n {
		t.Fatal("source block fixture count must equal endpoint count")
	}
	reply := func(req mcWireRequest, source int) json.RawMessage {
		mu.Lock()
		counts[req.Method]++
		mu.Unlock()
		raw := cfg.Routes[req.Method]
		if req.Method == "eth_getBlockByNumber" || req.Method == "eth_getBlockByHash" {
			var key string
			var full bool
			if len(req.Params) > 0 {
				_ = json.Unmarshal(req.Params[0], &key)
			}
			if len(req.Params) > 1 {
				_ = json.Unmarshal(req.Params[1], &full)
			}
			if req.Method == "eth_getBlockByNumber" {
				if full {
					raw = cfg.BlocksByNumber[key]
				} else {
					raw = cfg.HeadersByNumber[key]
				}
			} else {
				if full {
					raw = cfg.BlocksByHash[key]
					if raw != nil && len(cfg.SourceBlocks) != 0 {
						raw = cfg.SourceBlocks[source]
					}
				} else {
					raw = cfg.HeadersByHash[key]
				}
			}
		}
		return raw
	}
	handler := func(w http.ResponseWriter, r *http.Request, source int) {
		if r.URL.Path == "/__memorybench_stats" {
			mu.Lock()
			defer mu.Unlock()
			_ = json.NewEncoder(w).Encode(counts)
			return
		}
		var req mcWireRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		raw := reply(req, source)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":`))
		_, _ = w.Write(req.ID)
		if raw == nil {
			_, _ = w.Write([]byte(`,"error":{"code":-32601,"message":"unconfigured memory benchmark fixture route"}}`))
			return
		}
		_, _ = w.Write([]byte(`,"result":`))
		_, _ = w.Write(raw)
		_, _ = w.Write([]byte(`}`))
	}
	endpoints := make([]string, n)
	for i := range n {
		var serve http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler(w, r, i) })
		if len(cfg.HeadEvents) != 0 {
			serve = mcWSHandler(t, serve, cfg.HeadEvents, func(req mcWireRequest) json.RawMessage { return reply(req, i) })
		}
		srv := httptest.NewServer(serve)
		defer srv.Close()
		endpoints[i] = srv.URL
	}
	if err := json.NewEncoder(os.Stdout).Encode(struct{ Endpoints []string }{endpoints}); err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// Filtering happens before a sub-benchmark starts its allocation counter.
func mcSelected(tb testing.TB, name string) bool {
	tb.Helper()
	pattern := os.Getenv("ETHGUARD_MEMORYBENCH_FILTER")
	if pattern == "" {
		return true
	}
	matched, err := regexp.MatchString(pattern, name)
	if err != nil {
		tb.Fatalf("invalid method filter: %v", err)
	}
	return matched
}

func mcJSON(t testing.TB, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func mcFields(t testing.TB, value any) map[string]json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(mcJSON(t, value), &fields); err != nil {
		t.Fatal(err)
	}
	return fields
}

// Geth's JSON includes null for optional header members whose official schema
// permits absence but not null. Fixture setup supplies the strict wire shape.
func admissionHeader(t testing.TB, raw json.RawMessage) json.RawMessage {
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
	return mcJSON(t, fields)
}

type mcFixtures struct {
	Config                               mcServerConfig
	BlockHash, TxHash                    ethapi.Hash
	Address                              ethapi.Address
	TxBinary                             *types.Transaction
	TxNative                             *ethapi.Transaction
	TxRaw, BlockRaw, ReceiptRaw, LogsRaw json.RawMessage
	Binary                               []byte
	Call                                 ethapi.CallMsg
	Filter                               ethapi.FilterQuery
	Reference                            ethapi.BlockReference
	Simulate                             ethapi.SimulateV1Request
	SimulateRaw                          json.RawMessage
	SimulateBase                         ethapi.SimulateBlockReference
}

func mcVector(t testing.TB, method, name string) ([]json.RawMessage, json.RawMessage) {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("module root not found")
		}
		dir = parent
	}
	data, err := os.ReadFile(filepath.Join(dir, "internal/rpcschema/spec/vectors", method, name))
	if err != nil {
		t.Fatal(err)
	}
	var params []json.RawMessage
	var result json.RawMessage
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, ">> ") {
			var req struct{ Params []json.RawMessage }
			if err := json.Unmarshal([]byte(line[3:]), &req); err != nil {
				t.Fatal(err)
			}
			params = req.Params
		}
		if strings.HasPrefix(line, "<< ") {
			var res struct{ Result json.RawMessage }
			if err := json.Unmarshal([]byte(line[3:]), &res); err != nil {
				t.Fatal(err)
			}
			result = res.Result
		}
	}
	if len(result) == 0 {
		t.Fatal("missing vector result")
	}
	return params, result
}

func mcMakeFixtures(t testing.TB) *mcFixtures {
	t.Helper()
	key, err := crypto.HexToECDSA("deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	if err != nil {
		t.Fatal(err)
	}
	to := common.HexToAddress("0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	tx, err := types.SignTx(types.NewTransaction(7, to, big.NewInt(1), 50000, big.NewInt(2), bytes.Repeat([]byte{0xab}, 128)), types.NewEIP155Signer(big.NewInt(1)), key)
	if err != nil {
		t.Fatal(err)
	}
	return mcBuildFixtures(t, tx, to, crypto.PubkeyToAddress(key.PublicKey))
}

func mcBuildFixtures(t testing.TB, tx *types.Transaction, to, from common.Address) *mcFixtures {
	t.Helper()
	f := &mcFixtures{TxBinary: tx, TxHash: ethapi.Hash(tx.Hash().Hex()), Address: ethapi.Address(strings.ToLower(from.Hex()))}
	var err error
	f.Binary, err = tx.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	log := &types.Log{Address: to, Topics: []common.Hash{common.HexToHash("0x42")}, Data: []byte{1, 2}, BlockNumber: 16, TxHash: tx.Hash(), TxIndex: 0, Index: 0}
	receipt := &types.Receipt{Type: types.LegacyTxType, Status: 1, CumulativeGasUsed: 30000, GasUsed: 30000, Logs: []*types.Log{log}, TxHash: tx.Hash(), BlockNumber: big.NewInt(16), TransactionIndex: 0, EffectiveGasPrice: big.NewInt(2)}
	receipt.Bloom = types.CreateBloom(receipt)
	cfg := mcServerConfig{Routes: make(map[string]json.RawMessage), HeadersByHash: make(map[string]json.RawMessage), HeadersByNumber: make(map[string]json.RawMessage), BlocksByHash: make(map[string]json.RawMessage), BlocksByNumber: make(map[string]json.RawMessage)}
	var parent common.Hash
	var head *types.Header
	for i := int64(0); i <= 16; i++ {
		head = &types.Header{ParentHash: parent, Number: big.NewInt(i), Difficulty: big.NewInt(1), UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash, GasLimit: 30000000, Time: uint64(i) * 12, BaseFee: big.NewInt(1)}
		if i == 16 {
			head.TxHash = types.DeriveSha(types.Transactions{tx}, trie.NewStackTrie(nil))
			head.ReceiptHash = types.DeriveSha(types.Receipts{receipt}, trie.NewStackTrie(nil))
			head.Bloom = receipt.Bloom
			head.GasUsed = 30000
		}
		raw := admissionHeader(t, mcJSON(t, head))
		cfg.HeadersByHash[head.Hash().Hex()] = raw
		cfg.HeadersByNumber[fmt.Sprintf("0x%x", i)] = raw
		parent = head.Hash()
	}
	f.BlockHash = ethapi.Hash(head.Hash().Hex())
	receipt.BlockHash = head.Hash()
	log.BlockHash = head.Hash()
	txFields := mcFields(t, tx)
	txFields["from"] = mcJSON(t, strings.ToLower(from.Hex()))
	txFields["blockHash"] = mcJSON(t, head.Hash().Hex())
	txFields["blockNumber"] = json.RawMessage(`"0x10"`)
	txFields["blockTimestamp"] = json.RawMessage(`"0xc0"`)
	txFields["transactionIndex"] = json.RawMessage(`"0x0"`)
	f.TxRaw = mcJSON(t, txFields)
	f.TxNative, _, err = ethguard.DecodeTransaction(f.TxRaw)
	if err != nil {
		t.Fatal(err)
	}
	var blockFields map[string]json.RawMessage
	if err := json.Unmarshal(cfg.HeadersByHash[string(f.BlockHash)], &blockFields); err != nil {
		t.Fatal(err)
	}
	blockFields["transactions"] = mcJSON(t, []json.RawMessage{f.TxRaw})
	blockFields["uncles"] = json.RawMessage(`[]`)
	blockFields["size"] = mcJSON(t, fmt.Sprintf("0x%x", types.NewBlockWithHeader(head).WithBody(types.Body{Transactions: types.Transactions{tx}}).Size()))
	f.BlockRaw = mcJSON(t, blockFields)
	cfg.BlocksByHash[string(f.BlockHash)] = f.BlockRaw
	cfg.BlocksByNumber["0x10"] = f.BlockRaw
	for _, tag := range []string{"latest", "safe", "finalized", "pending"} {
		cfg.HeadersByNumber[tag] = cfg.HeadersByHash[string(f.BlockHash)]
		cfg.BlocksByNumber[tag] = f.BlockRaw
	}
	cfg.HeadersByNumber["earliest"] = cfg.HeadersByNumber["0x0"]
	receiptFields := mcFields(t, receipt)
	delete(receiptFields, "root")
	receiptFields["from"] = mcJSON(t, strings.ToLower(from.Hex()))
	receiptFields["to"] = mcJSON(t, strings.ToLower(to.Hex()))
	f.ReceiptRaw = mcJSON(t, receiptFields)
	f.LogsRaw = mcJSON(t, []*types.Log{log})
	f.Call, err = ethapi.NewCallMsg(mcJSON(t, map[string]any{"from": strings.ToLower(from.Hex()), "to": strings.ToLower(to.Hex()), "input": "0x0102"}))
	if err != nil {
		t.Fatal(err)
	}
	f.Reference = ethapi.BlockReference{BlockHash: &f.BlockHash}
	f.Filter, err = ethapi.NewFilterQuery(mcJSON(t, map[string]any{"blockHash": string(f.BlockHash)}))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"eth_chainId": `"0x1"`, "net_version": `"1"`, "net_peerCount": `"0x2"`, "net_listening": `true`, "eth_syncing": `false`, "eth_blockNumber": `"0x10"`, "eth_getBalance": `"0x64"`, "eth_getTransactionCount": `"0x7"`, "eth_getBlockTransactionCountByHash": `"0x1"`, "eth_getBlockTransactionCountByNumber": `"0x1"`, "eth_getStorageAt": `"0x0000000000000000000000000000000000000000000000000000000000000001"`, "eth_getCode": `"0x6000"`, "eth_call": `"0x0102"`, "eth_estimateGas": `"0x7530"`, "eth_gasPrice": `"0x2"`, "eth_maxPriorityFeePerGas": `"0x1"`, "eth_blobBaseFee": `"0x1"`, "eth_feeHistory": `{"oldestBlock":"0x10","baseFeePerGas":["0x1","0x1"],"gasUsedRatio":[0.001],"reward":[["0x1"]]}`, "eth_createAccessList": `{"accessList":[],"gasUsed":"0x7530"}`} {
		cfg.Routes[k] = json.RawMessage(v)
	}
	cfg.Routes["eth_getTransactionByHash"] = f.TxRaw
	cfg.Routes["eth_getTransactionByBlockHashAndIndex"] = f.TxRaw
	cfg.Routes["eth_getTransactionReceipt"] = f.ReceiptRaw
	cfg.Routes["eth_getBlockReceipts"] = mcJSON(t, []json.RawMessage{f.ReceiptRaw})
	cfg.Routes["eth_getLogs"] = f.LogsRaw
	cfg.Routes["eth_sendRawTransaction"] = mcJSON(t, string(f.TxHash))
	params, simResult := mcVector(t, "eth_simulateV1", "ethSimulate-simple.io")
	f.SimulateRaw = params[0]
	f.Simulate, err = ethapi.NewSimulateV1Request(params[0])
	if err != nil {
		t.Fatal(err)
	}
	var simBlocks []struct{ ParentHash ethapi.Hash }
	if err := json.Unmarshal(simResult, &simBlocks); err != nil || len(simBlocks) != 1 {
		t.Fatal("invalid simulate fixture")
	}
	f.SimulateBase = ethapi.SimulateBlockReference{BlockHash: &simBlocks[0].ParentHash}
	cfg.Routes["eth_simulateV1"] = simResult
	_, simHead := mcVector(t, "eth_getBlockByNumber", "get-latest.io")
	cfg.HeadersByHash[string(simBlocks[0].ParentHash)] = simHead
	f.Config = cfg
	return f
}
