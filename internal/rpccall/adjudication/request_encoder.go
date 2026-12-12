package adjudication

import (
	"context"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strconv"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

// FreezeParamsBounded is the controlled snapshot path. The pure input check
// precedes library serialization; user marshaler products are checked before
// encoding/json can compact, HTML-escape or copy them into library storage.
func FreezeParamsBounded(params []any, limits RequestLimits) ([]any, json.RawMessage, error) {
	return FreezeParamsBoundedWithScope(params, limits, nil)
}

// FreezeParamsBoundedWithScope uses the same snapshot implementation while
// releasing a managed leaf permit around arbitrary user callbacks.
func FreezeParamsBoundedWithScope(params []any, limits RequestLimits, scope *ProcessingScope) ([]any, json.RawMessage, error) {
	_, err := CheckRequestInput(params, limits)
	if err != nil {
		return nil, nil, err
	}
	if params == nil {
		return nil, nil, nil
	}
	enc := boundedRequestEncoder{limits: limits, scope: scope}
	snapshot, err := enc.params(params)
	if err != nil {
		// Error classification can invoke a user error's Is or Unwrap hooks.
		// Like the marshaler itself, those hooks must run outside the leaf D.
		var passthrough bool
		if resumeErr := scope.Outside(func() error {
			passthrough = errors.Is(err, rpc.ErrMemoryBudget) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
			return nil
		}); resumeErr != nil {
			return nil, nil, errors.Join(err, resumeErr)
		}
		if passthrough {
			return nil, nil, err
		}
		return nil, nil, boundedRequestEncodingError{cause: err}
	}
	if err := checkRawParams(snapshot, limits); err != nil {
		return nil, nil, err
	}
	snapshot = snapshot[:len(snapshot):len(snapshot)]
	// A bounded top-level syntax scan finds views without unmarshaling/copying
	// the values or invoking a custom marshaler a second time.
	spans := requestArraySpans(snapshot)
	frozen := make([]any, len(spans))
	for i, span := range spans {
		frozen[i] = json.RawMessage(snapshot[span[0]:span[1]:span[1]])
	}
	return frozen, snapshot, nil
}

type boundedRequestEncoder struct {
	limits RequestLimits
	scope  *ProcessingScope
}

func (e *boundedRequestEncoder) append(dst, part []byte, limit int) ([]byte, error) {
	if len(part) > limit-len(dst) {
		return nil, requestLimitError()
	}
	if len(dst)+len(part) > cap(dst) {
		capacity := max(len(dst)+len(part), min(limit, max(16, cap(dst)*2)))
		next := make([]byte, len(dst), capacity)
		copy(next, dst)
		dst = next
	}
	return append(dst, part...), nil
}

func (e *boundedRequestEncoder) raw(raw []byte, limit, depth int) ([]byte, error) {
	if len(raw) > limit {
		return nil, requestLimitError()
	}
	limits := e.limits
	limits.MaxBytes = int64(limit)
	if err := checkRawRequest(raw, limits, depth); err != nil {
		return nil, err
	}
	if _, ok := requestRawSize(raw, uint64(limit)); !ok {
		return nil, requestLimitError()
	}
	return json.Marshal(json.RawMessage(raw))
}

func (e *boundedRequestEncoder) quoted(text string, limit int) ([]byte, error) {
	if _, ok := requestStringSize(text, uint64(max(0, limit))); !ok {
		return nil, requestLimitError()
	}
	return json.Marshal(text)
}

func (e *boundedRequestEncoder) value(v reflect.Value, limit, depth int) ([]byte, error) {
	if limit < 0 || depth > e.limits.MaxDepth {
		return nil, requestLimitError()
	}
	if !v.IsValid() {
		return e.nullValue(limit)
	}
	for v.Kind() == reflect.Interface {
		if v.IsNil() {
			return e.nullValue(limit)
		}
		v = v.Elem()
	}
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return e.nullValue(limit)
	}
	info := classifyRequestType(v.Type())
	if info.needsPreflight() {
		if err := e.checkValue(v, limit, depth); err != nil {
			return nil, err
		}
	}
	if info.kind == requestValueJSONNumber && v.CanInterface() {
		return e.marshalLimited(v.Interface(), limit)
	}
	if raw, handled, err := e.marshalCustom(v, info, limit, depth); handled {
		return raw, err
	}
	switch info.kind {
	case requestValuePointer, requestValueBigIntPtr:
		return e.value(v.Elem(), limit, depth+1)
	case requestValueString, requestValueJSONNumber:
		return e.quoted(v.String(), limit)
	case requestValueByteSlice:
		return e.encodeByteSlice(v, limit, depth)
	case requestValueSlice, requestValueArray, requestValueRawMessage:
		return e.encodeSequence(v, info.kind != requestValueArray, limit, depth)
	case requestValueMap:
		return e.encodeMap(v, limit, depth)
	case requestValueStruct, requestValueBigInt:
		return e.encodeStruct(v, limit, depth)
	default:
		if !v.CanInterface() {
			return nil, fmt.Errorf("inaccessible JSON field")
		}
		return e.marshalLimited(v.Interface(), limit)
	}
}

