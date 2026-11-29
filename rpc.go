package ethguard

import (
	"context"
	"encoding/json"
	"math/big"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client"
)

// AnchorBlockHash returns a newly established corroborated block reference
// behind moving-tag reads through the library-owned anchor strategy.
func (c *Client) AnchorBlockHash(ctx context.Context) (string, CallResult, error) {
	value, result, err := c.impl.AnchorBlockHash(ctx)
	return value, CallResult(result), err
}

// AnchorBlockHashForTag establishes a fixed-majority reference for the
// requested moving tag without changing its finality semantics. The returned
// evidence is provider-backed agreement, not independent consensus proof.
func (c *Client) AnchorBlockHashForTag(ctx context.Context, tag string) (string, CallResult, error) {
	value, result, err := c.impl.AnchorBlockHashForTag(ctx, tag)
	return value, CallResult(result), err
}

// AnchorBlockHeight returns the height of the currently corroborated block
// reference. It rides the same establishment as AnchorBlockHash — the
// response carries number and hash together, so no extra fan-out is
// needed.
func (c *Client) AnchorBlockHeight(ctx context.Context) (uint64, CallResult, error) {
	value, result, err := c.impl.AnchorBlockHeight(ctx)
	return value, CallResult(result), err
}

// BlockByHash returns the corroborated block with the given hash.
func (c *Client) BlockByHash(ctx context.Context, hash ethapi.Hash) (*ethapi.Block, CallResult, error) {
	value, result, err := c.impl.BlockByHash(ctx, hash)
	return value, CallResult(result), err
}

// BlockByNumber returns the corroborated block at number. Nil requests the
// latest common reference. Negative values preserve the geth tag conventions.
func (c *Client) BlockByNumber(ctx context.Context, number *big.Int) (*ethapi.Block, CallResult, error) {
	value, result, err := c.impl.BlockByNumber(ctx, number)
	return value, CallResult(result), err
}

// HeaderByHash requests only the header of the corroborated block.
func (c *Client) HeaderByHash(ctx context.Context, hash ethapi.Hash) (*ethapi.Header, CallResult, error) {
	value, result, err := c.impl.HeaderByHash(ctx, hash)
	return value, CallResult(result), err
}

// HeaderByNumber follows the same reference rules as BlockByNumber while
// requesting only the header.
func (c *Client) HeaderByNumber(ctx context.Context, number *big.Int) (*ethapi.Header, CallResult, error) {
	value, result, err := c.impl.HeaderByNumber(ctx, number)
	return value, CallResult(result), err
}

// BlockNumber reports the height of the latest complete header accepted by
// the fixed source rule. The same method plan serves typed and raw callers.
func (c *Client) BlockNumber(ctx context.Context) (uint64, CallResult, error) {
	value, result, err := c.impl.BlockNumber(ctx)
	return value, CallResult(result), err
}

// ChainID returns the fleet-corroborated chain ID.
func (c *Client) ChainID(ctx context.Context) (*big.Int, CallResult, error) {
	value, result, err := c.impl.ChainID(ctx)
	return value, CallResult(result), err
}

// NetworkID returns the corroborated legacy chain identity (net_version
// spells in decimal what eth_chainId spells in hex).
func (c *Client) NetworkID(ctx context.Context) (*big.Int, CallResult, error) {
	value, result, err := c.impl.NetworkID(ctx)
	return value, CallResult(result), err
}

// BalanceAt returns the corroborated balance of account at blockNumber; nil
// means the currently corroborated reference behind "latest".
func (c *Client) BalanceAt(ctx context.Context, account ethapi.Address, blockNumber *big.Int) (*big.Int, CallResult, error) {
	value, result, err := c.impl.BalanceAt(ctx, account, blockNumber)
	return value, CallResult(result), err
}

// BalanceAtHash returns the corroborated balance of account in the state at
// blockHash. The hash pin is sent as EIP-1898 with requireCanonical=false,
// matching go-ethereum's BalanceAtHash contract.
func (c *Client) BalanceAtHash(ctx context.Context, account ethapi.Address, blockHash ethapi.Hash) (*big.Int, CallResult, error) {
	value, result, err := c.impl.BalanceAtHash(ctx, account, blockHash)
	return value, CallResult(result), err
}

func (c *Client) PendingBalanceAt(ctx context.Context, account ethapi.Address) (*big.Int, CallResult, error) {
	value, result, err := c.impl.PendingBalanceAt(ctx, account)
	return value, CallResult(result), err
}

