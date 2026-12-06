package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

func nativeMemoryPolicy(n int) *runtime.CallMemoryPolicy {
	// Explicit test coefficients and ceilings, never calibrated defaults.
	limits := read.ReceiveLimits{ResponseLimit: 1 << 20, IdentityResponseLimit: 512, ReferenceResponseLimit: 1 << 20, DependencyResponseLimit: 1 << 20, MaxRetainedResponseBytes: 8 << 20, Request: adjudication.RequestLimits{MaxBytes: 1 << 20, MaxItems: 10000, MaxDepth: 32, MaxDependencies: 1024}}
	work := runtime.Workset{Limits: limits, FixedBytes: 1 << 20, PerMemberBytes: 1 << 20}
	return &runtime.CallMemoryPolicy{CapacityBytes: clientWorksetAmount(work, n), MaxCalls: 2, ProcessingSlots: 1, MaxWaiters: 1, WaitTimeout: time.Second, Small: work, Dynamic: work, Heavy: work}
}

func nativeMemoryFleet(t *testing.T, head json.RawMessage, policies ...*runtime.CallMemoryPolicy) (*Client, []*rpctest.Node) {
	t.Helper()
	nodes := make([]*rpctest.Node, 3)
	cfg := Config{ChainID: 1}
	for i := range nodes {
		node := rpctest.NewNode(1)
		nodes[i] = node
		t.Cleanup(node.Close)
		node.ReturnRaw(methods.MethodGetBlockByNumber, head)
		node.ReturnRaw(methods.MethodGetBlockByHash, head)
		cfg.Endpoints = append(cfg.Endpoints, node.URL())
	}
	policy := nativeMemoryPolicy(3)
	if len(policies) > 0 {
		policy = policies[0]
	}
	c, err := openWithCallMemory(cfg, policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, nodes
}

func nativeMemoryHeader(t *testing.T) (json.RawMessage, ethapi.Hash) {
	t.Helper()
	header := &types.Header{Number: big.NewInt(16), Difficulty: new(big.Int), UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash, GasLimit: 30000000, Time: 192, BaseFee: new(big.Int)}
	raw, err := header.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for key, value := range fields {
		if string(value) == "null" {
			delete(fields, key)
		}
	}
	fields["transactions"] = json.RawMessage(`[]`)
	fields["uncles"] = json.RawMessage(`[]`)
	fields["size"] = json.RawMessage(`"0x200"`)
	raw, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return raw, ethapi.Hash(header.Hash().Hex())
}

func TestNativeMemoryHTTPReadMethodsAndShapes(t *testing.T) {
	head, hash := nativeMemoryHeader(t)
	address := ethapi.Address("0x" + strings.Repeat("0", 40))
	slot := ethapi.Hash("0x" + strings.Repeat("0", 64))
	quantity := ethapi.Quantity("0x10")
	blockRef := ethapi.BlockReference{BlockNumber: &quantity}
	query := ethapi.FilterQuery{FilterByBlockHash: &ethapi.FilterQueryHash{BlockHash: hash}}
	type run func(context.Context, *Client) (CallResult, error)
	cases := []struct {
		name, method string
		reply        json.RawMessage
		selected     bool
		want         error
		run          run
	}{
		{"chain", methods.MethodChainID, json.RawMessage(`"0x1"`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) { _, r, e := c.ChainID(ctx); return r, e }},
		{"network", methods.MethodNetVersion, json.RawMessage(`"1"`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) { _, r, e := c.NetworkID(ctx); return r, e }},
		{"balance-number", methods.MethodGetBalance, json.RawMessage(`"0x1"`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.BalanceAt(ctx, address, big.NewInt(16))
			return r, e
		}},
		{"balance-hash", methods.MethodGetBalance, json.RawMessage(`"0x1"`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.BalanceAtHash(ctx, address, hash)
			return r, e
		}},
		{"balance-latest", methods.MethodGetBalance, json.RawMessage(`"0x1"`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.BalanceAt(ctx, address, nil)
			return r, e
		}},
		{"balance-pending", methods.MethodGetBalance, json.RawMessage(`"0x1"`), true, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.PendingBalanceAt(ctx, address)
			return r, e
		}},
		{"nonce-number", methods.MethodGetTransactionCount, json.RawMessage(`"0x1"`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.NonceAt(ctx, address, big.NewInt(16))
			return r, e
		}},
		{"nonce-hash", methods.MethodGetTransactionCount, json.RawMessage(`"0x1"`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.NonceAtHash(ctx, address, hash)
			return r, e
		}},
		{"nonce-pending", methods.MethodGetTransactionCount, json.RawMessage(`"0x1"`), true, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.PendingNonceAt(ctx, address)
			return r, e
		}},
		{"storage-number", methods.MethodGetStorageAt, json.RawMessage(`"0x` + strings.Repeat("0", 64) + `"`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.StorageAt(ctx, address, slot, big.NewInt(16))
			return r, e
		}},
		{"storage-hash", methods.MethodGetStorageAt, json.RawMessage(`"0x` + strings.Repeat("0", 64) + `"`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.StorageAtHash(ctx, address, slot, hash)
			return r, e
		}},
		{"storage-pending", methods.MethodGetStorageAt, json.RawMessage(`"0x` + strings.Repeat("0", 64) + `"`), true, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.PendingStorageAt(ctx, address, slot)
			return r, e
		}},
		{"code-number", methods.MethodGetCode, json.RawMessage(`"0x0102"`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.CodeAt(ctx, address, big.NewInt(16))
			return r, e
		}},
		{"code-hash", methods.MethodGetCode, json.RawMessage(`"0x0102"`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.CodeAtHash(ctx, address, hash)
			return r, e
		}},
		{"code-pending", methods.MethodGetCode, json.RawMessage(`"0x0102"`), true, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.PendingCodeAt(ctx, address)
			return r, e
		}},
		{"call-number", methods.MethodCall, json.RawMessage(`"0x0102"`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.CallContract(ctx, ethapi.CallMsg{}, big.NewInt(16))
			return r, e
		}},
		{"call-hash", methods.MethodCall, json.RawMessage(`"0x0102"`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.CallContractAtHash(ctx, ethapi.CallMsg{}, hash)
			return r, e
		}},
		{"call-pending", methods.MethodCall, json.RawMessage(`"0x0102"`), true, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.PendingCallContract(ctx, ethapi.CallMsg{})
			return r, e
		}},
		{"estimate", methods.MethodEstimateGas, json.RawMessage(`"0x5208"`), true, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.EstimateGas(ctx, ethapi.CallMsg{})
			return r, e
		}},
		{"estimate-number", methods.MethodEstimateGas, json.RawMessage(`"0x5208"`), true, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.EstimateGasAtBlock(ctx, ethapi.CallMsg{}, big.NewInt(16))
			return r, e
		}},
		{"estimate-hash", methods.MethodEstimateGas, json.RawMessage(`"0x5208"`), true, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.EstimateGasAtBlockHash(ctx, ethapi.CallMsg{}, hash)
			return r, e
		}},
		{"gas-price", methods.MethodGasPrice, json.RawMessage(`"0x1"`), true, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.SuggestGasPrice(ctx)
			return r, e
		}},
		{"gas-tip", methods.MethodMaxPriorityFeePerGas, json.RawMessage(`"0x1"`), true, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.SuggestGasTipCap(ctx)
			return r, e
		}},
		{"blob-fee", methods.MethodBlobBaseFee, json.RawMessage(`"0x1"`), true, nil, func(ctx context.Context, c *Client) (CallResult, error) { _, r, e := c.BlobBaseFee(ctx); return r, e }},
		{"peer-count", methods.MethodPeerCount, json.RawMessage(`"0x1"`), true, nil, func(ctx context.Context, c *Client) (CallResult, error) { _, r, e := c.PeerCount(ctx); return r, e }},
		{"sync", methods.MethodSyncing, json.RawMessage(`false`), true, nil, func(ctx context.Context, c *Client) (CallResult, error) { _, r, e := c.SyncProgress(ctx); return r, e }},
		{"block-number", methods.MethodBlockNumber, nil, false, nil, func(ctx context.Context, c *Client) (CallResult, error) { _, r, e := c.BlockNumber(ctx); return r, e }},
		{"block-hash", methods.MethodGetBlockByHash, head, false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.BlockByHash(ctx, hash)
			return r, e
		}},
		{"block-height", methods.MethodGetBlockByNumber, head, false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.BlockByNumber(ctx, big.NewInt(16))
			return r, e
		}},
		{"header-hash", methods.MethodGetBlockByHash, head, false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.HeaderByHash(ctx, hash)
			return r, e
		}},
		{"header-height", methods.MethodGetBlockByNumber, head, false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.HeaderByNumber(ctx, big.NewInt(16))
			return r, e
		}},
		{"tx-absent", methods.MethodGetTransactionByHash, json.RawMessage(`null`), false, rpc.ErrNotFound, func(ctx context.Context, c *Client) (CallResult, error) {
			_, _, r, e := c.TransactionByHash(ctx, slot)
			return r, e
		}},
		{"tx-in-block-absent", methods.MethodGetTransactionByBlockHashAndIndex, json.RawMessage(`null`), false, rpc.ErrNotFound, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.TransactionInBlock(ctx, hash, 0)
			return r, e
		}},
		{"tx-count", methods.MethodGetBlockTransactionCountByHash, json.RawMessage(`"0x0"`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.TransactionCount(ctx, hash)
			return r, e
		}},
		{"pending-count", methods.MethodGetBlockTransactionCountByNumber, json.RawMessage(`"0x0"`), true, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.PendingTransactionCount(ctx)
			return r, e
		}},
		{"receipt-absent", methods.MethodGetTransactionReceipt, json.RawMessage(`null`), false, rpc.ErrNotFound, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.TransactionReceipt(ctx, slot)
			return r, e
		}},
		{"receipts-empty", methods.MethodGetBlockReceipts, json.RawMessage(`[]`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.BlockReceipts(ctx, blockRef)
			return r, e
		}},
		{"logs-empty", methods.MethodGetLogs, json.RawMessage(`[]`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.FilterLogs(ctx, query)
			return r, e
		}},
		{"fee-history", methods.MethodFeeHistory, json.RawMessage(`{"oldestBlock":"0x10","baseFeePerGas":["0x0","0x0"],"gasUsedRatio":[0],"reward":[["0x1"]]}`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.FeeHistory(ctx, 1, big.NewInt(16), []float64{50})
			return r, e
		}},
		{"access-list", methods.MethodCreateAccessList, json.RawMessage(`{"accessList":[],"gasUsed":"0x5208"}`), false, nil, func(ctx context.Context, c *Client) (CallResult, error) {
			_, r, e := c.CreateAccessList(ctx, map[string]any{})
			return r, e
		}},
	}
	seen := make(map[string]bool)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, nodes := nativeMemoryFleet(t, head)
			if tc.reply != nil {
				for _, node := range nodes {
					node.ReturnRaw(tc.method, tc.reply)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			result, err := tc.run(ctx, c)
			if (tc.want == nil && err != nil) || (tc.want != nil && !errors.Is(err, tc.want)) || result.Err != err || result.Decision == nil { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
				t.Fatalf("native %s result=%+v err=%v want=%v", tc.name, result, err, tc.want)
			}
			d := result.Decision
			status := rpc.Corroborated
			if tc.selected {
				status = rpc.Selected
			}
			if d.Status != status || d.Adjudication.Basis != 3 || d.Adjudication.Required < 1 {
				t.Fatalf("native method lost its contract: %+v", d)
			}
			if tc.name == "access-list" {
				if d.Reference == nil || d.Reference.Hash != string(hash) || d.Prepared == nil {
					t.Fatalf("omitted access-list reference was not established: %+v", d)
				}
				var params []json.RawMessage
				if err := json.Unmarshal(d.Prepared.Params, &params); err != nil || len(params) != 2 {
					t.Fatalf("access-list default parameters: %s / %v", d.Prepared.Params, err)
				}
				var pinned map[string]string
				if err := json.Unmarshal(params[1], &pinned); err != nil || pinned["blockHash"] != string(hash) {
					t.Fatalf("access-list default did not bind Prepared to its reference: %s / %v", params[1], err)
				}
			}
			if u := c.runtime.CallMemoryUsage(); u.PeakReservedBytes != nativeMemoryPolicy(3).CapacityBytes || u.Entries != 0 || u.ReservedBytes != 0 {
				t.Fatalf("native %s bypassed or leaked its root: %+v", tc.name, u)
			}
			if len(nodes[0].Calls()) == 0 {
				t.Fatal("native call never reached real HTTP")
			}
			seen[tc.method] = true
		})
	}
	for _, method := range methods.RegisteredNames() {
		if method == methods.MethodListening || method == methods.MethodSimulateV1 {
			continue
		} // generic-only; simulation has its own official-vector case below
		if !seen[method] {
			t.Fatalf("native method missing from HTTP coverage: %s", method)
		}
	}
}

