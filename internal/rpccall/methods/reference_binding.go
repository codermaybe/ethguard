package methods

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	objectheader "github.com/codermaybe/ethguard/internal/ethobject/header"
	logobject "github.com/codermaybe/ethguard/internal/ethobject/log"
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
		prepared, err := objectheader.Prepare(raw)
		if err != nil {
			return fmt.Errorf("%w: path header: %v", rpc.ErrMalformedResponse, err)
		}
		head := prepared.Protocol
		if !head.Number.IsUint64() || head.Number.Uint64() != height || !strings.EqualFold(prepared.Hash.Hex(), hash) {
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
func bindInclusion(ctx context.Context, _ rpc.Request, ref *rpc.ReferenceEvidence, value jsonsafe.Value, call rpc.AdmissionCaller) error {
	if value.Kind() == 'n' {
		return sourceObservesReference(ctx, ref, call)
	}
	var blockHash, blockNumber jsonsafe.Value
	if err := value.Members(func(name string, member jsonsafe.Value) error {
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
	prepared, err := objectheader.Prepare(raw)
	if err != nil {
		return fmt.Errorf("%w: inclusion header: %v", rpc.ErrMalformedResponse, err)
	}
	number := prepared.Protocol.Number
	if !number.IsUint64() || number.Uint64() != height || !strings.EqualFold(prepared.Hash.Hex(), *fields.BlockHash) {
		return fmt.Errorf("%w: source inclusion differs from its canonical block", rpc.ErrAnchorMismatch)
	}
	return nil
}

// bindReferenceBlock retains both parts of an established block identity when
// the wire request has been rewritten from a height to a hash.
func bindReferenceBlock(_ context.Context, _ rpc.Request, ref *rpc.ReferenceEvidence, value jsonsafe.Value, _ rpc.AdmissionCaller) error {
	if value.Kind() == 'n' {
		return nil
	}
	return bindBlockIdentity(ref, value, "number", "hash")
}

func bindReferenceReceipts(_ context.Context, _ rpc.Request, ref *rpc.ReferenceEvidence, value jsonsafe.Value, _ rpc.AdmissionCaller) error {
	if value.Kind() == 'n' {
		return nil
	}
	return value.Elements(func(_ int, row jsonsafe.Value) error {
		return bindBlockIdentity(ref, row, "blockNumber", "blockHash")
	})
}

func bindBlockIdentity(ref *rpc.ReferenceEvidence, value jsonsafe.Value, numberField, hashField string) error {
	fields := make(map[string]json.RawMessage)
	if err := value.Members(func(name string, child jsonsafe.Value) error {
		if name == numberField || name == hashField {
			fields[name] = child.Raw()
		}
		return nil
	}); err != nil {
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
	prepared, err := objectheader.Prepare(raw)
	if err != nil {
		return fmt.Errorf("%w: absence context: %v", rpc.ErrMalformedResponse, err)
	}
	number := prepared.Protocol.Number
	if !number.IsUint64() || number.Uint64() != ref.Height || !strings.EqualFold(prepared.Hash.Hex(), ref.Hash) {
		return fmt.Errorf("%w: absence source has a different path", rpc.ErrAnchorMismatch)
	}
	return nil
}

// readLogsOnReference decomposes a height range into hash-addressed requests
// along one verified path. Empty blocks carry the same frozen path context as
// nonempty blocks; no provider-local moving tag is sent during the traversal.
func readLogsOnReference(ctx context.Context, req rpc.Request, ref *rpc.ReferenceEvidence, call rpc.AdmissionCaller) (result json.RawMessage, judgment rpc.Interpretation, failure error) {
	dependencyFailed := false
	dependency := call
	call = func(ctx context.Context, method string, params []any) (json.RawMessage, error) {
		raw, err := dependency(ctx, method, params)
		dependencyFailed = err != nil
		return raw, err
	}
	defer func() {
		if failure != nil && !dependencyFailed && judgment.Cause == nil {
			state := rpc.InterpretationRejected
			if errors.Is(failure, context.Canceled) || errors.Is(failure, context.DeadlineExceeded) {
				state = rpc.InterpretationUnassessed
			}
			judgment = rpc.Interpretation{State: state, Cause: failure}
		}
	}()

	filter, ok := req.Params[0].(map[string]any)
	if !ok {
		return nil, rpc.Interpretation{}, fmt.Errorf("%w: expected log filter", rpc.ErrInvalidRequest)
	}
	if _, pinned := filter["blockHash"]; pinned {
		raw, err := call(ctx, req.Method, req.Params)
		return raw, rpc.Interpretation{}, err
	}
	from, err := rangeHeight(filter["fromBlock"])
	if err != nil {
		return nil, rpc.Interpretation{}, err
	}
	to, err := rangeHeight(filter["toBlock"])
	if err != nil {
		return nil, rpc.Interpretation{}, err
	}
	end := ref
	if ref.RangeEnd != nil {
		end = ref.RangeEnd
	}
	if to != end.Height || from > to {
		return nil, rpc.Interpretation{}, fmt.Errorf("%w: range does not match frozen endpoint", rpc.ErrAnchorMismatch)
	}
	query := make(map[string]any, len(filter))
	for key, v := range filter {
		if key != "fromBlock" && key != "toBlock" {
			query[key] = v
		}
	}
	// Keep borrowed row tokens until one exact-sized output is assembled. A
	// RawMessage encoder would compact unknown values and destroy byte identity.
	var chunks []jsonsafe.Value
	total := 2
	retained := 0
	err = walkReference(ctx, end, from, call, func(height uint64, hash string, _ *big.Int, _, _ uint64) error {
		if ref.RangeEnd != nil && height == ref.Height && !strings.EqualFold(hash, ref.Hash) {
			return fmt.Errorf("%w: range endpoints belong to different paths", rpc.ErrAnchorMismatch)
		}
		query["blockHash"] = hash
		raw, err := call(ctx, req.Method, []any{query})
		if err != nil {
			return err
		}
		view, err := jsonsafe.Parse(raw)
		if err != nil {
			return fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)
		}
		if err := logobject.ValidateResponseChecked(rpc.Request{Method: req.Method, Params: []any{query}}, view); err != nil {
			return fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)
		}
		count := 0
		if err := view.Elements(func(_ int, row jsonsafe.Value) error {
			separator := 0
			if total > 2 {
				separator = 1
			}
			if len(row.Raw()) > int(jsonsafe.MaxBodyBytes)-total-separator {
				return fmt.Errorf("%w: log range exceeds response byte budget", rpc.ErrMalformedResponse)
			}
			total += separator + len(row.Raw())
			count++
			return nil
		}); err != nil {
			return err
		}
		if count > 0 {
			// Borrowing a row keeps the whole source array alive, including its
			// outer whitespace. Bound that storage independently of output size.
			if len(raw) > int(jsonsafe.MaxBodyBytes)-retained {
				failure := fmt.Errorf("%w: log range exceeds retained response byte budget", rpc.ErrMemoryBudget)
				judgment = rpc.Interpretation{Cause: failure}
				return failure
			}
			retained += len(raw)
			chunks = append(chunks, view)
		}
		return nil
	})
	if err != nil {
		return nil, judgment, err
	}
	out := make(json.RawMessage, 1, total)
	out[0] = '['
	for i := len(chunks) - 1; i >= 0; i-- {
		if err := chunks[i].Elements(func(_ int, row jsonsafe.Value) error {
			if len(out) > 1 {
				out = append(out, ',')
			}
			out = append(out, row.Raw()...)
			return nil
		}); err != nil {
			return nil, rpc.Interpretation{}, err
		}
	}
	out = append(out, ']')
	// This is a new document: read's source admission owns its only complete
	// Parse, including the global value count. Per-block admission is not a
	// safety credential for these bytes.
	return out, rpc.Interpretation{}, nil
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
func bindFeeHistory(ctx context.Context, _ rpc.Request, ref *rpc.ReferenceEvidence, value jsonsafe.Value, call rpc.AdmissionCaller) error {
	fields, err := response.ReadFeeHistoryResult(value, true)
	if err != nil {
		return fmt.Errorf("%w: fee history: %v", rpc.ErrMalformedResponse, err)
	}
	var oldestBlock string
	var baseFee []string
	if fields.BaseFeePerGas.Kind() != '[' || fields.GasUsedRatio.Kind() != '[' ||
		json.Unmarshal(fields.OldestBlock.Raw(), &oldestBlock) != nil ||
		json.Unmarshal(fields.BaseFeePerGas.Raw(), &baseFee) != nil {
		return fmt.Errorf("%w: fee history", rpc.ErrMalformedResponse)
	}
	count, _ := fields.GasUsedRatio.ArrayLen()
	gasRatio := make([]json.Number, count)
	if err := fields.GasUsedRatio.Elements(func(i int, item jsonsafe.Value) error {
		number, err := codec.CanonicalNumber(item.Raw())
		gasRatio[i] = number
		return err
	}); err != nil {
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
		if !feeHistoryGasRatioMatches(gasRatio[i], gasUsed, gasLimit) {
			return fmt.Errorf("%w: fee history gas ratio disagrees with path at %d", rpc.ErrAnchorMismatch, height)
		}
		return nil
	})
}

// feeHistoryGasRatioMatches compares a canonical schema-admitted ratio to the
// exact header fraction with the existing inclusive absolute tolerance 1e-12.
// This is a cross-field rule, not an additional numeric representation limit.
func feeHistoryGasRatioMatches(number json.Number, gasUsed, gasLimit uint64) bool {
	want := new(big.Rat)
	if gasLimit != 0 {
		want.SetFrac(new(big.Int).SetUint64(gasUsed), new(big.Int).SetUint64(gasLimit))
	}
	tolerance := big.NewRat(1, 1_000_000_000_000)
	lower := new(big.Rat).Sub(want, tolerance)
	upper := new(big.Rat).Add(want, tolerance)
	if codec.CompareNumbers(number, "0") < 0 {
		return false // The admitted schema requires a nonnegative ratio.
	}
	if codec.CompareNumbers(number, "1e-32") < 0 {
		// Any positive lower bound is at least 1/(gasLimit * 10^12),
		// which exceeds 1e-32 for uint64 gasLimit. The upper bound is
		// always at least 1e-12. Thus no exponent expansion is needed
		// even for an input such as 1e-999999999999999999999999.
		return lower.Sign() <= 0
	}
	// A schema-admitted number is <= 1. After the tiny-number case above,
	// its canonical scientific order is in [-32, 0]. The denominator
	// below therefore grows only with the supplied significant digits.
	coefficient := number.String()
	exponent := 0
	if index := strings.IndexByte(coefficient, 'e'); index >= 0 {
		var err error
		exponent, err = strconv.Atoi(coefficient[index+1:])
		if err != nil || exponent < -32 || exponent > 0 {
			return false
		}
		coefficient = coefficient[:index]
	}
	scale := -exponent
	if point := strings.IndexByte(coefficient, '.'); point >= 0 {
		scale += len(coefficient) - point - 1
		coefficient = coefficient[:point] + coefficient[point+1:]
	}
	numerator, ok := new(big.Int).SetString(coefficient, 10)
	if !ok {
		return false
	}
	denominator := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)
	actual := new(big.Rat).SetFrac(numerator, denominator)
	return actual.Cmp(lower) >= 0 && actual.Cmp(upper) <= 0
}
