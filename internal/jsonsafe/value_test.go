package jsonsafe

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestValueVisitsBorrowedChildrenInWireOrder(t *testing.T) {
	raw := []byte(` {"\u0061":[null,{"x":"a}\\\"b"},1e400],"b":true} `)
	value, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	err = value.Members(func(name string, child Value) error {
		names = append(names, name)
		if len(child.Raw()) != cap(child.Raw()) {
			t.Fatal("child can append into adjacent input")
		}
		if name == "a" {
			var items []string
			if err := child.Elements(func(index int, item Value) error {
				if index != len(items) {
					t.Fatal("array order changed")
				}
				items = append(items, string(item.Raw()))
				return nil
			}); err != nil {
				return err
			}
			if !reflect.DeepEqual(items, []string{"null", `{"x":"a}\\\"b"}`, "1e400"}) {
				t.Fatalf("elements = %#v", items)
			}
		}
		return nil
	})
	if err != nil || !reflect.DeepEqual(names, []string{"a", "b"}) {
		t.Fatalf("members = %#v, %v", names, err)
	}
}

func TestValueRejectsBeforeVisitingAndStopsOnConsumerError(t *testing.T) {
	for _, raw := range []string{`{"a":1,"\u0061":2}`, `[0,?]`, `[] []`} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Fatalf("Parse(%q) succeeded", raw)
		}
	}
	stop := errors.New("consumer exhausted")
	for _, raw := range []string{`[1,2,3]`, `{"a":1,"b":2}`} {
		value, err := Parse([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		visits := 0
		if value.Kind() == '[' {
			err = value.Elements(func(int, Value) error { visits++; return stop })
		} else {
			err = value.Members(func(string, Value) error { visits++; return stop })
		}
		if !errors.Is(err, stop) || visits != 1 {
			t.Fatalf("visits = %d, error = %v", visits, err)
		}
	}
	var zero Value
	if zero.Kind() != 0 || zero.Members(nil) == nil || zero.Elements(nil) == nil {
		t.Fatal("zero view must reject traversal")
	}
}

func FuzzValueTraversalMatchesStandardJSON(f *testing.F) {
	for _, raw := range []string{`[]`, `{}`, `[0,{},null,"x"]`, `{"\u0078":[{"/":1e400}],"y":false}`, `{"x":"\ud800"}`} {
		f.Add([]byte(raw))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 64<<10 {
			t.Skip()
		}
		value, err := Parse(raw)
		if err != nil {
			return
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var want any
		if err := decoder.Decode(&want); err != nil {
			t.Fatal(err)
		}
		var materialize func(Value) any
		materialize = func(v Value) any {
			switch v.Kind() {
			case '{':
				out := make(map[string]any)
				if err := v.Members(func(name string, child Value) error { out[name] = materialize(child); return nil }); err != nil {
					t.Fatal(err)
				}
				return out
			case '[':
				out := make([]any, 0)
				if err := v.Elements(func(_ int, child Value) error { out = append(out, materialize(child)); return nil }); err != nil {
					t.Fatal(err)
				}
				return out
			default:
				decoder := json.NewDecoder(bytes.NewReader(v.Raw()))
				decoder.UseNumber()
				var out any
				if err := decoder.Decode(&out); err != nil {
					t.Fatal(err)
				}
				return out
			}
		}
		if got := materialize(value); !reflect.DeepEqual(got, want) {
			t.Fatalf("traversal = %#v; standard JSON = %#v", got, want)
		}
	})
}

func BenchmarkValidateLargeArray(b *testing.B) {
	raw := []byte("[" + strings.Repeat("0,", (4<<20)-1) + "0]")
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if err := Validate(raw); err != nil {
			b.Fatal(err)
		}
	}
}
