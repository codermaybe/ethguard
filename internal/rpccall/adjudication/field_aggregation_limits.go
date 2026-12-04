package adjudication

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
	"unsafe"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

// FieldAggregationLimits declares one complete full-diagnostics operation.
// Path and value bytes count every construction, including duplicate candidates
// and intermediate paths. Leaves counts candidate visits, including identical
// result reuse; SourceRefs counts each vote appended to a candidate. Projection
// bounds the final Core passed to projection and initial delivery. All zero
// preserves ordinary behavior; a partial declaration is invalid.
type FieldAggregationLimits struct {
	MaxPathBytes       uint64
	MaxLeaves          uint64
	MaxValueBytes      uint64
	MaxSourceRefs      uint64
	MaxProjectionBytes uint64
}

// Validate rejects incomplete declarations and capacities that cannot be
// represented by the platform or by the experimental workset calculation.
func (l FieldAggregationLimits) Validate() error {
	if l == (FieldAggregationLimits{}) {
		return nil
	}
	maxField := max(uint64(unsafe.Sizeof(rpc.FieldObservation{})), uint64(unsafe.Sizeof(rpc.ExtensionField{})), uint64(unsafe.Sizeof(rpc.ConflictField{})))
	if l.MaxPathBytes == 0 || l.MaxLeaves == 0 || l.MaxValueBytes == 0 || l.MaxSourceRefs == 0 || l.MaxProjectionBytes == 0 ||
		l.MaxPathBytes > uint64(math.MaxInt) || l.MaxValueBytes > uint64(math.MaxInt) ||
		l.MaxLeaves > uint64(math.MaxInt)/maxField || l.MaxSourceRefs > uint64(math.MaxInt)/uint64(unsafe.Sizeof(rpc.SourceRef{})) ||
		l.MaxProjectionBytes > uint64(jsonsafe.MaxBodyBytes) {
		return fmt.Errorf("rpc: invalid full field aggregation limits: %w", rpc.ErrInvalidRequest)
	}
	// A declaration must at least fit its own accounting, independently of
	// the later fleet and response ceiling. This does not allocate capacities.
	_, err := fieldAggregationWorksetBytes(l, 1, 1)
	return err
}

// FieldAggregationLimitError is a local diagnostic-work refusal. It never
// attributes malformed data or a communication failure to an upstream.
type FieldAggregationLimitError struct {
	Kind              string
	Limit, Used, Next uint64
}

func (e *FieldAggregationLimitError) Error() string {
	return fmt.Sprintf("rpc: full diagnostics %s limit %d exceeded (used %d, next %d)", e.Kind, e.Limit, e.Used, e.Next)
}

func (*FieldAggregationLimitError) Unwrap() error { return rpc.ErrMemoryBudget }

// CheckProjectionBytes checks the already formed Core before any diagnostic
// projector or delivery copy. A failed resolution may still carry a Core and
// must pass this same check. Callers validate the declaration before execution.
func (l FieldAggregationLimits) CheckProjectionBytes(size int) error {
	if l == (FieldAggregationLimits{}) {
		return nil
	}
	if size < 0 {
		return fmt.Errorf("rpc: negative projection length: %w", rpc.ErrInvalidRequest)
	}
	return checkFieldCharge("projection bytes", l.MaxProjectionBytes, 0, uint64(size))
}

