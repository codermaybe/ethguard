package adjudication

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

// FrozenRequest owns the JSON semantics and wire slots of one invocation.
// Request views are read-only. Only declared slots can be rewritten;
// unchanged slots retain their original bytes and semantics.
type FrozenRequest struct {
	method   string
	params   []any
	wire     []any
	snapshot json.RawMessage
	limits   RequestLimits
	dirty    bool
}

func FreezeRequest(req rpc.Request, limits RequestLimits) (*FrozenRequest, error) {
	wire, snapshot, err := FreezeParamsBounded(req.Params, limits)
	if err != nil {
		return nil, err
	}
	var params []any
	if snapshot != nil {
		if err := decodeRequestJSON(snapshot, &params); err != nil {
			return nil, err
		}
	}
	return &FrozenRequest{method: req.Method, params: params, wire: wire, snapshot: snapshot, limits: limits}, nil
}

func decodeRequestJSON(raw []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(dst); err != nil {
		return fmt.Errorf("decode request parameters: %v: %w", err, rpc.ErrInvalidRequest)
	}
	return nil
}

// Request borrows immutable JSON values, including nested objects and arrays.
func (f *FrozenRequest) Request() rpc.Request {
	return rpc.Request{Method: f.method, Params: f.params}
}

// RequestView borrows the already-owned semantic values and raw slots read-only.
// Validators return only an error, never a replacement request.
type RequestView struct {
	request rpc.Request
	wire    []any
}

func (f *FrozenRequest) View() RequestView { return RequestView{request: f.Request(), wire: f.wire} }
func (v RequestView) Request() rpc.Request { return v.request }

// ParamJSON borrows a validated parameter without another encode/decode pass.
func (v RequestView) ParamJSON(index int) json.RawMessage {
	if index < 0 || index >= len(v.wire) {
		return nil
	}
	return v.wire[index].(json.RawMessage)
}

// RequestParamPreparation declares one method-owned slot that can be normalized.
// Prepare receives validated JSON and returns nil to keep the existing slot.
type RequestParamPreparation struct {
	Position int
	Prepare  func(context.Context, RequestView) (json.RawMessage, error)
}

func (f *FrozenRequest) PrepareMethod(ctx context.Context, plan ReadPlan) (bool, error) {
	if plan.ValidateRequest != nil {
		if err := plan.ValidateRequest(ctx, f.View()); err != nil {
			return false, err
		}
	}
	if plan.PrepareParam == nil {
		return false, nil
	}
	raw, err := plan.PrepareParam.Prepare(ctx, f.View())
	if err != nil || raw == nil {
		return false, err
	}
	pos := plan.PrepareParam.Position
	if pos < 0 || pos >= len(f.params) {
		return false, fmt.Errorf("method preparation position %d is invalid: %w", pos, rpc.ErrInvalidReadPlan)
	}
	if err := f.setParam(pos, raw); err != nil {
		return false, err
	}
	return true, nil
}

// ApplyReferenceDefault inserts the declared default in the owned slot table.
func (f *FrozenRequest) ApplyReferenceDefault(plan ReadPlan) error {
	if !plan.referenceDefaultNeeded(f.Request()) {
		return nil
	}
	return f.setParam(plan.Reference.Positions[0], plan.Reference.DefaultTag)
}

// PrepareWithReference commits all reference slots together. The second result
// reports whether this step wrote any slots, independently of the pin text.
func (f *FrozenRequest) PrepareWithReference(plan ReadPlan, ref rpc.ReferenceEvidence, refOK bool, basis Basis) (pin string, changed bool, err error) {
	next := *f
	next.dirty = false // Ignore earlier changes only on the tentative copy.
	pin, err = plan.rewriteReference(f.Request(), ref, refOK, basis, next.setParam)
	if err != nil {
		return "", false, err
	}
	if next.dirty {
		*f = next
	}
	return pin, next.dirty, nil
}

func (f *FrozenRequest) setParam(pos int, value any) error {
	if pos < 0 || pos > len(f.params) {
		return fmt.Errorf("request parameter position %d is invalid: %w", pos, rpc.ErrInvalidReadPlan)
	}
	// Leave room for the other unchanged slots and JSON array punctuation.
	// Check the new slot's byte allowance before making it visible to readers.
	size := 2
	count := len(f.wire)
	if pos == count {
		count++
	}
	if count > 0 {
		size += count - 1
	}
	for i, slot := range f.wire {
		if i != pos {
			size += len(slot.(json.RawMessage))
		}
	}
	encoder := boundedRequestEncoder{limits: f.limits}
	raw, err := encoder.value(reflect.ValueOf(value), int(f.limits.MaxBytes)-size, 0)
	if err != nil {
		return err
	}
	if _, isRaw := value.(json.RawMessage); isRaw {
		if err := jsonsafe.Validate(raw); err != nil {
			return fmt.Errorf("invalid prepared parameter: %w: %w", rpc.ErrInvalidRequest, err)
		}
		value = nil
		if err := decodeRequestJSON(raw, &value); err != nil {
			return err
		}
	}
	f.params, f.wire = slices.Clone(f.params), slices.Clone(f.wire)
	if pos == len(f.params) {
		f.params = append(f.params, value)
		f.wire = append(f.wire, json.RawMessage(raw))
	} else {
		f.params[pos], f.wire[pos] = value, json.RawMessage(raw)
	}
	f.dirty = true
	return nil
}

// Wire joins the final slots once. Both transport parameters and audit bytes
// borrow this final snapshot; no user callback or semantic decoder runs here.
func (f *FrozenRequest) Wire() ([]any, json.RawMessage, error) {
	if !f.dirty {
		return f.wire, f.snapshot, nil
	}
	size := 2
	for i, slot := range f.wire {
		if i > 0 {
			size++
		}
		size += len(slot.(json.RawMessage))
	}
	if int64(size) > f.limits.MaxBytes {
		return nil, nil, requestLimitError()
	}
	raw := make([]byte, 0, size)
	raw = append(raw, '[')
	wire := make([]any, len(f.wire))
	for i, slot := range f.wire {
		if i > 0 {
			raw = append(raw, ',')
		}
		start := len(raw)
		raw = append(raw, slot.(json.RawMessage)...)
		wire[i] = json.RawMessage(raw[start:len(raw):len(raw)])
	}
	raw = append(raw, ']')
	if err := checkRawParams(raw, f.limits); err != nil {
		return nil, nil, err
	}
	f.wire, f.snapshot, f.dirty = wire, raw, false
	return f.wire, f.snapshot, nil
}
