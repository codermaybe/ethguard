package adjudication

import (
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/rpc"
)

func boundedRequestLimits() RequestLimits {
	return RequestLimits{MaxBytes: 1 << 20, MaxItems: 4096, MaxDepth: 32, MaxDependencies: 8}
}

type boundedMarshaler struct {
	State  []byte
	Raw    []byte
	Calls  *int
	Before func()
}

func (m boundedMarshaler) MarshalJSON() ([]byte, error) {
	if m.Calls != nil {
		*m.Calls++
	}
	if m.Before != nil {
		m.Before()
	}
	return m.Raw, nil
}

type boundedPointerMarshaler struct{ N int }

func (m *boundedPointerMarshaler) MarshalJSON() ([]byte, error) {
	return []byte(strconv.Itoa(m.N + 100)), nil
}

type boundedTextKey int

func (k boundedTextKey) MarshalText() ([]byte, error) {
	return []byte("key-" + strconv.Itoa(int(k))), nil
}

type boundedPointerZero int

func (z *boundedPointerZero) IsZero() bool { return *z == 7 }

type boundedEmbedA struct {
	X int
	A string
}
type boundedEmbedB struct {
	X int
	B string
}
type boundedTagA struct {
	X int `json:"X"`
}

func TestBoundedFreezeMatchesStandardJSONAndCallsOnce(t *testing.T) {
	for _, params := range [][]any{
		nil, {}, {nil, true, false, 1, int64(-9), 3.5, json.Number("1e2"), []byte{1, 2, 3}, [2]byte{1, 2}},
		{"<>&\u2028\u2029\n\x00", string([]byte{0xff}), json.RawMessage(` {"x":"<"} `)},
		{map[boundedTextKey]any{2: "two", 1: nil}},
		{struct {
			boundedEmbedA
			boundedEmbedB
		}{boundedEmbedA{1, "a"}, boundedEmbedB{2, "b"}}},
		{struct {
			boundedTagA
			boundedEmbedB
		}{boundedTagA{1}, boundedEmbedB{2, "b"}}},
		{struct {
			*boundedEmbedA
			boundedEmbedB
		}{nil, boundedEmbedB{2, "b"}}},
		{struct {
			Q     int                `json:",string"`
			S     string             `json:",string"`
			Skip  string             `json:"-"`
			Empty []int              `json:",omitempty"`
			Zero  boundedPointerZero `json:",omitzero"`
		}{Q: 3, S: "<\n", Skip: "no", Zero: 7}},
		{[]boundedPointerMarshaler{{1}}, map[string]boundedPointerMarshaler{"x": {1}}},
	} {
		frozen, snapshot, err := FreezeParamsBounded(params, boundedRequestLimits())
		if err != nil {
			t.Fatal(err)
		}
		var want []byte
		if params != nil {
			want, err = json.Marshal(params)
			if err != nil {
				t.Fatal(err)
			}
		}
		if string(snapshot) != string(want) || len(frozen) != len(params) {
			t.Fatalf("JSON mismatch: got=%s want=%s", snapshot, want)
		}
	}
	calls := 0
	params := []any{struct{ Nested []any }{[]any{map[string]any{"v": boundedMarshaler{Raw: []byte(`{"v":"<\u2028"}`), Calls: &calls}}}}}
	frozen, snapshot, err := FreezeParamsBounded(params, boundedRequestLimits())
	if err != nil || calls != 1 || len(frozen) != 1 {
		t.Fatalf("nested custom: %s %v calls=%d", snapshot, err, calls)
	}
	calls = 0
	want, err := json.Marshal(params)
	if err != nil || calls != 1 || string(want) != string(snapshot) {
		t.Fatalf("nested output differs: %s vs %s", snapshot, want)
	}
	if len(snapshot) > 0 && len(frozen) > 0 {
		raw := frozen[0].(json.RawMessage)
		raw[0] = 'X'
		if snapshot[1] != 'X' {
			t.Fatal("wire view does not borrow its one snapshot")
		}
	}
}

func TestBoundedFreezeOpaqueStateAndProducts(t *testing.T) {
	limits := boundedRequestLimits()
	limits.MaxBytes = 128
	calls := 0
	value := boundedMarshaler{State: make([]byte, 2<<20), Raw: []byte(`{}`), Calls: &calls}
	facts, err := CheckRequestInput([]any{value}, limits)
	if err != nil || !facts.Opaque || calls != 0 {
		t.Fatalf("opaque implementation state was inspected: %+v %v", facts, err)
	}
	_, raw, err := FreezeParamsBounded([]any{value}, limits)
	if err != nil || string(raw) != `[{}]` || calls != 1 {
		t.Fatalf("opaque small product: %s %v calls=%d", raw, err, calls)
	}
	for _, product := range [][]byte{[]byte(`"` + strings.Repeat("x", 129) + `"`), []byte(`"` + strings.Repeat("<", 24) + `"`), []byte(`"` + strings.Repeat("\u2028", 24) + `"`)} {
		calls = 0
		value.Raw = product
		if _, _, err := FreezeParamsBounded([]any{value}, limits); !errors.Is(err, rpc.ErrMemoryBudget) || calls != 1 {
			t.Fatalf("product bypassed bound: %v calls=%d", err, calls)
		}
	}
	if _, _, err := FreezeParamsBounded([]any{value, make(chan int)}, boundedRequestLimits()); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("opaque sibling admitted unsupported JSON: %v", err)
	}
}

