package adjudication

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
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
// represented by the platform or by the workset calculation.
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

// Evaluation is the output of the generic observation evaluator. Accepted
// contains paths with exactly one value meeting the invocation threshold.
// Diagnostics retains values below that threshold and paths with multiple
// threshold-qualified values. Method packages project Accepted into Core and
// Accepted Extensions; diagnostics never changes the core result.
type Evaluation struct {
	Accepted    []rpc.FieldObservation
	Diagnostics rpc.FieldDiagnostics
	// Malformed names the sources whose response carried a value that failed
	// generic JSON validation. They abstain from every field vote while the
	// quorum denominator stays the fixed basis size, mirroring how strict and
	// median treat a single undecodable answer as a fault rather than a
	// verdict. When every value-bearing source is malformed there is no vote
	// to report and the function still fails with ErrMalformedResponse.
	Malformed []MalformedSource
}

// MalformedSource attributes one abstention to its source.
type MalformedSource struct {
	Source rpc.SourceRef
	Err    error
}

type fieldCandidate struct {
	value   json.RawMessage
	sources []rpc.SourceRef
}

// AggregateFields flattens object and array responses into JSON Pointer paths
// and groups equal values by source. A path enters Accepted only when exactly
// one value reaches quorum. Multiple values reaching quorum are reported as a
// conflict rather than choosing arbitrarily. Quorum must be positive.
//
// This function performs only generic JSON work. It does not know Ethereum
// field names, scalar kinds, method semantics, or whether a field is part of
// a standard response.
func AggregateFields(observations []rpc.Observation, quorum int) (Evaluation, error) {
	return aggregateFields(observations, quorum, nil)
}

// AggregateFieldsWithLimits runs the same evaluator with a complete local
// diagnostics declaration. Exhaustion returns no partial evaluation. A zero
// declaration preserves AggregateFields behavior, including error ordering.
func AggregateFieldsWithLimits(observations []rpc.Observation, quorum int, limits FieldAggregationLimits) (Evaluation, error) {
	if err := limits.Validate(); err != nil {
		return Evaluation{}, err
	}
	if limits == (FieldAggregationLimits{}) {
		return aggregateFields(observations, quorum, nil)
	}
	return aggregateFields(observations, quorum, &fieldAggregationUsage{limits: limits})
}

func aggregateFields(observations []rpc.Observation, quorum int, usage *fieldAggregationUsage) (Evaluation, error) {
	if quorum <= 0 {
		return Evaluation{}, fmt.Errorf("rpc: observation quorum must be positive")
	}

	groups := make(map[string]map[string]*fieldCandidate)
	seen := make(map[string]int, len(observations))
	var result Evaluation
	reuseFields := identicalObservedResults(observations)
	haveFirst := false
	var firstErr error
	for i, observation := range observations {
		id := observation.Source.ID
		if id == "" {
			return Evaluation{}, fmt.Errorf("rpc: observation %d has no source identity", i)
		}
		if first, ok := seen[id]; ok {
			return Evaluation{}, fmt.Errorf("rpc: duplicate observation source %q at %d and %d", id, first, i)
		}
		seen[id] = i
		if observation.Response.Err() != nil || observation.Response.Answer.Result == nil {
			continue
		}

		if reuseFields && haveFirst {
			if firstErr != nil {
				result.Malformed = append(result.Malformed, MalformedSource{Source: observation.Source, Err: firstErr})
			} else {
				// Every candidate belongs to the same validated raw result. Each
				// still owns its source slice and receives this source's vote.
				for _, byValue := range groups {
					for _, item := range byValue {
						if err := usage.visit(nil, true); err != nil {
							return Evaluation{}, err
						}
						item.sources = append(item.sources, observation.Source)
					}
				}
			}
			continue
		}
		value, err := decodeObservedJSON(observation.Response.Answer.Result)
		if reuseFields {
			haveFirst = true
			firstErr = err
		}
		if err != nil {
			result.Malformed = append(result.Malformed, MalformedSource{Source: observation.Source, Err: err})
			continue
		}
		if err := collectFieldCandidates("", value, observation.Source, groups, usage); err != nil {
			return Evaluation{}, err
		}
	}

	if len(groups) == 0 && len(result.Malformed) > 0 {
		first := result.Malformed[0]
		id := first.Source.ID
		if id == "" {
			id = first.Source.Name
		}
		return Evaluation{}, fmt.Errorf("rpc: source %q: %w: %v", id, rpc.ErrMalformedResponse, first.Err)
	}
	for path, byValue := range groups {
		var qualified []rpc.FieldObservation
		var residuals []rpc.FieldObservation
		for _, item := range byValue {
			sort.Slice(item.sources, func(i, j int) bool {
				if item.sources[i].ID != item.sources[j].ID {
					return item.sources[i].ID < item.sources[j].ID
				}
				return item.sources[i].Name < item.sources[j].Name
			})
			field := rpc.FieldObservation{
				Path:    path,
				Value:   item.value,
				Sources: item.sources,
			}
			if len(item.sources) >= quorum {
				qualified = append(qualified, field)
			} else {
				residuals = append(residuals, field)
			}
		}
		sort.Slice(qualified, func(i, j int) bool { return string(qualified[i].Value) < string(qualified[j].Value) })
		sort.Slice(residuals, func(i, j int) bool { return string(residuals[i].Value) < string(residuals[j].Value) })
		switch len(qualified) {
		case 0:
			result.Diagnostics.Residuals = append(result.Diagnostics.Residuals, residuals...)
		case 1:
			result.Accepted = append(result.Accepted, qualified[0])
			result.Diagnostics.Residuals = append(result.Diagnostics.Residuals, residuals...)
		default:
			result.Diagnostics.Conflicts = append(result.Diagnostics.Conflicts, rpc.ConflictField{Path: path, Values: qualified})
			result.Diagnostics.Residuals = append(result.Diagnostics.Residuals, residuals...)
		}
	}

	sortFieldObservations(result.Accepted)
	sortFieldObservations(result.Diagnostics.Residuals)
	sort.Slice(result.Diagnostics.Conflicts, func(i, j int) bool {
		return result.Diagnostics.Conflicts[i].Path < result.Diagnostics.Conflicts[j].Path
	})
	return result, nil
}

