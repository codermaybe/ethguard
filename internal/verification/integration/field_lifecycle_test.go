package ethguard_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/fieldprojection"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

// T09.2 locks the lifecycle of every protected field: representation
// variation, protected-field mutation, round-trip through the canonical
// encoder, and field conservation. All assertions run through the real
// aggregator and method policies. Simulate uses a pinned official result vector;
// no golden output or live provider is involved.

type t09Resolution int

const (
	t09Strict t09Resolution = iota
	t09Median
	t09Local
)

type t09MutationExpect int

const (
	t09MutationStrict t09MutationExpect = iota
	t09MutationMedian
	t09MutationLocal
)

type t09FieldRow struct {
	method string
	params []any

	// variants are equivalent spellings of one protected answer. At least
	// three are required so each one can occupy every pool position.
	variants []json.RawMessage
	// other is a legal answer with a different protected value.
	other json.RawMessage
	// mutation is an answer that must fail admission or encoding. When
	// mutationFault is set, the source instead returns a provider error; that
	// is the only available gate for whole-answer local methods.
	mutation      json.RawMessage
	mutationFault bool
	fieldHint     string

	decode func(json.RawMessage) (string, error)
	// typed is the production Client/adapter probe. Round trips compare its
	// result for the raw answer with its result for the canonical Value; a
	// test-side decoder cannot stand in for that boundary.
	typed      func(*testing.T, *t09Fleet, []any) (string, error)
	resolution t09Resolution

	protected []string
	outside   []string
	// omitted lists fields the method's declared result domain deliberately
	// omits: standard schema metadata that is derived from the core result or
	// from inclusion context, and vendor fields where no semantic projector
	// exists. The omission is asserted, not inferred.
	omitted []string
	// schema is the exact official result-path set for this method. It is
	// compared for equality, so a newly added nested transaction, log, or
	// receipt field fails until the row declares it.
	schema []string
	// schemaOmitted lists nested official paths the encoder deliberately drops
	// even though their top-level object is protected.
	schemaOmitted []string
	projector     bool
	// nullOmitted lists protected members whose source JSON null folds to
	// omission (the registered geth unset-pointer fold for the post-fork
	// optional header members), while other protected nulls keep their
	// row-level nullPreserved treatment.
	nullOmitted []string
	// nullPreserved declares that admitted protected JSON null fields survive
	// encoding (block headers and standalone transactions). Other rows retain
	// their existing projection contract, where null is omitted from Value.
	nullPreserved bool
	// whole marks upstream-local methods whose entire answer is the selected
	// value. They have no cross-source protected-field admission; the typed
	// boundary is asserted separately.
	whole bool

	mutationExpect t09MutationExpect
	mutationReject int
	notes          string
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

var t09BlockSchemaPaths = []string{
	"/baseFeePerGas",
	"/blobGasUsed",
	"/blockAccessListHash",
	"/difficulty",
	"/excessBlobGas",
	"/extraData",
	"/gasLimit",
	"/gasUsed",
	"/hash",
	"/logsBloom",
	"/miner",
	"/mixHash",
	"/nonce",
	"/number",
	"/parentBeaconBlockRoot",
	"/parentHash",
	"/receiptsRoot",
	"/requestsHash",
	"/sha3Uncles",
	"/slotNumber",
	"/size",
	"/stateRoot",
	"/timestamp",
	"/transactions",
	"/transactions/*",
	"/transactions/*/accessList",
	"/transactions/*/accessList/*",
	"/transactions/*/accessList/*/address",
	"/transactions/*/accessList/*/storageKeys",
	"/transactions/*/accessList/*/storageKeys/*",
	"/transactions/*/authorizationList",
	"/transactions/*/authorizationList/*",
	"/transactions/*/authorizationList/*/address",
	"/transactions/*/authorizationList/*/chainId",
	"/transactions/*/authorizationList/*/nonce",
	"/transactions/*/authorizationList/*/r",
	"/transactions/*/authorizationList/*/s",
	"/transactions/*/authorizationList/*/yParity",
	"/transactions/*/blobVersionedHashes",
	"/transactions/*/blobVersionedHashes/*",
	"/transactions/*/blockHash",
	"/transactions/*/blockNumber",
	"/transactions/*/blockTimestamp",
	"/transactions/*/chainId",
	"/transactions/*/from",
	"/transactions/*/gas",
	"/transactions/*/gasPrice",
	"/transactions/*/hash",
	"/transactions/*/input",
	"/transactions/*/maxFeePerBlobGas",
	"/transactions/*/maxFeePerGas",
	"/transactions/*/maxPriorityFeePerGas",
	"/transactions/*/nonce",
	"/transactions/*/r",
	"/transactions/*/s",
	"/transactions/*/to",
	"/transactions/*/transactionIndex",
	"/transactions/*/type",
	"/transactions/*/v",
	"/transactions/*/value",
	"/transactions/*/yParity",
	"/transactionsRoot",
	"/uncles",
	"/uncles/*",
	"/withdrawals",
	"/withdrawals/*",
	"/withdrawals/*/address",
	"/withdrawals/*/amount",
	"/withdrawals/*/index",
	"/withdrawals/*/validatorIndex",
	"/withdrawalsRoot",
}
var t09ReceiptSchemaPaths = []string{
	"/blobGasPrice",
	"/blobGasUsed",
	"/blockHash",
	"/blockNumber",
	"/contractAddress",
	"/cumulativeGasUsed",
	"/effectiveGasPrice",
	"/from",
	"/gasUsed",
	"/logs",
	"/logs/*",
	"/logs/*/address",
	"/logs/*/blockHash",
	"/logs/*/blockNumber",
	"/logs/*/blockTimestamp",
	"/logs/*/data",
	"/logs/*/logIndex",
	"/logs/*/removed",
	"/logs/*/topics",
	"/logs/*/topics/*",
	"/logs/*/transactionHash",
	"/logs/*/transactionIndex",
	"/logsBloom",
	"/root",
	"/status",
	"/to",
	"/transactionHash",
	"/transactionIndex",
	"/type",
}
var t09BlockReceiptsSchemaPaths = []string{
	"/*",
	"/*/blobGasPrice",
	"/*/blobGasUsed",
	"/*/blockHash",
	"/*/blockNumber",
	"/*/contractAddress",
	"/*/cumulativeGasUsed",
	"/*/effectiveGasPrice",
	"/*/from",
	"/*/gasUsed",
	"/*/logs",
	"/*/logs/*",
	"/*/logs/*/address",
	"/*/logs/*/blockHash",
	"/*/logs/*/blockNumber",
	"/*/logs/*/blockTimestamp",
	"/*/logs/*/data",
	"/*/logs/*/logIndex",
	"/*/logs/*/removed",
	"/*/logs/*/topics",
	"/*/logs/*/topics/*",
	"/*/logs/*/transactionHash",
	"/*/logs/*/transactionIndex",
	"/*/logsBloom",
	"/*/root",
	"/*/status",
	"/*/to",
	"/*/transactionHash",
	"/*/transactionIndex",
	"/*/type",
}
var t09TransactionSchemaPaths = []string{
	"/accessList",
	"/accessList/*",
	"/accessList/*/address",
	"/accessList/*/storageKeys",
	"/accessList/*/storageKeys/*",
	"/authorizationList",
	"/authorizationList/*",
	"/authorizationList/*/address",
	"/authorizationList/*/chainId",
	"/authorizationList/*/nonce",
	"/authorizationList/*/r",
	"/authorizationList/*/s",
	"/authorizationList/*/yParity",
	"/blobVersionedHashes",
	"/blobVersionedHashes/*",
	"/blockHash",
	"/blockNumber",
	"/blockTimestamp",
	"/chainId",
	"/from",
	"/gas",
	"/gasPrice",
	"/hash",
	"/input",
	"/maxFeePerBlobGas",
	"/maxFeePerGas",
	"/maxPriorityFeePerGas",
	"/nonce",
	"/r",
	"/s",
	"/to",
	"/transactionIndex",
	"/type",
	"/v",
	"/value",
	"/yParity",
}
var t09LogSchemaPaths = []string{
	"/*",
	"/*/address",
	"/*/blockHash",
	"/*/blockNumber",
	"/*/blockTimestamp",
	"/*/data",
	"/*/logIndex",
	"/*/removed",
	"/*/topics",
	"/*/topics/*",
	"/*/transactionHash",
	"/*/transactionIndex",
}
var t09FeeSchemaPaths = []string{
	"/baseFeePerBlobGas",
	"/baseFeePerBlobGas/*",
	"/baseFeePerGas",
	"/baseFeePerGas/*",
	"/blobGasUsedRatio",
	"/blobGasUsedRatio/*",
	"/gasUsedRatio",
	"/gasUsedRatio/*",
	"/oldestBlock",
	"/reward",
	"/reward/*",
	"/reward/*/*",
}
var t09AccessSchemaPaths = []string{
	"/accessList",
	"/accessList/*",
	"/accessList/*/address",
	"/accessList/*/storageKeys",
	"/accessList/*/storageKeys/*",
	"/error",
	"/gasUsed",
}
var t09SyncingSchemaPaths = []string{
	"",
	"/currentBlock",
	"/highestBlock",
	"/startingBlock",
}

// Pinned Simulate result paths, including nested calls, logs, and transactions.
var t09SimulateSchemaPaths = []string{
	"/*",
	"/*/baseFeePerGas",
	"/*/blobGasUsed",
	"/*/blockAccessListHash",
	"/*/calls",
	"/*/calls/*",
	"/*/calls/*/error",
	"/*/calls/*/error/code",
	"/*/calls/*/error/message",
	"/*/calls/*/gasUsed",
	"/*/calls/*/logs",
	"/*/calls/*/logs/*",
	"/*/calls/*/logs/*/address",
	"/*/calls/*/logs/*/blockHash",
	"/*/calls/*/logs/*/blockNumber",
	"/*/calls/*/logs/*/blockTimestamp",
	"/*/calls/*/logs/*/data",
	"/*/calls/*/logs/*/logIndex",
	"/*/calls/*/logs/*/removed",
	"/*/calls/*/logs/*/topics",
	"/*/calls/*/logs/*/topics/*",
	"/*/calls/*/logs/*/transactionHash",
	"/*/calls/*/logs/*/transactionIndex",
	"/*/calls/*/maxUsedGas",
	"/*/calls/*/returnData",
	"/*/calls/*/status",
	"/*/difficulty",
	"/*/excessBlobGas",
	"/*/extraData",
	"/*/gasLimit",
	"/*/gasUsed",
	"/*/hash",
	"/*/logsBloom",
	"/*/miner",
	"/*/mixHash",
	"/*/nonce",
	"/*/number",
	"/*/parentBeaconBlockRoot",
	"/*/parentHash",
	"/*/receiptsRoot",
	"/*/requestsHash",
	"/*/sha3Uncles",
	"/*/slotNumber",
	"/*/size",
	"/*/stateRoot",
	"/*/timestamp",
	"/*/transactions",
	"/*/transactions/*",
	"/*/transactions/*/accessList",
	"/*/transactions/*/accessList/*",
	"/*/transactions/*/accessList/*/address",
	"/*/transactions/*/accessList/*/storageKeys",
	"/*/transactions/*/accessList/*/storageKeys/*",
	"/*/transactions/*/authorizationList",
	"/*/transactions/*/authorizationList/*",
	"/*/transactions/*/authorizationList/*/address",
	"/*/transactions/*/authorizationList/*/chainId",
	"/*/transactions/*/authorizationList/*/nonce",
	"/*/transactions/*/authorizationList/*/r",
	"/*/transactions/*/authorizationList/*/s",
	"/*/transactions/*/authorizationList/*/yParity",
	"/*/transactions/*/blobVersionedHashes",
	"/*/transactions/*/blobVersionedHashes/*",
	"/*/transactions/*/blockHash",
	"/*/transactions/*/blockNumber",
	"/*/transactions/*/blockTimestamp",
	"/*/transactions/*/chainId",
	"/*/transactions/*/from",
	"/*/transactions/*/gas",
	"/*/transactions/*/gasPrice",
	"/*/transactions/*/hash",
	"/*/transactions/*/input",
	"/*/transactions/*/maxFeePerBlobGas",
	"/*/transactions/*/maxFeePerGas",
	"/*/transactions/*/maxPriorityFeePerGas",
	"/*/transactions/*/nonce",
	"/*/transactions/*/r",
	"/*/transactions/*/s",
	"/*/transactions/*/to",
	"/*/transactions/*/transactionIndex",
	"/*/transactions/*/type",
	"/*/transactions/*/v",
	"/*/transactions/*/value",
	"/*/transactions/*/yParity",
	"/*/transactionsRoot",
	"/*/uncles",
	"/*/uncles/*",
	"/*/withdrawals",
	"/*/withdrawals/*",
	"/*/withdrawals/*/address",
	"/*/withdrawals/*/amount",
	"/*/withdrawals/*/index",
	"/*/withdrawals/*/validatorIndex",
	"/*/withdrawalsRoot",
}

func t09FieldRows(t *testing.T) []t09FieldRow {
	t.Helper()
	chain := t09NewChain(t)
	block, blockHash := chain.block(t09AnchorHeight, 1_700_000_000, 21_000)
	// A second block with the same height but a different header: a legal fork
	// answer for eth_getBlockByNumber, and a binding failure for byHash.
	fork := t09SetField(t, block, "size", "0x999")
	otherHeight, _ := chain.block(t09AnchorHeight+1, 1_700_000_200, 21_000)
	receipt := chain.receipt(blockHash, t09AnchorHeight, "0x5208")
	receipt2 := chain.receipt2(blockHash, t09AnchorHeight, "0x5208")
	otherReceipt := chain.receipt(blockHash, t09AnchorHeight, "0x1")
	otherReceipt2 := chain.receipt2(blockHash, t09AnchorHeight, "0x1")
	minedTx := chain.txObject(true, blockHash, t09AnchorHeight, 0)
	otherTx := chain.txObject(true, blockHash, t09AnchorHeight, 1)
	otherInBlockTx := chain.tx2Object(true, blockHash, t09AnchorHeight, 0)
	logs := t09Logs(blockHash, chain.txHash)
	otherLogs := t09JSON([]json.RawMessage{t09Log(blockHash, chain.txHash, t09AnchorHeight, 0, "0x00fe")})
	receipts := t09JSON([]json.RawMessage{receipt, receipt2})
	otherReceipts := t09JSON([]json.RawMessage{otherReceipt, otherReceipt2})
	fee := t09FeeHistory()
	otherFee := json.RawMessage(`{"oldestBlock":"0xf","baseFeePerGas":["0x1","0x2","0x3"],"gasUsedRatio":[0.5,0.25],"reward":[["0x2"],["0x3"]],"vendor":"t09"}`)
	access := t09AccessList()
	otherAccess := json.RawMessage(`{"accessList":[{"address":"0x00000000000000000000000000000000000000cc","storageKeys":["0x0000000000000000000000000000000000000000000000000000000000000001","0x0000000000000000000000000000000000000000000000000000000000000002"]}],"gasUsed":"0x5209","vendor":"t09"}`)

	wordA := "0x" + strings.Repeat("00", 31) + "aa"
	wordB := "0x" + strings.Repeat("00", 31) + "bb"
	wrongHash := "0x" + strings.Repeat("77", 32)

	blockProtected := []string{
		"parentHash", "sha3Uncles", "miner", "stateRoot", "transactionsRoot",
		"receiptsRoot", "logsBloom", "difficulty", "number", "gasLimit",
		"gasUsed", "timestamp", "extraData", "mixHash", "nonce",
		"baseFeePerGas", "withdrawalsRoot", "blobGasUsed", "excessBlobGas",
		"parentBeaconBlockRoot", "requestsHash", "blockAccessListHash",
		"slotNumber", "hash", "size", "transactions", "uncles", "withdrawals",
	}
	receiptProtected := []string{
		"transactionHash", "transactionIndex", "blockHash", "blockNumber",
		"from", "to", "contractAddress", "cumulativeGasUsed", "gasUsed",
		"effectiveGasPrice", "blobGasUsed", "blobGasPrice", "root",
		"logsBloom", "logs", "status", "type",
	}
	txProtected := []string{
		"type", "chainId", "nonce", "to", "gas", "gasPrice",
		"maxPriorityFeePerGas", "maxFeePerGas", "maxFeePerBlobGas",
		"value", "input", "accessList", "authorizationList",
		"blobVersionedHashes", "blockTimestamp",
		"v", "r", "s", "yParity", "hash", "from", "blockHash", "blockNumber",
		"transactionIndex",
	}
	logProtected := []string{
		"address", "topics", "data", "blockNumber", "transactionHash",
		"transactionIndex", "blockHash", "logIndex", "removed", "blockTimestamp",
	}
	feeProtected := []string{"oldestBlock", "baseFeePerGas", "gasUsedRatio", "reward", "baseFeePerBlobGas", "blobGasUsedRatio"}
	accessProtected := []string{"accessList", "gasUsed", "error"}

	simulate := t09SimulateResult(t)
	simulateOther := t09SetNestedField(t, simulate, 0, "gasUsed", "0x1")
	simulateMutation := t09DeleteNestedField(t, simulate, 0, "calls")

	return []t09FieldRow{
		{
			method:   methods.MethodSimulateV1,
			params:   []any{map[string]any{"blockStateCalls": []any{map[string]any{}}}, "0x10"},
			variants: t09Variants(t, simulate), other: simulateOther, mutation: simulateMutation,
			fieldHint: "SimulateBlock", decode: t09DecodeSimulate, typed: t09TypedSimulate,
			schema: t09SimulateSchemaPaths, resolution: t09Strict,
			protected: append(append([]string{}, blockProtected...), "calls"),
			outside:   []string{"vendor"}, projector: true,
			mutationExpect: t09MutationStrict, mutationReject: 1,
		},
		{
			method:         methods.MethodChainID,
			variants:       t09Variants(t, json.RawMessage(`"0x1"`)),
			other:          json.RawMessage(`"0x2"`),
			mutation:       json.RawMessage(`true`),
			fieldHint:      "hex quantity",
			decode:         t09DecodeBig,
			typed:          t09TypedChainID,
			resolution:     t09Strict,
			protected:      []string{"$"},
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
		},
		{
			method:         methods.MethodGetBlockByHash,
			params:         []any{blockHash, true},
			variants:       t09Variants(t, block),
			other:          otherHeight,
			mutation:       t09DeleteField(t, block, "hash"),
			fieldHint:      "block",
			decode:         t09DecodeBlock,
			typed:          t09TypedBlockByHash,
			schema:         t09BlockSchemaPaths,
			resolution:     t09Strict,
			protected:      blockProtected,
			outside:        []string{"totalDifficulty", "vendor"},
			projector:      true,
			nullOmitted:    []string{"baseFeePerGas", "withdrawalsRoot", "blobGasUsed", "excessBlobGas", "parentBeaconBlockRoot", "requestsHash", "blockAccessListHash", "slotNumber"},
			nullPreserved:  true,
			mutationExpect: t09MutationStrict,
			mutationReject: 0,
			notes:          "a different block cannot satisfy the requested hash; the second dissent is an admission fault, not a legal Reject. JSON-escaped hex is covered by TestVerificationEscapedHexAdmissionBoundary",
		},
		{
			method:         methods.MethodGetBlockByNumber,
			params:         []any{fmt.Sprintf("0x%x", t09AnchorHeight), true},
			variants:       t09Variants(t, block),
			other:          fork,
			mutation:       t09DeleteField(t, block, "hash"),
			fieldHint:      "block",
			decode:         t09DecodeBlock,
			typed:          t09TypedBlockByNumber,
			schema:         t09BlockSchemaPaths,
			resolution:     t09Strict,
			protected:      blockProtected,
			outside:        []string{"totalDifficulty", "vendor"},
			projector:      true,
			nullOmitted:    []string{"baseFeePerGas", "withdrawalsRoot", "blobGasUsed", "excessBlobGas", "parentBeaconBlockRoot", "requestsHash", "blockAccessListHash", "slotNumber"},
			nullPreserved:  true,
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
			notes:          "JSON-escaped hex is covered by TestVerificationEscapedHexAdmissionBoundary",
		},
		{
			method:         methods.MethodGetBalance,
			params:         []any{t09Address, fmt.Sprintf("0x%x", t09AnchorHeight)},
			variants:       t09Variants(t, json.RawMessage(`"0x64"`)),
			other:          json.RawMessage(`"0x3e8"`),
			mutation:       json.RawMessage(`"0x01"`),
			fieldHint:      "hex quantity",
			decode:         t09DecodeBig,
			typed:          t09TypedBalance,
			resolution:     t09Strict,
			protected:      []string{"$"},
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
		},
		{
			method:         methods.MethodGetTransactionReceipt,
			params:         []any{chain.txHash},
			variants:       t09Variants(t, receipt),
			other:          otherReceipt,
			mutation:       t09DeleteField(t, receipt, "logs"),
			fieldHint:      "receipt",
			decode:         t09DecodeReceipt,
			typed:          t09TypedReceipt,
			schema:         t09ReceiptSchemaPaths,
			resolution:     t09Strict,
			protected:      receiptProtected,
			outside:        []string{"l1Fee", "vendor"},
			projector:      true,
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
		},
		{
			method:         methods.MethodGetTransactionByHash,
			params:         []any{chain.txHash},
			variants:       t09VariantsNoEscape(t, minedTx),
			other:          otherTx,
			mutation:       t09SetField(t, minedTx, "hash", wrongHash),
			fieldHint:      "transaction",
			decode:         t09DecodeTransaction,
			typed:          t09TypedTransaction,
			schema:         t09TransactionSchemaPaths,
			resolution:     t09Strict,
			protected:      txProtected,
			outside:        []string{"vendor"},
			projector:      true,
			nullPreserved:  true,
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
			notes:          "JSON-escaped hex is covered by TestVerificationEscapedHexAdmissionBoundary; legal official null fee fields retain their presence",
		},
		{
			method:         methods.MethodGetBlockReceipts,
			params:         []any{blockHash},
			variants:       t09Variants(t, receipts),
			other:          otherReceipts,
			mutation:       t09DeleteNestedField(t, receipts, 0, "logs"),
			fieldHint:      "receipt",
			decode:         t09DecodeBlockReceipts,
			typed:          t09TypedBlockReceipts,
			schema:         t09BlockReceiptsSchemaPaths,
			resolution:     t09Strict,
			protected:      receiptProtected,
			outside:        []string{"l1Fee", "vendor"},
			projector:      true,
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
		},
		{
			method:         methods.MethodGetTransactionCount,
			params:         []any{t09Address, fmt.Sprintf("0x%x", t09AnchorHeight)},
			variants:       t09Variants(t, json.RawMessage(`"0xa"`)),
			other:          json.RawMessage(`"0xb"`),
			mutation:       json.RawMessage(`"0x01"`),
			fieldHint:      "hex quantity",
			decode:         t09DecodeBig,
			typed:          t09TypedNonce,
			resolution:     t09Strict,
			protected:      []string{"$"},
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
		},
		{
			method:         methods.MethodGetBlockTransactionCountByHash,
			params:         []any{blockHash},
			variants:       t09Variants(t, json.RawMessage(`"0xa"`)),
			other:          json.RawMessage(`"0xb"`),
			mutation:       json.RawMessage(`"0x01"`),
			fieldHint:      "hex quantity",
			decode:         t09DecodeBig,
			typed:          t09TypedTransactionCount,
			resolution:     t09Strict,
			protected:      []string{"$"},
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
		},
		{
			method:         methods.MethodGetBlockTransactionCountByNumber,
			params:         []any{"pending"},
			variants:       t09Variants(t, json.RawMessage(`"0xa"`)),
			other:          json.RawMessage(`"0xb"`),
			mutation:       json.RawMessage(`true`),
			fieldHint:      "hex quantity",
			decode:         t09DecodeQuantity,
			typed:          t09TypedPendingTransactionCount,
			resolution:     t09Local,
			protected:      []string{"$"},
			mutationExpect: t09MutationLocal,
			mutationReject: 1,
		},
		{
			method:         methods.MethodGetStorageAt,
			params:         []any{t09Address, t09StorageKey, fmt.Sprintf("0x%x", t09AnchorHeight)},
			variants:       t09Variants(t, json.RawMessage(`"`+wordA+`"`)),
			other:          json.RawMessage(`"` + wordB + `"`),
			mutation:       json.RawMessage(`"0x01"`),
			fieldHint:      "storage word",
			decode:         t09DecodeBytes,
			typed:          t09TypedStorage,
			resolution:     t09Strict,
			protected:      []string{"$"},
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
		},
		{
			method:         methods.MethodGetTransactionByBlockHashAndIndex,
			params:         []any{blockHash, uint(0)},
			variants:       t09VariantsNoEscape(t, minedTx),
			other:          otherInBlockTx,
			mutation:       t09DeleteField(t, minedTx, "from"),
			fieldHint:      "transaction",
			decode:         t09DecodeTransaction,
			typed:          t09TypedTransactionInBlock,
			resolution:     t09Strict,
			schema:         t09TransactionSchemaPaths,
			protected:      txProtected,
			outside:        []string{"vendor"},
			projector:      true,
			nullPreserved:  true,
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
			notes:          "inclusion context is part of the protected transaction envelope; vendor metadata is projected out",
		},
		{
			method:         methods.MethodGetCode,
			params:         []any{t09Address, fmt.Sprintf("0x%x", t09AnchorHeight)},
			variants:       t09Variants(t, json.RawMessage(`"0x6080"`)),
			other:          json.RawMessage(`"0x6081"`),
			mutation:       json.RawMessage(`"0xabc"`),
			fieldHint:      "hex data",
			decode:         t09DecodeBytes,
			typed:          t09TypedCode,
			resolution:     t09Strict,
			protected:      []string{"$"},
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
		},
		{
			method:         methods.MethodCall,
			params:         []any{map[string]any{"to": t09Address}, fmt.Sprintf("0x%x", t09AnchorHeight)},
			variants:       t09Variants(t, json.RawMessage(`"0xdeadbeef"`)),
			other:          json.RawMessage(`"0xdeadbeee"`),
			mutation:       json.RawMessage(`"0xdeadbee"`),
			fieldHint:      "hex data",
			decode:         t09DecodeBytes,
			typed:          t09TypedCall,
			resolution:     t09Strict,
			protected:      []string{"$"},
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
			notes:          "success data only; revert Value/RevertContext and 4e withholding have dedicated tests",
		},
		{
			method:         methods.MethodEstimateGas,
			params:         []any{map[string]any{"to": t09Address}, fmt.Sprintf("0x%x", t09AnchorHeight)},
			variants:       t09Variants(t, json.RawMessage(`"0x5208"`)),
			other:          json.RawMessage(`"0x5209"`),
			mutation:       json.RawMessage(`"0x05208"`),
			fieldHint:      "hex quantity",
			decode:         t09DecodeQuantity,
			typed:          t09TypedEstimateGas,
			resolution:     t09Median,
			protected:      []string{"$"},
			mutationExpect: t09MutationMedian,
			mutationReject: 1,
		},
		{
			method:         methods.MethodGetLogs,
			params:         []any{map[string]any{"blockHash": blockHash}},
			variants:       t09Variants(t, logs),
			other:          otherLogs,
			mutation:       t09DeleteNestedField(t, logs, 0, "topics"),
			fieldHint:      "topics",
			decode:         t09DecodeLogs,
			typed:          t09TypedLogs,
			schema:         t09LogSchemaPaths,
			resolution:     t09Strict,
			protected:      logProtected,
			outside:        []string{"vendor"},
			projector:      true,
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
		},
		{
			method:         methods.MethodFeeHistory,
			params:         []any{uint64(2), fmt.Sprintf("0x%x", t09AnchorHeight), []float64{50}},
			variants:       t09Variants(t, fee),
			other:          otherFee,
			mutation:       t09DeleteField(t, fee, "oldestBlock"),
			fieldHint:      "feeHistory",
			decode:         t09DecodeFee,
			typed:          t09TypedFeeHistory,
			schema:         t09FeeSchemaPaths,
			resolution:     t09Strict,
			protected:      feeProtected,
			outside:        []string{"vendor"},
			projector:      true,
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
		},
		{
			method:         methods.MethodGasPrice,
			variants:       t09Variants(t, json.RawMessage(`"0x3b9aca00"`)),
			other:          json.RawMessage(`"0x3b9aca01"`),
			mutation:       json.RawMessage(`"0x03b9aca00"`),
			fieldHint:      "hex quantity",
			decode:         t09DecodeBig,
			typed:          t09TypedGasPrice,
			resolution:     t09Median,
			protected:      []string{"$"},
			mutationExpect: t09MutationMedian,
			mutationReject: 1,
		},
		{
			method:         methods.MethodMaxPriorityFeePerGas,
			variants:       t09Variants(t, json.RawMessage(`"0x5f5e100"`)),
			other:          json.RawMessage(`"0x5f5e101"`),
			mutation:       json.RawMessage(`"0x05f5e100"`),
			fieldHint:      "hex quantity",
			decode:         t09DecodeBig,
			typed:          t09TypedMaxPriorityFee,
			resolution:     t09Median,
			protected:      []string{"$"},
			mutationExpect: t09MutationMedian,
			mutationReject: 1,
		},
		{
			method:         methods.MethodBlobBaseFee,
			variants:       t09Variants(t, json.RawMessage(`"0x1"`)),
			other:          json.RawMessage(`"0x2"`),
			mutation:       json.RawMessage(`"0x01"`),
			fieldHint:      "hex quantity",
			decode:         t09DecodeBig,
			typed:          t09TypedBlobBaseFee,
			resolution:     t09Median,
			protected:      []string{"$"},
			mutationExpect: t09MutationMedian,
			mutationReject: 1,
		},
		{
			method:         methods.MethodCreateAccessList,
			params:         []any{map[string]any{"to": t09Address}, fmt.Sprintf("0x%x", t09AnchorHeight)},
			variants:       t09Variants(t, access),
			other:          otherAccess,
			mutation:       t09DeleteField(t, access, "accessList"),
			fieldHint:      "accessList",
			decode:         t09DecodeAccess,
			typed:          t09TypedAccessList,
			schema:         t09AccessSchemaPaths,
			resolution:     t09Strict,
			protected:      accessProtected,
			outside:        []string{"vendor"},
			omitted:        []string{"vendor"},
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
			notes:          "no semantic projector is registered; vendor fields are a declared encoder omission",
		},
		{
			method:         methods.MethodPeerCount,
			variants:       []json.RawMessage{json.RawMessage(`"0x5"`), json.RawMessage(`"0x05"`), json.RawMessage(`"\u0030x5"`)},
			other:          json.RawMessage(`"0x6"`),
			mutation:       json.RawMessage(`"0xzz"`),
			fieldHint:      "hex quantity",
			decode:         t09DecodeQuantity,
			typed:          t09TypedPeerCount,
			resolution:     t09Local,
			protected:      []string{"$"},
			mutationExpect: t09MutationLocal,
		},
		{
			method:         methods.MethodSyncing,
			variants:       []json.RawMessage{json.RawMessage(`false`), json.RawMessage(` false `), json.RawMessage("false\n")},
			other:          json.RawMessage(`false`),
			mutationFault:  true,
			decode:         t09DecodeSyncing,
			typed:          t09TypedSyncing,
			schema:         t09SyncingSchemaPaths,
			resolution:     t09Local,
			protected:      []string{"currentBlock", "highestBlock", "startingBlock"},
			whole:          true,
			mutationExpect: t09MutationLocal,
			notes:          "T09 uses only the legal false state. The progress-object form is not synthesized (pipeline 5.1.1) and remains a capture gap; decision 0061 pins only its top-level shape, while nested field typing stays a typed-projection boundary",
		},
		{
			method:         methods.MethodNetVersion,
			variants:       []json.RawMessage{json.RawMessage(`"1"`), json.RawMessage(`"01"`), json.RawMessage(`"\u0031"`)},
			other:          json.RawMessage(`"2"`),
			mutation:       json.RawMessage(`"0x1"`),
			fieldHint:      "decimal string",
			decode:         t09DecodeDecimal,
			typed:          t09TypedNetVersion,
			resolution:     t09Strict,
			protected:      []string{"$"},
			mutationExpect: t09MutationStrict,
			mutationReject: 1,
		},
		{
			method:         methods.MethodListening,
			variants:       []json.RawMessage{json.RawMessage(`true`), json.RawMessage(`true`), json.RawMessage(`true`)},
			other:          json.RawMessage(`false`),
			mutationFault:  true,
			decode:         t09DecodeBool,
			typed:          t09TypedListening,
			resolution:     t09Local,
			protected:      []string{"$"},
			whole:          true,
			mutationExpect: t09MutationLocal,
			notes:          "upstream-local whole answer: no cross-source protected-field admission; typed boundary test covers wrong-typed fields",
		},
	}
}

// TestVerificationFieldLifecycleCoverage keeps the T09.2 table and the registered
// method inventory in lockstep in both directions. A new registered method or
// a stale row fails with the method name.
func TestVerificationFieldLifecycleCoverage(t *testing.T) {
	rows := t09FieldRows(t)
	// BlockNumber projects a validated reference; its response spelling and
	// header mutation coverage live in TestVerificationMethodScenarioBlockNumber.
	seen := map[string]bool{methods.MethodBlockNumber: true}
	assertSchemaFieldsDeclared(t, t09FieldRow{method: methods.MethodBlockNumber, protected: []string{"$"}})
	for _, row := range rows {
		if seen[row.method] {
			t.Fatalf("%s: duplicate field-lifecycle row", row.method)
		}
		seen[row.method] = true
		if len(row.variants) < 3 {
			t.Fatalf("%s: %d representation variants, want at least 3", row.method, len(row.variants))
		}
		if row.mutation == nil && !row.mutationFault {
			t.Fatalf("%s: no protected-field mutation", row.method)
		}
		if row.decode == nil {
			t.Fatalf("%s: no typed decoder", row.method)
		}
		if !row.whole && len(row.protected) == 0 {
			t.Fatalf("%s: no protected field declaration", row.method)
		}
		if row.resolution != t09Strict && row.resolution != t09Median && row.resolution != t09Local {
			t.Fatalf("%s: unknown resolution %d", row.method, row.resolution)
		}
		assertSchemaFieldsDeclared(t, row)
		switch row.mutationExpect {
		case t09MutationStrict:
			if row.resolution != t09Strict {
				t.Fatalf("%s: strict mutation expectation on a non-strict method", row.method)
			}
		case t09MutationMedian:
			if row.resolution != t09Median {
				t.Fatalf("%s: median mutation expectation on a non-median method", row.method)
			}
		case t09MutationLocal:
			if row.resolution != t09Local {
				t.Fatalf("%s: local mutation expectation on a non-local method", row.method)
			}
		default:
			t.Fatalf("%s: unknown mutation expectation %d", row.method, row.mutationExpect)
		}
	}
	for _, name := range methods.RegisteredNames() {
		if !seen[name] {
			t.Fatalf("registered method %q has no T09.2 field-lifecycle row", name)
		}
		seen[name] = false
	}
	for name, present := range seen {
		if present {
			t.Fatalf("row %q names no registered method", name)
		}
	}
}

// assertSchemaFieldsDeclared compares the exact pinned execution-apis result
// path set with the row's declaration. Nested transaction, log, receipt, and
// fee paths are included, so adding one to the schema fails until the row names
// it. Each path is then classified by its nearest declared object, with
// schemaOmitted for nested fields the encoder drops.
func assertSchemaFieldsDeclared(t *testing.T, row t09FieldRow) {
	t.Helper()
	fields, err := fieldprojection.ExecutionAPIStandardFields(row.method)
	if err != nil {
		t.Fatalf("%s: schema fields: %v", row.method, err)
	}

	official := make(map[string]bool, len(fields))
	for _, field := range fields {
		official[field.Path] = true
	}
	if len(official) == 1 && official[""] {
		if len(row.protected) == 0 || row.protected[0] != "$" {
			t.Fatalf("%s: scalar schema lacks a $-root declaration", row.method)
		}
		return
	}

	declared := make(map[string]bool, len(row.schema))
	for _, path := range row.schema {
		declared[path] = true
	}
	for path := range official {
		if !declared[path] {
			t.Fatalf("%s: schema path %q has no exact lifecycle declaration", row.method, path)
		}
	}
	for path := range declared {
		if !official[path] {
			t.Fatalf("%s: declared schema path %q is not in the pinned schema", row.method, path)
		}
	}

	for path := range official {
		if path == "" {
			if !row.whole {
				t.Fatalf("%s: object-root schema path on a non-whole method", row.method)
			}
			continue
		}
		normalized := stripSchemaArrayPrefix(path)
		if normalized == "" || strings.Trim(normalized, "/*") == "" {
			continue
		}
		if containsString(row.schemaOmitted, normalized) {
			continue
		}
		top := topLevelField(normalized)
		if top == "" {
			t.Fatalf("%s: schema path %q has no field token", row.method, path)
		}
		if !containsString(row.protected, top) && !containsString(row.outside, top) && !containsString(row.omitted, top) {
			t.Fatalf("%s: schema path %q (root %q) has no lifecycle declaration", row.method, path, top)
		}
	}
}

// stripSchemaArrayPrefix removes leading array-element wrappers such as the
// /*/ in eth_getBlockReceipts and eth_getLogs results.
func stripSchemaArrayPrefix(path string) string {
	for strings.HasPrefix(path, "/*") {
		path = strings.TrimPrefix(path, "/*")
	}
	return path
}

func topLevelField(path string) string {
	for _, token := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if token == "" || token == "*" {
			continue
		}
		token = strings.ReplaceAll(token, "~1", "/")
		return strings.ReplaceAll(token, "~0", "~")
	}
	return ""
}