func (e *boundedRequestEncoder) nullValue(limit int) ([]byte, error) {
	if limit < 4 {
		return nil, requestLimitError()
	}
	return []byte("null"), nil
}

func (e *boundedRequestEncoder) marshalLimited(v any, limit int) ([]byte, error) {
	raw, err := json.Marshal(v)
	if len(raw) > limit {
		return nil, requestLimitError()
	}
	return raw, err
}

func (e *boundedRequestEncoder) marshalCustom(v reflect.Value, info requestTypeInfo, limit, depth int) ([]byte, bool, error) {
	if marshaler := requestJSONMarshaler(v, info); marshaler != nil {
		var raw []byte
		err := e.userCallback(info, func() error { var err error; raw, err = marshaler.MarshalJSON(); return err })
		if err != nil {
			return nil, true, err
		}
		encoded, err := e.raw(raw, limit, depth)
		return encoded, true, err
	}
	if text := requestTextMarshaler(v, info); text != nil {
		var raw []byte
		err := e.userCallback(info, func() error { var err error; raw, err = text.MarshalText(); return err })
		if err != nil {
			return nil, true, err
		}
		if len(raw) > limit {
			return nil, true, requestLimitError()
		}
		encoded, err := e.quoted(string(raw), limit)
		return encoded, true, err
	}
	return nil, false, nil
}

func requestJSONMarshaler(v reflect.Value, info requestTypeInfo) json.Marshaler {
	if v.CanAddr() && info.has(requestTypePtrJSONMarshaler) {
		if addr := v.Addr(); addr.CanInterface() {
			return addr.Interface().(json.Marshaler)
		}
	}
	if info.has(requestTypeJSONMarshaler) && v.CanInterface() {
		return v.Interface().(json.Marshaler)
	}
	return nil
}

func requestTextMarshaler(v reflect.Value, info requestTypeInfo) encoding.TextMarshaler {
	if v.CanAddr() && info.has(requestTypePtrTextMarshaler) {
		if addr := v.Addr(); addr.CanInterface() {
			return addr.Interface().(encoding.TextMarshaler)
		}
	}
	if info.has(requestTypeTextMarshaler) && v.CanInterface() {
		return v.Interface().(encoding.TextMarshaler)
	}
	return nil
}

func (e *boundedRequestEncoder) encodeByteSlice(v reflect.Value, limit, depth int) ([]byte, error) {
	if v.IsNil() {
		return e.nullValue(limit)
	}
	if v.CanInterface() {
		if uint64(v.Len()) > uint64(max(0, limit)) || (uint64(v.Len())+2)/3*4+2 > uint64(max(0, limit)) {
			return nil, requestLimitError()
		}
		return e.marshalLimited(v.Interface(), limit)
	}
	return e.encodeSequence(v, true, limit, depth)
}

func (e *boundedRequestEncoder) encodeSequence(v reflect.Value, isSlice bool, limit, depth int) ([]byte, error) {
	if isSlice && v.IsNil() {
		return e.nullValue(limit)
	}
	out := []byte{'['}
	for i := range v.Len() {
		if i > 0 {
			var err error
			out, err = e.append(out, []byte{','}, limit)
			if err != nil {
				return nil, err
			}
		}
		raw, err := e.value(v.Index(i), limit-len(out)-1, depth+1)
		if err != nil {
			return nil, err
		}
		out, err = e.append(out, raw, limit)
		if err != nil {
			return nil, err
		}
	}
	return e.append(out, []byte{']'}, limit)
}