func nativeVector(t *testing.T, path string) ([]json.RawMessage, json.RawMessage) {
	t.Helper()
	raw, err := os.ReadFile("../rpcschema/spec/vectors/" + path)
	if err != nil {
		t.Fatal(err)
	}
	var params []json.RawMessage
	var result json.RawMessage
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, ">> ") {
			var req struct{ Params []json.RawMessage }
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, ">> ")), &req); err != nil {
				t.Fatal(err)
			}
			params = req.Params
		}
		if strings.HasPrefix(line, "<< ") {
			var resp struct{ Result json.RawMessage }
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "<< ")), &resp); err != nil {
				t.Fatal(err)
			}
			result = resp.Result
		}
	}
	if result == nil {
		t.Fatal("official vector has no result")
	}
	return params, result
}

func TestNativeMemoryHTTPSimulateOfficialVector(t *testing.T) {
	_, head := nativeVector(t, "eth_getBlockByNumber/get-latest.io")
	params, reply := nativeVector(t, "eth_simulateV1/ethSimulate-simple.io")
	payload, err := ethapi.NewSimulateV1Request(params[0])
	if err != nil {
		t.Fatal(err)
	}
	c, nodes := nativeMemoryFleet(t, head)
	for _, node := range nodes {
		node.ReturnRaw(methods.MethodSimulateV1, reply)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	blocks, result, err := c.SimulateV1(ctx, payload, nil)
	if err != nil || len(blocks) == 0 || result.Decision == nil || result.Decision.Status != rpc.Corroborated {
		t.Fatalf("controlled official simulation: blocks=%d result=%+v err=%v", len(blocks), result, err)
	}
	assertMemoryIdle(t, c)
}

func TestNativeMemoryChecksOriginalInputBeforeGeneratedMarshal(t *testing.T) {
	head, _ := nativeMemoryHeader(t)
	c, nodes := nativeMemoryFleet(t, head)
	huge := ethapi.Data("0x" + strings.Repeat("ab", 1<<20))
	_, tx, _ := nativeMemoryTransaction(t)
	tx.SignedLegacyTransaction.Input = huge
	for name, run := range map[string]func() (CallResult, error){
		"CallMsg": func() (CallResult, error) {
			_, r, e := c.CallContract(t.Context(), ethapi.CallMsg{Input: &huge}, nil)
			return r, e
		},
		"SimulateRaw": func() (CallResult, error) {
			_, r, e := c.SimulateV1(t.Context(), ethapi.SimulateV1Request{AdditionalProperties: map[string]json.RawMessage{"vendor": json.RawMessage(`"` + string(huge) + `"`)}}, nil)
			return r, e
		},
		"TransactionAux": func() (CallResult, error) {
			_, r, e := c.TransactionSender(t.Context(), tx, ethapi.Hash("0x"+strings.Repeat("0", 64)), 0)
			return r, e
		},
		"BigInt": func() (CallResult, error) {
			_, r, e := c.BalanceAt(t.Context(), ethapi.Address("0x"+strings.Repeat("0", 40)), new(big.Int).Lsh(big.NewInt(1), 1<<23))
			return r, e
		},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := run()
			if !errors.Is(err, rpc.ErrMemoryBudget) || result.Decision == nil || result.Decision.Prepared != nil || result.Decision.Adjudication.Reason != rpc.ReasonResourceLimit || result.Decision.Adjudication.Basis != 3 {
				t.Fatalf("unbounded original input reached generated marshal: %+v %v", result, err)
			}
			assertMemoryIdle(t, c)
		})
	}
	for _, node := range nodes {
		if len(node.Calls()) != 0 {
			t.Fatal("input rejection contacted HTTP")
		}
	}
}

