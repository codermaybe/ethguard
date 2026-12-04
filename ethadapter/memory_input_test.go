package ethadapter

import (
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/crypto/kzg4844"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/holiman/uint256"
)

func shapeTestLimits() adapterbridge.InputLimits {
	return adapterbridge.InputLimits{MaxBytes: 4 << 20, MaxItems: 1 << 20, MaxDepth: 32, MaxDependencies: 100}
}

func TestMemoryInputRejectsBeforeConversion(t *testing.T) {
	huge := new(big.Int).Lsh(big.NewInt(1), 1<<18)
	for name, value := range map[string]any{
		"big reference":    huge,
		"call value":       ethereum.CallMsg{Value: huge},
		"call fee":         ethereum.CallMsg{GasFeeCap: huge},
		"call data":        ethereum.CallMsg{Data: make([]byte, 4096)},
		"filter addresses": ethereum.FilterQuery{Addresses: make([]common.Address, 100)},
		"filter topics":    ethereum.FilterQuery{Topics: [][]common.Hash{make([]common.Hash, 100)}},
		"access keys":      ethereum.CallMsg{AccessList: types.AccessList{{StorageKeys: make([]common.Hash, 100)}}},
		"authorization":    ethereum.CallMsg{AuthorizationList: make([]types.SetCodeAuthorization, 100)},
		"simulate balance": ethclient.SimulateOptions{BlockStateCalls: []ethclient.SimulateBlock{{StateOverrides: map[common.Address]ethereum.OverrideAccount{{}: {Balance: huge}}}}},
		"simulate storage": ethclient.SimulateOptions{BlockStateCalls: []ethclient.SimulateBlock{{Calls: make([]ethereum.CallMsg, 100)}}},
	} {
		t.Run(name, func(t *testing.T) {
			l := shapeTestLimits()
			l.MaxBytes = 1024
			if err := checkMemoryInput(l, value); !errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatalf("shape=%v", err)
			}
		})
	}
	for _, limit := range []string{"items", "depth"} {
		t.Run(limit, func(t *testing.T) {
			l := shapeTestLimits()
			if limit == "items" {
				l.MaxItems = 1
			} else {
				l.MaxDepth = 1
			}
			if err := checkMemoryInput(l, ethereum.CallMsg{}); !errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatalf("shape=%v", err)
			}
		})
	}
}

// Count JSON keys, values and containers independently of the shape code.
func jsonShape(v any) (items uint64, depth int) {
	items = 1
	switch v := v.(type) {
	case map[string]any:
		depth = 1
		for _, child := range v {
			n, d := jsonShape(child)
			items += 1 + n
			depth = max(depth, d+1)
		}
	case []any:
		depth = 1
		for _, child := range v {
			n, d := jsonShape(child)
			items += n
			depth = max(depth, d+1)
		}
	}
	return
}
func assertInputShapeCovers(t *testing.T, original any, encoded any) {
	t.Helper()
	raw, err := json.Marshal(encoded)
	if err != nil {
		t.Fatal(err)
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	items, depth := jsonShape(value)
	l := shapeTestLimits()
	s := inputShape{bytes: uint64(l.MaxBytes), items: l.MaxItems, depth: l.MaxDepth}
	s.value(original, 1)
	if s.err != nil {
		t.Fatal(s.err)
	}
	usedBytes, usedItems := uint64(l.MaxBytes)-s.bytes, l.MaxItems-s.items
	if uint64(len(raw)) > usedBytes || items > usedItems {
		t.Fatalf("actual bytes/items=%d/%d exceeds shape=%d/%d", len(raw), items, usedBytes, usedItems)
	}
	// The native scanner visits generated DTO members, including optional
	// pointers and union branches which disappear from the marshaled JSON.
	nativeLimits := adjudication.RequestLimits{MaxBytes: l.MaxBytes, MaxItems: l.MaxItems, MaxDepth: l.MaxDepth}
	facts, err := adjudication.CheckRequestInput([]any{encoded}, nativeLimits)
	if err != nil {
		t.Fatal(err)
	}
	if facts.InputBytes > usedBytes || facts.Items > usedItems {
		t.Fatalf("native DTO bytes/items=%d/%d exceeds shape=%d/%d", facts.InputBytes, facts.Items, usedBytes, usedItems)
	}
	for d := 1; d < l.MaxDepth; d++ {
		nativeLimits.MaxDepth = d
		if _, err := adjudication.CheckRequestInput([]any{encoded}, nativeLimits); err == nil {
			break
		}
		small := l
		small.MaxDepth = d
		if err := checkMemoryInput(small, original); !errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatalf("native DTO rejected depth %d after shape allowed it: %v", d, err)
		}
	}
	for d := 1; d < depth; d++ {
		small := l
		small.MaxDepth = d
		if err := checkMemoryInput(small, original); !errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatalf("actual depth %d accepted at %d: %v", depth, d, err)
		}
	}
}

