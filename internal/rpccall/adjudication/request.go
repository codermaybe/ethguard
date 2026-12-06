package adjudication

import (
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

// WorkloadFacts are request-shape facts, never a reservation or a byte ledger.
// InputBytes is a conservative JSON-size bound; opaque user marshalers are
// checked again when their one serialized product returns to the library.
type WorkloadFacts struct {
	InputBytes       uint64
	Items            uint64
	Dependencies     uint64
	FullTransactions bool
	Opaque           bool
}

// RequestLimits bounds library-controlled request preparation and snapshots.
// Runtime selects these limits with the whole-call workset before preparation.
type RequestLimits struct {
	MaxBytes        int64
	MaxItems        uint64
	MaxDepth        int
	MaxDependencies uint64
}

// FreezeParams performs the same controlled serialization in both memory modes.
// User callbacks run once, the complete snapshot passes the shared safety domain
// before semantic use, and raw wire views borrow that one owned snapshot.
// Nil parameters remain nil, distinct from an explicitly empty array.
func FreezeParams(params []any) ([]any, json.RawMessage, error) {
	return FreezeParamsWithScope(params, nil)
}

// FreezeParamsWithScope applies the JSON safety ceilings without a reserved
// workset, releasing the processing permit around arbitrary user callbacks.
func FreezeParamsWithScope(params []any, scope *ProcessingScope) ([]any, json.RawMessage, error) {
	return FreezeParamsBoundedWithScope(params, RequestLimits{
		MaxBytes: jsonsafe.MaxBodyBytes,
		// The resource preflight also counts object names; jsonsafe counts only
		// values. Its complete-document validation remains authoritative.
		MaxItems: 2 * jsonsafe.MaxValues,
		MaxDepth: jsonsafe.MaxNestingDepth,
	}, scope)
}

func (l RequestLimits) Validate() error {
	if l.MaxBytes <= 0 || l.MaxBytes > jsonsafe.MaxBodyBytes || l.MaxDepth <= 0 || l.MaxDepth > jsonsafe.MaxNestingDepth {
		return fmt.Errorf("request byte/depth limits must be positive and within JSON safety bounds: %w", rpc.ErrInvalidRequest)
	}
	return nil
}

func requestLimitError() error {
	return fmt.Errorf("request shape exceeds the reserved workset: %w", rpc.ErrMemoryBudget)
}

// CheckRequestInput inspects caller-owned values without serializing or cloning
// their payloads. Native generated marshalers are inspected before execution;
// arbitrary user marshalers remain opaque and are bounded again on return.
func CheckRequestInput(params []any, limits RequestLimits) (WorkloadFacts, error) {
	if err := limits.Validate(); err != nil {
		return WorkloadFacts{}, err
	}
	if params == nil {
		return WorkloadFacts{}, nil
	}
	scan := requestInputScan{limits: limits}
	if uint64(len(params)) > limits.MaxItems {
		return WorkloadFacts{}, requestLimitError()
	}
	if err := scan.addBytes(2 + uint64(len(params))); err != nil {
		return WorkloadFacts{}, err
	}
	for _, v := range params {
		if err := scan.visit(reflect.ValueOf(v), 0); err != nil {
			return WorkloadFacts{}, err
		}
	}
	return scan.facts, nil
}

type requestInputScan struct {
	limits RequestLimits
	facts  WorkloadFacts
}

func (s *requestInputScan) addBytes(n uint64) error {
	if n > uint64(s.limits.MaxBytes)-s.facts.InputBytes {
		return requestLimitError()
	}
	s.facts.InputBytes += n
	return nil
}

func (s *requestInputScan) addItems(n uint64) error {
	if n > s.limits.MaxItems-s.facts.Items {
		return requestLimitError()
	}
	s.facts.Items += n
	return nil
}

func nativeJSONType(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t.PkgPath() == "github.com/codermaybe/ethguard/ethapi"
}

func (s *requestInputScan) visit(v reflect.Value, depth int) error {
	if depth > s.limits.MaxDepth {
		return requestLimitError()
	}
	// Interface slots carry Go representation, not another JSON value or
	// application nesting level. Normalize them before charging either limit.
	for v.IsValid() && v.Kind() == reflect.Interface {
		if v.IsNil() {
			v = reflect.Value{}
			break
		}
		v = v.Elem()
	}
	if err := s.addItems(1); err != nil {
		return err
	}
	if !v.IsValid() {
		return s.addBytes(4)
	}
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return s.addBytes(4)
	}
	if v.CanInterface() && v.Type() == reflect.TypeOf((*big.Int)(nil)) {
		n := v.Interface().(*big.Int)
		return s.addBytes(uint64(n.BitLen()) + 8)
	}
	if v.CanInterface() && v.Type() == reflect.TypeOf(big.Int{}) {
		n := v.Interface().(big.Int)
		return s.addBytes(uint64(n.BitLen()) + 8)
	}
	if v.CanInterface() && v.Type() == reflect.TypeOf(json.RawMessage{}) {
		raw := v.Interface().(json.RawMessage)
		if err := checkRawRequest(raw, s.limits, depth); err != nil {
			return err
		}
		size, ok := requestRawSize(raw, uint64(s.limits.MaxBytes)-s.facts.InputBytes)
		if !ok {
			return requestLimitError()
		}
		return s.addBytes(size)
	}
	if !nativeJSONType(v.Type()) && (v.Type().Implements(requestMarshalerType) || v.Type().Implements(requestTextType) || v.CanAddr() && (v.Addr().Type().Implements(requestMarshalerType) || v.Addr().Type().Implements(requestTextType))) {
		s.facts.Opaque = true
		return nil
	}
	if v.Type().Implements(requestZeroType) || reflect.PointerTo(v.Type()).Implements(requestZeroType) {
		s.facts.Opaque = true
	}
	switch v.Kind() {
	case reflect.Pointer:
		return s.visit(v.Elem(), depth+1)
	case reflect.String:
		size, ok := requestStringSize(v.String(), uint64(s.limits.MaxBytes)-s.facts.InputBytes)
		if !ok {
			return requestLimitError()
		}
		return s.addBytes(size)
	case reflect.Bool:
		return s.addBytes(5)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr, reflect.Float32, reflect.Float64:
		return s.addBytes(32)
	case reflect.Array, reflect.Slice:
		if v.Kind() == reflect.Slice && v.IsNil() {
			return s.addBytes(4)
		}
		if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
			if uint64(v.Len()) > uint64(s.limits.MaxBytes) {
				return requestLimitError()
			}
			return s.addBytes((uint64(v.Len())+2)/3*4 + 2)
		}
		if uint64(v.Len()) > s.limits.MaxItems-s.facts.Items {
			return requestLimitError()
		}
		if err := s.addBytes(2 + uint64(v.Len())); err != nil {
			return err
		}
		for i := 0; i < v.Len(); i++ {
			if err := s.visit(v.Index(i), depth+1); err != nil {
				return err
			}
		}
	case reflect.Map:
		if !requestMapKeySupported(v.Type().Key()) {
			return fmt.Errorf("unsupported JSON map key: %w", rpc.ErrInvalidRequest)
		}
		if v.IsNil() {
			return s.addBytes(4)
		}
		if v.Len() > 0 && (v.Type().Key().Size() > uintptr(s.limits.MaxBytes) || v.Type().Elem().Size() > uintptr(s.limits.MaxBytes)) {
			return requestLimitError()
		}
		if uint64(v.Len()) > s.limits.MaxItems-s.facts.Items {
			return requestLimitError()
		}
		if err := s.addBytes(2 + uint64(v.Len())*2); err != nil {
			return err
		}
		it := v.MapRange()
		for it.Next() {
			if err := s.visit(it.Key(), depth+1); err != nil {
				return err
			}
			if err := s.visit(it.Value(), depth+1); err != nil {
				return err
			}
		}
	case reflect.Struct:
		if err := s.addBytes(2); err != nil {
			return err
		}
		native := nativeJSONType(v.Type())
		for i := 0; i < v.NumField(); i++ {
			field := v.Type().Field(i)
			if field.PkgPath != "" {
				continue
			}
			jsonTag := field.Tag.Get("json")
			if int64(len(jsonTag)) > s.limits.MaxBytes {
				return requestLimitError()
			}
			options := requestFieldTag(jsonTag)
			if options.omit && !native {
				continue
			}
			tag := options.name
			if tag == "" || options.omit {
				tag = field.Name
			}
			size, ok := requestStringSize(tag, uint64(s.limits.MaxBytes)-s.facts.InputBytes)
			if !ok {
				return requestLimitError()
			}
			if err := s.addBytes(size + 2); err != nil {
				return err
			}
			if options.quoted {
				if err := s.addBytes(8); err != nil {
					return err
				}
				value := v.Field(i)
				for value.Kind() == reflect.Pointer && !value.IsNil() {
					value = value.Elem()
				}
				if value.Kind() == reflect.String {
					if uint64(value.Len()) > uint64(s.limits.MaxBytes)/12 {
						return requestLimitError()
					}
					if err := s.addBytes(uint64(value.Len()) * 12); err != nil {
						return err
					}
				}
			}
			if err := s.visit(v.Field(i), depth+1); err != nil {
				return err
			}
		}
	default:
		// Opaque custom values are interpreted exactly once by their marshaler.
		return fmt.Errorf("request contains unsupported JSON value: %w", rpc.ErrInvalidRequest)
	}
	return nil
}

