package methods

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strings"

	objectheader "github.com/codermaybe/ethguard/internal/ethobject/header"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// walkReference visits one immutable parent path in descending height order.
// Each object is checked against its child commitment before it is consumed;
// the working header set is constant-size even for a long range.
func walkReference(ctx context.Context, ref *rpc.ReferenceEvidence, low uint64, call rpc.AdmissionCaller, visit func(uint64, string, *big.Int, uint64, uint64) error) error {
	if ref == nil || call == nil {
		return fmt.Errorf("%w: missing reference path", rpc.ErrReferenceRequired)
	}
	if low > ref.Height {
		return fmt.Errorf("%w: range starts after selected reference", rpc.ErrInvalidRequest)
	}
	hash := ref.Hash
	for height := ref.Height; ; height-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := call(ctx, "eth_getBlockByHash", []any{hash, false})
		if err != nil {
			return err
		}
		head, err := objectheader.Decode(raw)
		if err != nil {
			return fmt.Errorf("%w: path header: %v", rpc.ErrMalformedResponse, err)
		}
		if !head.Number.IsUint64() || head.Number.Uint64() != height || !strings.EqualFold(head.Hash().Hex(), hash) {
			return fmt.Errorf("%w: path header does not match frozen reference", rpc.ErrAnchorMismatch)
		}
		if err := visit(height, hash, head.BaseFee, head.GasUsed, head.GasLimit); err != nil {
			return err
		}
		if height == low {
			return nil
		}
		hash = head.ParentHash.Hex()
	}
}

// bindInclusion keeps transaction identity separate from inclusion identity.
// A mined response binds to the source's canonical block at its reported
// height; agreeing business observations then corroborate that inclusion on
// the original voting basis. This does not claim an ancestry proof from the
// current head. A null/pending response remains an observation in the frozen
// reference context, never proof of global absence.
func bindInclusion(ctx context.Context, _ rpc.Request, ref *rpc.ReferenceEvidence, value json.RawMessage, call rpc.AdmissionCaller) error {
	if codec.IsJSONNull(value) {
		return sourceObservesReference(ctx, ref, call)
	}
	input, err := jsonsafe.Parse(value)
	if err != nil {
		return fmt.Errorf("%w: inclusion: %v", rpc.ErrMalformedResponse, err)
	}
	var blockHash, blockNumber jsonsafe.Value
	if err := input.Members(func(name string, member jsonsafe.Value) error {
		switch name {
		case "blockHash":
			blockHash = member
		case "blockNumber":
			blockNumber = member
		}
		return nil
	}); err != nil {
		return fmt.Errorf("%w: inclusion: %v", rpc.ErrMalformedResponse, err)
	}
	var fields struct {
		BlockHash   *string
		BlockNumber *string
	}
	if blockHash.Kind() != 0 {
		if err := json.Unmarshal(blockHash.Raw(), &fields.BlockHash); err != nil {
			return fmt.Errorf("%w: inclusion: %v", rpc.ErrMalformedResponse, err)
		}
	}
	if blockNumber.Kind() != 0 {
		if err := json.Unmarshal(blockNumber.Raw(), &fields.BlockNumber); err != nil {
			return fmt.Errorf("%w: inclusion: %v", rpc.ErrMalformedResponse, err)
		}
	}
	if fields.BlockHash == nil {
		return sourceObservesReference(ctx, ref, call)
	}
	if fields.BlockNumber == nil {
		return fmt.Errorf("%w: missing inclusion height", rpc.ErrMalformedResponse)
	}
	height, err := rpc.ParseHexQuantity(*fields.BlockNumber)
	if err != nil {
		return fmt.Errorf("%w: inclusion height", rpc.ErrMalformedResponse)
	}
	raw, err := call(ctx, "eth_getBlockByNumber", []any{fmt.Sprintf("0x%x", height), false})
	if err != nil {
		return err
	}
	head, err := objectheader.Decode(raw)
	if err != nil {
		return fmt.Errorf("%w: inclusion header: %v", rpc.ErrMalformedResponse, err)
	}
	if !head.Number.IsUint64() || head.Number.Uint64() != height || !strings.EqualFold(head.Hash().Hex(), *fields.BlockHash) {
		return fmt.Errorf("%w: source inclusion differs from its canonical block", rpc.ErrAnchorMismatch)
	}
	return nil
}