func TestMemoryTransactionSenderProductsBoundGeneratedDTOs(t *testing.T) {
	key, err := crypto.HexToECDSA(strings.Repeat("01", 32))
	if err != nil {
		t.Fatal(err)
	}
	to := common.Address{1}
	one, q := big.NewInt(1), uint256.NewInt(1)
	access := types.AccessList{{Address: to, StorageKeys: []common.Hash{{1}}}}
	auth, err := types.SignSetCode(key, types.SetCodeAuthorization{ChainID: *q, Address: to})
	if err != nil {
		t.Fatal(err)
	}
	for _, inner := range []types.TxData{
		&types.LegacyTx{Gas: 21000, GasPrice: one, Value: one, To: &to},
		&types.AccessListTx{ChainID: one, Gas: 30000, GasPrice: one, Value: one, To: &to, AccessList: access},
		&types.DynamicFeeTx{ChainID: one, Gas: 30000, GasFeeCap: one, GasTipCap: one, Value: one, To: &to, AccessList: access},
		&types.BlobTx{ChainID: q, Gas: 30000, GasFeeCap: q, GasTipCap: q, Value: q, To: to, BlobFeeCap: q, AccessList: access, BlobHashes: []common.Hash{{1}}},
		&types.SetCodeTx{ChainID: q, Gas: 30000, GasFeeCap: q, GasTipCap: q, Value: q, To: to, AccessList: access, AuthList: []types.SetCodeAuthorization{auth}},
	} {
		t.Run(reflect.TypeOf(inner).String(), func(t *testing.T) {
			tx, err := types.SignTx(types.NewTx(inner), types.LatestSignerForChainID(one), key)
			if err != nil {
				t.Fatal(err)
			}
			converted, _, err := fromTransaction(tx)
			if err != nil {
				t.Fatal(err)
			}
			assertInputShapeCovers(t, tx, converted)
		})
	}
}

func TestMemoryShapeRejectsCountOverflow(t *testing.T) {
	s := inputShape{bytes: ^uint64(0), items: ^uint64(0), depth: 64}
	s.repeat(int(^uint(0)>>1), 384, 16)
	if !errors.Is(s.err, rpc.ErrMemoryBudget) {
		t.Fatalf("overflow was accepted: %+v", s)
	}
}
func TestMemoryInputBoundsCompleteFromProducts(t *testing.T) {
	q := uint256.NewInt(1)
	call := ethereum.CallMsg{To: new(common.Address), Gas: 21, GasPrice: big.NewInt(1), GasFeeCap: big.NewInt(2), GasTipCap: big.NewInt(3), BlobGasFeeCap: big.NewInt(4), Value: big.NewInt(5), Data: []byte{1, 2}, AccessList: types.AccessList{{StorageKeys: []common.Hash{{}}}}, BlobHashes: []common.Hash{{}}, AuthorizationList: []types.SetCodeAuthorization{{ChainID: *q, R: *q, S: *q}}}
	converted, _, err := FromGethCallMsg(call)
	if err != nil {
		t.Fatal(err)
	}
	assertInputShapeCovers(t, call, converted)
	filter := ethereum.FilterQuery{FromBlock: big.NewInt(0), ToBlock: big.NewInt(3), Addresses: []common.Address{{}}, Topics: [][]common.Hash{{{}}, nil}}
	query, _, err := FromGethFilterQuery(filter)
	if err != nil {
		t.Fatal(err)
	}
	assertInputShapeCovers(t, filter, query)
	opts := ethclient.SimulateOptions{BlockStateCalls: []ethclient.SimulateBlock{{Calls: []ethereum.CallMsg{call}, BlockOverrides: &ethereum.BlockOverrides{Number: big.NewInt(1), Difficulty: big.NewInt(2), Time: 3, GasLimit: 4, Coinbase: common.Address{1}, Random: common.Hash{1}, BaseFee: big.NewInt(5)}, StateOverrides: map[common.Address]ethereum.OverrideAccount{{}: {Nonce: 1, Code: []byte{1}, Balance: big.NewInt(1), State: map[common.Hash]common.Hash{{}: {}}, StateDiff: map[common.Hash]common.Hash{{}: {}}}}}}}
	// Both state/stateDiff are deliberately measured even if the semantic
	// constructor rejects their combination. Use each valid product in turn.
	for _, stateDiff := range []bool{false, true} {
		account := opts.BlockStateCalls[0].StateOverrides[common.Address{}]
		if stateDiff {
			account.State = nil
			account.StateDiff = map[common.Hash]common.Hash{{}: {}}
		} else {
			account.StateDiff = nil
		}
		opts.BlockStateCalls[0].StateOverrides[common.Address{}] = account
		value, _, err := fromSimulate(opts)
		if err != nil {
			t.Fatal(err)
		}
		assertInputShapeCovers(t, opts, value)
	}
}

