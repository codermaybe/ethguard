package ethadapter

import (
	"encoding/json"
	"fmt"
	"math/big"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/trie"
	"github.com/holiman/uint256"
)

// ToGethHeader converts all header commitments and verifies the advertised hash.
func ToGethHeader(h *ethapi.Header) (*types.Header, ConversionReport, error) {
	if h == nil {
		return nil, ConversionReport{}, conversionError("Header", "value", "nil header", nil)
	}
	c := converter{kind: "Header"}
	out := &types.Header{
		ParentHash: c.hash("parentHash", string(h.ParentHash)), UncleHash: c.hash("sha3Uncles", string(h.Sha3uncles)),
		Coinbase: c.address("miner", string(h.Miner)), Root: c.hash("stateRoot", string(h.StateRoot)),
		TxHash: c.hash("transactionsRoot", string(h.TransactionsRoot)), ReceiptHash: c.hash("receiptsRoot", string(h.ReceiptsRoot)),
		Difficulty: c.big("difficulty", string(h.Difficulty)), Number: c.big("number", string(h.Number)),
		GasLimit: c.u64("gasLimit", string(h.GasLimit)), GasUsed: c.u64("gasUsed", string(h.GasUsed)), Time: c.u64("timestamp", string(h.Timestamp)),
		Extra: c.bytes("extraData", string(h.ExtraData), -1), MixDigest: c.hash("mixHash", string(h.MixHash)),
		BaseFee: c.optionalBig("baseFeePerGas", h.BaseFeePerGas), WithdrawalsHash: c.optionalHash("withdrawalsRoot", h.WithdrawalsRoot),
		BlobGasUsed: c.optionalU64("blobGasUsed", h.BlobGasUsed), ExcessBlobGas: c.optionalU64("excessBlobGas", h.ExcessBlobGas),
		ParentBeaconRoot: c.optionalHash("parentBeaconBlockRoot", h.ParentBeaconBlockRoot), RequestsHash: c.optionalHash("requestsHash", h.RequestsHash),
		BlockAccessListHash: c.optionalHash("blockAccessListHash", h.BlockAccessListHash),
	}
	copy(out.Bloom[:], c.bytes("logsBloom", string(h.LogsBloom), len(out.Bloom)))
	copy(out.Nonce[:], c.bytes("nonce", string(h.Nonce), len(out.Nonce)))
	if h.SlotNumber != nil {
		n := c.u64("slotNumber", string(*h.SlotNumber))
		out.SlotNumber = &n
	}
	want := c.hash("hash", string(h.Hash))
	if c.err != nil {
		return nil, c.report, c.err
	}
	if out.Hash() != want {
		return nil, c.report, conversionError("Header", "hash", "header hash mismatch", nil)
	}
	return out, c.report, nil
}

// ToGethTransaction converts a signed transaction, validates its signature, and
// verifies the payload hash. The reported RPC context does not belong to a
// types.Transaction. The public ethapi transaction has no blob-sidecar carrier.
func ToGethTransaction(tx *ethapi.Transaction) (*types.Transaction, ConversionReport, error) {
	if tx == nil {
		return nil, ConversionReport{}, conversionError("Transaction", "value", "nil transaction", nil)
	}
	var report ConversionReport
	out, err := toGethTransactionValue(*tx, &report)
	return out, report, err
}

// transactionFields borrows the signed payload and RPC context of either public
// transaction union. Block context is mandatory; query context may be null.
type transactionFields struct {
	typ               uint8
	txType            ethapi.Quantity
	chainID           *ethapi.Quantity
	nonce, gas, value ethapi.Quantity
	gasPrice          *ethapi.Quantity
	feeCap, tipCap    ethapi.Quantity
	blobFeeCap        ethapi.Quantity
	input             ethapi.Data
	to                *ethapi.Address
	legacyV, r, s     ethapi.Quantity
	parity            ethapi.HexByte
	v                 *ethapi.HexByte
	access            []ethapi.AccessListItem
	blobHashes        []ethapi.Hash
	authorizations    []ethapi.AuthorizationTuple
	from              ethapi.Address
	hash              ethapi.Hash
	blockHash         *ethapi.Hash
	blockNumber       *ethapi.Quantity
	blockTimestamp    *ethapi.Quantity
	transactionIndex  *ethapi.Quantity
}