// bindReferenceBlock retains both parts of an established block identity when
// the wire request has been rewritten from a height to a hash.
func bindReferenceBlock(_ context.Context, _ rpc.Request, ref *rpc.ReferenceEvidence, value json.RawMessage, _ rpc.AdmissionCaller) error {
	if codec.IsJSONNull(value) {
		return nil
	}
	return bindBlockIdentity(ref, value, "number", "hash")
}

func bindReferenceReceipts(_ context.Context, _ rpc.Request, ref *rpc.ReferenceEvidence, value json.RawMessage, _ rpc.AdmissionCaller) error {
	var rows []json.RawMessage
	if err := json.Unmarshal(value, &rows); err != nil {
		return fmt.Errorf("%w: receipt list: %v", rpc.ErrMalformedResponse, err)
	}
	for _, row := range rows {
		if err := bindBlockIdentity(ref, row, "blockNumber", "blockHash"); err != nil {
			return err
		}
	}
	return nil
}

func bindBlockIdentity(ref *rpc.ReferenceEvidence, value json.RawMessage, numberField, hashField string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(value, &fields); err != nil {
		return fmt.Errorf("%w: block identity: %v", rpc.ErrMalformedResponse, err)
	}
	var number, hash string
	if json.Unmarshal(fields[numberField], &number) != nil || json.Unmarshal(fields[hashField], &hash) != nil {
		return fmt.Errorf("%w: missing block identity", rpc.ErrMalformedResponse)
	}
	height, err := rpc.ParseHexQuantity(number)
	if err != nil || height != ref.Height || !strings.EqualFold(hash, ref.Hash) {
		return fmt.Errorf("%w: response block identity differs from reference", rpc.ErrMalformedResponse)
	}
	return nil
}

func sourceObservesReference(ctx context.Context, ref *rpc.ReferenceEvidence, call rpc.AdmissionCaller) error {
	raw, err := call(ctx, "eth_getBlockByNumber", []any{fmt.Sprintf("0x%x", ref.Height), false})
	if err != nil {
		return err
	}
	head, err := objectheader.Decode(raw)
	if err != nil {
		return fmt.Errorf("%w: absence context: %v", rpc.ErrMalformedResponse, err)
	}
	if !head.Number.IsUint64() || head.Number.Uint64() != ref.Height || !strings.EqualFold(head.Hash().Hex(), ref.Hash) {
		return fmt.Errorf("%w: absence source has a different path", rpc.ErrAnchorMismatch)
	}
	return nil
}

