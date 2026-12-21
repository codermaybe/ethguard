package response

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func allUnknown(value jsonsafe.Value, visit func([]string, jsonsafe.Value) error) error {
	return value.Members(func(key string, child jsonsafe.Value) error { return visit([]string{key}, child) })
}
func extensionFixture(t *testing.T, source, raw string) ExtensionSample {
	t.Helper()
	value, err := jsonsafe.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	sample, err := extractExtensions(rpc.SourceRef{ID: source}, value, allUnknown)
	if err != nil {
		t.Fatal(err)
	}
	return sample
}

func TestExtensionsPreserveWholeOriginalTokens(t *testing.T) {
	raw := []byte(` { "a/~": { "b":1.0, "a":"\u0061" } , "number":1e400 } `)
	value, err := jsonsafe.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	sample, err := extractExtensions(rpc.SourceRef{ID: "a"}, value, allUnknown)
	if err != nil {
		t.Fatal(err)
	}
	for i := range raw {
		raw[i] = '!'
	}
	result, err := CollectExtensions([]ExtensionSample{sample})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Fields) != 2 || result.Fields[0].Path != "/a~1~0" || string(result.Fields[0].Value) != `{ "b":1.0, "a":"\u0061" }` || string(result.Fields[1].Value) != "1e400" {
		t.Fatalf("whole original tokens: %+v", result)
	}
	clone := result.Clone()
	clone.Fields[0].Value[0] = '!'
	clone.Fields[0].Sources[0].ID = "changed"
	if result.Fields[0].Value[0] != '{' || result.Fields[0].Sources[0].ID != "a" {
		t.Fatal("independent snapshot shares mutable data")
	}
}

func TestExtensionsDistinctBytesSurviveHashCollisions(t *testing.T) {
	samples := []ExtensionSample{
		extensionFixture(t, "b", `{"x":1,"object":{"a":1,"b":2}}`),
		extensionFixture(t, "a", `{"x":1,"object":{ "b":2, "a":1 }}`),
		extensionFixture(t, "c", `{"x":1.0,"object":{"a":1,"b":2}}`),
	}
	result, err := collectExtensions(samples, func([]byte) [sha256.Size]byte { return [sha256.Size]byte{} })
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Fields) != 4 {
		t.Fatalf("raw variants merged: %+v", result.Fields)
	}
	for _, field := range result.Fields {
		if field.Path == "/x" && string(field.Value) == "1" {
			if len(field.Sources) != 2 || field.Sources[0].ID != "a" || field.Sources[1].ID != "b" {
				t.Fatalf("provenance: %+v", field)
			}
		}
	}
	duplicate := append(samples, samples[0])
	if _, err := CollectExtensions(duplicate); err == nil {
		t.Fatal("duplicate source inflated provenance")
	}
}

func TestExtensionsEqualLengthHashCollisionOrdersRawBytesAndSources(t *testing.T) {
	makeSample := func(id, name, url string, x, y string) ExtensionSample {
		value, err := jsonsafe.Parse([]byte(`{"x":` + x + `,"y":` + y + `}`))
		if err != nil {
			t.Fatal(err)
		}
		sample, err := extractExtensions(rpc.SourceRef{ID: id, Name: name, URL: url}, value, allUnknown)
		if err != nil {
			t.Fatal(err)
		}
		return sample
	}
	samples := []ExtensionSample{
		makeSample("z-id", "same", "url-z", `"bb"`, `1`),
		makeSample("a-id", "same", "url-a", `"bb"`, `1`),
		makeSample("c-id", "same", "url-a", `"aa"`, `1`),
		makeSample("b-id", "same", "url-a", `"bb"`, `1`),
		makeSample("d-id", "name-a", "url-z", `"bb"`, `1`),
	}
	result, err := collectExtensions(samples, func([]byte) [sha256.Size]byte { return [sha256.Size]byte{} })
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Fields) != 3 {
		t.Fatalf("field groups = %d, want three exact values: %+v", len(result.Fields), result.Fields)
	}
	want := []struct {
		path, value string
		sources     []string
	}{
		{"/x", `"aa"`, []string{"c-id"}},
		{"/x", `"bb"`, []string{"d-id", "a-id", "b-id", "z-id"}},
		{"/y", `1`, []string{"d-id", "a-id", "b-id", "c-id", "z-id"}},
	}
	for i, field := range result.Fields {
		if field.Path != want[i].path || string(field.Value) != want[i].value || len(field.Sources) != len(want[i].sources) {
			t.Fatalf("field %d = %+v, want %+v", i, field, want[i])
		}
		for j, source := range field.Sources {
			if source.ID != want[i].sources[j] {
				t.Fatalf("field %d source %d = %q, want %q", i, j, source.ID, want[i].sources[j])
			}
		}
	}
	clone := result.Clone()
	clone.Fields[1].Value[1] = 'x'
	clone.Fields[1].Sources[0].Name = "changed"
	if string(result.Fields[1].Value) != `"bb"` || result.Fields[1].Sources[0].Name != "name-a" {
		t.Fatal("extension delivery aliases its clone")
	}
}

