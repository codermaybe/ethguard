package transaction

import (
	"fmt"
	"strconv"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/protocol/fromrpc"
)

// inclusion is the common context of an already validated transaction branch.
// It borrows only the typed value during one source's preparation.
type inclusion struct {
	hash                                   ethapi.Hash
	blockHash                              *ethapi.Hash
	blockNumber, timestamp, index, chainID *ethapi.Quantity
	from                                   ethapi.Address
}

func contextOf(value *ethapi.Transaction) inclusion {
	switch {
	case value.Signed7702Transaction != nil:
		v := value.Signed7702Transaction
		return inclusion{v.Hash, v.BlockHash, v.BlockNumber, v.BlockTimestamp, v.TransactionIndex, &v.ChainId, v.From}
	case value.Signed4844Transaction != nil:
		v := value.Signed4844Transaction
		return inclusion{v.Hash, v.BlockHash, v.BlockNumber, v.BlockTimestamp, v.TransactionIndex, &v.ChainId, v.From}
	case value.Signed1559Transaction != nil:
		v := value.Signed1559Transaction
		return inclusion{v.Hash, v.BlockHash, v.BlockNumber, v.BlockTimestamp, v.TransactionIndex, &v.ChainId, v.From}
	case value.Signed2930Transaction != nil:
		v := value.Signed2930Transaction
		return inclusion{v.Hash, v.BlockHash, v.BlockNumber, v.BlockTimestamp, v.TransactionIndex, &v.ChainId, v.From}
	case value.SignedLegacyTransaction != nil:
		v := value.SignedLegacyTransaction
		return inclusion{v.Hash, v.BlockHash, v.BlockNumber, v.BlockTimestamp, v.TransactionIndex, v.ChainId, v.From}
	}
	return inclusion{}
}

// QueryContext borrows the context of a generated-constructor-checked query
// value. It does not repeat admission, recover a sender, or reparse JSON.
func QueryContext(value *ethapi.Transaction) (pending bool, from ethapi.Address) {
	wire := contextOf(value)
	return wire.blockHash == nil, wire.from
}

// CalculationFromBlockValue constructs algorithm input from a generated-model
// checked block row. The containing block already admitted its payload, so
// delivery does not repeat the transaction hash or inclusion verification.
func CalculationFromBlockValue(value ethapi.BlockTransaction) (*protocol.Transaction, error) {
	query, err := queryFromBlock(value)
	if err != nil {
		return nil, err
	}
	return fromrpc.Transaction(query)
}

// PayloadFromBlockValue shares the signed-payload checks with transaction
// queries. Its input must come from the generated Block constructor.
func PayloadFromBlockValue(value ethapi.BlockTransaction) (*protocol.Transaction, error) {
	query, err := queryFromBlock(value)
	if err != nil {
		return nil, err
	}
	checked, err := validateValue(&query)
	if err != nil {
		return nil, err
	}
	return checked.payload, nil
}

// AdmitBlockConsensusBytes binds a checked full-block transaction and transfers
// its independently owned signed consensus encoding for source-local trie input.
// Neither the protocol payload nor the typed model is retained with the bytes.
func AdmitBlockConsensusBytes(value ethapi.BlockTransaction, head *protocol.Header, index int) ([]byte, error) {
	query, err := queryFromBlock(value)
	if err != nil {
		return nil, err
	}
	checked, err := validateValue(&query)
	if err != nil {
		return nil, err
	}
	wire := contextOf(&query)
	if checked.blockHash == nil || *checked.blockHash != head.Hash() {
		return nil, fmt.Errorf("blockHash does not match containing block")
	}
	if wire.blockNumber == nil || string(*wire.blockNumber) != "0x"+head.Number.Text(16) {
		return nil, fmt.Errorf("blockNumber does not match containing block")
	}
	if wire.timestamp == nil || string(*wire.timestamp) != "0x"+strconv.FormatUint(head.Time, 16) {
		return nil, fmt.Errorf("blockTimestamp does not match containing block")
	}
	if !checked.indexPresent || checked.index != strconv.Itoa(index) {
		return nil, fmt.Errorf("transactionIndex does not match containing block")
	}
	return checked.consensus, nil
}

