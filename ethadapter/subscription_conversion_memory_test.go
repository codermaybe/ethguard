package ethadapter

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rlp"
)

// Independent graph measurement for the closed DTO/geth shapes below. Shared
// pointers are counted each time, including complete slice capacities and the
// unexported big.Int word slice. This measures logical live storage, not malloc.
func subscriptionTestGraph(v reflect.Value) uint64 {
	if !v.IsValid() {
		return 0
	}
	n := uint64(v.Type().Size())
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			n += subscriptionTestGraph(v.Elem())
		}
	case reflect.String:
		n += uint64(v.Len())
	case reflect.Slice:
		n += uint64(v.Cap()) * uint64(v.Type().Elem().Size())
		for i := 0; i < v.Len(); i++ {
			n += subscriptionTestGraph(v.Index(i)) - uint64(v.Type().Elem().Size())
		}
	case reflect.Array:
		for i := 0; i < v.Len(); i++ {
			n += subscriptionTestGraph(v.Index(i)) - uint64(v.Type().Elem().Size())
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			n += subscriptionTestGraph(v.Field(i)) - uint64(v.Field(i).Type().Size())
		}
	}
	return n
}
func subscriptionGraph(value any) uint64 { return subscriptionTestGraph(reflect.ValueOf(value)) }

func subscriptionMemoryHeader(t *testing.T) (*ethapi.Header, *types.Header) {
	t.Helper()
	u := uint64(1)
	hash := common.Hash{1}
	h := &types.Header{ParentHash: hash, UncleHash: types.EmptyUncleHash, Root: hash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash, Difficulty: new(big.Int).Lsh(big.NewInt(1), 16384), Number: big.NewInt(17), GasLimit: 30000000, Time: 123, Extra: []byte(strings.Repeat("x", 32768)), BaseFee: new(big.Int).Lsh(big.NewInt(1), 16384), WithdrawalsHash: &hash, BlobGasUsed: &u, ExcessBlobGas: &u, ParentBeaconRoot: &hash, RequestsHash: &hash, BlockAccessListHash: &hash, SlotNumber: &u}
	raw, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for k, v := range fields {
		if string(v) == "null" {
			delete(fields, k)
		}
	}
	raw, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	native, err := ethapi.NewHeader(raw)
	if err != nil {
		t.Fatal(err)
	}
	return &native, h
}

func subscriptionMemoryLog(bytes, topics int) ethapi.Log {
	hash := ethapi.Hash("0x" + strings.Repeat("ab", 32))
	address := ethapi.Address("0x" + strings.Repeat("12", 20))
	data := ethapi.Data("0x" + strings.Repeat("ab", bytes))
	q := ethapi.Quantity("0x1")
	removed := false
	rows := make([]ethapi.Hash, topics)
	for i := range rows {
		rows[i] = hash
	}
	return ethapi.Log{Address: &address, Topics: &rows, Data: &data, BlockNumber: &q, TransactionHash: hash, TransactionIndex: &q, BlockHash: &hash, LogIndex: &q, Removed: &removed, BlockTimestamp: &q}
}
func subscriptionMemoryReceipt(logs []ethapi.Log) *ethapi.Receipt {
	q := ethapi.Quantity("0x1")
	large := ethapi.Quantity("0x1" + strings.Repeat("a", 4096))
	hash := ethapi.Hash("0x" + strings.Repeat("ab", 32))
	address := ethapi.Address("0x" + strings.Repeat("12", 20))
	addressPtr := &address
	typ := ethapi.HexByte("0x03")
	return &ethapi.Receipt{TransactionHash: hash, TransactionIndex: q, BlockHash: hash, BlockNumber: large, From: address, CumulativeGasUsed: q, GasUsed: q, EffectiveGasPrice: large, LogsBloom: ethapi.Bloom("0x" + strings.Repeat("00", 256)), Logs: logs, Status: &q, Type: &typ, ContractAddress: &addressPtr, To: &addressPtr, BlobGasUsed: &q, BlobGasPrice: &large}
}

