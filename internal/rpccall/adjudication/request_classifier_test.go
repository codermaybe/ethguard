package adjudication

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/rpc"
)

type panicMarshaler struct{}

func (panicMarshaler) MarshalJSON() ([]byte, error) {
	panic("MarshalJSON must not be called during type classification or input scan")
}

type panicPtrMarshaler struct{}

func (*panicPtrMarshaler) MarshalJSON() ([]byte, error) {
	panic("(*panicPtrMarshaler).MarshalJSON must not be called during type classification or input scan")
}

type panicTextMarshaler struct{}

func (panicTextMarshaler) MarshalText() ([]byte, error) {
	panic("MarshalText must not be called during type classification or input scan")
}

type panicPtrTextMarshaler struct{}

func (*panicPtrTextMarshaler) MarshalText() ([]byte, error) {
	panic("(*panicPtrTextMarshaler).MarshalText must not be called during type classification or input scan")
}

type panicZeroer struct{}

func (panicZeroer) IsZero() bool {
	panic("IsZero must not be called during type classification or input scan")
}

type panicPtrZeroer struct{}

func (*panicPtrZeroer) IsZero() bool {
	panic("(*panicPtrZeroer).IsZero must not be called during type classification or input scan")
}

type countedJSONMarshaler struct {
	calls *int
	raw   string
	err   error
}

func (m *countedJSONMarshaler) MarshalJSON() ([]byte, error) {
	*m.calls++
	if m.err != nil {
		return nil, m.err
	}
	return []byte(m.raw), nil
}

type countedTextMarshaler struct {
	calls *int
	text  string
	err   error
}

func (m *countedTextMarshaler) MarshalText() ([]byte, error) {
	*m.calls++
	if m.err != nil {
		return nil, m.err
	}
	return []byte(m.text), nil
}

type countedZeroValue struct {
	calls *int
	zero  bool
	value string
}

func (z *countedZeroValue) IsZero() bool {
	*z.calls++
	return z.zero
}