func (e *boundedRequestEncoder) encodeMap(v reflect.Value, limit, depth int) ([]byte, error) {
	if !requestMapKeySupported(v.Type().Key()) {
		return nil, fmt.Errorf("unsupported JSON map key")
	}
	if v.Len() > 0 && (v.Type().Key().Size() > uintptr(max(0, limit)) || v.Type().Elem().Size() > uintptr(max(0, limit))) {
		return nil, requestLimitError()
	}
	if v.IsNil() {
		return e.nullValue(limit)
	}
	type member struct {
		key   string
		value reflect.Value
	}
	members := make([]member, 0, v.Len())
	keyRemaining := limit - 2
	it := v.MapRange()
	for it.Next() {
		if uint64(len(members)) >= e.limits.MaxItems || uint64(v.Len()) > e.limits.MaxItems {
			return nil, requestLimitError()
		}
		key, err := requestMapKey(it.Key(), keyRemaining, e.scope)
		if err != nil {
			return nil, err
		}
		if uint64(v.Len()) > e.limits.MaxItems {
			return nil, requestLimitError()
		}
		width, ok := requestStringSize(key, uint64(max(0, keyRemaining)))
		if !ok || width+2 > uint64(max(0, keyRemaining)) {
			return nil, requestLimitError()
		}
		keyRemaining -= int(width) + 2
		members = append(members, member{key, it.Value()})
	}
	sort.Slice(members, func(i, j int) bool { return members[i].key < members[j].key })
	out := []byte{'{'}
	for i, m := range members {
		if i > 0 {
			var err error
			out, err = e.append(out, []byte{','}, limit)
			if err != nil {
				return nil, err
			}
		}
		key, err := e.quoted(m.key, limit-len(out)-2)
		if err != nil {
			return nil, err
		}
		out, err = e.append(out, key, limit)
		if err != nil {
			return nil, err
		}
		out, err = e.append(out, []byte{':'}, limit)
		if err != nil {
			return nil, err
		}
		raw, err := e.value(m.value, limit-len(out)-1, depth+1)
		if err != nil {
			return nil, err
		}
		out, err = e.append(out, raw, limit)
		if err != nil {
			return nil, err
		}
	}
	return e.append(out, []byte{'}'}, limit)
}

func (e *boundedRequestEncoder) encodeStruct(v reflect.Value, limit, depth int) ([]byte, error) {
	fields, err := requestStructFields(v, e.limits.MaxItems, e.limits.MaxDepth-depth, limit)
	if err != nil {
		return nil, err
	}
	out := []byte{'{'}
	used := 0
	for _, f := range fields {
		if f.absent {
			continue
		}
		if f.omitZero {
			if err := e.checkValue(f.value, limit-len(out)-1, depth+1); err != nil {
				return nil, err
			}
		}
		zero := false
		if f.omitZero {
			zero, err = requestZero(f.value, limit-len(out)-1, e.scope)
			if err != nil {
				return nil, err
			}
		}
		if f.omitEmpty && requestEmpty(f.value) || zero {
			continue
		}
		if used > 0 {
			out, err = e.append(out, []byte{','}, limit)
			if err != nil {
				return nil, err
			}
		}
		key, err := e.quoted(f.name, limit-len(out)-2)
		if err != nil {
			return nil, err
		}
		out, err = e.append(out, key, limit)
		if err != nil {
			return nil, err
		}
		out, err = e.append(out, []byte{':'}, limit)
		if err != nil {
			return nil, err
		}
		raw, err := e.value(f.value, limit-len(out)-1, depth+1)
		if err != nil {
			return nil, err
		}
		if f.quoted && requestStringOption(f.value) {
			raw, err = e.quoted(string(raw), limit-len(out)-1)
			if err != nil {
				return nil, err
			}
		}
		out, err = e.append(out, raw, limit)
		if err != nil {
			return nil, err
		}
		used++
	}
	return e.append(out, []byte{'}'}, limit)
}

func requestMapKey(v reflect.Value, limit int, scope *ProcessingScope) (string, error) {
	if v.Kind() == reflect.String {
		return v.String(), nil
	}
	if v.CanInterface() {
		if m, ok := v.Interface().(encoding.TextMarshaler); ok {
			if v.Kind() == reflect.Pointer && v.IsNil() {
				return "", nil
			}
			var raw []byte
			err := scope.Outside(func() error { var err error; raw, err = m.MarshalText(); return err })
			if err != nil {
				return "", err
			}
			if _, ok := requestStringBytesSize(raw, limit); !ok {
				return "", requestLimitError()
			}
			return string(raw), nil
		}
	}
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return strconv.FormatUint(v.Uint(), 10), nil
	}
	return "", fmt.Errorf("unsupported JSON map key")
}