// TestVerificationFieldRepresentationStability places every spelling in every pool
// position. The canonical Value must not move, while the representative (or
// local Support) follows capture order. The same run checks that protected
// fields are present and declared outside fields are absent.
func TestVerificationFieldRepresentationStability(t *testing.T) {
	for _, row := range t09FieldRows(t) {
		t.Run(row.method, func(t *testing.T) {
			var canonical json.RawMessage
			for rotation := 0; rotation < len(row.variants); rotation++ {
				fleet := t09NewFleet(t, len(row.variants))
				payloads := make([]json.RawMessage, len(row.variants))
				for i := range payloads {
					payloads[i] = row.variants[(i+rotation)%len(row.variants)]
				}
				fleet.returnRaw(row.method, payloads)
				decision, err := callDecision(fleet.client.Call(fleet.context(t), row.method, row.params...))
				if err != nil {
					t.Fatalf("rotation %d: %v", rotation, err)
				}
				if canonical == nil {
					canonical = append(json.RawMessage(nil), decision.Value...)
				} else if !bytes.Equal(canonical, decision.Value) {
					t.Fatalf("rotation %d moved the canonical Value:\nfirst %s\nnow   %s", rotation, canonical, decision.Value)
				}
				switch row.resolution {
				case t09Strict:
					if decision.Status != rpc.Corroborated || len(decision.Support) != len(t09ObservedIndices(decision, fleet, t09AllIndices(len(row.variants)))) || len(decision.Reject) != 0 {
						t.Fatalf("rotation %d: strict decision = %+v", rotation, decision)
					}
					if len(decision.Support) < len(row.variants)/2+1 || decision.Representative != decision.Support[0] {
						t.Fatalf("rotation %d: invalid majority or representative: %+v", rotation, decision)
					}
				case t09Median:
					if decision.Status != rpc.Selected || len(decision.Support) != len(t09ObservedIndices(decision, fleet, t09AllIndices(len(row.variants)))) || len(decision.Reject) != 0 {
						t.Fatalf("rotation %d: median decision = %+v", rotation, decision)
					}
					if decision.Representative.Name != fleet.names[0] {
						t.Fatalf("rotation %d: median representative = %q, want %q", rotation, decision.Representative.Name, fleet.names[0])
					}
				case t09Local:
					if decision.Status != rpc.Selected || len(decision.Support) != 1 || len(decision.Reject) != 0 {
						t.Fatalf("rotation %d: local decision = %+v", rotation, decision)
					}
					if decision.Representative != (rpc.SourceRef{}) {
						t.Fatalf("rotation %d: local representative = %+v, want zero", rotation, decision.Representative)
					}
					if decision.Support[0].Name != fleet.names[0] {
						t.Fatalf("rotation %d: local support = %q, want %q", rotation, decision.Support[0].Name, fleet.names[0])
					}
				}
				if len(decision.Participants) != len(row.variants) {
					t.Fatalf("rotation %d: participants = %d, want fixed basis %d", rotation, len(decision.Participants), len(row.variants))
				}
				if decision.Prepared == nil {
					t.Fatalf("rotation %d: prepared request missing", rotation)
				}
				t09AssertConservation(t, row, payloads[0], decision)
				t09AssertTypedRoundTrip(t, row, payloads[0], decision.Value)
			}
		})
	}
}