func TestClassifyRequestTypeIsPureAndZeroAlloc(t *testing.T) {
	nativeData := ethapi.Data("0x01")
	nativeMsg := ethapi.CallMsg{Input: &nativeData}

	cases := []struct {
		name               string
		typ                reflect.Type
		wantKind           requestValueKind
		wantNative         bool
		wantControlled     bool
		wantJSON           bool
		wantPtrJSON        bool
		wantText           bool
		wantPtrText        bool
		wantZero           bool
		wantPtrZero        bool
		wantNeedsPreflight bool
	}{
		{
			name:               "bigIntPtr",
			typ:                reflect.TypeOf((*big.Int)(nil)),
			wantKind:           requestValueBigIntPtr,
			wantControlled:     true,
			wantJSON:           true,
			wantText:           true,
			wantNeedsPreflight: true,
		},
		{
			name:               "bigIntValue",
			typ:                reflect.TypeOf(big.Int{}),
			wantKind:           requestValueBigInt,
			wantControlled:     true,
			wantPtrJSON:        true,
			wantPtrText:        true,
			wantNeedsPreflight: true,
		},
		{
			name:               "rawMessage",
			typ:                reflect.TypeOf(json.RawMessage{}),
			wantKind:           requestValueRawMessage,
			wantJSON:           true,
			wantPtrJSON:        true,
			wantNeedsPreflight: true,
		},
		{
			name:     "jsonNumber",
			typ:      reflect.TypeOf(json.Number("")),
			wantKind: requestValueJSONNumber,
		},
		{
			name:               "nativeEthapiStruct",
			typ:                reflect.TypeOf(nativeMsg),
			wantKind:           requestValueStruct,
			wantNative:         true,
			wantControlled:     true,
			wantJSON:           true,
			wantPtrJSON:        true,
			wantNeedsPreflight: true,
		},
		{
			name:               "nativeEthapiPtr",
			typ:                reflect.TypeOf(&nativeData),
			wantKind:           requestValuePointer,
			wantNative:         true,
			wantControlled:     true,
			wantJSON:           true,
			wantNeedsPreflight: true,
		},
		{
			name:               "panicJSONValue",
			typ:                reflect.TypeOf(panicMarshaler{}),
			wantKind:           requestValueStruct,
			wantJSON:           true,
			wantPtrJSON:        true,
			wantNeedsPreflight: true,
		},
		{
			name:               "panicJSONPtrReceiver",
			typ:                reflect.TypeOf(panicPtrMarshaler{}),
			wantKind:           requestValueStruct,
			wantPtrJSON:        true,
			wantNeedsPreflight: true,
		},
		{
			name:               "panicTextValue",
			typ:                reflect.TypeOf(panicTextMarshaler{}),
			wantKind:           requestValueStruct,
			wantText:           true,
			wantPtrText:        true,
			wantNeedsPreflight: true,
		},
		{
			name:               "panicTextPtrReceiver",
			typ:                reflect.TypeOf(panicPtrTextMarshaler{}),
			wantKind:           requestValueStruct,
			wantPtrText:        true,
			wantNeedsPreflight: true,
		},
		{
			name:               "panicZeroValue",
			typ:                reflect.TypeOf(panicZeroer{}),
			wantKind:           requestValueStruct,
			wantZero:           true,
			wantPtrZero:        true,
			wantNeedsPreflight: true,
		},
		{
			name:               "panicZeroPtrReceiver",
			typ:                reflect.TypeOf(panicPtrZeroer{}),
			wantKind:           requestValueStruct,
			wantPtrZero:        true,
			wantNeedsPreflight: true,
		},
		{
			name:               "byteSlice",
			typ:                reflect.TypeOf([]byte(nil)),
			wantKind:           requestValueByteSlice,
			wantNeedsPreflight: true,
		},
		{
			name:               "slice",
			typ:                reflect.TypeOf([]int(nil)),
			wantKind:           requestValueSlice,
			wantNeedsPreflight: true,
		},
		{
			name:               "array",
			typ:                reflect.TypeOf([3]int{}),
			wantKind:           requestValueArray,
			wantNeedsPreflight: true,
		},
		{
			name:               "map",
			typ:                reflect.TypeOf(map[string]int(nil)),
			wantKind:           requestValueMap,
			wantNeedsPreflight: true,
		},
		{
			name:     "string",
			typ:      reflect.TypeOf(""),
			wantKind: requestValueString,
		},
		{
			name:     "bool",
			typ:      reflect.TypeOf(false),
			wantKind: requestValueBool,
		},
		{
			name:     "number",
			typ:      reflect.TypeOf(uint64(0)),
			wantKind: requestValueNumber,
		},
		{
			name:     "pointer",
			typ:      reflect.TypeOf((*int)(nil)),
			wantKind: requestValuePointer,
		},
		{
			name:     "unsupportedChan",
			typ:      reflect.TypeOf(make(chan int)),
			wantKind: requestValueUnsupported,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info := classifyRequestType(tc.typ)
			if info.kind != tc.wantKind {
				t.Fatalf("kind = %v, want %v", info.kind, tc.wantKind)
			}
			if info.isNative() != tc.wantNative {
				t.Fatalf("isNative = %v, want %v", info.isNative(), tc.wantNative)
			}
			if info.isControlled() != tc.wantControlled {
				t.Fatalf("isControlled = %v, want %v", info.isControlled(), tc.wantControlled)
			}
			if info.has(requestTypeJSONMarshaler) != tc.wantJSON {
				t.Fatalf("has(JSON) = %v, want %v", info.has(requestTypeJSONMarshaler), tc.wantJSON)
			}
			if info.has(requestTypePtrJSONMarshaler) != tc.wantPtrJSON {
				t.Fatalf("has(PtrJSON) = %v, want %v", info.has(requestTypePtrJSONMarshaler), tc.wantPtrJSON)
			}
			if info.has(requestTypeTextMarshaler) != tc.wantText {
				t.Fatalf("has(Text) = %v, want %v", info.has(requestTypeTextMarshaler), tc.wantText)
			}
			if info.has(requestTypePtrTextMarshaler) != tc.wantPtrText {
				t.Fatalf("has(PtrText) = %v, want %v", info.has(requestTypePtrTextMarshaler), tc.wantPtrText)
			}
			if info.has(requestTypeZeroer) != tc.wantZero {
				t.Fatalf("has(Zero) = %v, want %v", info.has(requestTypeZeroer), tc.wantZero)
			}
			if info.has(requestTypePtrZeroer) != tc.wantPtrZero {
				t.Fatalf("has(PtrZero) = %v, want %v", info.has(requestTypePtrZeroer), tc.wantPtrZero)
			}
			if info.needsPreflight() != tc.wantNeedsPreflight {
				t.Fatalf("needsPreflight = %v, want %v", info.needsPreflight(), tc.wantNeedsPreflight)
			}
			allocs := testing.AllocsPerRun(20, func() {
				_ = classifyRequestType(tc.typ)
			})
			if allocs != 0 {
				t.Fatalf("classifyRequestType(%v) allocated %.2f times, want 0", tc.typ, allocs)
			}
		})
	}

	// CheckRequestInput must never invoke user callbacks while marking Opaque.
	facts, err := CheckRequestInput([]any{
		panicMarshaler{},
		&panicPtrMarshaler{},
		panicTextMarshaler{},
		&panicPtrTextMarshaler{},
		panicZeroer{},
		&panicPtrZeroer{},
	}, boundedRequestLimits())
	if err != nil {
		t.Fatalf("CheckRequestInput with panic callbacks failed: %v", err)
	}
	if !facts.Opaque {
		t.Fatal("CheckRequestInput must mark user callbacks as Opaque")
	}
}