type requestJSONField struct {
	name                                        string
	value                                       reflect.Value
	depth                                       int
	tagged, omitEmpty, omitZero, quoted, absent bool
	order                                       int
}

func requestStructFields(v reflect.Value, maxItems uint64, maxDepth, metadataBytes int) ([]requestJSONField, error) {
	var fields []requestJSONField
	var visit func(reflect.Value, reflect.Type, int, bool) error
	path := make(map[reflect.Type]bool)
	visit = func(v reflect.Value, typ reflect.Type, depth int, absent bool) error {
		if path[typ] {
			return nil
		}
		path[typ] = true
		defer delete(path, typ)
		if depth > maxDepth {
			return requestLimitError()
		}
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			var value reflect.Value
			if v.IsValid() {
				value = v.Field(i)
			}
			base := field.Type
			for base.Kind() == reflect.Pointer {
				base = base.Elem()
			}
			if field.PkgPath != "" && !(field.Anonymous && base.Kind() == reflect.Struct) {
				continue
			}
			options, skip, err := requestStructFieldRule(field, int64(metadataBytes), false)
			if err != nil {
				return err
			}
			if skip {
				continue
			}
			name := options.name
			if field.Anonymous && name == "" && base.Kind() == reflect.Struct {
				missing := absent
				for value.IsValid() && value.Kind() == reflect.Pointer {
					if value.IsNil() {
						value = reflect.Value{}
						missing = true
						break
					}
					value = value.Elem()
				}
				if err := visit(value, base, depth+1, missing); err != nil {
					return err
				}
				continue
			}
			tagged := name != ""
			if name == "" {
				name = field.Name
			}
			f := requestJSONField{name: name, value: value, depth: depth, tagged: tagged, order: len(fields), absent: absent, omitEmpty: options.omitEmpty, omitZero: options.omitZero, quoted: options.quoted}
			if uint64(len(fields)) >= maxItems {
				return requestLimitError()
			}
			fields = append(fields, f)
		}
		return nil
	}
	if err := visit(v, v.Type(), 0, false); err != nil {
		return nil, err
	}
	// At the shallowest depth a single tagged declaration wins. Ambiguous
	// declarations are omitted, matching encoding/json's embedding rules.
	selected := make([]requestJSONField, 0, len(fields))
	byName := make(map[string][]requestJSONField, len(fields))
	for _, f := range fields {
		byName[f.name] = append(byName[f.name], f)
	}
	for _, group := range byName {
		minDepth := group[0].depth
		for _, f := range group {
			minDepth = min(minDepth, f.depth)
		}
		var winner requestJSONField
		count, tagged := 0, 0
		for _, f := range group {
			if f.depth != minDepth {
				continue
			}
			count++
			if f.tagged {
				winner = f
				tagged++
			} else if tagged == 0 {
				winner = f
			}
		}
		if count == 1 || tagged == 1 {
			selected = append(selected, winner)
		}
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].order < selected[j].order })
	return selected, nil
}

func requestEmpty(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return v.Len() == 0
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr, reflect.Float32, reflect.Float64, reflect.Interface, reflect.Pointer:
		return v.IsZero()
	}
	return false
}

var requestMarshalerType = reflect.TypeOf((*json.Marshaler)(nil)).Elem()

var requestTextType = reflect.TypeOf((*encoding.TextMarshaler)(nil)).Elem()

var requestZeroType = reflect.TypeOf((*interface{ IsZero() bool })(nil)).Elem()