// TestVerificationEvidenceDiagnosticsConservation requires all three live sources
// on a fixed four-member basis. Their identical core value corroborates, but
// differing vendor fields remain residuals without their own extension quorum.
func TestVerificationEvidenceDiagnosticsConservation(t *testing.T) {
	base := t09FeeHistory()
	outlier := t09SetField(t, base, "vendor", "other")
	fleet := t09NewFleet(t, 4)
	installFeePath(fleet.nodes)
	fleet.nodes[0].ReturnRaw(methods.MethodFeeHistory, base)
	fleet.nodes[1].ReturnRaw(methods.MethodFeeHistory, base)
	fleet.nodes[2].ReturnRaw(methods.MethodFeeHistory, base)
	fleet.nodes[3].ReturnRaw(methods.MethodFeeHistory, outlier)
	// Make the distinctive observation necessary to finish the majority.
	// s2 is unavailable; 0,1,3 are all required on the fixed four-member basis.
	fleet.nodes[2].Fail(methods.MethodFeeHistory, -32603, "unavailable")
	decision, err := callDecision(fleet.client.Call(fleet.context(t), methods.MethodFeeHistory,
		uint64(2), fmt.Sprintf("0x%x", t09AnchorHeight), []float64{50}))
	if err != nil {
		t.Fatal(err)
	}
	if decision.Status != rpc.Corroborated || len(decision.Support) != 3 {
		t.Fatalf("decision = %+v, want all three live sources supporting the core value", decision)
	}
	if decision.Diagnostics == nil {
		t.Fatal("diagnostics missing")
	}
	var residual *rpc.FieldObservation
	for i := range decision.Diagnostics.Residuals {
		if decision.Diagnostics.Residuals[i].Path == "/vendor" && string(decision.Diagnostics.Residuals[i].Value) == `"other"` {
			residual = &decision.Diagnostics.Residuals[i]
		}
	}
	if residual == nil || string(residual.Value) != `"other"` || len(residual.Sources) != 1 || residual.Sources[0].Name != fleet.names[3] {
		t.Fatalf("vendor residual = %+v", residual)
	}

	if decision.Extensions != nil && len(decision.Extensions.Fields) != 0 {
		t.Fatalf("two vendor observations gained a three-source extension majority: %+v", decision.Extensions)
	}

	if bytes.Contains(decision.Value, []byte("vendor")) {
		t.Fatalf("vendor entered Value: %s", decision.Value)
	}
}