// NonceAt returns the corroborated account nonce of account at blockNumber;
// nil pins the moving tag to the currently corroborated reference.
func (c *Client) NonceAt(ctx context.Context, account ethapi.Address, blockNumber *big.Int) (uint64, CallResult, error) {
	value, result, err := c.impl.NonceAt(ctx, account, blockNumber)
	return value, CallResult(result), err
}

// NonceAtHash returns the corroborated account nonce in the state at
// blockHash. The hash pin is sent as EIP-1898 with requireCanonical=false.
func (c *Client) NonceAtHash(ctx context.Context, account ethapi.Address, blockHash ethapi.Hash) (uint64, CallResult, error) {
	value, result, err := c.impl.NonceAtHash(ctx, account, blockHash)
	return value, CallResult(result), err
}

func (c *Client) PendingNonceAt(ctx context.Context, account ethapi.Address) (uint64, CallResult, error) {
	value, result, err := c.impl.PendingNonceAt(ctx, account)
	return value, CallResult(result), err
}

// StorageAt returns the corroborated value of key in account's storage at
// blockNumber; nil pins the moving tag to the currently corroborated reference.
func (c *Client) StorageAt(ctx context.Context, account ethapi.Address, key ethapi.Hash, blockNumber *big.Int) ([]byte, CallResult, error) {
	value, result, err := c.impl.StorageAt(ctx, account, key, blockNumber)
	return value, CallResult(result), err
}

// StorageAtHash returns the corroborated value of key in account's storage
// at blockHash. The hash pin is sent as EIP-1898 with
// requireCanonical=false.
func (c *Client) StorageAtHash(ctx context.Context, account ethapi.Address, key ethapi.Hash, blockHash ethapi.Hash) ([]byte, CallResult, error) {
	value, result, err := c.impl.StorageAtHash(ctx, account, key, blockHash)
	return value, CallResult(result), err
}

func (c *Client) PendingStorageAt(ctx context.Context, account ethapi.Address, key ethapi.Hash) ([]byte, CallResult, error) {
	value, result, err := c.impl.PendingStorageAt(ctx, account, key)
	return value, CallResult(result), err
}

// CodeAt returns the corroborated contract code of account at blockNumber; nil
// pins the moving tag to the currently corroborated reference. An externally
// owned account answers empty code, not an error.
func (c *Client) CodeAt(ctx context.Context, account ethapi.Address, blockNumber *big.Int) ([]byte, CallResult, error) {
	value, result, err := c.impl.CodeAt(ctx, account, blockNumber)
	return value, CallResult(result), err
}

// CodeAtHash returns the corroborated contract code of account at blockHash.
// The hash pin is sent as EIP-1898 with requireCanonical=false.
func (c *Client) CodeAtHash(ctx context.Context, account ethapi.Address, blockHash ethapi.Hash) ([]byte, CallResult, error) {
	value, result, err := c.impl.CodeAtHash(ctx, account, blockHash)
	return value, CallResult(result), err
}

func (c *Client) PendingCodeAt(ctx context.Context, account ethapi.Address) ([]byte, CallResult, error) {
	value, result, err := c.impl.PendingCodeAt(ctx, account)
	return value, CallResult(result), err
}

// PeerCount returns one healthy source's count of its own peers — an
// upstream-local result, selected not compared.
func (c *Client) PeerCount(ctx context.Context) (uint64, CallResult, error) {
	value, result, err := c.impl.PeerCount(ctx)
	return value, CallResult(result), err
}

// SyncProgress reports the consulted source's sync state; nil means it
// considers itself fully synced.
func (c *Client) SyncProgress(ctx context.Context) (*ethapi.SyncProgress, CallResult, error) {
	value, result, err := c.impl.SyncProgress(ctx)
	return value, CallResult(result), err
}

// TransactionByHash returns the fleet-corroborated transaction for the hash and
// whether the fleet saw it as still pending; ethereum.NotFound when the
// fleet corroborates no such transaction exists. Pending transactions are
// ordinary corroborated objects here: while they stay pending, honest sources
// hold identical payloads.
func (c *Client) TransactionByHash(ctx context.Context, hash ethapi.Hash) (*ethapi.Transaction, bool, CallResult, error) {
	value, pending, result, err := c.impl.TransactionByHash(ctx, hash)
	return value, pending, CallResult(result), err
}