func TestRequestClassifierDifferentialCorpus(t *testing.T) {
	type corpusCase struct {
		name     string
		build    func() (params []any, checkCalls func(t *testing.T))
		limits   RequestLimits
		wantErr  error
		wantScan error
	}

	defaultLimits := boundedRequestLimits()
	bigVal := big.NewInt(1234567890)
	nativeData := ethapi.Data("0x1234")
	var nilPtr *int
	var nilSlice []int
	var nilBytes []byte
	var nilMap map[string]int

	cases := []corpusCase{
		{
			name:   "nilParams",
			limits: defaultLimits,
			build: func() ([]any, func(*testing.T)) {
				return nil, nil
			},
		},
		{
			name:   "emptyParams",
			limits: defaultLimits,
			build: func() ([]any, func(*testing.T)) {
				return []any{}, nil
			},
		},
		{
			name:   "primitivesAndNils",
			limits: defaultLimits,
			build: func() ([]any, func(*testing.T)) {
				return []any{
					nil, nilPtr, nilSlice, nilBytes, nilMap,
					true, false, int64(-42), uint64(99), 3.25,
					"hello <&> \u2028", json.Number("12345"),
					[]byte("abc"), [2]int{7, 8},
				}, nil
			},
		},
		{
			name:   "bigIntRawAndNativeEthapi",
			limits: defaultLimits,
			build: func() ([]any, func(*testing.T)) {
				return []any{
					bigVal,
					*bigVal,
					json.RawMessage(`{"a":[1,2],"b":"<tag>"}`),
					ethapi.CallMsg{Input: &nativeData},
				}, nil
			},
		},
		{
			name:   "mapsStructsAndCustomMarshalersOnce",
			limits: defaultLimits,
			build: func() ([]any, func(*testing.T)) {
				jsonCalls, textCalls, zeroCalls := 0, 0, 0
				type sample struct {
					JSON     *countedJSONMarshaler `json:"j"`
					Text     *countedTextMarshaler `json:"t"`
					OmitZero *countedZeroValue     `json:"oz,omitzero"`
					KeepZero *countedZeroValue     `json:"kz,omitzero"`
					Quoted   int                   `json:"q,string"`
					Omit     string                `json:"-"`
					Empty    string                `json:"e,omitempty"`
				}
				params := []any{
					map[boundedTextKey]any{
						2: "two",
						1: []int{1, 2, 3},
					},
					sample{
						JSON:     &countedJSONMarshaler{calls: &jsonCalls, raw: `{"k":"v"}`},
						Text:     &countedTextMarshaler{calls: &textCalls, text: "txt"},
						OmitZero: &countedZeroValue{calls: &zeroCalls, zero: true, value: "drop"},
						KeepZero: &countedZeroValue{calls: &zeroCalls, zero: false, value: "keep"},
						Quoted:   77,
						Omit:     "hidden",
					},
				}
				return params, func(t *testing.T) {
					if jsonCalls != 1 {
						t.Fatalf("MarshalJSON calls = %d, want 1", jsonCalls)
					}
					if textCalls != 1 {
						t.Fatalf("MarshalText calls = %d, want 1", textCalls)
					}
					if zeroCalls != 2 {
						t.Fatalf("IsZero calls = %d, want 2", zeroCalls)
					}
				}
			},
		},
		{
			name:   "unsupportedValueRejectedAtPreflightBeforeCallbacks",
			limits: defaultLimits,
			build: func() ([]any, func(*testing.T)) {
				jsonCalls := 0
				params := []any{
					&countedJSONMarshaler{calls: &jsonCalls, raw: `"never"`},
					make(chan int),
				}
				return params, func(t *testing.T) {
					if jsonCalls != 0 {
						t.Fatalf("callback ran %d times despite preflight unsupported value", jsonCalls)
					}
				}
			},
			wantScan: rpc.ErrInvalidRequest,
			wantErr:  rpc.ErrInvalidRequest,
		},
		{
			name:   "unsupportedMapKeyRejectedAtPreflightBeforeCallbacks",
			limits: defaultLimits,
			build: func() ([]any, func(*testing.T)) {
				jsonCalls := 0
				params := []any{
					&countedJSONMarshaler{calls: &jsonCalls, raw: `"never"`},
					map[float64]string{1.5: "x"},
				}
				return params, func(t *testing.T) {
					if jsonCalls != 0 {
						t.Fatalf("callback ran %d times despite preflight map key error", jsonCalls)
					}
				}
			},
			wantScan: rpc.ErrInvalidRequest,
			wantErr:  rpc.ErrInvalidRequest,
		},
		{
			name:   "byteLimitExceededAtPreflightBeforeCallbacks",
			limits: RequestLimits{MaxBytes: 32, MaxItems: 64, MaxDepth: 8},
			build: func() ([]any, func(*testing.T)) {
				jsonCalls := 0
				params := []any{
					&countedJSONMarshaler{calls: &jsonCalls, raw: `"never"`},
					strings.Repeat("a", 64),
				}
				return params, func(t *testing.T) {
					if jsonCalls != 0 {
						t.Fatalf("callback ran %d times despite preflight byte limit", jsonCalls)
					}
				}
			},
			wantScan: rpc.ErrMemoryBudget,
			wantErr:  rpc.ErrMemoryBudget,
		},
		{
			name:   "depthLimitExceededAtPreflight",
			limits: RequestLimits{MaxBytes: 1024, MaxItems: 64, MaxDepth: 2},
			build: func() ([]any, func(*testing.T)) {
				return []any{[][][]int{{{1}}}}, nil
			},
			wantScan: rpc.ErrMemoryBudget,
			wantErr:  rpc.ErrMemoryBudget,
		},
		{
			name:   "dynamicCallbackOutputExceedsByteLimit",
			limits: RequestLimits{MaxBytes: 32, MaxItems: 64, MaxDepth: 8},
			build: func() ([]any, func(*testing.T)) {
				jsonCalls := 0
				params := []any{
					&countedJSONMarshaler{calls: &jsonCalls, raw: `"` + strings.Repeat("x", 64) + `"`},
				}
				return params, func(t *testing.T) {
					if jsonCalls != 1 {
						t.Fatalf("MarshalJSON calls = %d, want 1", jsonCalls)
					}
				}
			},
			wantErr: rpc.ErrMemoryBudget,
		},
		{
			name:   "marshalerErrorWrappedAsInvalidRequest",
			limits: defaultLimits,
			build: func() ([]any, func(*testing.T)) {
				jsonCalls := 0
				params := []any{
					&countedJSONMarshaler{calls: &jsonCalls, err: errors.New("boom")},
				}
				return params, func(t *testing.T) {
					if jsonCalls != 1 {
						t.Fatalf("MarshalJSON calls = %d, want 1", jsonCalls)
					}
				}
			},
			wantErr: rpc.ErrInvalidRequest,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			params, checkCalls := tc.build()
			_, scanErr := CheckRequestInput(params, tc.limits)
			if tc.wantScan != nil {
				if !errors.Is(scanErr, tc.wantScan) {
					t.Fatalf("CheckRequestInput err = %v, want %v", scanErr, tc.wantScan)
				}
			} else if scanErr != nil {
				t.Fatalf("CheckRequestInput unexpected err: %v", scanErr)
			}

			frozen, snapshot, err := FreezeParamsBounded(params, tc.limits)
			if checkCalls != nil {
				checkCalls(t)
			}
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("FreezeParamsBounded err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("FreezeParamsBounded unexpected err: %v", err)
			}
			if params == nil {
				if frozen != nil || snapshot != nil {
					t.Fatalf("nil params produced non-nil result: %v %s", frozen, snapshot)
				}
				return
			}

			// Compare against stdlib encoding/json on a fresh build so stateful counters start at 0.
			stdParams, _ := tc.build()
			want, err := json.Marshal(stdParams)
			if err != nil {
				t.Fatalf("stdlib json.Marshal failed: %v", err)
			}
			if !bytes.Equal(snapshot, want) {
				t.Fatalf("snapshot mismatch:\n got: %s\nwant: %s", snapshot, want)
			}
		})
	}
}