func requestZero(v reflect.Value, limit int, scope *ProcessingScope) (bool, error) {
	info := classifyRequestType(v.Type())
	var zeroer interface{ IsZero() bool }
	if info.has(requestTypeZeroer) && v.CanInterface() {
		if (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) && v.IsNil() {
			return true, nil
		}
		if v.Kind() == reflect.Interface && v.Elem().Kind() == reflect.Pointer && v.Elem().IsNil() {
			return true, nil
		}
		if v.CanAddr() && info.has(requestTypePtrZeroer) && v.Addr().CanInterface() {
			zeroer = v.Addr().Interface().(interface{ IsZero() bool })
		} else {
			zeroer = v.Interface().(interface{ IsZero() bool })
		}
	} else if info.has(requestTypePtrZeroer) {
		if !v.CanAddr() {
			if v.Type().Size() > uintptr(max(0, limit)) {
				return false, requestLimitError()
			}
			copy := reflect.New(v.Type()).Elem()
			copy.Set(v)
			v = copy
		}
		if v.Addr().CanInterface() {
			zeroer = v.Addr().Interface().(interface{ IsZero() bool })
		}
	}
	if zeroer == nil {
		return v.IsZero(), nil
	}
	if info.isControlled() {
		return zeroer.IsZero(), nil
	}
	var zero bool
	err := scope.Outside(func() error { zero = zeroer.IsZero(); return nil })
	return zero, err
}

func requestStringOption(v reflect.Value) bool {
	info := classifyRequestType(v.Type())
	if info.hasMarshaler(v.CanAddr()) {
		return false
	}
	if v.Kind() == reflect.Pointer && v.Type().Name() == "" {
		if v.IsNil() {
			return false
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr, reflect.Float32, reflect.Float64, reflect.String:
		return true
	}
	return false
}

func requestArraySpans(raw []byte) [][2]int {
	var spans [][2]int
	depth := 0
	quoted, escaped := false, false
	start := 1
	for i := 1; i < len(raw)-1; i++ {
		b := raw[i]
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
		if b == '"' {
			quoted = true
			continue
		}
		switch b {
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		case ',':
			if depth == 0 {
				spans = append(spans, [2]int{start, i})
				start = i + 1
			}
		}
	}
	if len(raw) > 2 {
		spans = append(spans, [2]int{start, len(raw) - 1})
	}
	return spans
}

// The parameter container itself is fixed metadata, not an input item or an
// extra application nesting level. Check its children as one aggregate before
// any semantic decoder builds a tree from the snapshot.
func checkRawParams(snapshot []byte, limits RequestLimits) error {
	if len(snapshot) < 2 {
		return fmt.Errorf("invalid request snapshot: %w", rpc.ErrInvalidRequest)
	}
	if err := checkRawRequest(snapshot[1:len(snapshot)-1], limits, 0); err != nil {
		return err
	}
	if err := jsonsafe.ValidateParams(snapshot); err != nil {
		return fmt.Errorf("invalid request snapshot: %w: %w", rpc.ErrInvalidRequest, err)
	}
	return nil
}

func (e *boundedRequestEncoder) checkValue(v reflect.Value, remaining, depth int) error {
	if remaining <= 0 {
		return requestLimitError()
	}
	limits := e.limits
	limits.MaxBytes = int64(remaining)
	scan := requestInputScan{limits: limits}
	return scan.visit(v, depth)
}

func (e *boundedRequestEncoder) params(params []any) ([]byte, error) {
	limit := int(e.limits.MaxBytes)
	out := []byte{'['}
	for i, value := range params {
		if i > 0 {
			var err error
			out, err = e.append(out, []byte{','}, limit)
			if err != nil {
				return nil, err
			}
		}
		raw, err := e.value(reflect.ValueOf(value), limit-len(out)-1, 0)
		if err != nil {
			return nil, err
		}
		out, err = e.append(out, raw, limit)
		if err != nil {
			return nil, err
		}
	}
	return e.append(out, []byte{']'}, limit)
}

type boundedRequestEncodingError struct{ cause error }

func (boundedRequestEncodingError) Error() string { return "rpc: request encoding failed" }

func (e boundedRequestEncodingError) Unwrap() []error { return []error{rpc.ErrInvalidRequest, e.cause} }

// A text-key callback's returned bytes remain user-owned until this check.
// Converting to string afterwards copies at most the remaining aggregate cap.
func requestStringBytesSize(raw []byte, limit int) (int, bool) {
	if len(raw) > limit {
		return 0, false
	}
	// A conservative 6x bound avoids a library copy just to measure quoting.
	if len(raw) > (max(0, limit)-2)/6 {
		return 0, false
	}
	return len(raw)*6 + 2, true
}

func (e *boundedRequestEncoder) userCallback(info requestTypeInfo, callback func() error) error {
	if info.isControlled() || info.kind == requestValueRawMessage {
		return callback()
	}
	return e.scope.Outside(callback)
}