// queryFromBlock changes only non-null inclusion members to their nullable
// query representation. Payload strings and slices are borrowed unchanged;
// requiredness and branch selection have already been checked by the schema.
func queryFromBlock(value ethapi.BlockTransaction) (ethapi.Transaction, error) {
	var out ethapi.Transaction
	selected := 0
	if value.Signed7702Transaction != nil {
		selected++
		v := value.Signed7702Transaction
		out.Signed7702Transaction = &ethapi.SetCodeTransaction{
			AccessList:           v.AccessList,
			AuthorizationList:    v.AuthorizationList,
			ChainId:              v.ChainId,
			Gas:                  v.Gas,
			GasPrice:             v.GasPrice,
			Input:                v.Input,
			MaxFeePerGas:         v.MaxFeePerGas,
			MaxPriorityFeePerGas: v.MaxPriorityFeePerGas,
			Nonce:                v.Nonce,
			R:                    v.R,
			S:                    v.S,
			To:                   v.To,
			Type:                 v.Type,
			V:                    v.V,
			Value:                v.Value,
			YParity:              v.YParity,
			BlockHash:            &v.BlockHash,
			BlockNumber:          &v.BlockNumber,
			BlockTimestamp:       &v.BlockTimestamp,
			From:                 v.From,
			Hash:                 v.Hash,
			TransactionIndex:     &v.TransactionIndex,
		}
	}
	if value.Signed4844Transaction != nil {
		selected++
		v := value.Signed4844Transaction
		out.Signed4844Transaction = &ethapi.BlobTransaction{
			AccessList:           v.AccessList,
			BlobVersionedHashes:  v.BlobVersionedHashes,
			ChainId:              v.ChainId,
			Gas:                  v.Gas,
			GasPrice:             v.GasPrice,
			Input:                v.Input,
			MaxFeePerBlobGas:     v.MaxFeePerBlobGas,
			MaxFeePerGas:         v.MaxFeePerGas,
			MaxPriorityFeePerGas: v.MaxPriorityFeePerGas,
			Nonce:                v.Nonce,
			R:                    v.R,
			S:                    v.S,
			To:                   v.To,
			Type:                 v.Type,
			V:                    v.V,
			Value:                v.Value,
			YParity:              v.YParity,
			BlockHash:            &v.BlockHash,
			BlockNumber:          &v.BlockNumber,
			BlockTimestamp:       &v.BlockTimestamp,
			From:                 v.From,
			Hash:                 v.Hash,
			TransactionIndex:     &v.TransactionIndex,
		}
	}
	if value.Signed1559Transaction != nil {
		selected++
		v := value.Signed1559Transaction
		out.Signed1559Transaction = &ethapi.EIP1559Transaction{
			AccessList:           v.AccessList,
			ChainId:              v.ChainId,
			Gas:                  v.Gas,
			GasPrice:             v.GasPrice,
			Input:                v.Input,
			MaxFeePerGas:         v.MaxFeePerGas,
			MaxPriorityFeePerGas: v.MaxPriorityFeePerGas,
			Nonce:                v.Nonce,
			R:                    v.R,
			S:                    v.S,
			To:                   v.To,
			Type:                 v.Type,
			V:                    v.V,
			Value:                v.Value,
			YParity:              v.YParity,
			BlockHash:            &v.BlockHash,
			BlockNumber:          &v.BlockNumber,
			BlockTimestamp:       &v.BlockTimestamp,
			From:                 v.From,
			Hash:                 v.Hash,
			TransactionIndex:     &v.TransactionIndex,
		}
	}
	if value.Signed2930Transaction != nil {
		selected++
		v := value.Signed2930Transaction
		out.Signed2930Transaction = &ethapi.AccessListTransaction{
			AccessList:       v.AccessList,
			ChainId:          v.ChainId,
			Gas:              v.Gas,
			GasPrice:         v.GasPrice,
			Input:            v.Input,
			Nonce:            v.Nonce,
			R:                v.R,
			S:                v.S,
			To:               v.To,
			Type:             v.Type,
			V:                v.V,
			Value:            v.Value,
			YParity:          v.YParity,
			BlockHash:        &v.BlockHash,
			BlockNumber:      &v.BlockNumber,
			BlockTimestamp:   &v.BlockTimestamp,
			From:             v.From,
			Hash:             v.Hash,
			TransactionIndex: &v.TransactionIndex,
		}
	}
	if value.SignedLegacyTransaction != nil {
		selected++
		v := value.SignedLegacyTransaction
		out.SignedLegacyTransaction = &ethapi.LegacyTransaction{
			ChainId:          v.ChainId,
			Gas:              v.Gas,
			GasPrice:         v.GasPrice,
			Input:            v.Input,
			Nonce:            v.Nonce,
			R:                v.R,
			S:                v.S,
			To:               v.To,
			Type:             v.Type,
			V:                v.V,
			Value:            v.Value,
			BlockHash:        &v.BlockHash,
			BlockNumber:      &v.BlockNumber,
			BlockTimestamp:   &v.BlockTimestamp,
			From:             v.From,
			Hash:             v.Hash,
			TransactionIndex: &v.TransactionIndex,
		}
	}
	if selected != 1 {
		return ethapi.Transaction{}, fmt.Errorf("block transaction has %d selected branches", selected)
	}
	return out, nil
}