// AggregateFieldsWithCorroboration applies the invocation's frozen voting
// basis to field observations. Every captured member occupies the denominator,
// including absent, gated, failed, and malformed members; observations only
// determine which members contribute field votes.
//
// Passing the Basis instead of deriving its size from observations prevents
// partial delivery from shrinking majority support.
func AggregateFieldsWithCorroboration(observations []rpc.Observation, basis Basis) (Evaluation, error) {
	return AggregateFields(observations, basis.Required())
}

// identicalObservedResults permits reuse only for an entirely identical set of
// value-bearing responses. Mixed results keep the ordinary per-source path.
// Source identities are checked by AggregateFields in their original order.
func identicalObservedResults(observations []rpc.Observation) bool {
	var first json.RawMessage
	count := 0
	for _, observation := range observations {
		raw := observation.Response.Answer.Result
		if observation.Response.Err() != nil || raw == nil {
			continue
		}
		// Oversized values must reach the usual constant-time validation rejection
		// without first comparing their entire contents. Do not trim JSON input.
		if int64(len(raw)) > jsonsafe.MaxBodyBytes {
			return false
		}
		if count == 0 {
			first = raw
		} else if !bytes.Equal(first, raw) {
			return false
		}
		count++
	}
	return count > 1
}

func decodeObservedJSON(raw []byte) (any, error) {
	if err := jsonsafe.Validate(raw); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

// collectFieldCandidates consumes a completely validated tree. Each candidate
// owns the bytes returned by json.Marshal and its source slice; both can be
// transferred to the delivered observation without another copy.
func collectFieldCandidates(path string, value any, source rpc.SourceRef, groups map[string]map[string]*fieldCandidate, usage *fieldAggregationUsage) error {
	switch current := value.(type) {
	case map[string]any:
		if len(current) != 0 {
			for key, item := range current {
				child, err := usage.join(path, key)
				if err != nil {
					return err
				}
				if err := collectFieldCandidates(child, item, source, groups, usage); err != nil {
					return err
				}
			}
			return nil
		}
	case []any:
		if len(current) != 0 {
			for index, item := range current {
				child, err := usage.joinIndex(path, index)
				if err != nil {
					return err
				}
				if err := collectFieldCandidates(child, item, source, groups, usage); err != nil {
					return err
				}
			}
			return nil
		}
	}
	if err := usage.visit(value, false); err != nil {
		return err
	}
	raw := mustMarshal(value)
	valueKey := string(raw)
	byValue := groups[path]
	if byValue == nil {
		byValue = make(map[string]*fieldCandidate)
		groups[path] = byValue
	}
	item := byValue[valueKey]
	if item == nil {
		item = &fieldCandidate{value: raw}
		byValue[valueKey] = item
	}
	item.sources = append(item.sources, source)
	return nil
}

func joinJSONPointer(path, token string) string {
	token = strings.ReplaceAll(strings.ReplaceAll(token, "~", "~0"), "/", "~1")
	return path + "/" + token
}

func mustMarshal(value any) json.RawMessage {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(fmt.Sprintf("rpc: marshal validated JSON value: %v", err))
	}
	return raw
}

func sortFieldObservations(fields []rpc.FieldObservation) {
	sort.Slice(fields, func(i, j int) bool {
		if fields[i].Path != fields[j].Path {
			return fields[i].Path < fields[j].Path
		}
		return string(fields[i].Value) < string(fields[j].Value)
	})
}