// TransactionCount returns the fleet-corroborated transaction count for an
// immutable block hash. A corroborated JSON null maps to ethereum.NotFound.
func (c *Client) TransactionCount(ctx context.Context, blockHash ethapi.Hash) (uint, CallResult, error) {
	value, result, err := c.impl.TransactionCount(ctx, blockHash)
	return value, CallResult(result), err
}

// TransactionInBlock returns the transaction at an index in an immutable
// block, or ethereum.NotFound when the block/index has no transaction.
func (c *Client) TransactionInBlock(ctx context.Context, blockHash ethapi.Hash, index uint) (*ethapi.Transaction, CallResult, error) {
	value, result, err := c.impl.TransactionInBlock(ctx, blockHash, index)
	return value, CallResult(result), err
}

// TransactionSender returns the sender reported for the transaction at the
// requested immutable block/index. It deliberately performs a fresh RPC read
// and never relies on hidden sender state attached to the transaction value;
// the returned address is the RPC-declared sender at this decision's trust
// level, not a recovered or inclusion-proven identity.
func (c *Client) TransactionSender(ctx context.Context, tx *ethapi.Transaction, blockHash ethapi.Hash, index uint) (ethapi.Address, CallResult, error) {
	value, result, err := c.impl.TransactionSender(ctx, tx, blockHash, index)
	return value, CallResult(result), err
}

// PendingTransactionCount returns a node-local observation of the pending
// transaction count. Pending mempools are not a network-wide consensus value.
func (c *Client) PendingTransactionCount(ctx context.Context) (uint, CallResult, error) {
	value, result, err := c.impl.PendingTransactionCount(ctx)
	return value, CallResult(result), err
}

// TransactionReceipt returns the corroborated receipt for the requested
// transaction, or ethereum.NotFound for a corroborated absence.
func (c *Client) TransactionReceipt(ctx context.Context, hash ethapi.Hash) (*ethapi.Receipt, CallResult, error) {
	value, result, err := c.impl.TransactionReceipt(ctx, hash)
	return value, CallResult(result), err
}

// BlockReceipts returns the corroborated receipt list for a hash, height, or
// moving tag. The read plan binds every receipt to the requested block.
func (c *Client) BlockReceipts(ctx context.Context, blockRef ethapi.BlockReference) ([]ethapi.Receipt, CallResult, error) {
	value, result, err := c.impl.BlockReceipts(ctx, blockRef)
	return value, CallResult(result), err
}

// FilterLogs returns the fleet-corroborated logs matching q. Range filters are
// pinned to the corroborated reference exactly like any other anchored read —
// the policy rewrites moving tags and defaults missing bounds inside the
// filter object; a blockHash query addresses immutable content directly.
func (c *Client) FilterLogs(ctx context.Context, q ethapi.FilterQuery) ([]ethapi.Log, CallResult, error) {
	value, result, err := c.impl.FilterLogs(ctx, q)
	return value, CallResult(result), err
}

// CallContract returns the fleet-corroborated result of executing msg at
// blockNumber; nil pins the moving tag to the currently corroborated reference.
// A fleet-corroborated revert is an observation, not a pipeline failure: it is
// returned as a *RevertError carrying the revert context, while the
// corroboration claim stays on the decision evidence.
func (c *Client) CallContract(ctx context.Context, msg ethapi.CallMsg, blockNumber *big.Int) ([]byte, CallResult, error) {
	value, result, err := c.impl.CallContract(ctx, msg, blockNumber)
	return value, CallResult(result), err
}

func (c *Client) CallContractAtHash(ctx context.Context, msg ethapi.CallMsg, blockHash ethapi.Hash) ([]byte, CallResult, error) {
	value, result, err := c.impl.CallContractAtHash(ctx, msg, blockHash)
	return value, CallResult(result), err
}

func (c *Client) PendingCallContract(ctx context.Context, msg ethapi.CallMsg) ([]byte, CallResult, error) {
	value, result, err := c.impl.PendingCallContract(ctx, msg)
	return value, CallResult(result), err
}

// EstimateGas returns the fleet's lower-median gas estimate for msg at the
// currently corroborated reference — a variable result, Selected at best, never
// claimed corroborated. A fleet that unanimously fails estimation fails as
// no-valid-response; the revert is never laundered into a number.
func (c *Client) EstimateGas(ctx context.Context, msg ethapi.CallMsg) (uint64, CallResult, error) {
	value, result, err := c.impl.EstimateGas(ctx, msg)
	return value, CallResult(result), err
}