func transactionDestination(value **ethapi.Address) *ethapi.Address {
	if value == nil {
		return nil
	}
	return *value
}

// A nil report requests validation only, as needed for sender lookup.
func toGethTransactionValue[T ethapi.Transaction | ethapi.BlockTransaction](tx T, report *ConversionReport) (*types.Transaction, error) {
	var fields transactionFields
	branches := 0
	switch value := any(tx).(type) {
	case ethapi.Transaction:
		if v := value.SignedLegacyTransaction; v != nil {
			branches++
			fields = transactionFields{typ: types.LegacyTxType, txType: v.Type, chainID: v.ChainId,
				nonce: v.Nonce, gas: v.Gas, value: v.Value, gasPrice: &v.GasPrice, input: v.Input,
				to: transactionDestination(v.To), legacyV: v.V, r: v.R, s: v.S, from: v.From, hash: v.Hash,
				blockHash: v.BlockHash, blockNumber: v.BlockNumber, blockTimestamp: v.BlockTimestamp, transactionIndex: v.TransactionIndex}
		}
		if v := value.Signed2930Transaction; v != nil {
			branches++
			fields = transactionFields{typ: types.AccessListTxType, txType: v.Type, chainID: &v.ChainId,
				nonce: v.Nonce, gas: v.Gas, value: v.Value, gasPrice: &v.GasPrice, input: v.Input,
				to: transactionDestination(v.To), parity: v.YParity, v: v.V, r: v.R, s: v.S, access: v.AccessList,
				from: v.From, hash: v.Hash, blockHash: v.BlockHash, blockNumber: v.BlockNumber,
				blockTimestamp: v.BlockTimestamp, transactionIndex: v.TransactionIndex}
		}
		if v := value.Signed1559Transaction; v != nil {
			branches++
			fields = transactionFields{typ: types.DynamicFeeTxType, txType: v.Type, chainID: &v.ChainId,
				nonce: v.Nonce, gas: v.Gas, value: v.Value, gasPrice: &v.GasPrice, feeCap: v.MaxFeePerGas, tipCap: v.MaxPriorityFeePerGas,
				input: v.Input, to: transactionDestination(v.To), parity: v.YParity, v: v.V, r: v.R, s: v.S, access: v.AccessList,
				from: v.From, hash: v.Hash, blockHash: v.BlockHash, blockNumber: v.BlockNumber,
				blockTimestamp: v.BlockTimestamp, transactionIndex: v.TransactionIndex}
		}
		if v := value.Signed4844Transaction; v != nil {
			branches++
			fields = transactionFields{typ: types.BlobTxType, txType: v.Type, chainID: &v.ChainId,
				nonce: v.Nonce, gas: v.Gas, value: v.Value, gasPrice: v.GasPrice, feeCap: v.MaxFeePerGas, tipCap: v.MaxPriorityFeePerGas,
				blobFeeCap: v.MaxFeePerBlobGas, input: v.Input, to: &v.To, parity: v.YParity, v: v.V, r: v.R, s: v.S,
				access: v.AccessList, blobHashes: v.BlobVersionedHashes, from: v.From, hash: v.Hash,
				blockHash: v.BlockHash, blockNumber: v.BlockNumber, blockTimestamp: v.BlockTimestamp, transactionIndex: v.TransactionIndex}
		}
		if v := value.Signed7702Transaction; v != nil {
			branches++
			fields = transactionFields{typ: types.SetCodeTxType, txType: v.Type, chainID: &v.ChainId,
				nonce: v.Nonce, gas: v.Gas, value: v.Value, gasPrice: v.GasPrice, feeCap: v.MaxFeePerGas, tipCap: v.MaxPriorityFeePerGas,
				input: v.Input, to: &v.To, parity: v.YParity, v: v.V, r: v.R, s: v.S, access: v.AccessList, authorizations: v.AuthorizationList,
				from: v.From, hash: v.Hash, blockHash: v.BlockHash, blockNumber: v.BlockNumber,
				blockTimestamp: v.BlockTimestamp, transactionIndex: v.TransactionIndex}
		}
	case ethapi.BlockTransaction:
		if v := value.SignedLegacyTransaction; v != nil {
			branches++
			fields = transactionFields{typ: types.LegacyTxType, txType: v.Type, chainID: v.ChainId,
				nonce: v.Nonce, gas: v.Gas, value: v.Value, gasPrice: &v.GasPrice, input: v.Input,
				to: transactionDestination(v.To), legacyV: v.V, r: v.R, s: v.S, from: v.From, hash: v.Hash,
				blockHash: &v.BlockHash, blockNumber: &v.BlockNumber, blockTimestamp: &v.BlockTimestamp, transactionIndex: &v.TransactionIndex}
		}
		if v := value.Signed2930Transaction; v != nil {
			branches++
			fields = transactionFields{typ: types.AccessListTxType, txType: v.Type, chainID: &v.ChainId,
				nonce: v.Nonce, gas: v.Gas, value: v.Value, gasPrice: &v.GasPrice, input: v.Input,
				to: transactionDestination(v.To), parity: v.YParity, v: v.V, r: v.R, s: v.S, access: v.AccessList,
				from: v.From, hash: v.Hash, blockHash: &v.BlockHash, blockNumber: &v.BlockNumber,
				blockTimestamp: &v.BlockTimestamp, transactionIndex: &v.TransactionIndex}
		}
		if v := value.Signed1559Transaction; v != nil {
			branches++
			fields = transactionFields{typ: types.DynamicFeeTxType, txType: v.Type, chainID: &v.ChainId,
				nonce: v.Nonce, gas: v.Gas, value: v.Value, gasPrice: &v.GasPrice, feeCap: v.MaxFeePerGas, tipCap: v.MaxPriorityFeePerGas,
				input: v.Input, to: transactionDestination(v.To), parity: v.YParity, v: v.V, r: v.R, s: v.S, access: v.AccessList,
				from: v.From, hash: v.Hash, blockHash: &v.BlockHash, blockNumber: &v.BlockNumber,
				blockTimestamp: &v.BlockTimestamp, transactionIndex: &v.TransactionIndex}
		}
		if v := value.Signed4844Transaction; v != nil {
			branches++
			fields = transactionFields{typ: types.BlobTxType, txType: v.Type, chainID: &v.ChainId,
				nonce: v.Nonce, gas: v.Gas, value: v.Value, gasPrice: v.GasPrice, feeCap: v.MaxFeePerGas, tipCap: v.MaxPriorityFeePerGas,
				blobFeeCap: v.MaxFeePerBlobGas, input: v.Input, to: &v.To, parity: v.YParity, v: v.V, r: v.R, s: v.S,
				access: v.AccessList, blobHashes: v.BlobVersionedHashes, from: v.From, hash: v.Hash,
				blockHash: &v.BlockHash, blockNumber: &v.BlockNumber, blockTimestamp: &v.BlockTimestamp, transactionIndex: &v.TransactionIndex}
		}
		if v := value.Signed7702Transaction; v != nil {
			branches++
			fields = transactionFields{typ: types.SetCodeTxType, txType: v.Type, chainID: &v.ChainId,
				nonce: v.Nonce, gas: v.Gas, value: v.Value, gasPrice: v.GasPrice, feeCap: v.MaxFeePerGas, tipCap: v.MaxPriorityFeePerGas,
				input: v.Input, to: &v.To, parity: v.YParity, v: v.V, r: v.R, s: v.S, access: v.AccessList, authorizations: v.AuthorizationList,
				from: v.From, hash: v.Hash, blockHash: &v.BlockHash, blockNumber: &v.BlockNumber,
				blockTimestamp: &v.BlockTimestamp, transactionIndex: &v.TransactionIndex}
		}
	}
	if branches != 1 {
		return nil, conversionError("Transaction", "value", "invalid union", nil)
	}
	return convertTransactionFields(fields, report)
}