func TestRequestClassifierCallbackCancellationAndScopeRelease(t *testing.T) {
	gate := make(processingTestGate, 1)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	scope, err := BeginProcessing(ctx, gate)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()

	calls := 0
	param := processingJSONCallback(func() ([]byte, error) {
		calls++
		// Verify permit was released before invoking user callback.
		release, err := gate.Acquire(ctx)
		if err != nil {
			return nil, err
		}
		release()
		cancel()
		return []byte(`"ok"`), nil
	})
	_, _, err = FreezeParamsBoundedWithScope([]any{param}, boundedRequestLimits(), scope)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("callback calls = %d, want 1", calls)
	}
}

func FuzzFreezeParamsBoundedMatchesJSON(f *testing.F) {
	f.Add(uint8(0), "hello", int64(42), uint8(2), true)
	f.Add(uint8(1), "<script>&\u2028", int64(-999), uint8(4), false)
	f.Add(uint8(2), "0123456789", int64(0), uint8(1), true)
	f.Add(uint8(3), "", int64(7), uint8(3), false)

	f.Fuzz(func(t *testing.T, shape uint8, text string, num int64, count uint8, flag bool) {
		if len(text) > 128 {
			text = text[:128]
		}
		n := int(count % 6)
		type fuzzStruct struct {
			Text   string          `json:"t,omitempty"`
			Num    int64           `json:"n,string"`
			Flag   bool            `json:"f"`
			Bytes  []byte          `json:"b,omitempty"`
			Big    *big.Int        `json:"big,omitempty"`
			Raw    json.RawMessage `json:"raw,omitempty"`
			Hidden string          `json:"-"`
		}

		var params []any
		switch shape % 5 {
		case 0:
			params = []any{text, num, flag, nil}
		case 1:
			items := make([]int64, n)
			for i := range n {
				items[i] = num + int64(i)
			}
			params = []any{items, []byte(text)}
		case 2:
			m := make(map[string]any, n)
			for i := range n {
				m["k"+strconv.Itoa(i)] = text
			}
			params = []any{m, json.Number(strconv.FormatInt(num, 10))}
		case 3:
			rawJSON, err := json.Marshal(text)
			if err != nil {
				t.Fatal(err)
			}
			params = []any{fuzzStruct{
				Text:   text,
				Num:    num,
				Flag:   flag,
				Bytes:  []byte(text),
				Big:    big.NewInt(num),
				Raw:    json.RawMessage(rawJSON),
				Hidden: "ignore",
			}}
		case 4:
			calls := 0
			rawJSON, err := json.Marshal(text)
			if err != nil {
				t.Fatal(err)
			}
			params = []any{
				&countedJSONMarshaler{calls: &calls, raw: string(rawJSON)},
				&countedTextMarshaler{calls: &calls, text: text},
			}
			_, snapshot, err := FreezeParamsBounded(params, boundedRequestLimits())
			if err != nil {
				t.Fatalf("FreezeParamsBounded failed: %v", err)
			}
			if calls != 2 {
				t.Fatalf("callbacks invoked %d times, want 2", calls)
			}
			wantCalls := 0
			want, err := json.Marshal([]any{
				&countedJSONMarshaler{calls: &wantCalls, raw: string(rawJSON)},
				&countedTextMarshaler{calls: &wantCalls, text: text},
			})
			if err != nil {
				t.Fatalf("json.Marshal failed: %v", err)
			}
			if !bytes.Equal(snapshot, want) {
				t.Fatalf("snapshot mismatch:\n got: %s\nwant: %s", snapshot, want)
			}
			return
		}

		_, snapshot, err := FreezeParamsBounded(params, boundedRequestLimits())
		if err != nil {
			t.Fatalf("FreezeParamsBounded failed: %v", err)
		}
		want, err := json.Marshal(params)
		if err != nil {
			t.Fatalf("json.Marshal failed: %v", err)
		}
		if !bytes.Equal(snapshot, want) {
			t.Fatalf("snapshot mismatch:\n got: %s\nwant: %s", snapshot, want)
		}
	})
}