// TestVerificationProtectedMutationFails mutates or deletes a protected field in one
// source of a four-member basis. The faulty source must not vote or shrink
// the denominator: two matching answers cannot reach Q = max(2, N/2+1) = 3.
func TestVerificationProtectedMutationFails(t *testing.T) {
	for _, row := range t09FieldRows(t) {
		t.Run(row.method, func(t *testing.T) {
			fleet := t09NewFleet(t, 4)
			if row.method == methods.MethodFeeHistory {
				installFeePath(fleet.nodes)
			}
			// Local stops at the first healthy source. A mutation after that
			// source could never be observed, so place it in the first slot;
			// the selected answer and the basis stay unchanged.
			faulty := 3
			if row.mutationExpect == t09MutationLocal {
				faulty = 0
			}
			healthy := []json.RawMessage{row.variants[0], row.variants[0], row.other}
			for i := 0; i < 4; i++ {
				switch {
				case i == faulty && row.mutationFault:
					continue
				case i == faulty:
					fleet.returnAt(row.method, i, row.mutation)
				case faulty == 3:
					fleet.returnAt(row.method, i, healthy[i])
				default:
					fleet.returnAt(row.method, i, healthy[i-1])
				}
			}
			if row.mutationFault {
				fleet.failProvider(row.method, faulty)
			}
			decision, err := callDecision(fleet.client.Call(fleet.context(t), row.method, row.params...))
			switch row.mutationExpect {
			case t09MutationStrict:
				wantErr := rpc.ErrConflict
				if row.mutationReject == 0 {
					wantErr = rpc.ErrInsufficientSupport
				}
				if !errors.Is(err, wantErr) || decision.Status != rpc.Unknown {
					t.Fatalf("mutation was accepted: status %v err %v", decision.Status, err)
				}
				if len(decision.Support) != 2 || len(decision.Reject) != row.mutationReject {
					t.Fatalf("membership = support %d reject %d, want 2/%d", len(decision.Support), len(decision.Reject), row.mutationReject)
				}
			case t09MutationMedian:
				if err != nil || decision.Status != rpc.Selected {
					t.Fatalf("median mutation = status %v err %v", decision.Status, err)
				}
				if len(decision.Support) != 2 || len(decision.Reject) != 1 {
					t.Fatalf("median membership = support %d reject %d, want 2/1", len(decision.Support), len(decision.Reject))
				}
			case t09MutationLocal:
				if err != nil || decision.Status != rpc.Selected {
					t.Fatalf("local mutation = status %v err %v", decision.Status, err)
				}
				if len(decision.Support) != 1 || len(decision.Reject) != 0 {
					t.Fatalf("local membership = support %d reject %d, want 1/0", len(decision.Support), len(decision.Reject))
				}
			}
			t09AssertSourceAbsent(t, row.method, fleet.names[faulty], decision.Support, decision.Reject)
			if len(decision.Faults) == 0 {
				t.Fatal("mutated source left no fault")
			}
			t09AssertFaultNames(t, row.method, row.fieldHint, decision.Faults)
			if row.mutationExpect == t09MutationLocal && row.mutationFault {
				found := false
				for _, fault := range decision.SourceFaults {
					if fault.Source.Name == fleet.names[faulty] {
						found = true
					}
				}
				if !found {
					t.Fatalf("local mutation source %q missing from SourceFaults: %+v", fleet.names[faulty], decision.SourceFaults)
				}
			}
			if len(decision.Value) != 0 {
				t09AssertDecodedValue(t, row.method, row.decode, row.variants[0], decision.Value)
			}
		})
	}
}