func (c *converter) uint256(field, value string) *uint256.Int {
	n, err := parseCanonicalUint256(value)
	if err != nil {
		c.fail(field, "invalid uint256 quantity", err)
		return new(uint256.Int)
	}
	return n
}

func (c *converter) quantitySpelling(field string, value *ethapi.Quantity) {
	if value != nil {
		if err := validateCanonicalQuantity(string(*value)); err != nil {
			c.fail(field, "invalid unsigned quantity", err)
		}
	}
}

func (c *converter) accessList(value []ethapi.AccessListItem) types.AccessList {
	if value == nil {
		c.fail("accessList", "expected a non-null array", nil)
	}
	out := make(types.AccessList, len(value))
	for i, item := range value {
		out[i].Address = c.address("accessList.address", string(item.Address))
		if item.StorageKeys == nil {
			c.fail("accessList.storageKeys", "expected a non-null array", nil)
		}
		out[i].StorageKeys = make([]common.Hash, len(item.StorageKeys))
		for j, key := range item.StorageKeys {
			out[i].StorageKeys[j] = c.hash("accessList.storageKeys", string(key))
		}
	}
	return out
}

func convertTransactionFields(f transactionFields, report *ConversionReport) (*types.Transaction, error) {
	c := converter{kind: "Transaction"}
	if c.u64("type", string(f.txType)) != uint64(f.typ) {
		c.fail("type", "disagrees with transaction union branch", nil)
	}
	nonce, gas := c.u64("nonce", string(f.nonce)), c.u64("gas", string(f.gas))
	input := c.bytes("input", string(f.input), -1)
	var to *common.Address
	if f.to != nil {
		a := c.address("to", string(*f.to))
		to = &a
	}
	c.address("from", string(f.from))
	c.optionalHash("blockHash", f.blockHash)
	c.quantitySpelling("blockNumber", f.blockNumber)
	c.quantitySpelling("blockTimestamp", f.blockTimestamp)
	c.quantitySpelling("transactionIndex", f.transactionIndex)
	want := c.hash("hash", string(f.hash))
	var gasPrice *big.Int
	if f.typ == types.LegacyTxType || f.typ == types.AccessListTxType {
		gasPrice = c.big("gasPrice", string(*f.gasPrice))
	} else {
		c.quantitySpelling("gasPrice", f.gasPrice)
	}
	var access types.AccessList
	if f.typ != types.LegacyTxType {
		access = c.accessList(f.access)
	}
	var parity byte
	if f.typ != types.LegacyTxType {
		parity = c.hexByte("yParity", string(f.parity))
		if parity > 1 {
			c.fail("yParity", "must be zero or one", nil)
		}
		if f.v != nil && c.hexByte("v", string(*f.v)) != parity {
			c.fail("v", "disagrees with yParity", nil)
		}
	}
	var out *types.Transaction
	switch f.typ {
	case types.LegacyTxType:
		out = types.NewTx(&types.LegacyTx{Nonce: nonce, GasPrice: gasPrice, Gas: gas, To: to,
			Value: c.big("value", string(f.value)), Data: input, V: c.big("v", string(f.legacyV)), R: c.big("r", string(f.r)), S: c.big("s", string(f.s))})
		if f.chainID != nil && out.ChainId().Cmp(c.big("chainId", string(*f.chainID))) != 0 {
			c.fail("chainId", "disagrees with signature V", nil)
		}
	case types.AccessListTxType:
		out = types.NewTx(&types.AccessListTx{ChainID: c.big("chainId", string(*f.chainID)), Nonce: nonce, GasPrice: gasPrice, Gas: gas, To: to,
			Value: c.big("value", string(f.value)), Data: input, AccessList: access, V: new(big.Int).SetUint64(uint64(parity)), R: c.big("r", string(f.r)), S: c.big("s", string(f.s))})
	case types.DynamicFeeTxType:
		out = types.NewTx(&types.DynamicFeeTx{ChainID: c.big("chainId", string(*f.chainID)), Nonce: nonce,
			GasTipCap: c.big("maxPriorityFeePerGas", string(f.tipCap)), GasFeeCap: c.big("maxFeePerGas", string(f.feeCap)), Gas: gas, To: to,
			Value: c.big("value", string(f.value)), Data: input, AccessList: access, V: new(big.Int).SetUint64(uint64(parity)), R: c.big("r", string(f.r)), S: c.big("s", string(f.s))})
	case types.BlobTxType:
		if f.blobHashes == nil {
			c.fail("blobVersionedHashes", "expected a non-null array", nil)
		}
		hashes := make([]common.Hash, len(f.blobHashes))
		for i, hash := range f.blobHashes {
			hashes[i] = c.hash("blobVersionedHashes", string(hash))
		}
		out = types.NewTx(&types.BlobTx{ChainID: c.uint256("chainId", string(*f.chainID)), Nonce: nonce,
			GasTipCap: c.uint256("maxPriorityFeePerGas", string(f.tipCap)), GasFeeCap: c.uint256("maxFeePerGas", string(f.feeCap)), Gas: gas, To: *to,
			Value: c.uint256("value", string(f.value)), Data: input, AccessList: access, BlobFeeCap: c.uint256("maxFeePerBlobGas", string(f.blobFeeCap)), BlobHashes: hashes,
			V: uint256.NewInt(uint64(parity)), R: c.uint256("r", string(f.r)), S: c.uint256("s", string(f.s))})
	case types.SetCodeTxType:
		if f.authorizations == nil {
			c.fail("authorizationList", "expected a non-null array", nil)
		}
		auth := make([]types.SetCodeAuthorization, len(f.authorizations))
		for i, item := range f.authorizations {
			p := c.hexByte("authorizationList.yParity", string(item.YParity))
			if p > 1 {
				c.fail("authorizationList.yParity", "must be zero or one", nil)
			}
			auth[i] = types.SetCodeAuthorization{ChainID: *c.uint256("authorizationList.chainId", string(item.ChainId)),
				Address: c.address("authorizationList.address", string(item.Address)), Nonce: c.u64("authorizationList.nonce", string(item.Nonce)),
				V: p, R: *c.uint256("authorizationList.r", string(item.R)), S: *c.uint256("authorizationList.s", string(item.S))}
		}
		out = types.NewTx(&types.SetCodeTx{ChainID: c.uint256("chainId", string(*f.chainID)), Nonce: nonce,
			GasTipCap: c.uint256("maxPriorityFeePerGas", string(f.tipCap)), GasFeeCap: c.uint256("maxFeePerGas", string(f.feeCap)), Gas: gas, To: *to,
			Value: c.uint256("value", string(f.value)), Data: input, AccessList: access, AuthList: auth,
			V: uint256.NewInt(uint64(parity)), R: c.uint256("r", string(f.r)), S: c.uint256("s", string(f.s))})
	}
	if c.err != nil {
		return nil, c.err
	}
	v, r, sigS := out.RawSignatureValues()
	var signatureParity big.Int
	signatureParity.Set(v)
	if f.typ == types.LegacyTxType {
		if v.Cmp(big.NewInt(35)) >= 0 {
			signatureParity.Sub(v, big.NewInt(35))
			signatureParity.And(&signatureParity, big.NewInt(1))
		} else {
			signatureParity.Sub(v, big.NewInt(27))
		}
	}
	if !signatureParity.IsUint64() || signatureParity.Uint64() > 1 || !crypto.ValidateSignatureValues(byte(signatureParity.Uint64()), r, sigS, false) {
		return nil, conversionError("Transaction", "signature", "invalid signed transaction", nil)
	}
	if out.Hash() != want {
		return nil, conversionError("Transaction", "hash", "transaction hash mismatch", nil)
	}
	// A failed transaction must not contribute omissions to its block.
	if report == nil {
		return out, nil
	}
	for _, field := range []string{"from", "blockHash", "blockNumber", "blockTimestamp", "transactionIndex"} {
		report.add(field, "RPC context is not carried by types.Transaction")
	}
	if f.typ == types.DynamicFeeTxType || f.typ == types.BlobTxType || f.typ == types.SetCodeTxType {
		if f.gasPrice != nil {
			report.add("gasPrice", "effective RPC gas price is not a signed dynamic-fee transaction field")
		}
	}
	if f.typ == types.BlobTxType {
		report.add("blobSidecar", "ethapi exposes signed blob hashes but does not carry a blob sidecar")
	}
	return out, nil
}