func BenchmarkClassifyRequestType(b *testing.B) {
	types := []reflect.Type{
		reflect.TypeOf(""),
		reflect.TypeOf(uint64(0)),
		reflect.TypeOf((*big.Int)(nil)),
		reflect.TypeOf(json.RawMessage{}),
		reflect.TypeOf(ethapi.CallMsg{}),
		reflect.TypeOf(map[string]any{}),
		reflect.TypeOf([]byte(nil)),
	}
	b.ReportAllocs()
	for i := range b.N {
		_ = classifyRequestType(types[i%len(types)])
	}
}

func BenchmarkRequestInputAndFreezeSmall(b *testing.B) {
	limits := boundedRequestLimits()
	params := []any{"0x0000000000000000000000000000000000000001", "latest"}

	b.Run("CheckRequestInput", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if _, err := CheckRequestInput(params, limits); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("FreezeParamsBounded", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if _, _, err := FreezeParamsBounded(params, limits); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkRequestInputAndFreezeDynamic(b *testing.B) {
	limits := boundedRequestLimits()
	data := ethapi.Data("0x" + strings.Repeat("ab", 64))
	params := []any{
		ethapi.CallMsg{Input: &data},
		map[string]any{
			"fromBlock": "0x10",
			"toBlock":   "latest",
			"topics":    []string{"0x01", "0x02", "0x03"},
		},
		big.NewInt(1_000_000_000),
		json.RawMessage(`{"blockHash":"0x0000000000000000000000000000000000000000000000000000000000000001"}`),
	}

	b.Run("CheckRequestInput", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if _, err := CheckRequestInput(params, limits); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("FreezeParamsBounded", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if _, _, err := FreezeParamsBounded(params, limits); err != nil {
				b.Fatal(err)
			}
		}
	})
}