func TestMemoryTransactionFiveLayoutsAndEncodedBounds(t *testing.T) {
	bigOne := big.NewInt(1)
	q := uint256.NewInt(1)
	for _, inner := range []types.TxData{
		&types.LegacyTx{GasPrice: bigOne, Value: bigOne, V: bigOne, R: bigOne, S: bigOne, Data: []byte{1}},
		&types.AccessListTx{ChainID: bigOne, GasPrice: bigOne, Value: bigOne, V: bigOne, R: bigOne, S: bigOne, AccessList: types.AccessList{{StorageKeys: []common.Hash{{}}}}},
		&types.DynamicFeeTx{ChainID: bigOne, GasTipCap: bigOne, GasFeeCap: bigOne, Value: bigOne, V: bigOne, R: bigOne, S: bigOne},
		&types.BlobTx{ChainID: q, GasTipCap: q, GasFeeCap: q, Value: q, BlobFeeCap: q, V: q, R: q, S: q, BlobHashes: []common.Hash{{}}, Sidecar: types.NewBlobTxSidecar(0, []kzg4844.Blob{{}}, []kzg4844.Commitment{{}}, []kzg4844.Proof{{}})},
		&types.SetCodeTx{ChainID: q, GasTipCap: q, GasFeeCap: q, Value: q, V: q, R: q, S: q, AuthList: []types.SetCodeAuthorization{{ChainID: *q, R: *q, S: *q}}},
	} {
		t.Run(reflect.TypeOf(inner).String(), func(t *testing.T) {
			tx := types.NewTx(inner)
			if err := checkMemoryInput(shapeTestLimits(), tx); err != nil {
				t.Fatal(err)
			}
			assertInputShapeCovers(t, tx, tx)
		})
	}
	if !bigIntLayout() || !accessListLayout() || !authorizationLayout() || !sidecarLayout() {
		t.Fatal("geth/stdlib layout changed: review the closed memory contract")
	}
	wrong := append([]transactionField(nil), legacyShape...)
	wrong[0].name = "Changed"
	if transactionLayout(reflect.TypeFor[types.LegacyTx](), wrong) {
		t.Fatal("layout mismatch accepted")
	}
	if err := checkMemoryInput(shapeTestLimits(), new(types.Transaction)); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("nil inner=%v", err)
	}
}
func TestMemoryTransactionPrivateAmountsAndSidecarsAreBounded(t *testing.T) {
	huge := new(big.Int).Lsh(big.NewInt(1), 1<<18)
	for _, inner := range []types.TxData{
		&types.LegacyTx{Value: huge}, &types.LegacyTx{GasPrice: huge}, &types.LegacyTx{V: huge},
		&types.AccessListTx{ChainID: huge}, &types.DynamicFeeTx{GasFeeCap: huge},
		&types.AccessListTx{AccessList: types.AccessList{{StorageKeys: make([]common.Hash, 100)}}},
		&types.SetCodeTx{AuthList: make([]types.SetCodeAuthorization, 100)},
	} {
		l := shapeTestLimits()
		l.MaxBytes = 2048
		if err := checkMemoryInput(l, types.NewTx(inner)); !errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatalf("%T=%v", inner, err)
		}
	}
	for _, sidecar := range []*types.BlobTxSidecar{
		{Blobs: make([]kzg4844.Blob, 1)}, {Commitments: make([]kzg4844.Commitment, 30)}, {Proofs: make([]kzg4844.Proof, 30)},
	} {
		l := shapeTestLimits()
		l.MaxBytes = 2048
		if err := checkMemoryInput(l, types.NewTx(&types.BlobTx{Sidecar: sidecar})); !errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatalf("sidecar=%v", err)
		}
	}
}
func TestMemoryDeclarationCoversEveryUnaryMethod(t *testing.T) {
	typ := reflect.TypeFor[*Client]()
	exempt := map[string]bool{"Close": true, "Core": true, "Status": true, "SubscribeNewHead": true, "SubscribeFilterLogs": true, "SubscribeTransactionReceipts": true}
	for i := 0; i < typ.NumMethod(); i++ {
		name := typ.Method(i).Name
		if exempt[name] {
			continue
		}
		d, err := adapterDeclaration(name)
		if err != nil || d.Method == "" {
			t.Fatalf("unmapped method %s: %v", name, err)
		}
	}
	for _, name := range []string{"HeaderByHash", "BlockByHash", "TransactionSender", "TransactionInBlock"} {
		d, err := adapterDeclaration(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(name, "Block") && d.Output != adapterbridge.FullBlock {
			t.Fatal(d)
		}
	}
}