// TestVerificationEscapedHexAdmissionBoundary checks that equivalent JSON string
// escapes are transparent before the private geth payload bridge. All sources
// must remain valid votes; no representation-dependent fault may be hidden.
func TestVerificationEscapedHexAdmissionBoundary(t *testing.T) {
	chain := t09NewChain(t)
	block, hash := chain.block(t09AnchorHeight, 1_700_000_000, 21_000)
	tx := chain.txObject(true, hash, t09AnchorHeight, 0)
	for _, tc := range []struct {
		method string
		params []any
		legal  json.RawMessage
		field  string
	}{
		{methods.MethodGetBlockByHash, []any{hash, true}, block, "block"},
		{methods.MethodGetBlockByNumber, []any{fmt.Sprintf("0x%x", t09AnchorHeight), true}, block, "block"},
		{methods.MethodGetTransactionByHash, []any{chain.txHash}, tx, "transaction"},
	} {
		t.Run(tc.method, func(t *testing.T) {
			fleet := t09NewFleet(t, 3)
			escaped := t09EscapeFirstHex(t, tc.legal)
			if bytes.Equal(escaped, tc.legal) {
				t.Fatal("escaped variant did not change the wire bytes")
			}
			fleet.returnRaw(tc.method, []json.RawMessage{escaped, tc.legal, tc.legal})
			decision, err := callDecision(fleet.client.Call(fleet.context(t), tc.method, tc.params...))
			if err != nil {
				t.Fatalf("literal sources did not carry the quorum: %v", err)
			}
			wantSupport := t09ObservedCount(t, decision, 3)
			firstSupport := t09ObservedIndices(decision, fleet, []int{0, 1, 2})[0]
			if decision.Status != rpc.Corroborated || len(decision.Support) != wantSupport || len(decision.Reject) != 0 {
				t.Fatalf("decision = %+v, want %d supporting sources", decision, wantSupport)
			}
			if decision.Representative.Name != fleet.names[firstSupport] || decision.Support[0].Name != fleet.names[firstSupport] {
				t.Fatalf("representative/support = %q/%+v, want first admitted source %q", decision.Representative.Name, decision.Support, fleet.names[firstSupport])
			}
			if len(decision.Faults) != 0 {
				t.Fatalf("equivalent spelling faulted: %v", decision.Faults)
			}
			t09AssertDecodedValue(t, tc.method, t09FieldRowFor(t, tc.method).decode, tc.legal, decision.Value)
		})
	}
}