// readLogsOnReference decomposes a height range into hash-addressed requests
// along one verified path. Empty blocks carry the same frozen path context as
// nonempty blocks; no provider-local moving tag is sent during the traversal.
func readLogsOnReference(ctx context.Context, req rpc.Request, ref *rpc.ReferenceEvidence, call rpc.AdmissionCaller) (json.RawMessage, error) {
	filter, ok := req.Params[0].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: expected log filter", rpc.ErrInvalidRequest)
	}
	if _, pinned := filter["blockHash"]; pinned {
		return call(ctx, req.Method, req.Params)
	}
	from, err := rangeHeight(filter["fromBlock"])
	if err != nil {
		return nil, err
	}
	to, err := rangeHeight(filter["toBlock"])
	if err != nil {
		return nil, err
	}
	end := ref
	if ref.RangeEnd != nil {
		end = ref.RangeEnd
	}
	if to != end.Height || from > to {
		return nil, fmt.Errorf("%w: range does not match frozen endpoint", rpc.ErrAnchorMismatch)
	}
	query := make(map[string]any, len(filter))
	for key, v := range filter {
		if key != "fromBlock" && key != "toBlock" {
			query[key] = v
		}
	}
	// Store only actual returned content. The header walk itself is constant
	// memory; a response exceeding the normal RPC byte budget fails boundedly.
	var chunks [][]json.RawMessage
	total := 2
	err = walkReference(ctx, end, from, call, func(height uint64, hash string, _ *big.Int, _, _ uint64) error {
		if ref.RangeEnd != nil && height == ref.Height && !strings.EqualFold(hash, ref.Hash) {
			return fmt.Errorf("%w: range endpoints belong to different paths", rpc.ErrAnchorMismatch)
		}
		query["blockHash"] = hash
		raw, err := call(ctx, req.Method, []any{query})
		if err != nil {
			return err
		}
		if err := validateLogsResponse(rpc.Request{Method: req.Method, Params: []any{query}}, raw); err != nil {
			return fmt.Errorf("%w: %v", rpc.ErrMalformedResponse, err)
		}
		var rows []json.RawMessage
		if err := json.Unmarshal(raw, &rows); err != nil {
			return err
		}
		if len(rows) > 0 {
			total += len(raw)
			if int64(total) > jsonsafe.MaxBodyBytes {
				return fmt.Errorf("%w: log range exceeds response byte budget", rpc.ErrMalformedResponse)
			}
			chunks = append(chunks, rows)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	rows := make([]json.RawMessage, 0)
	for i := len(chunks) - 1; i >= 0; i-- {
		rows = append(rows, chunks[i]...)
	}
	return codec.MarshalNoEscape(rows)
}

func rangeHeight(v any) (uint64, error) {
	s, ok := v.(string)
	if !ok {
		return 0, fmt.Errorf("%w: invalid range height", rpc.ErrInvalidRequest)
	}
	if s == "earliest" {
		return 0, nil
	}
	h, err := rpc.ParseHexQuantity(s)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid range height", rpc.ErrInvalidRequest)
	}
	return h, nil
}

// bindFeeHistory consumes an admitted fee history and verifies the per-block
// fields that headers actually commit to. Rewards and the forecast entry remain
// fixed-basis source observations; no atomic-snapshot or state-proof guarantee
// is manufactured for them.
func bindFeeHistory(ctx context.Context, _ rpc.Request, ref *rpc.ReferenceEvidence, value json.RawMessage, call rpc.AdmissionCaller) error {
	input, err := jsonsafe.Parse(value)
	if err != nil {
		return fmt.Errorf("%w: fee history: %v", rpc.ErrMalformedResponse, err)
	}
	fields, err := response.ReadFeeHistoryResult(input, true)
	if err != nil {
		return fmt.Errorf("%w: fee history: %v", rpc.ErrMalformedResponse, err)
	}
	var oldestBlock string
	var baseFee []string
	var gasRatio []float64
	if fields.BaseFeePerGas.Kind() != '[' || fields.GasUsedRatio.Kind() != '[' ||
		json.Unmarshal(fields.OldestBlock.Raw(), &oldestBlock) != nil ||
		json.Unmarshal(fields.BaseFeePerGas.Raw(), &baseFee) != nil ||
		json.Unmarshal(fields.GasUsedRatio.Raw(), &gasRatio) != nil {
		return fmt.Errorf("%w: fee history", rpc.ErrMalformedResponse)
	}
	oldest, err := rpc.ParseHexQuantity(oldestBlock)
	if err != nil {
		return fmt.Errorf("%w: fee history oldest block: %v", rpc.ErrMalformedResponse, err)
	}
	if len(gasRatio) == 0 || len(baseFee) != len(gasRatio)+1 {
		return fmt.Errorf("%w: fee history array dimensions", rpc.ErrMalformedResponse)
	}
	if oldest > ref.Height || uint64(len(gasRatio)-1) != ref.Height-oldest {
		return fmt.Errorf("%w: fee history does not end at frozen reference", rpc.ErrAnchorMismatch)
	}
	return walkReference(ctx, ref, oldest, call, func(height uint64, _ string, want *big.Int, gasUsed, gasLimit uint64) error {
		i := height - oldest
		fee, ok := new(big.Int).SetString(strings.TrimPrefix(baseFee[i], "0x"), 16)
		if want == nil {
			want = new(big.Int)
		}
		if !ok || fee.Cmp(want) != 0 {
			return fmt.Errorf("%w: fee history base fee disagrees with path at %d", rpc.ErrAnchorMismatch, height)
		}
		ratio := float64(0)
		if gasLimit > 0 {
			ratio = float64(gasUsed) / float64(gasLimit)
		}
		if math.Abs(gasRatio[i]-ratio) > 1e-12 {
			return fmt.Errorf("%w: fee history gas ratio disagrees with path at %d", rpc.ErrAnchorMismatch, height)
		}
		return nil
	})
}