func TestBoundedFreezeRejectsOversizedNativeInputsBeforeCallbacks(t *testing.T) {
	limits := boundedRequestLimits()
	limits.MaxBytes = 512
	data := ethapi.Data("0x" + strings.Repeat("00", 1024))
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"call", ethapi.CallMsg{Input: &data}},
		{"block-number", new(big.Int).Lsh(big.NewInt(1), 4096)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			callback := boundedMarshaler{Raw: []byte("null"), Calls: &calls}
			_, _, err := FreezeParamsBounded([]any{callback, tc.value}, limits)
			if !errors.Is(err, rpc.ErrMemoryBudget) || calls != 0 {
				t.Fatalf("expected preflight rejection, got %v calls=%d", err, calls)
			}
		})
	}
}

func TestBoundedFreezeRechecksAfterCallbacks(t *testing.T) {
	limits := boundedRequestLimits()
	limits.MaxBytes = 256
	limits.MaxItems = 64
	for _, kind := range []string{"bytes", "map", "native"} {
		t.Run(kind, func(t *testing.T) {
			calls := 0
			var later any = []byte{1}
			params := []any{boundedMarshaler{Raw: []byte(`null`), Calls: &calls, Before: func() {
				switch kind {
				case "bytes":
					later = make([]byte, 1024)
				case "map":
					m := map[string]any{}
					for i := 0; i < 100; i++ {
						m[strconv.Itoa(i)] = nil
					}
					later = m
				case "native":
					d := ethapi.Data("0x" + strings.Repeat("00", 1024))
					later = ethapi.CallMsg{Input: &d}
				}
			}}, nil}
			original := params[0].(boundedMarshaler)
			before := original.Before
			original.Before = func() { before(); params[1] = later }
			params[0] = original
			params[1] = later
			if _, _, err := FreezeParamsBounded(params, limits); !errors.Is(err, rpc.ErrMemoryBudget) || calls != 1 {
				t.Fatalf("callback mutation escaped: %v calls=%d", err, calls)
			}
		})
	}
}

func TestBoundedFreezeZeroItemAndDepthBudgets(t *testing.T) {
	limits := boundedRequestLimits()
	limits.MaxItems = 0
	limits.MaxDependencies = 0
	for _, params := range [][]any{nil, {}} {
		if _, _, err := FreezeParamsBounded(params, limits); err != nil {
			t.Fatalf("noargs rejected: %v", err)
		}
	}
	calls := 0
	if _, _, err := FreezeParamsBounded([]any{boundedMarshaler{Raw: []byte("null"), Calls: &calls}}, limits); !errors.Is(err, rpc.ErrMemoryBudget) || calls != 0 {
		t.Fatal("zero items admitted a callback")
	}
	limits = boundedRequestLimits()
	limits.MaxItems = 3
	value := boundedMarshaler{Raw: []byte(`[1,2,3,4]`)}
	if _, _, err := FreezeParamsBounded([]any{value}, limits); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("opaque items unchecked: %v", err)
	}
	limits = boundedRequestLimits()
	limits.MaxDepth = 2
	deep := []any{map[string]any{"v": []any{[]any{1}}}}
	if _, err := CheckRequestInput(deep, limits); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("deep input admitted: %v", err)
	}
	var cycle []any
	cycle = append(cycle, nil)
	cycle[0] = cycle
	if _, err := CheckRequestInput(cycle, boundedRequestLimits()); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("cycle unbounded: %v", err)
	}
}

type boundedPointerText string

func (v *boundedPointerText) MarshalText() ([]byte, error) { return []byte("hello"), nil }

type boundedHuge struct {
	Padding [2 << 20]byte `json:"-"`
	Visible int
}

// Unexported padding keeps the IsZero receiver copy at 2MiB.
type boundedLargeZero struct{ _ [2 << 20]byte }

func (*boundedLargeZero) IsZero() bool { return true }

type boundedLargeKey int

func (k boundedLargeKey) MarshalText() ([]byte, error) {
	return []byte(strconv.Itoa(int(k)) + strings.Repeat("k", 128)), nil
}