// JSON string compatibility must not repair a false hash declaration or
// bypass binding the signed transaction to the requested identity/context.
func TestVerificationTransactionEscapedHexBinding(t *testing.T) {
	chain := t09NewChain(t)
	_, hash := chain.block(t09AnchorHeight, 1_700_000_000, 21_000)
	tx := chain.txObject(true, hash, t09AnchorHeight, 0)
	wrongHash := "0x" + strings.Repeat("77", 32)
	for _, tc := range []struct {
		name, method string
		params       []any
		bad          json.RawMessage
	}{
		{"declared_hash", methods.MethodGetTransactionByHash, []any{chain.txHash}, t09SetField(t, tx, "hash", wrongHash)},
		{"requested_hash", methods.MethodGetTransactionByHash, []any{chain.txHash}, chain.tx2Object(true, hash, t09AnchorHeight, 0)},
		{"requested_block", methods.MethodGetTransactionByBlockHashAndIndex, []any{hash, "0x0"}, t09SetField(t, tx, "blockHash", wrongHash)},
		{"requested_index", methods.MethodGetTransactionByBlockHashAndIndex, []any{hash, "0x0"}, t09SetField(t, tx, "transactionIndex", "0x1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fleet := t09NewFleet(t, 2)
			fleet.nodes[0].ReturnRaw(tc.method, tx)
			fleet.nodes[1].ReturnRaw(tc.method, t09EscapeFirstHex(t, tc.bad))
			decision, err := callDecision(fleet.client.Call(fleet.context(t), tc.method, tc.params...))
			if !errors.Is(err, rpc.ErrInsufficientSupport) {
				t.Fatalf("invalid source gained vote: %v", err)
			}
			if decision.Status != rpc.Unknown || len(decision.Support) != 1 || len(decision.Reject) != 0 || len(decision.Faults) != 1 || len(decision.Participants) != 2 {
				t.Fatalf("escape bypassed transaction binding: %+v", decision)
			}
			t09AssertSourceAbsent(t, tc.method, fleet.names[1], decision.Support, decision.Reject)
		})
	}
}

// TestVerificationTypedRoundTrip compares typed(raw) with typed(canonical) through the
// production Client/adapter. The canonical value comes from the production
// EncodeCheck/EncodeCommit path, not from a test-side encoder, and each source
// is exercised alone so no cluster can hide a per-source encoding difference.
func TestVerificationTypedRoundTrip(t *testing.T) {
	for _, row := range t09FieldRows(t) {
		t.Run(row.method, func(t *testing.T) {
			for index, variant := range row.variants {
				fleet := t09NewFleet(t, 1)
				fleet.returnOne(row.method, variant)
				decision, err := callDecision(fleet.client.Call(fleet.context(t), row.method, row.params...))
				if err != nil {
					t.Fatalf("variant %d: %v", index, err)
				}
				t09AssertTypedRoundTrip(t, row, variant, decision.Value)
			}
		})
	}
}

// t09AssertTypedRoundTrip feeds raw and canonical bytes to the method's
// production typed probe in separate one-source fleets. The comparison is the
// public typed result, not a test-side lossless summary.
func t09AssertTypedRoundTrip(t *testing.T, row t09FieldRow, raw, canonical json.RawMessage) {
	t.Helper()
	if row.typed == nil {
		t.Fatalf("%s: no production typed probe", row.method)
	}
	rawFleet := t09NewFleet(t, 1)
	rawFleet.returnOne(row.method, raw)
	want, err := row.typed(t, rawFleet, row.params)
	if err != nil {
		t.Fatalf("typed(raw %s): %v", trimValue(raw), err)
	}
	canonicalFleet := t09NewFleet(t, 1)
	canonicalFleet.returnOne(row.method, canonical)
	got, err := row.typed(t, canonicalFleet, row.params)
	if err != nil {
		t.Fatalf("typed(canonical %s): %v", trimValue(canonical), err)
	}
	if got != want {
		t.Fatalf("typed(raw) = %q, typed(canonical) = %q", want, got)
	}
}