// ToGethBlock requires complete transactions and matching uncle headers. It
// verifies body roots in addition to every advertised header/transaction hash.
func ToGethBlock(b *ethapi.Block, uncles []*ethapi.Header) (*types.Block, ConversionReport, error) {
	if b == nil {
		return nil, ConversionReport{}, conversionError("Block", "value", "nil block", nil)
	}
	c := converter{kind: "Block"}
	if b.Difficulty == nil {
		return nil, c.report, conversionError("Block", "difficulty", "missing header commitment", nil)
	}
	h, report, err := ToGethHeader(&ethapi.Header{
		BaseFeePerGas: b.BaseFeePerGas, BlobGasUsed: b.BlobGasUsed, BlockAccessListHash: b.BlockAccessListHash, Difficulty: *b.Difficulty,
		ExcessBlobGas: b.ExcessBlobGas, ExtraData: b.ExtraData, GasLimit: b.GasLimit, GasUsed: b.GasUsed, Hash: b.Hash, LogsBloom: b.LogsBloom,
		Miner: b.Miner, MixHash: b.MixHash, Nonce: b.Nonce, Number: b.Number, ParentBeaconBlockRoot: b.ParentBeaconBlockRoot, ParentHash: b.ParentHash,
		ReceiptsRoot: b.ReceiptsRoot, RequestsHash: b.RequestsHash, Sha3uncles: b.Sha3uncles, SlotNumber: b.SlotNumber, StateRoot: b.StateRoot,
		Timestamp: b.Timestamp, TransactionsRoot: b.TransactionsRoot, WithdrawalsRoot: b.WithdrawalsRoot,
	})
	if err != nil {
		return nil, report, err
	}
	c.report.merge(report)
	c.quantitySpelling("size", &b.Size)
	c.report.add("size", "provider-reported size is not retained; types.Block computes its encoded size")
	if len(uncles) != len(b.Uncles) {
		return nil, c.report, conversionError("Block", "uncles", "complete matching uncle headers are required", nil)
	}
	body := types.Body{Uncles: make([]*types.Header, len(uncles))}
	for i, uncle := range uncles {
		converted, extra, err := ToGethHeader(uncle)
		c.report.merge(extra)
		if err != nil {
			return nil, c.report, err
		}
		if converted.Hash() != c.hash(fmt.Sprintf("uncles[%d]", i), string(b.Uncles[i])) {
			c.fail("uncles", "uncle hash mismatch", nil)
		}
		body.Uncles[i] = converted
	}
	if types.CalcUncleHash(body.Uncles) != h.UncleHash {
		c.fail("sha3Uncles", "uncle root mismatch", nil)
	}
	if (b.Transactions.FullTransactions == nil) == (b.Transactions.TransactionHashes == nil) {
		c.fail("transactions", "exactly one transaction representation is required", nil)
	}
	if b.Transactions.TransactionHashes != nil && len(*b.Transactions.TransactionHashes) != 0 {
		c.fail("transactions", "full transaction bodies are required", nil)
	}
	if b.Transactions.FullTransactions != nil {
		body.Transactions = make([]*types.Transaction, len(*b.Transactions.FullTransactions))
		for i, item := range *b.Transactions.FullTransactions {
			converted, err := toGethTransactionValue(item, &c.report)
			if err != nil {
				return nil, c.report, err
			}
			body.Transactions[i] = converted
		}
	}
	if c.err != nil {
		return nil, c.report, c.err
	}
	if types.DeriveSha(types.Transactions(body.Transactions), trie.NewStackTrie(nil)) != h.TxHash {
		return nil, c.report, conversionError("Block", "transactionsRoot", "transaction trie root mismatch", nil)
	}
	if (b.Withdrawals == nil) != (h.WithdrawalsHash == nil) {
		return nil, c.report, conversionError("Block", "withdrawals", "withdrawals presence disagrees with header", nil)
	}
	if b.Withdrawals != nil {
		body.Withdrawals = make([]*types.Withdrawal, len(*b.Withdrawals))
		for i, w := range *b.Withdrawals {
			body.Withdrawals[i] = &types.Withdrawal{Index: c.u64("withdrawals.index", string(w.Index)), Validator: c.u64("withdrawals.validatorIndex", string(w.ValidatorIndex)), Address: c.address("withdrawals.address", string(w.Address)), Amount: c.u64("withdrawals.amount", string(w.Amount))}
		}
		if types.DeriveSha(types.Withdrawals(body.Withdrawals), trie.NewStackTrie(nil)) != *h.WithdrawalsHash {
			c.fail("withdrawalsRoot", "withdrawal trie root mismatch", nil)
		}
	}
	if c.err != nil {
		return nil, c.report, c.err
	}
	return types.NewBlockWithHeader(h).WithBody(body), c.report, nil
}