func TestSubscriptionMemoryThreeToFinalGraphsFitTheirOutputGroup(t *testing.T) {
	check := func(name string, source, target any) {
		t.Helper()
		// The complete incoming event/audit adds to this source-only lower
		// bound. A failure here disproves the proposed 4*n output group.
		n := 2*subscriptionGraph(source) + 4096
		if got := subscriptionGraph(target); got > 4*n {
			t.Errorf("%s geth graph=%d exceeds output group=%d", name, got, 4*n)
		}
	}
	header, want := subscriptionMemoryHeader(t)
	converted, _, err := ToGethHeader(header)
	if err != nil || converted.Hash() != want.Hash() {
		t.Fatalf("header conversion=%v", err)
	}
	check("header", header, []*types.Header{converted})
	encoded, err := rlp.EncodeToBytes(converted)
	if err != nil {
		t.Fatal(err)
	}
	if scratch, group := uint64(cap(encoded))+uint64(unsafe.Sizeof(*converted)), 4*(2*subscriptionGraph(header)+4096); scratch > group {
		t.Fatalf("header RLP scratch=%d exceeds group=%d", scratch, group)
	}
	for _, spec := range []struct {
		name                 string
		bytes, topics, count int
	}{{"large-data", 1 << 18, 4, 1}, {"many-topics", 0, 4096, 1}, {"dense-small", 0, 0, 512}} {
		t.Run(spec.name, func(t *testing.T) {
			logs := make([]ethapi.Log, spec.count)
			out := make([]types.Log, spec.count)
			for i := range logs {
				logs[i] = subscriptionMemoryLog(spec.bytes, spec.topics)
				var err error
				out[i], _, err = ToGethLog(logs[i])
				if err != nil {
					t.Fatal(err)
				}
			}
			check("logs", logs, out)
			receipt := subscriptionMemoryReceipt(logs)
			value, _, err := ToGethReceipt(receipt)
			if err != nil {
				t.Fatal(err)
			}
			check("receipts", receipt, [][]*types.Receipt{{value}})
		})
	}
}

func TestSubscriptionMemoryFieldParsingFitsIndependentScratchGroup(t *testing.T) {
	for _, size := range []int{0, 1, 32, 4096, 1 << 18} {
		value := "0x" + strings.Repeat("ab", size)
		quoted := strconv.Quote(value)
		raw := json.RawMessage(quoted)
		parsed, err := ethapi.NewData(raw)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := hex.DecodeString(string(parsed)[2:])
		if err != nil {
			t.Fatal(err)
		}
		scratch := struct {
			quote   string
			raw     json.RawMessage
			parsed  ethapi.Data
			decoded []byte
		}{quoted, raw, parsed, decoded}
		n := 2*uint64(len(value)) + 4096
		if got := subscriptionGraph(scratch); got > 4*n {
			t.Fatalf("data field scratch %d exceeds %d", got, 4*n)
		}
		quantity := "0x1" + strings.Repeat("a", size)
		quoted = strconv.Quote(quantity)
		raw = json.RawMessage(quoted)
		q, err := ethapi.NewQuantity(raw)
		if err != nil {
			t.Fatal(err)
		}
		integer, ok := new(big.Int).SetString(string(q)[2:], 16)
		if !ok {
			t.Fatal("quantity parsing failed")
		}
		qScratch := struct {
			quote   string
			raw     json.RawMessage
			parsed  ethapi.Quantity
			integer *big.Int
		}{quoted, raw, q, integer}
		n = 2*uint64(len(quantity)) + 4096
		if got := subscriptionGraph(qScratch); got > 4*n {
			t.Fatalf("quantity scratch %d exceeds %d", got, 4*n)
		}
	}
}

func TestSubscriptionMemoryFixedReportsDoNotGrowWithRows(t *testing.T) {
	omissionCatalog := [...]ConversionOmission{
		{Field: "block.size", Reason: "not represented on geth type"},
		{Field: "block.totalDifficulty", Reason: "not represented on geth type"},
		{Field: "transaction.blockHash", Reason: "not represented on geth type"},
		{Field: "transaction.blockNumber", Reason: "not represented on geth type"},
		{Field: "transaction.from", Reason: "not represented on geth type"},
		{Field: "receipt.from", Reason: "not represented on geth type"},
		{Field: "receipt.to", Reason: "not represented on geth type"},
		{Field: "log.removed", Reason: "not represented on geth type"},
	}
	var aggregate ConversionReport
	for range 4096 {
		aggregate.merge(ConversionReport{Omissions: omissionCatalog[:]})
	}
	if len(aggregate.Omissions) != len(omissionCatalog) {
		t.Fatal("report grew with event rows")
	}
	// Three simultaneous reports: current item, aggregate, and observer copy.
	fixed := 3*subscriptionGraph(aggregate) + uint64(unsafe.Sizeof(preparedSubscriptionObservation{})) + uint64(unsafe.Sizeof(SubscriptionAudit{}))
	if fixed > 64<<10 {
		t.Fatalf("fixed observation graph=%d exceeds 64KiB", fixed)
	}
}