// t09AssertConservation traces every field of one observation to a declared
// destination: the protected Value, a declared encoder omission, or (for
// upstream-local whole answers) the selected value itself.
func t09AssertConservation(t *testing.T, row t09FieldRow, raw json.RawMessage, decision rpc.Decision) {
	t.Helper()
	if row.whole {
		t09AssertWholeCanonical(t, row.method, raw, decision.Value)
		return
	}
	if row.protected[0] == "$" {
		if len(decision.Value) == 0 {
			t.Fatal("scalar canonical Value is empty")
		}
		return
	}
	rawObject := t09FirstObject(t, raw)
	valueObject := t09FirstObject(t, decision.Value)
	for key := range rawObject {
		if !containsString(row.protected, key) && !containsString(row.outside, key) && !containsString(row.omitted, key) {
			t.Fatalf("field %q has no declared lifecycle destination", key)
		}
	}
	for key := range valueObject {
		if !containsString(row.protected, key) {
			t.Fatalf("Value contains undeclared field %q", key)
		}
	}
	for _, key := range row.protected {
		rawValue, present := rawObject[key]
		if !present {
			continue
		}
		_, inValue := valueObject[key]
		if bytes.Equal(bytes.TrimSpace(rawValue), []byte("null")) {
			if row.nullPreserved && !containsString(row.nullOmitted, key) {
				if !inValue || !bytes.Equal(bytes.TrimSpace(valueObject[key]), []byte("null")) {
					t.Fatalf("null field %q was not preserved by the canonical encoder", key)
				}
				continue
			}
			// The canonical projection drops JSON null: the field has no
			// value, so its absence from Value is the declared destination.
			if inValue {
				t.Fatalf("null field %q entered Value", key)
			}
			continue
		}
		if !inValue {
			t.Fatalf("protected field %q disappeared from Value", key)
		}
	}
	for _, key := range row.outside {
		if _, present := valueObject[key]; present {
			t.Fatalf("outside field %q entered Value", key)
		}
	}
	for _, key := range row.omitted {
		if _, present := valueObject[key]; present {
			t.Fatalf("encoder-omitted field %q entered Value", key)
		}
	}
	if row.projector {
		found := false
		for _, field := range decision.Extensions.Fields {
			if strings.HasSuffix(field.Path, "/vendor") || field.Path == "/vendor" {
				found = true
				if len(field.Sources) != len(decision.Support) {
					t.Fatalf("vendor extension sources = %d, want 3", len(field.Sources))
				}
			}
		}
		if !found {
			t.Fatalf("vendor field was not projected as an extension: %+v", decision.Extensions)
		}
	}
}

func t09FirstObject(t *testing.T, raw json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	var rows []json.RawMessage
	if err := json.Unmarshal(raw, &rows); err == nil {
		if len(rows) == 0 {
			return map[string]json.RawMessage{}
		}
		raw = rows[0]
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatalf("decode object %s: %v", raw, err)
	}
	return object
}

// TestVerificationCallRevertValueAndContext pins the T08 split: provider code and
// message are context in Decision.Revert, while Value carries only the
// accepted data projection. Reordering the captured sources must not move
// Value; it moves the context and representative.
func TestVerificationCallRevertValueAndContext(t *testing.T) {
	const data = `"0xdead"`
	payloads := []struct {
		code    int
		message string
		data    json.RawMessage
	}{
		{3, "execution reverted", json.RawMessage(data)},
		{-32000, "execution reverted: reverted", json.RawMessage(`"0xDEAD"`)},
		{3, "Reverted", json.RawMessage(`"\u0030xdead"`)},
	}
	params := []any{map[string]any{"to": t09Address}, fmt.Sprintf("0x%x", t09AnchorHeight)}
	var canonical json.RawMessage
	for rotation := 0; rotation < len(payloads); rotation++ {
		fleet := t09NewFleet(t, len(payloads))
		for i, node := range fleet.nodes {
			p := payloads[(i+rotation)%len(payloads)]
			node.FailWithData(methods.MethodCall, p.code, p.message, p.data, true)
		}
		decision, err := callDecision(fleet.client.Call(fleet.context(t), methods.MethodCall, params...))
		if err != nil {
			t.Fatalf("rotation %d: %v", rotation, err)
		}
		if decision.Status != rpc.Corroborated || decision.Revert == nil {
			t.Fatalf("rotation %d: decision = %+v", rotation, decision)
		}
		if canonical == nil {
			canonical = append(json.RawMessage(nil), decision.Value...)
		} else if !bytes.Equal(canonical, decision.Value) {
			t.Fatalf("rotation %d: Value moved: %s vs %s", rotation, canonical, decision.Value)
		}
		if string(decision.Value) != `{"data":"0xdead"}` {
			t.Fatalf("rotation %d: Value = %s, want only canonical data", rotation, decision.Value)
		}
		if bytes.Contains(decision.Value, []byte("code")) || bytes.Contains(decision.Value, []byte("message")) {
			t.Fatalf("rotation %d: provider context entered Value: %s", rotation, decision.Value)
		}
		first := t09ObservedIndices(decision, fleet, []int{0, 1, 2})[0]
		want := payloads[(rotation+first)%len(payloads)]
		if decision.Revert.Code != want.code || decision.Revert.Message != want.message {
			t.Fatalf("rotation %d: revert context = %+v, want %d/%q", rotation, decision.Revert, want.code, want.message)
		}
		if decision.Representative != decision.Support[0] {
			t.Fatalf("rotation %d: representative = %q, want %q", rotation, decision.Representative.Name, decision.Support[0].Name)
		}
		if len(decision.Dimensions) != 2 {
			t.Fatalf("rotation %d: dimensions = %+v", rotation, decision.Dimensions)
		}
		dataDimension := decision.Dimensions[1]
		if dataDimension.Name != "data" || !dataDimension.Returned || len(dataDimension.Support) != t09ObservedCount(t, decision, len(payloads)) {
			t.Fatalf("rotation %d: data dimension = %+v", rotation, dataDimension)
		}
	}
}

// TestVerificationCallRevertNonHexDataCanonical extends the Value invariant to
// non-hex revert data: key order, whitespace, and numeric spelling are
// comparison-only differences, so rotating them through the pool must not
// move the canonical data bytes.
func TestVerificationCallRevertNonHexDataCanonical(t *testing.T) {
	payloads := []json.RawMessage{
		json.RawMessage(`{"b":2,"a":1}`),
		json.RawMessage(`{ "a": 1, "b": 2 }`),
		json.RawMessage(`{"a":1.0,"b":2}`),
	}
	params := []any{map[string]any{"to": t09Address}, fmt.Sprintf("0x%x", t09AnchorHeight)}
	for rotation := range payloads {
		fleet := t09NewFleet(t, len(payloads))
		for i, node := range fleet.nodes {
			node.FailWithData(methods.MethodCall, 3, "execution reverted", payloads[(i+rotation)%len(payloads)], true)
		}
		decision, err := callDecision(fleet.client.Call(fleet.context(t), methods.MethodCall, params...))
		if err != nil {
			t.Fatalf("rotation %d: %v", rotation, err)
		}
		if decision.Status != rpc.Corroborated || string(decision.Value) != `{"data":{"a":1,"b":2}}` {
			t.Fatalf("rotation %d: decision = %+v, Value = %s", rotation, decision, decision.Value)
		}
		if decision.Dimensions[1].Returned != true || len(decision.Dimensions[1].Support) != t09ObservedCount(t, decision, len(payloads)) {
			t.Fatalf("rotation %d: data dimension = %+v", rotation, decision.Dimensions[1])
		}
	}
}

