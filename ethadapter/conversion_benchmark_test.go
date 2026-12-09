package ethadapter_test

import (
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/holiman/uint256"
)

func benchmarkSignedTransactions(b *testing.B) ([]ethapi.Transaction, []map[string]json.RawMessage, types.Transactions) {
	b.Helper()
	key, err := crypto.HexToECDSA(strings.Repeat("01", 32))
	if err != nil {
		b.Fatal(err)
	}
	to := common.HexToAddress("0x99")
	access := types.AccessList{{Address: to, StorageKeys: []common.Hash{common.HexToHash("0x77")}}}
	auth, err := types.SignSetCode(key, types.SetCodeAuthorization{ChainID: *uint256.NewInt(1), Address: to, Nonce: 2})
	if err != nil {
		b.Fatal(err)
	}
	blobHash := common.HexToHash("0x88")
	blobHash[0] = 1
	inners := []types.TxData{
		&types.LegacyTx{Nonce: 1, Gas: 21000, GasPrice: big.NewInt(3), To: &to, Value: big.NewInt(1), Data: []byte{1}},
		&types.AccessListTx{ChainID: big.NewInt(1), Nonce: 2, Gas: 30000, GasPrice: big.NewInt(3), To: &to, Value: big.NewInt(1), AccessList: access},
		&types.DynamicFeeTx{ChainID: big.NewInt(1), Nonce: 3, Gas: 30000, GasFeeCap: big.NewInt(3), GasTipCap: big.NewInt(2), To: &to, Value: big.NewInt(1), AccessList: access},
		&types.BlobTx{ChainID: uint256.NewInt(1), Nonce: 4, Gas: 30000, GasFeeCap: uint256.NewInt(3), GasTipCap: uint256.NewInt(2), To: to, Value: uint256.NewInt(1), AccessList: access, BlobFeeCap: uint256.NewInt(3), BlobHashes: []common.Hash{blobHash}},
		&types.SetCodeTx{ChainID: uint256.NewInt(1), Nonce: 5, Gas: 50000, GasFeeCap: uint256.NewInt(3), GasTipCap: uint256.NewInt(2), To: to, Value: uint256.NewInt(1), AccessList: access, AuthList: []types.SetCodeAuthorization{auth}},
	}
	marshal := func(value any) json.RawMessage {
		raw, err := json.Marshal(value)
		if err != nil {
			b.Fatal(err)
		}
		return raw
	}
	transactions := make([]ethapi.Transaction, len(inners))
	signed := make(types.Transactions, len(inners))
	rows := make([]map[string]json.RawMessage, len(inners))
	for i, inner := range inners {
		signed[i], err = types.SignTx(types.NewTx(inner), types.LatestSignerForChainID(big.NewInt(1)), key)
		if err != nil {
			b.Fatal(err)
		}
		if err := json.Unmarshal(marshal(signed[i]), &rows[i]); err != nil {
			b.Fatal(err)
		}
		rows[i]["from"] = marshal(crypto.PubkeyToAddress(key.PublicKey))
		rows[i]["gasPrice"] = marshal("0x3")
		for _, field := range []string{"blockHash", "blockNumber", "blockTimestamp", "transactionIndex"} {
			rows[i][field] = json.RawMessage("null")
		}
		transactions[i], err = ethapi.NewTransaction(marshal(rows[i]))
		if err != nil {
			b.Fatal(err)
		}
	}
	return transactions, rows, signed
}

func benchmarkBlock(b *testing.B) *ethapi.Block {
	b.Helper()
	_, rows, signed := benchmarkSignedTransactions(b)
	marshal := func(value any) json.RawMessage {
		raw, err := json.Marshal(value)
		if err != nil {
			b.Fatal(err)
		}
		return raw
	}
	body := make(types.Transactions, 200)
	blockRows := make([]map[string]json.RawMessage, len(rows))
	for i := range body {
		body[i] = signed[i%len(signed)]
	}
	head := contractBaseHeader()
	head.TxHash = types.DeriveSha(body, trie.NewStackTrie(nil))
	for _, row := range rows {
		row["blockHash"] = marshal(head.Hash())
		row["blockNumber"] = marshal("0x11")
		row["blockTimestamp"] = marshal("0x7b")
	}
	for i := range blockRows {
		row := make(map[string]json.RawMessage, len(rows[i%len(rows)])+1)
		for field, raw := range rows[i%len(rows)] {
			row[field] = raw
		}
		row["transactionIndex"] = marshal(fmt.Sprintf("0x%x", i))
		blockRows[i] = row
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(marshal(head), &fields); err != nil {
		b.Fatal(err)
	}
	for field, raw := range fields {
		if string(raw) == "null" {
			delete(fields, field)
		}
	}
	fields["transactions"] = marshal(blockRows)
	fields["uncles"] = marshal([]common.Hash{})
	fields["size"] = marshal("0x100")
	block, err := ethapi.NewBlock(marshal(fields))
	if err != nil {
		b.Fatal(err)
	}
	base := *block.Transactions.FullTransactions
	full := make([]ethapi.BlockTransaction, len(body))
	for i := range full {
		item := base[i%len(base)]
		index := ethapi.Quantity(fmt.Sprintf("0x%x", i))
		switch {
		case item.SignedLegacyTransaction != nil:
			value := *item.SignedLegacyTransaction
			value.TransactionIndex = index
			item.SignedLegacyTransaction = &value
		case item.Signed2930Transaction != nil:
			value := *item.Signed2930Transaction
			value.TransactionIndex = index
			item.Signed2930Transaction = &value
		case item.Signed1559Transaction != nil:
			value := *item.Signed1559Transaction
			value.TransactionIndex = index
			item.Signed1559Transaction = &value
		case item.Signed4844Transaction != nil:
			value := *item.Signed4844Transaction
			value.TransactionIndex = index
			item.Signed4844Transaction = &value
		case item.Signed7702Transaction != nil:
			value := *item.Signed7702Transaction
			value.TransactionIndex = index
			item.Signed7702Transaction = &value
		}
		full[i] = item
	}
	block.Transactions.FullTransactions = &full
	return &block
}

func BenchmarkToGethTransaction(b *testing.B) {
	transactions, _, _ := benchmarkSignedTransactions(b)
	for i := range transactions {
		b.Run(fmt.Sprintf("type%d", i), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, _, err := ethadapter.ToGethTransaction(&transactions[i]); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkToGethBlock(b *testing.B) {
	block := benchmarkBlock(b)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, _, err := ethadapter.ToGethBlock(block, nil); err != nil {
			b.Fatal(err)
		}
	}
}
