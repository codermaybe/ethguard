// Package protocoloracle converts independently encoded geth fixtures across
// the production protocol seam. It is test-only; production must not import it.
package protocoloracle

import (
	"testing"

	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rlp"

	"github.com/codermaybe/ethguard/internal/ethprotocol"
)

func Header(t testing.TB, value *types.Header) *ethprotocol.Header {
	t.Helper()
	if value == nil {
		return nil
	}
	raw, err := rlp.EncodeToBytes(value)
	if err != nil {
		t.Fatal(err)
	}
	var out ethprotocol.Header
	if err := out.UnmarshalRLP(raw); err != nil {
		t.Fatal(err)
	}
	return &out
}

func Transaction(t testing.TB, value *types.Transaction) *ethprotocol.Transaction {
	t.Helper()
	if value == nil {
		return nil
	}
	raw, err := value.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	var out ethprotocol.Transaction
	if err := out.UnmarshalBinary(raw); err != nil {
		t.Fatal(err)
	}
	return &out
}

func Transactions(t testing.TB, values types.Transactions) ethprotocol.Transactions {
	t.Helper()
	if values == nil {
		return nil
	}
	out := make(ethprotocol.Transactions, len(values))
	for i, value := range values {
		out[i] = Transaction(t, value)
	}
	return out
}

// GethReceipt sends consensus bytes to the independent receipt trie oracle.
func GethReceipt(t testing.TB, value *ethprotocol.Receipt) *types.Receipt {
	t.Helper()
	var out types.Receipt
	if err := out.UnmarshalBinary(value.ConsensusBytes()); err != nil {
		t.Fatal(err)
	}
	return &out
}
