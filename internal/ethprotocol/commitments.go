// Package ethprotocol owns private protocol values and commitment primitives.
// Public JSON models and provider compatibility belong to ethapi/ethobject.
package ethprotocol

import "github.com/codermaybe/ethguard/internal/ethprotocol/rlp"

// TransactionRoot commits the ordered consensus payloads. A network sidecar
// never contributes to transaction identity or the block transaction trie.
func TransactionRoot(txs Transactions) (Hash, error) {
	values := make([][]byte, len(txs))
	for i, tx := range txs {
		var err error
		values[i], err = tx.ConsensusBytes()
		if err != nil {
			return Hash{}, err
		}
	}
	return OrderedRoot(values), nil
}

func ReceiptRoot(receipts []*Receipt) Hash {
	values := make([][]byte, len(receipts))
	for i, receipt := range receipts {
		values[i] = receipt.ConsensusBytes()
	}
	return OrderedRoot(values)
}

func WithdrawalRoot(withdrawals []*Withdrawal) Hash {
	values := make([][]byte, len(withdrawals))
	for i, withdrawal := range withdrawals {
		values[i] = withdrawal.MarshalRLP()
	}
	return OrderedRoot(values)
}

func CalcUncleHash(headers []*Header) Hash {
	values := make([][]byte, len(headers))
	for i, header := range headers {
		values[i] = header.MarshalRLP()
	}
	return Keccak(rlp.EncodeList(values...))
}