// requestStringSize matches encoding/json's HTML-escaped string width without
// allocating the escaped value. The remaining limit stops the scan early.
func requestStringSize(value string, remaining uint64) (uint64, bool) {
	n := uint64(2)
	if n > remaining || uint64(len(value)) > remaining-n {
		return 0, false
	}
	for i := 0; i < len(value); {
		b := value[i]
		width := uint64(1)
		switch {
		case b == '"' || b == '\\':
			width = 2
			i++
		case b == '<' || b == '>' || b == '&':
			width = 6
			i++
		case b < 0x20:
			width = 6
			if b == '\b' || b == '\f' || b == '\n' || b == '\r' || b == '\t' {
				width = 2
			}
			i++
		case b < utf8.RuneSelf:
			i++
		default:
			r, size := utf8.DecodeRuneInString(value[i:])
			width = uint64(size)
			if r == utf8.RuneError && size == 1 || r == '\u2028' || r == '\u2029' {
				width = 6
			}
			i += size
		}
		if width > remaining-n {
			return 0, false
		}
		n += width
	}
	return n, true
}

// Raw JSON is already quoted and escaped. Account only for HTML and line
// separator expansion that encoding/json adds while compacting its product;
// charging every byte six times rejects safe ASCII snapshots unnecessarily.
func requestRawSize(raw []byte, remaining uint64) (uint64, bool) {
	size := uint64(len(raw))
	if size > remaining {
		return 0, false
	}
	for i := 0; i < len(raw); i++ {
		growth := uint64(0)
		switch raw[i] {
		case '<', '>', '&':
			growth = 5
		default:
			if raw[i] >= utf8.RuneSelf {
				r, width := utf8.DecodeRune(raw[i:])
				if r == '\u2028' || r == '\u2029' {
					growth = 3
				}
				i += width - 1
			}
		}
		if growth > remaining-size {
			return 0, false
		}
		size += growth
	}
	return size, true
}