func blockResult(b *ethapi.Block, result ethguard.CallResult) (*types.Block, ConversionReport, error) {
	var uncles []*ethapi.Header
	if result.Decision != nil && len(result.Decision.Provenance) != 0 {
		var raws []json.RawMessage
		if err := json.Unmarshal(result.Decision.Provenance, &raws); err != nil {
			return nil, ConversionReport{}, conversionError("Block", "provenance", "expected admitted uncle header array", err)
		}
		uncles = make([]*ethapi.Header, len(raws))
		for i, raw := range raws {
			// The provenance retains the source's block-shaped uncle response.
			// Decode only Header's public field set, then revalidate commitments.
			var header ethapi.Header
			if err := json.Unmarshal(raw, &header); err != nil {
				return nil, ConversionReport{}, conversionError("Block", "provenance", "invalid uncle header", err)
			}
			uncles[i] = &header
		}
	}
	return ToGethBlock(b, uncles)
}

// ToGethLog preserves known log fields and reports absent scalar fields whose
// presence is not represented by types.Log.
func ToGethLog(l ethapi.Log) (types.Log, ConversionReport, error) {
	c := converter{kind: "Log"}
	out := types.Log{TxHash: c.hash("transactionHash", string(l.TransactionHash))}
	if l.Address != nil {
		out.Address = c.address("address", string(*l.Address))
	} else {
		c.report.add("address", "absent becomes Go zero value")
	}
	if l.Topics != nil {
		out.Topics = make([]common.Hash, len(*l.Topics))
		for i, topic := range *l.Topics {
			out.Topics[i] = c.hash("topics", string(topic))
		}
	}
	if l.Data != nil {
		out.Data = c.bytes("data", string(*l.Data), -1)
	}
	if l.BlockHash != nil {
		out.BlockHash = c.hash("blockHash", string(*l.BlockHash))
	} else {
		c.report.add("blockHash", "absent becomes Go zero value")
	}
	if l.BlockNumber != nil {
		out.BlockNumber = c.u64("blockNumber", string(*l.BlockNumber))
	} else {
		c.report.add("blockNumber", "absent becomes Go zero value")
	}
	if l.TransactionIndex != nil {
		out.TxIndex = c.uint("transactionIndex", string(*l.TransactionIndex))
	} else {
		c.report.add("transactionIndex", "absent becomes Go zero value")
	}
	if l.LogIndex != nil {
		out.Index = c.uint("logIndex", string(*l.LogIndex))
	} else {
		c.report.add("logIndex", "absent becomes Go zero value")
	}
	if l.Removed != nil {
		out.Removed = *l.Removed
	} else {
		c.report.add("removed", "absent becomes Go false")
	}
	if l.BlockTimestamp != nil {
		out.BlockTimestamp = c.u64("blockTimestamp", string(*l.BlockTimestamp))
	} else {
		c.report.add("blockTimestamp", "absent becomes Go zero value")
	}
	if c.err != nil {
		return types.Log{}, c.report, c.err
	}
	return out, c.report, nil
}