func (c *Client) EstimateGasAtBlock(ctx context.Context, msg ethapi.CallMsg, blockNumber *big.Int) (uint64, CallResult, error) {
	value, result, err := c.impl.EstimateGasAtBlock(ctx, msg, blockNumber)
	return value, CallResult(result), err
}

func (c *Client) EstimateGasAtBlockHash(ctx context.Context, msg ethapi.CallMsg, blockHash ethapi.Hash) (uint64, CallResult, error) {
	value, result, err := c.impl.EstimateGasAtBlockHash(ctx, msg, blockHash)
	return value, CallResult(result), err
}

// SuggestGasTipCap returns the fleet's lower-median priority-fee estimate —
// a variable result resolved by robust selection, never claimed corroborated.
func (c *Client) SuggestGasTipCap(ctx context.Context) (*big.Int, CallResult, error) {
	value, result, err := c.impl.SuggestGasTipCap(ctx)
	return value, CallResult(result), err
}

// SuggestGasPrice returns the fleet's lower-median gas price — a variable
// result resolved by robust selection, never claimed corroborated.
func (c *Client) SuggestGasPrice(ctx context.Context) (*big.Int, CallResult, error) {
	value, result, err := c.impl.SuggestGasPrice(ctx)
	return value, CallResult(result), err
}

// FeeHistory returns the fleet-corroborated fee history ending at the
// corroborated reference: lastBlock nil pins the moving "latest" tag, an
// explicit number passes through. The range is chain-determined once
// lastBlock is pinned, so the decision is Corroborated when sources agree;
// cross-client percentile rounding of Reward is the known liveness gate and
// fails closed as conflict until the soak measures it.
func (c *Client) FeeHistory(ctx context.Context, blockCount uint64, lastBlock *big.Int, rewardPercentiles []float64) (*ethapi.FeeHistoryResult, CallResult, error) {
	value, result, err := c.impl.FeeHistory(ctx, blockCount, lastBlock, rewardPercentiles)
	return value, CallResult(result), err
}

// BlobBaseFee returns the fleet's lower-median blob base fee (EIP-4844) — a
// variable result, so the decision is Selected at best, with outliers kept as
// evidence.
func (c *Client) BlobBaseFee(ctx context.Context) (*big.Int, CallResult, error) {
	value, result, err := c.impl.BlobBaseFee(ctx)
	return value, CallResult(result), err
}

// CreateAccessList creates an EIP-2930 access list for a transaction at the
// corroborated reference block or an explicitly provided block argument.
// This EthGuard typed extension returns the access list alongside its decision
// evidence in CallResult.
func (c *Client) CreateAccessList(ctx context.Context, msg any, blockNrOrHash ...any) (*ethapi.AccessListResult, CallResult, error) {
	value, result, err := c.impl.CreateAccessList(ctx, msg, blockNrOrHash...)
	return value, CallResult(result), err
}

// SimulateV1 executes a generated simulation request through the native method plan.
// nil base means latest. Inner failed calls are ordinary simulation results;
// synthetic block/log identities are not claims of real-chain inclusion.
func (c *Client) SimulateV1(ctx context.Context, payload ethapi.SimulateV1Request, base *ethapi.SimulateBlockReference) ([]ethapi.SimulateBlock, CallResult, error) {
	value, result, err := c.impl.SimulateV1(ctx, payload, base)
	return value, CallResult(result), err
}

// SendRawTransaction broadcasts signed transaction bytes to the full voting
// basis and adjudicates the outcome as relative trust (decision-map #4, the
// write-path prototype). The completion result carries WriteDecision — the
// CallResult.Err and the trailing error are the same conclusion.
//
// Semantics:
//
//   - The request rides pool.Broadcast: every requestable source is contacted
//     in one wave, with no tip-freshness gate and no first-success
//     short-circuit. The same raw bytes re-sent are idempotent, so this is
//     safe to retry at the caller level too.
//   - The voting basis is captured before any request (decision 0025): the
//     membership snapshot, the corroboration mode, and the support floor.
//     Forwarded mode tries one member at a time and reports a matching
//     WriteAccepted with Required=1 without claiming corroboration.
//   - A quorum-reaching hash cluster is WriteAccepted; minority dissent and
//     rejections are evidence, not failure. Rejection bodies never join the
//     hash cluster, even when their text suggests the transaction is already
//     in that source's pool; callers that need idempotent-retry semantics
//     should re-read via TransactionReceipt on the winning hash.
//     ReasonRejected describes answering sources only; an unavailable source
//     may already have received the transaction. Neither a rejection nor a
//     transport fault proves non-submission or transaction invalidity.
//   - Adjudication distinguishes conflicting candidates, insufficient support,
//     protocol rejection and a winning hash that differs from SubmittedHash.
//     Returned errors preserve the corresponding errors.Is classifications.
//
// Receipt waiting is deliberately separate: follow up with TransactionReceipt
// on the winning hash once the caller's confirmation policy decides the
// window.
func (c *Client) SendRawTransaction(ctx context.Context, rawTx []byte) (CallResult, error) {
	result, err := c.impl.SendRawTransaction(ctx, rawTx)
	return CallResult(result), err
}