func TestBoundedFreezePointerTextAndTypeOnlyEmbedding(t *testing.T) {
	for _, value := range []any{
		&struct {
			V boundedPointerText `json:",string"`
		}{"x"},
		struct{ *boundedHuge }{nil},
		struct {
			*boundedEmbedA
			boundedEmbedB
		}{nil, boundedEmbedB{X: 7, B: "b"}},
	} {
		limits := boundedRequestLimits()
		limits.MaxBytes = 4096
		_, got, err := FreezeParamsBounded([]any{value}, limits)
		if err != nil {
			t.Fatal(err)
		}
		want, err := json.Marshal([]any{value})
		if err != nil || string(got) != string(want) {
			t.Fatalf("field behavior differs: %s want=%s err=%v", got, want, err)
		}
	}
	limits := boundedRequestLimits()
	limits.MaxBytes = 128
	value := struct {
		V boundedLargeZero `json:",omitzero"`
	}{}
	if _, _, err := FreezeParamsBounded([]any{value}, limits); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("large IsZero receiver copy was unbounded: %v", err)
	}
	keys := map[boundedLargeKey]int{}
	for i := 0; i < 32; i++ {
		keys[boundedLargeKey(i)] = i
	}
	limits = boundedRequestLimits()
	limits.MaxBytes = 2048
	if _, _, err := FreezeParamsBounded([]any{keys}, limits); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("map text keys escaped aggregate cap: %v", err)
	}
}

func TestBoundedFreezeStringOptionFollowsOnePointer(t *testing.T) {
	n := 7
	p := &n
	text := boundedPointerText("x")
	textPointer := &text
	for _, value := range []any{struct {
		V **int `json:",string"` //nolint:staticcheck // Deliberately test encoding/json's behavior when string sees more than one pointer.
	}{&p}, struct {
		V **boundedPointerText `json:",string"` //nolint:staticcheck // Deliberately compare bounded encoding with encoding/json for a doubly indirect text marshaler.
	}{&textPointer}} {
		_, got, err := FreezeParamsBounded([]any{value}, boundedRequestLimits())
		want, standardErr := json.Marshal([]any{value})
		if err != nil || standardErr != nil || string(got) != string(want) {
			t.Fatalf("pointer string option differs: %s want=%s err=%v", got, want, err)
		}
	}
}

func TestBoundedFreezeCompleteDashAndInvalidFieldTags(t *testing.T) {
	value := struct {
		Dash    int `json:"-,"` //nolint:staticcheck // Deliberate edge tag: encoding/json treats '-' with an option comma as the field name.
		Omitted int `json:"-"`
		BadName int `json:"bad\\name"` //nolint:staticcheck // Deliberately malformed tag must fall back to the Go field name, matching encoding/json.
	}{Dash: 1, Omitted: 2, BadName: 3}
	_, got, err := FreezeParamsBounded([]any{value}, boundedRequestLimits())
	want, standardErr := json.Marshal([]any{value})
	if err != nil || standardErr != nil || string(got) != string(want) || string(got) != `[{"-":1,"BadName":3}]` {
		t.Fatalf("field tag rules differ: %s want=%s err=%v", got, want, err)
	}
	limits := boundedRequestLimits()
	limits.MaxBytes = 128
	typ := reflect.StructOf([]reflect.StructField{{Name: "Value", Type: reflect.TypeOf(1), Tag: reflect.StructTag(`json:"v,` + strings.Repeat(",", 4096) + `"`)}})
	if _, _, err := FreezeParamsBounded([]any{reflect.New(typ).Elem().Interface()}, limits); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("long field options bypassed metadata cap: %v", err)
	}
}

func TestBoundedFreezeAddressablePointerAndInterfaceIsZero(t *testing.T) {
	zero := boundedPointerZero(7)
	nonzero := boundedPointerZero(3)
	for _, value := range []any{
		&struct {
			Z *boundedPointerZero `json:",omitzero"`
		}{&zero},
		&struct {
			Z *boundedPointerZero `json:",omitzero"`
		}{&nonzero},
		&struct {
			Z interface{ IsZero() bool } `json:",omitzero"`
		}{&zero},
		&struct {
			Z interface{ IsZero() bool } `json:",omitzero"`
		}{&nonzero},
		&struct {
			Z interface{ IsZero() bool } `json:",omitzero"`
		}{(*boundedPointerZero)(nil)},
	} {
		_, got, err := FreezeParamsBounded([]any{value}, boundedRequestLimits())
		want, standardErr := json.Marshal([]any{value})
		if err != nil || standardErr != nil || string(got) != string(want) {
			t.Fatalf("addressable IsZero differs: %s want=%s err=%v", got, want, err)
		}
	}
}