// checkRawRequest bounds a marshaler product before a JSON decoder/compactor
// may allocate a nesting stack or copy the bytes. Syntax is checked separately.
func checkRawRequest(raw []byte, l RequestLimits, baseDepth int) error {
	if int64(len(raw)) > l.MaxBytes {
		return requestLimitError()
	}
	depth, quoted, escaped, scalar, items := baseDepth, false, false, false, uint64(0)
	for _, b := range raw {
		if quoted {
			if escaped {
				escaped = false
			} else if b == '\\' {
				escaped = true
			} else if b == '"' {
				quoted = false
			}
			continue
		}
		switch b {
		case '"':
			quoted = true
			items++
			scalar = false
		case '[', '{':
			depth++
			items++
			scalar = false
			if depth > l.MaxDepth {
				return requestLimitError()
			}
		case ']', '}':
			depth--
			scalar = false
		case ',', ':', ' ', '\t', '\r', '\n':
			scalar = false
		default:
			if !scalar {
				items++
				scalar = true
			}
		}
		if items > l.MaxItems {
			return requestLimitError()
		}
	}
	return nil
}

func requestValidTag(tag string) bool {
	for _, r := range tag {
		if !strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", r) && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func controlledRequestMarshaler(t reflect.Type) bool {
	return nativeJSONType(t) || t == reflect.TypeOf(big.Int{}) || t == reflect.TypeOf((*big.Int)(nil))
}

func requestMapKeySupported(t reflect.Type) bool {
	if t.Implements(requestTextType) {
		return true
	}
	switch t.Kind() {
	case reflect.String, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return true
	}
	return false
}

// Parse only known field options while borrowing the tag string. A long
// option list never allocates one substring slot per comma.
type requestJSONTag struct {
	name                              string
	omit, omitEmpty, omitZero, quoted bool
}

func requestFieldTag(tag string) requestJSONTag {
	if tag == "-" {
		return requestJSONTag{omit: true}
	}
	name, options, _ := strings.Cut(tag, ",")
	if !requestValidTag(name) {
		name = ""
	}
	result := requestJSONTag{name: name}
	for options != "" {
		var option string
		option, options, _ = strings.Cut(options, ",")
		switch option {
		case "omitempty":
			result.omitEmpty = true
		case "omitzero":
			result.omitZero = true
		case "string":
			result.quoted = true
		}
	}
	return result
}