// FieldAggregationWorksetBytes is the one additional whole-call reservation
// for full diagnostics. responseCeiling must cover each retained raw result,
// including composite reads; MaxProjectionBytes separately bounds final Core.
//
// R=N*responseCeiling, P/L/V/S/Q are the five declaration scalars. With F/X/C/K/Z
// the FieldObservation/ExtensionField/ConflictField/candidate/SourceRef sizes,
// T=L*(8F+4X+4C+2K+depth*sizeof(string)+256)+N*(Observation+MalformedSource+128).
// The amount is 2*(R+P+8V+6S*Z+T+64*(R+Q)+4*(32Q+2)+2Q+64KiB).
//
// R conservatively repeats base-A receive material. P covers all constructed
// paths; 8V covers marshal buffers, raw/key storage and projection/capture
// copies. 6S*Z and T cover append growth, map/candidate shells, sorting views,
// projection and the initial captured Decision. Immutable path/source text is
// shared. Decision.Diagnostics borrows the evaluation; it is not another copy.
// 64*(R+Q), per-entry 256/128, 64KiB and the outer factor two are explicit
// experimental tree/map/allocator allowances, pending R9/V2 calibration.
//
// Core canonicalization may expand each string input byte by at most six JSON
// escape bytes. A finite float64 needs at most a conservative 32 formatted
// bytes, even if its input number used one byte; punctuation does not grow.
// Thus 32Q+2 allows canonical bytes, and four such buffers allow encoding and
// growth overlap. Invalid/non-finite numbers retain the existing decode error.
// 2Q also allows the Core and initial capture copy. Arbitrary later Result()
// clones belong to the caller. This is not a Go heap, garbage or RSS bound.
func FieldAggregationWorksetBytes(l FieldAggregationLimits, members int, responseCeiling int64) (uint64, error) {
	if err := l.Validate(); err != nil {
		return 0, err
	}
	if l == (FieldAggregationLimits{}) {
		return 0, nil
	}
	if members <= 0 || responseCeiling <= 0 {
		return 0, fmt.Errorf("rpc: full diagnostics requires members and a positive response ceiling: %w", rpc.ErrInvalidRequest)
	}
	return fieldAggregationWorksetBytes(l, uint64(members), uint64(responseCeiling))
}

func fieldAggregationWorksetBytes(l FieldAggregationLimits, members, responseCeiling uint64) (uint64, error) {
	var overflow bool
	add := func(a, b uint64) uint64 {
		if b > math.MaxUint64-a {
			overflow = true
			return 0
		}
		return a + b
	}
	mul := func(a, b uint64) uint64 {
		if b != 0 && a > math.MaxUint64/b {
			overflow = true
			return 0
		}
		return a * b
	}
	f, x := uint64(unsafe.Sizeof(rpc.FieldObservation{})), uint64(unsafe.Sizeof(rpc.ExtensionField{}))
	c, k := uint64(unsafe.Sizeof(rpc.ConflictField{})), uint64(unsafe.Sizeof(fieldCandidate{}))
	z, h := uint64(unsafe.Sizeof(rpc.SourceRef{})), uint64(unsafe.Sizeof(""))
	r := mul(members, responseCeiling)
	perLeaf := add(add(mul(8, f), mul(4, x)), add(mul(4, c), mul(2, k)))
	perLeaf = add(perLeaf, add(mul(jsonsafe.MaxNestingDepth, h), 256))
	perMember := add(add(uint64(unsafe.Sizeof(rpc.Observation{})), uint64(unsafe.Sizeof(MalformedSource{}))), 128)
	t := add(mul(l.MaxLeaves, perLeaf), mul(members, perMember))
	b := add(add(r, l.MaxPathBytes), add(mul(8, l.MaxValueBytes), mul(mul(6, l.MaxSourceRefs), z)))
	b = add(b, add(t, mul(64, add(r, l.MaxProjectionBytes))))
	b = add(b, add(mul(4, add(mul(32, l.MaxProjectionBytes), 2)), mul(2, l.MaxProjectionBytes)))
	amount := mul(2, add(b, 64<<10))
	if overflow {
		return 0, fmt.Errorf("rpc: full field aggregation workset overflows: %w", rpc.ErrInvalidRequest)
	}
	return amount, nil
}

type fieldAggregationUsage struct {
	limits                                    FieldAggregationLimits
	pathBytes, leaves, valueBytes, sourceRefs uint64
}

func checkFieldCharge(kind string, limit, used, next uint64) error {
	if used > limit || next > limit-used {
		return &FieldAggregationLimitError{Kind: kind, Limit: limit, Used: used, Next: next}
	}
	return nil
}