type nativeMemoryMarshaler struct {
	calls atomic.Int32
	value string
}

func (p *nativeMemoryMarshaler) MarshalJSON() ([]byte, error) {
	p.calls.Add(1)
	return []byte(p.value), nil
}

func TestNativeMemoryOpaqueMarshalerBoundedAndCalledOnce(t *testing.T) {
	head, _ := nativeMemoryHeader(t)
	for _, large := range []bool{false, true} {
		t.Run(fmt.Sprint(large), func(t *testing.T) {
			c, nodes := nativeMemoryFleet(t, head)
			for _, node := range nodes {
				node.ReturnRaw(methods.MethodCreateAccessList, json.RawMessage(`{"accessList":[],"gasUsed":"0x1"}`))
			}
			param := &nativeMemoryMarshaler{value: `{}`}
			if large {
				param.value = `{"vendor":"` + strings.Repeat("x", 2<<20) + `"}`
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			_, result, err := c.CreateAccessList(ctx, param)
			if param.calls.Load() != 1 {
				t.Fatalf("custom marshaler calls=%d", param.calls.Load())
			}
			if large {
				if !errors.Is(err, rpc.ErrMemoryBudget) || result.Decision == nil || result.Decision.Adjudication.Reason != rpc.ReasonResourceLimit {
					t.Fatalf("oversized user product copied unchecked: %+v %v", result, err)
				}
			} else if err != nil || result.Decision == nil {
				t.Fatalf("supported opaque marshaler rejected: %+v %v", result, err)
			}
			assertMemoryIdle(t, c)
		})
	}
}

func nativeMemoryTransaction(t *testing.T) (json.RawMessage, *ethapi.Transaction, ethapi.Hash) {
	t.Helper()
	key, err := crypto.HexToECDSA("deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	if err != nil {
		t.Fatal(err)
	}
	to := common.HexToAddress("0x" + strings.Repeat("b", 40))
	tx, err := types.SignTx(types.NewTx(&types.LegacyTx{Nonce: 7, GasPrice: big.NewInt(1), Gas: 21000, To: &to, Value: big.NewInt(1)}), types.HomesteadSigner{}, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := tx.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"maxFeePerGas", "maxPriorityFeePerGas", "chainId", "accessList", "yParity"} {
		delete(fields, name)
	}
	for _, name := range []string{"blockHash", "blockNumber", "blockTimestamp", "transactionIndex"} {
		fields[name] = json.RawMessage(`null`)
	}
	fields["from"], _ = json.Marshal(strings.ToLower(crypto.PubkeyToAddress(key.PublicKey).Hex()))
	raw, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	value, err := ethapi.NewTransaction(raw)
	if err != nil {
		t.Fatal(err)
	}
	return raw, &value, ethapi.Hash(tx.Hash().Hex())
}

func TestNativeMemoryHTTPTransactionTypedAndSenderAuxiliary(t *testing.T) {
	head, blockHash := nativeMemoryHeader(t)
	raw, tx, hash := nativeMemoryTransaction(t)
	c, nodes := nativeMemoryFleet(t, head)
	for _, node := range nodes {
		node.ReturnRaw(methods.MethodGetTransactionByHash, raw)
		node.ReturnRaw(methods.MethodGetTransactionByBlockHashAndIndex, json.RawMessage(`null`))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	value, pending, result, err := c.TransactionByHash(ctx, hash)
	if err != nil || value == nil || !pending || result.Decision == nil || result.Decision.Status != rpc.Corroborated {
		t.Fatalf("controlled signed transaction decode: value=%v pending=%v result=%+v err=%v", value, pending, result, err)
	}
	assertMemoryIdle(t, c)
	_, result, err = c.TransactionSender(ctx, tx, blockHash, 0)
	if !errors.Is(err, rpc.ErrNotFound) || result.Decision == nil || result.Decision.Status != rpc.Corroborated {
		t.Fatalf("sender auxiliary was not checked within its single root: %+v %v", result, err)
	}
	assertMemoryIdle(t, c)
}

func TestNativeMemoryFixedInvalidInputKeepsInvalidRequest(t *testing.T) {
	head, _ := nativeMemoryHeader(t)
	c, nodes := nativeMemoryFleet(t, head)
	huge := strings.Repeat("z", 2<<20)
	for name, run := range map[string]func() (CallResult, error){
		"address": func() (CallResult, error) {
			_, r, e := c.BalanceAt(t.Context(), ethapi.Address(huge), nil)
			return r, e
		},
		"hash": func() (CallResult, error) { _, r, e := c.HeaderByHash(t.Context(), ethapi.Hash(huge)); return r, e },
		"prefix": func() (CallResult, error) {
			_, r, e := c.HeaderByHash(t.Context(), ethapi.Hash("1x"+strings.Repeat("0", 64)))
			return r, e
		},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := run()
			if !errors.Is(err, rpc.ErrInvalidRequest) || errors.Is(err, rpc.ErrMemoryBudget) || len(err.Error()) > 256 || result.Decision != nil {
				t.Fatalf("fixed invalid input lost bounded argument error: %+v %v", result, err)
			}
			assertMemoryIdle(t, c)
		})
	}
	for _, node := range nodes {
		if len(node.Calls()) != 0 {
			t.Fatal("fixed invalid input reached HTTP")
		}
	}
}