// ToGethReceipt preserves receipt fields and reports RPC sender/destination and
// optional scalar presence distinctions absent from types.Receipt.
func ToGethReceipt(r *ethapi.Receipt) (*types.Receipt, ConversionReport, error) {
	if r == nil {
		return nil, ConversionReport{}, conversionError("Receipt", "value", "nil receipt", nil)
	}
	c := converter{kind: "Receipt"}
	out := &types.Receipt{TxHash: c.hash("transactionHash", string(r.TransactionHash)), TransactionIndex: c.uint("transactionIndex", string(r.TransactionIndex)), BlockHash: c.hash("blockHash", string(r.BlockHash)), BlockNumber: c.big("blockNumber", string(r.BlockNumber)), CumulativeGasUsed: c.u64("cumulativeGasUsed", string(r.CumulativeGasUsed)), GasUsed: c.u64("gasUsed", string(r.GasUsed)), EffectiveGasPrice: c.big("effectiveGasPrice", string(r.EffectiveGasPrice))}
	copy(out.Bloom[:], c.bytes("logsBloom", string(r.LogsBloom), len(out.Bloom)))
	c.address("from", string(r.From))
	c.report.add("from", "RPC sender is not carried by types.Receipt")
	if r.To != nil && *r.To != nil {
		c.address("to", string(**r.To))
	}
	c.report.add("to", "RPC destination is not carried by types.Receipt")
	if r.ContractAddress != nil && *r.ContractAddress != nil {
		out.ContractAddress = c.address("contractAddress", string(**r.ContractAddress))
	} else {
		c.report.add("contractAddress", "absent or null becomes Go zero address")
	}
	if r.Type != nil {
		out.Type = c.hexByte("type", string(*r.Type))
		if out.Type > types.SetCodeTxType {
			c.fail("type", "unsupported receipt type", nil)
		}
	} else {
		c.report.add("type", "absent becomes legacy type zero")
	}
	if r.Status != nil {
		out.Status = c.u64("status", string(*r.Status))
		if out.Status > 1 {
			c.fail("status", "must be zero or one", nil)
		}
	} else {
		c.report.add("status", "absent becomes Go zero value")
	}
	if r.Root != nil {
		out.PostState = c.bytes("root", string(*r.Root), common.HashLength)
	}
	if r.Status == nil && r.Root == nil {
		c.fail("status", "status or post-state root is required", nil)
	}
	if r.BlobGasUsed != nil {
		out.BlobGasUsed = c.u64("blobGasUsed", string(*r.BlobGasUsed))
	} else {
		c.report.add("blobGasUsed", "absent becomes Go zero value")
	}
	out.BlobGasPrice = c.optionalBig("blobGasPrice", r.BlobGasPrice)
	var err error
	out.Logs, err = c.logPointers(r.Logs)
	if err != nil {
		return nil, c.report, err
	}
	if c.err != nil {
		return nil, c.report, c.err
	}
	return out, c.report, nil
}

func (c *converter) logPointers(logs []ethapi.Log) ([]*types.Log, error) {
	out := make([]*types.Log, len(logs))
	for i, log := range logs {
		converted, report, err := ToGethLog(log)
		c.report.merge(report)
		if err != nil {
			return nil, err
		}
		out[i] = &converted
	}
	return out, nil
}

func toGethReceipts(rows []ethapi.Receipt) ([]*types.Receipt, ConversionReport, error) {
	out := make([]*types.Receipt, len(rows))
	var report ConversionReport
	for i := range rows {
		value, item, err := ToGethReceipt(&rows[i])
		report.merge(item)
		if err != nil {
			return nil, report, err
		}
		out[i] = value
	}
	return out, report, nil
}