// visit checks all leaf operations before marshal, map insertion or append.
// A reused identical candidate has no new encoding but still visits/appends.
func (u *fieldAggregationUsage) visit(value any, reuse bool) error {
	if u == nil {
		return nil
	}
	var encoded uint64
	if !reuse {
		var fits bool
		encoded, fits = fieldValueBytes(value)
		if !fits {
			return &FieldAggregationLimitError{Kind: "value bytes", Limit: u.limits.MaxValueBytes, Used: u.valueBytes, Next: math.MaxUint64}
		}
	}
	if err := checkFieldCharge("leaves", u.limits.MaxLeaves, u.leaves, 1); err != nil {
		return err
	}
	if err := checkFieldCharge("value bytes", u.limits.MaxValueBytes, u.valueBytes, encoded); err != nil {
		return err
	}
	if err := checkFieldCharge("source refs", u.limits.MaxSourceRefs, u.sourceRefs, 1); err != nil {
		return err
	}
	u.leaves++
	u.valueBytes += encoded
	u.sourceRefs++
	return nil
}

// fieldPointerBytes scans without escaping or allocating. Both inputs are
// actual strings, so their lengths plus the slash fit uint64 on this platform;
// nevertheless each extra escape is checked before accumulation.
func fieldPointerBytes(path, token string) (uint64, bool) {
	n := uint64(len(path)) + 1 + uint64(len(token))
	for i := 0; i < len(token); i++ {
		if token[i] == '~' || token[i] == '/' {
			if n == math.MaxUint64 {
				return 0, false
			}
			n++
		}
	}
	return n, n <= uint64(math.MaxInt)
}

func (u *fieldAggregationUsage) join(path, token string) (string, error) {
	if u == nil {
		return joinJSONPointer(path, token), nil
	}
	size, fits := fieldPointerBytes(path, token)
	if !fits {
		return "", &FieldAggregationLimitError{Kind: "path bytes", Limit: u.limits.MaxPathBytes, Used: u.pathBytes, Next: math.MaxUint64}
	}
	if err := checkFieldCharge("path bytes", u.limits.MaxPathBytes, u.pathBytes, size); err != nil {
		return "", err
	}
	u.pathBytes += size
	var out strings.Builder
	out.Grow(int(size))
	out.WriteString(path)
	out.WriteByte('/')
	for i := 0; i < len(token); i++ {
		switch token[i] {
		case '~':
			out.WriteString("~0")
		case '/':
			out.WriteString("~1")
		default:
			out.WriteByte(token[i])
		}
	}
	return out.String(), nil
}

func (u *fieldAggregationUsage) joinIndex(path string, index int) (string, error) {
	if u == nil {
		return joinJSONPointer(path, strconv.Itoa(index)), nil
	}
	var digits [20]byte
	token := strconv.AppendUint(digits[:0], uint64(index), 10)
	size := uint64(len(path)) + 1 + uint64(len(token))
	if err := checkFieldCharge("path bytes", u.limits.MaxPathBytes, u.pathBytes, size); err != nil {
		return "", err
	}
	u.pathBytes += size
	var out strings.Builder
	out.Grow(int(size)) // size <= the validated MaxPathBytes <= MaxInt
	out.WriteString(path)
	out.WriteByte('/')
	out.Write(token)
	return out.String(), nil
}

// fieldValueBytes matches json.Marshal's encoding of decoded JSON leaves,
// including HTML escaping and invalid UTF-8 replacement, before any encoding.
// No compound nonempty value reaches this function from the tree traversal.
func fieldValueBytes(value any) (uint64, bool) {
	switch value := value.(type) {
	case string:
		n := uint64(2)
		for i := 0; i < len(value); {
			width, size := 1, uint64(1)
			c := value[i]
			switch {
			case c == '"' || c == '\\' || c == '\b' || c == '\f' || c == '\n' || c == '\r' || c == '\t':
				size = 2
			case c < 0x20 || c == '<' || c == '>' || c == '&':
				size = 6
			case c >= utf8.RuneSelf:
				r, w := utf8.DecodeRuneInString(value[i:])
				width, size = w, uint64(w)
				if r == utf8.RuneError && w == 1 || r == '\u2028' || r == '\u2029' {
					size = 6
				}
			}
			if size > math.MaxUint64-n {
				return 0, false
			}
			n += size
			i += width
		}
		return n, true
	case json.Number:
		return uint64(len(value)), true
	case bool:
		if value {
			return 4, true
		}
		return 5, true
	case nil:
		return 4, true
	case map[string]any:
		if len(value) == 0 {
			return 2, true
		}
	case []any:
		if len(value) == 0 {
			return 2, true
		}
	}
	panic("rpc: full field aggregation expected a decoded JSON leaf")
}
