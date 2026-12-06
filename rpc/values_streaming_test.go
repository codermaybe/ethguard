package rpc

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
)

func TestCanonicalJSONMatchesDecodedReference(t *testing.T) {
	for _, raw := range [][]byte{
		[]byte(`null`), []byte(`true`), []byte(`false`),
		[]byte(`1`), []byte(`1.0`), []byte(`1e0`), []byte(`-0`),
		[]byte(`9007199254740993`), []byte(`18446744073709551615`),
		[]byte(`1e400`), []byte(`1e-400`), []byte(`-1e400`),
		[]byte(`1e-6`), []byte(`1e-7`), []byte(`1e20`), []byte(`1e21`),
		[]byte(`1.7976931348623157e308`), []byte(`5e-324`), []byte(`-1e-400`),
		[]byte(`[]`), []byte(`{}`),
		[]byte(` { "z" : [ 1e0, 1.00, -0, {}, [] ], "a" : { "b":true, "a":null } } `),
		[]byte(`{"\\":"<>&", "/":"\u2028\u2029", "\u007a":"\ud800", "a":"\ud83d\ude00"}`),
		[]byte{'"', 'a', 0xff, 0xfe, 'z', '"'},
		[]byte{'{', '"', 0xff, '"', ':', '"', 0xfe, '"', '}'},
		[]byte(`{"z":1e400,"a":2e400}`),
		[]byte(`{"duplicate":0,"duplicate":1}`),
		[]byte(`{"broken": [1, 2,}`),
	} {
		t.Run(string(raw), func(t *testing.T) {
			checkCanonicalReference(t, raw)
		})
	}
}

func TestCanonicalJSONOwnsEncodedBytes(t *testing.T) {
	raw := []byte(` { "b": [ "<>&", 1.0 ], "a": true } `)
	want, err := canonicalDecodedReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	before := bytes.Clone(raw)
	got, err := EncodeCanonicalJSON(raw)
	if err != nil || !bytes.Equal(got, want) || !bytes.Equal(raw, before) {
		t.Fatalf("canonical output = %s/%v; input changed: %v", got, err, !bytes.Equal(raw, before))
	}
	for i := range raw {
		raw[i] = '!'
	}
	if !bytes.Equal(got, want) {
		t.Fatal("canonical output retained source bytes")
	}
}

func TestCanonicalJSONScalarErrorOrder(t *testing.T) {
	// Canonical object members are visited in sorted order. Numeric conversion
	// errors refer to that individual scalar rather than its source offset.
	for _, encode := range []func(json.RawMessage) (string, error){CanonicalJSON} {
		got, err := encode(json.RawMessage(`{"z":1e400,"a":2e400}`))
		var overflow *json.UnmarshalTypeError
		if got != "" || !errors.As(err, &overflow) || overflow.Value != "number 2e400" || overflow.Type != reflect.TypeFor[float64]() {
			t.Fatalf("canonical numeric error = %q, %T %v", got, err, err)
		}
	}
}

func TestCanonicalNumberErrorsMatchStandardScalarDecode(t *testing.T) {
	for _, raw := range []string{"1e400", "-1e400", "123456789e999999"} {
		var decoded any
		want := json.Unmarshal([]byte(raw), &decoded)
		_, got := EncodeCanonicalJSON(json.RawMessage(raw))
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("number error = %#v, standard scalar decode = %#v", got, want)
		}
	}
}

func FuzzCanonicalJSONMatchesDecodedReference(f *testing.F) {
	for _, raw := range [][]byte{
		[]byte(`{"b":[1,1.0,9007199254740993],"a":"<>&"}`),
		[]byte(`1e400`), []byte(`{"z":1e400,"a":2e400}`),
		[]byte{'"', 0xff, 0xfe, '"'}, []byte(`null`),
	} {
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 64<<10 {
			t.Skip()
		}
		checkCanonicalReference(t, raw)
	})
}

func checkCanonicalReference(t *testing.T, raw []byte) {
	t.Helper()
	want, wantErr := canonicalDecodedReference(raw)
	got, err := EncodeCanonicalJSON(raw)
	if (err == nil) != (wantErr == nil) || reflect.TypeOf(err) != reflect.TypeOf(wantErr) || !bytes.Equal(got, want) {
		t.Fatalf("canonical JSON = %s/%T %v; reference = %s/%T %v", got, err, err, want, wantErr, wantErr)
	}

}

func canonicalDecodedReference(raw []byte) (json.RawMessage, error) {
	var decoded any
	if err := jsonsafe.Decode(raw, &decoded); err != nil {
		return nil, err
	}
	return json.Marshal(decoded)
}

func BenchmarkCanonicalJSONBorrowedPayload(b *testing.B) {
	for _, fixture := range []struct {
		name string
		raw  json.RawMessage
	}{
		{"null-array", json.RawMessage("[" + strings.Repeat("null,", 65535) + "null]")},
		{"number-array", json.RawMessage("[" + strings.Repeat("1.0,", 65535) + "1.0]")},
		{"string", json.RawMessage(`{"payload":"` + strings.Repeat("a", 4<<20) + `"}`)},
	} {
		b.Run(fixture.name, func(b *testing.B) {
			for _, operation := range []struct {
				name string
				run  func(json.RawMessage) error
			}{
				{"encode", func(raw json.RawMessage) error { _, err := EncodeCanonicalJSON(raw); return err }},
				{"decoded-reference", func(raw json.RawMessage) error { _, err := canonicalDecodedReference(raw); return err }},
			} {
				b.Run(operation.name, func(b *testing.B) {
					b.SetBytes(int64(len(fixture.raw)))
					b.ReportAllocs()
					for i := 0; i < b.N; i++ {
						if err := operation.run(fixture.raw); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}