func nativeMemoryReceipt(t *testing.T, hash, blockHash ethapi.Hash) json.RawMessage {
	t.Helper()
	receipt := &types.Receipt{Type: types.LegacyTxType, Status: types.ReceiptStatusSuccessful, CumulativeGasUsed: 21000, Logs: []*types.Log{}, TxHash: common.HexToHash(string(hash)), GasUsed: 21000, BlockHash: common.HexToHash(string(blockHash)), BlockNumber: big.NewInt(16), TransactionIndex: 0, EffectiveGasPrice: big.NewInt(1)}
	raw, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "root")
	fields["from"] = json.RawMessage(`"0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`)
	raw, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestNativeMemoryHTTPReceiptBindAndDependencyLimit(t *testing.T) {
	head, blockHash := nativeMemoryHeader(t)
	_, _, hash := nativeMemoryTransaction(t)
	reply := nativeMemoryReceipt(t, hash, blockHash)
	for _, limited := range []bool{false, true} {
		t.Run(fmt.Sprint(limited), func(t *testing.T) {
			policy := nativeMemoryPolicy(3)
			if limited {
				policy.Dynamic.Limits.DependencyResponseLimit = 64
			}
			c, nodes := nativeMemoryFleet(t, head, policy)
			for _, node := range nodes {
				node.ReturnRaw(methods.MethodGetTransactionReceipt, reply)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			receipt, result, err := c.TransactionReceipt(ctx, hash)
			if limited {
				var body *transport.BodyLimitError
				if receipt != nil || !errors.Is(err, rpc.ErrMemoryBudget) || !errors.As(err, &body) || body.Source != transport.LocalMethodCap || body.Limit != 64 || result.Decision == nil || result.Decision.Adjudication.Reason != rpc.ReasonResourceLimit || result.Decision.Reference == nil {
					t.Fatalf("receipt Bind bypassed dependency cap or lost reference: %+v %v", result, err)
				}
			} else if err != nil || receipt == nil || receipt.TransactionHash != hash || result.Decision == nil || result.Decision.Status != rpc.Corroborated {
				t.Fatalf("controlled receipt Bind/typed decode failed: receipt=%+v result=%+v err=%v", receipt, result, err)
			}
			assertMemoryIdle(t, c)
		})
	}
}

func TestNativeMemoryHTTPFullBlockUncleAndHeader(t *testing.T) {
	uncle := &types.Header{ParentHash: common.HexToHash("0x1"), Number: big.NewInt(15), Difficulty: big.NewInt(1), GasLimit: 30000000, Time: 180}
	uncleRaw, err := uncle.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	head := &types.Header{ParentHash: common.HexToHash("0x2"), Number: big.NewInt(16), Difficulty: big.NewInt(1), GasLimit: 30000000, Time: 192, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash, UncleHash: types.CalcUncleHash([]*types.Header{uncle})}
	raw, err := head.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(validClientHeader(t, raw), &fields); err != nil {
		t.Fatal(err)
	}
	fields["transactions"] = json.RawMessage(`[]`)
	fields["uncles"], _ = json.Marshal([]common.Hash{uncle.Hash()})
	fields["size"] = json.RawMessage(`"0x200"`)
	raw, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	for _, limited := range []bool{false, true} {
		t.Run(fmt.Sprint(limited), func(t *testing.T) {
			policy := nativeMemoryPolicy(3)
			if limited {
				policy.Heavy.Limits.DependencyResponseLimit = 64
			}
			c, nodes := nativeMemoryFleet(t, raw, policy)
			for _, node := range nodes {
				node.ReturnRaw("eth_getUncleByBlockHashAndIndex", validClientHeader(t, uncleRaw))
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			block, result, err := c.BlockByHash(ctx, ethapi.Hash(head.Hash().Hex()))
			if limited {
				var body *transport.BodyLimitError
				if block != nil || !errors.Is(err, rpc.ErrMemoryBudget) || !errors.As(err, &body) || body.Limit != 64 || result.Decision == nil || result.Decision.Adjudication.Reason != rpc.ReasonResourceLimit {
					t.Fatalf("uncle cap did not govern full-block admission: %+v %v", result, err)
				}
			} else if err != nil || block == nil || len(block.Uncles) != 1 || result.Decision == nil || len(result.Decision.Provenance) == 0 {
				t.Fatalf("controlled full block lost uncle evidence: block=%+v result=%+v err=%v", block, result, err)
			}
			for _, node := range nodes {
				count := 0
				for _, call := range node.Calls() {
					if call.Method == "eth_getUncleByBlockHashAndIndex" {
						count++
					}
				}
				if count > 1 {
					t.Fatalf("uncle dependency retried %d times", count)
				}
			}
			assertMemoryIdle(t, c)
			// Header shape never needs the full block's uncle-fetch operation.
			header, result, err := c.HeaderByHash(ctx, ethapi.Hash(head.Hash().Hex()))
			if err != nil || header == nil || result.Decision == nil {
				t.Fatalf("header unnecessarily inherited full-block dependency cap: %+v %v", result, err)
			}
			assertMemoryIdle(t, c)
		})
	}
}

func TestNativeMemoryHTTPLogRangeUsesCustomRead(t *testing.T) {
	head, hash := nativeMemoryHeader(t)
	c, nodes := nativeMemoryFleet(t, head)
	for _, node := range nodes {
		node.Handle(methods.MethodGetLogs, func(call rpctest.Call) (any, error) {
			var filter map[string]json.RawMessage
			if len(call.Params) != 1 || json.Unmarshal(call.Params[0], &filter) != nil || string(filter["blockHash"]) != fmt.Sprintf("%q", hash) || filter["fromBlock"] != nil || filter["toBlock"] != nil {
				return nil, rpctest.RPCError(-32602, "range was not decomposed into immutable hash reads")
			}
			return []any{}, nil
		})
	}
	q := ethapi.Quantity("0x10")
	bound := ethapi.FilterBlock{BlockNumber: &q}
	query := ethapi.FilterQuery{FilterByBlockRange: &ethapi.FilterQueryRange{FromBlock: &bound, ToBlock: &bound}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	logs, result, err := c.FilterLogs(ctx, query)
	if err != nil || logs == nil || len(logs) != 0 || result.Decision == nil || result.Decision.Status != rpc.Corroborated || result.Decision.Reference == nil {
		t.Fatalf("controlled custom range read failed: %+v %v", result, err)
	}
	requests := 0
	for _, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method == methods.MethodGetLogs {
				requests++
			}
		}
	}
	if requests < 2 {
		t.Fatal("custom read did not contact the fixed quorum")
	}
	assertMemoryIdle(t, c)
}

func validClientHeader(t *testing.T, raw json.RawMessage) json.RawMessage {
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