// TestVerificationCallRevertWithheldDataConservation covers the reductive deletion
// destination: a short data cluster is removed from Value, its bytes stay in
// Provenance, and the sources remain in the fixed denominator.
func TestVerificationCallRevertWithheldDataConservation(t *testing.T) {
	fleet := t09NewFleet(t, 4)
	fleet.nodes[0].FailWithData(methods.MethodCall, 3, "execution reverted", json.RawMessage(`"0xaaaa"`), true)
	fleet.nodes[1].FailWithData(methods.MethodCall, -32000, "execution reverted", json.RawMessage(`"0xAAAA"`), true)
	fleet.nodes[2].FailWithData(methods.MethodCall, 3, "execution reverted", json.RawMessage(`"0xbbbb"`), true)
	fleet.nodes[3].FailWithData(methods.MethodCall, -32000, "execution reverted", json.RawMessage(`"0xBBBB"`), true)
	params := []any{map[string]any{"to": t09Address}, fmt.Sprintf("0x%x", t09AnchorHeight)}
	decision, err := callDecision(fleet.client.Call(fleet.context(t), methods.MethodCall, params...))
	if err != nil {
		t.Fatal(err)
	}
	if decision.Status != rpc.Corroborated || decision.Revert == nil {
		t.Fatalf("decision = %+v", decision)
	}
	if len(decision.DeletedFields) != 1 || decision.DeletedFields[0] != "data" {
		t.Fatalf("deleted fields = %v, want [data]", decision.DeletedFields)
	}
	if bytes.Contains(decision.Value, []byte("aaaa")) || bytes.Contains(decision.Value, []byte("bbbb")) {
		t.Fatalf("withheld data stayed in Value: %s", decision.Value)
	}
	// Revert execution can reach Q before the fourth data observation. Only
	// explicit decision-complete slots may be absent; the largest observed
	// concrete cluster still has fewer than Q members and must be withheld.
	observed := t09ObservedCount(t, decision, 4)
	support := t09ObservedIndices(decision, fleet, []int{0, 1})
	reject := t09ObservedIndices(decision, fleet, []int{2, 3})
	if len(reject) > len(support) {
		support, reject = reject, support
	}
	if len(support)+len(reject) != observed || len(support) != 2 || decision.Adjudication.Basis != 4 || decision.Adjudication.Required != 3 {
		t.Fatalf("withheld data lost fixed quorum: %+v", decision)
	}
	dataDimension := decision.Dimensions[1]
	if dataDimension.Returned || len(dataDimension.Abstain) != 0 {
		t.Fatalf("data dimension = %+v", dataDimension)
	}
	t09AssertSourceRefs(t, "withheld data", "support", dataDimension.Support, fleet, support)
	t09AssertSourceRefs(t, "withheld data", "reject", dataDimension.Reject, fleet, reject)
	if decision.Representative.Name != fleet.names[support[0]] {
		t.Fatalf("representative = %q, want %q", decision.Representative.Name, fleet.names[support[0]])
	}
	var provenance struct {
		Withheld []struct{ Source, Data string } `json:"withheld_revert_data"`
	}
	if err := json.Unmarshal(decision.Provenance, &provenance); err != nil {
		t.Fatal(err)
	}
	wantData := []string{"0xaaaa", "0xAAAA", "0xbbbb", "0xBBBB"}[support[0]]
	if len(provenance.Withheld) != 1 || provenance.Withheld[0].Source != decision.Representative.ID || provenance.Withheld[0].Data != wantData {
		t.Fatalf("Provenance must preserve only the representative's original bytes: %s", decision.Provenance)
	}
}

// TestVerificationCallRevertAbstainConservation separates missing, JSON null, empty
// bytes, and concrete data. Missing/null abstain and stay out of data Reject;
// the concrete split cannot reach Q, so data is withheld.
func TestVerificationCallRevertAbstainConservation(t *testing.T) {
	// A four-vote quorum requires all four revert answers.
	fleet := t09NewFleet(t, 6)
	fleet.nodes[0].FailWithData(methods.MethodCall, 3, "execution reverted", nil, false)
	fleet.nodes[1].FailWithData(methods.MethodCall, 3, "execution reverted", json.RawMessage(`null`), true)
	fleet.nodes[2].FailWithData(methods.MethodCall, 3, "execution reverted", json.RawMessage(`"0x"`), true)
	fleet.nodes[3].FailWithData(methods.MethodCall, 3, "execution reverted", json.RawMessage(`"0xdead"`), true)
	fleet.nodes[4].Return(methods.MethodCall, "0x01")
	fleet.nodes[5].Return(methods.MethodCall, "0x01")
	params := []any{map[string]any{"to": t09Address}, fmt.Sprintf("0x%x", t09AnchorHeight)}
	decision, err := callDecision(fleet.client.Call(fleet.context(t), methods.MethodCall, params...))
	if err != nil {
		t.Fatal(err)
	}
	if decision.Status != rpc.Corroborated || decision.Adjudication.Required != 4 || len(decision.Dimensions) != 2 {
		t.Fatalf("expected a four-vote revert with two dimensions, got %+v", decision)
	}
	dataDimension := decision.Dimensions[1]
	if len(dataDimension.Support) != 1 || len(dataDimension.Reject) != 1 || len(dataDimension.Abstain) != 2 || dataDimension.Returned {
		t.Fatalf("data dimension = %+v", dataDimension)
	}
	if dataDimension.Support[0].Name != fleet.names[2] || dataDimension.Reject[0].Name != fleet.names[3] {
		t.Fatalf("data support = %+v, reject = %+v", dataDimension.Support, dataDimension.Reject)
	}
	for _, source := range dataDimension.Abstain {
		if source.Name != fleet.names[0] && source.Name != fleet.names[1] {
			t.Fatalf("unexpected abstainer %q", source.Name)
		}
	}
	if len(decision.DeletedFields) != 1 || decision.DeletedFields[0] != "data" {
		t.Fatalf("deleted fields = %v", decision.DeletedFields)
	}
}

// TestVerificationLocalWholeAnswerShapeBoundary records the method-specific limit of
// the mutation invariant for upstream-local whole answers. T09 exercises only
// the top-level shapes each method declares (boolean for net_listening, false
// for eth_syncing); an illegal top-level shape is a policy fault and the typed
// path reports the same no-valid-response boundary. The syncing progress
// object is deliberately not synthesized here; pipeline 5.1.1 keeps that state
// a capture gap.
func TestVerificationLocalWholeAnswerShapeBoundary(t *testing.T) {
	t.Run(methods.MethodListening, func(t *testing.T) {
		fleet := t09NewFleet(t, 1)
		fleet.returnOne(methods.MethodListening, json.RawMessage(`"yes"`))
		decision, err := callDecision(fleet.client.Call(fleet.context(t), methods.MethodListening))
		if !errors.Is(err, rpc.ErrNoValidResponse) || decision.Status != rpc.Unknown || len(decision.Value) != 0 {
			t.Fatalf("non-boolean listening = status %v value %s err %v", decision.Status, decision.Value, err)
		}
		if _, err := fleet.client.Call(fleet.context(t), methods.MethodListening); !errors.Is(err, rpc.ErrNoValidResponse) {
			t.Fatalf("call boundary error = %v, want no valid response", err)
		}
	})
	t.Run(methods.MethodSyncing, func(t *testing.T) {
		fleet := t09NewFleet(t, 1)
		fleet.returnOne(methods.MethodSyncing, json.RawMessage(`true`))
		decision, err := callDecision(fleet.client.Call(fleet.context(t), methods.MethodSyncing))
		if !errors.Is(err, rpc.ErrNoValidResponse) || decision.Status != rpc.Unknown || len(decision.Value) != 0 {
			t.Fatalf("true syncing = status %v value %s err %v", decision.Status, decision.Value, err)
		}
		if _, _, err := fleet.client.SyncProgress(fleet.context(t)); !errors.Is(err, rpc.ErrNoValidResponse) {
			t.Fatalf("typed boundary error = %v, want no valid response", err)
		}
	})
}

func t09FieldRowFor(t *testing.T, method string) t09FieldRow {
	t.Helper()
	for _, row := range t09FieldRows(t) {
		if row.method == method {
			return row
		}
	}
	t.Fatalf("%s: no field-lifecycle row", method)
	return t09FieldRow{}
}

func t09SourceNames(refs []rpc.SourceRef) []string {
	out := make([]string, len(refs))
	for i, ref := range refs {
		out[i] = ref.Name
	}
	return out
}

// TestVerificationUpperPrefixSpelling covers the `0X` form where the method contract
// accepts it. Both eth_chainId and eth_getBalance use NormalizeWireQuantity,
// whose prefix comparison is case-insensitive; the canonical Value must still
// be the lowercase 0x form. Methods whose wire grammar requires the literal
// "0x" prefix are deliberately not extended here.
func TestVerificationUpperPrefixSpelling(t *testing.T) {
	for _, tc := range []struct {
		method string
		params []any
		raw    string
		want   string
	}{
		{methods.MethodChainID, nil, `"0X1"`, `"0x1"`},
		{methods.MethodGetBalance, []any{t09Address, "0x10"}, `"0X64"`, `"0x64"`},
	} {
		t.Run(tc.method, func(t *testing.T) {
			fleet := t09NewFleet(t, 3)
			fleet.returnOne(tc.method, json.RawMessage(tc.raw))
			decision, err := callDecision(fleet.client.Call(fleet.context(t), tc.method, tc.params...))
			if err != nil {
				t.Fatal(err)
			}
			if decision.Status != rpc.Corroborated || string(decision.Value) != tc.want {
				t.Fatalf("decision = %+v, Value = %s, want %s", decision, decision.Value, tc.want)
			}
		})
	}
}
