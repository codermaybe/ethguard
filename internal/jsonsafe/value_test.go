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

func TestValueStringEscapeBoundaries(t *testing.T) {
	for _, slashes := range []int{0, 1, 2, 3, 7, 15, 16, 31, 32, 63, 64, 65, 1024} {
		// Interior quotes follow odd wire escape runs; the final quote follows
		// an even one. String contents must not end an object or array span.
		text := "before" + strings.Repeat("\\", slashes) + "\"}]," + strings.Repeat("\\", slashes)
		key, err := json.Marshal(text)
		if err != nil {
			t.Fatal(err)
		}
		token, err := json.Marshal(text + "\"\"tail")
		if err != nil {
			t.Fatal(err)
		}
		object := []byte("{" + string(key) + ":" + string(token) + ",\"tail\":null}")
		value, err := Parse([]byte("[" + string(object) + "," + string(key) + ",7]"))
		if err != nil {
			t.Fatalf("slashes=%d: %v", slashes, err)
		}
		if count, err := value.ArrayLen(); err != nil || count != 3 {
			t.Fatalf("slashes=%d: array length=%d, %v", slashes, count, err)
		}
		var got [][]byte
		err = value.Elements(func(index int, child Value) error {
			got = append(got, child.Raw())
			if index != 0 {
				return nil
			}
			fields := make(map[string]json.RawMessage)
			err := child.Members(func(name string, field Value) error {
				fields[name] = field.Raw()
				return nil
			})
			if want := map[string]json.RawMessage{text: token, "tail": json.RawMessage("null")}; !reflect.DeepEqual(fields, want) {
				t.Fatalf("slashes=%d: members=%q, want=%q", slashes, fields, want)
			}
			return err
		})
		if want := [][]byte{object, key, []byte("7")}; err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("slashes=%d: elements=%q, %v", slashes, got, err)
		}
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

func BenchmarkValueStringTraversal(b *testing.B) {
	for _, fixture := range []struct {
		name, text string
	}{
		{"short", "0x1234567890abcdef"},
		{"large-ascii", strings.Repeat("ab", 32<<10)},
		{"escaped-quotes", strings.Repeat("\"", 32<<10)},
		{"trailing-backslashes", strings.Repeat("\\", 32<<10)},
	} {
		b.Run(fixture.name, func(b *testing.B) {
			token, err := json.Marshal(fixture.text)
			if err != nil {
				b.Fatal(err)
			}
			value, err := Parse([]byte("[" + string(token) + ",0]"))
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(value.Raw())))
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if err := value.Elements(func(_ int, _ Value) error { return nil }); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