func TestExtensionsCompleteAboveFormerLimits(t *testing.T) {
	var raw strings.Builder
	raw.WriteByte('{')
	for i := 0; i < 80; i++ {
		if i > 0 {
			raw.WriteByte(',')
		}
		fmt.Fprintf(&raw, `"k%d":"%s"`, i, strings.Repeat("x", 2048))
	}
	raw.WriteString(`,"large":"` + strings.Repeat("y", 32<<10) + `"}`)
	sample := extensionFixture(t, "only", raw.String())
	result, err := CollectExtensions([]ExtensionSample{sample})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Fields) != 81 {
		t.Fatalf("truncated entries: %d", len(result.Fields))
	}
	for _, field := range result.Fields {
		if field.Path == "/large" && len(field.Value) != (32<<10)+2 {
			t.Fatal("truncated value")
		}
	}
}

func TestExtensionPointerMeasureMatchesEncoding(t *testing.T) {
	for _, parts := range [][]string{{""}, {"a/~", "0", "~//"}, {"\ufffd\ufffd", "\U0001f600"}} {
		n, err := pointerSize(parts)
		if err != nil {
			t.Fatal(err)
		}
		encoded := encodePointer(parts, int(n))
		if len(encoded) != int(n) {
			t.Fatalf("pointer bytes %d != %q", n, encoded)
		}
	}
	raw := []byte{'{', '"', 0xff, '/', '~', '"', ':', '0', '}'}
	value, err := jsonsafe.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	sample, err := extractExtensions(rpc.SourceRef{ID: "a"}, value, allUnknown)
	if err != nil {
		t.Fatal(err)
	}
	if sample.fields[0].path != "/\ufffd~1~0" || len(sample.fields[0].path) > 3*len(raw)+1 {
		t.Fatalf("decoded path: %q", sample.fields[0].path)
	}
}

func TestExtensionsRejectChangingGeneratedWalk(t *testing.T) {
	value, err := jsonsafe.Parse(json.RawMessage(`{"x":1}`))
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	_, err = extractExtensions(rpc.SourceRef{ID: "a"}, value, func(v jsonsafe.Value, visit func([]string, jsonsafe.Value) error) error {
		calls++
		if calls == 2 {
			return nil
		}
		return allUnknown(v, visit)
	})
	if err == nil {
		t.Fatal("changing walker published partial fields")
	}
}

func TestExtensionSafetyStillChecksUnknownSubtrees(t *testing.T) {
	for _, raw := range []string{`{"vendor":{"x":1,"x":2}}`, `{"vendor":[1,]}`, `{"ok":1} trailing`} {
		if _, err := jsonsafe.Parse([]byte(raw)); err == nil {
			t.Fatalf("unsafe unknown accepted: %s", raw)
		}
	}
	raw := []byte(`{"unknown":"` + strings.Repeat("x", 1<<20) + `"}`)
	sample := extensionFixture(t, "a", string(raw))
	if !bytes.Equal(sample.fields[0].value, raw[11:len(raw)-1]) {
		t.Fatal("large token spelling changed")
	}
}