// SendTransaction mirrors go-ethereum's ethclient.SendTransaction: encode the
// signed transaction once through the BinaryTransaction contract (any value
// with MarshalBinary — *types.Transaction still qualifies), snapshot the
// bytes, and broadcast them. Encoding or local payload failures are local
// ErrInvalidRequest rejections; acceptance stays a propagation outcome, not a
// mining or executability claim.
func (c *Client) SendTransaction(ctx context.Context, tx BinaryTransaction) (CallResult, error) {
	result, err := c.impl.SendTransaction(ctx, tx)
	return CallResult(result), err
}

// SendTransactionSync broadcasts a signed transaction and waits for its
// receipt, preserving the normal write decision and lifecycle semantics. The
// input is the BinaryTransaction contract: the transaction is encoded once,
// snapshotted, and every later validation consumes the same bytes.
func (c *Client) SendTransactionSync(ctx context.Context, tx BinaryTransaction, timeout *time.Duration) (*ethapi.Receipt, CallResult, error) {
	value, result, err := c.impl.SendTransactionSync(ctx, tx, timeout)
	return value, CallResult(result), err
}

// SendRawTransactionSync broadcasts raw signed bytes and waits for the
// corresponding receipt.
func (c *Client) SendRawTransactionSync(ctx context.Context, rawTx []byte, timeout *time.Duration) (*ethapi.Receipt, CallResult, error) {
	value, result, err := c.impl.SendRawTransactionSync(ctx, rawTx, timeout)
	return value, CallResult(result), err
}

// Call is the generic decision entry for declared executable reads. The
// allow-list is the existing catalog / read-plan registry — the single
// source of truth the typed methods drive — and the route check completes
// before any network contact: write methods (with a pointer to
// SendRawTransaction for eth_sendRawTransaction), unregistered, unimplemented,
// and subscription methods fail locally with ErrInvalidRequest. A declared
// read whose plan failed to compile is absent from the registry and fails
// closed the same way; the pool's Forward stays an internal execution
// capability, not a public bypass for unknown methods.
//
// A registered read keeps its own method contract through Call: selection,
// pending-local, and explicit single-source Forwarded semantics are the
// method's, and Call never upgrades them. The success JSON rides
// result.Decision.Value — Call adds no second business-value return — and
// CallResult.Err equals the trailing error. Call is not the typed safety
// entry: it applies no typed object decoding and makes no corroboration
// demand beyond the method's own contract.
func (c *Client) Call(ctx context.Context, method string, params ...any) (CallResult, error) {
	result, err := c.impl.Call(ctx, method, params...)
	return CallResult(result), err
}

// DecodeBlock delegates the public root decoding entry point to the shared
// production typed projection module.
func DecodeBlock(raw json.RawMessage) (*ethapi.Block, error) {
	return client.DecodeBlock(raw)
}

// DecodeBlockHeaderOnly delegates the header projection of a fullTx=false
// block response to internal/typed; the public value is the official
// generated Header.
func DecodeBlockHeaderOnly(raw json.RawMessage) (*ethapi.Header, error) {
	return client.DecodeBlockHeaderOnly(raw)
}

// DecodeReceipt delegates receipt projection to internal/typed.
func DecodeReceipt(raw json.RawMessage) (*ethapi.Receipt, error) {
	return client.DecodeReceipt(raw)
}

// DecodeReceipts delegates receipt-list projection to internal/typed.
func DecodeReceipts(raw json.RawMessage) ([]ethapi.Receipt, error) {
	return client.DecodeReceipts(raw)
}

// DecodeTransaction delegates transaction projection to internal/typed.
func DecodeTransaction(raw json.RawMessage) (*ethapi.Transaction, bool, error) {
	return client.DecodeTransaction(raw)
}
