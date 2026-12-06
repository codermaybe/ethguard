package adjudication

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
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
	sample, err := ExtractExtensions(rpc.SourceRef{ID: source}, value, allUnknown)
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
	sample, err := ExtractExtensions(rpc.SourceRef{ID: "a"}, value, allUnknown)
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
	sample, err := ExtractExtensions(rpc.SourceRef{ID: "a"}, value, allUnknown)
	if err != nil {
		t.Fatal(err)
	}
	if sample.fields[0].path != "/\ufffd~1~0" || len(sample.fields[0].path) > 3*len(raw)+1 {
		t.Fatalf("decoded path: %q", sample.fields[0].path)
	}
}

func TestExtensionWorksetRejectsOverflow(t *testing.T) {
	for _, input := range []struct {
		bytes   uint64
		members int
	}{{0, 1}, {1, 0}, {math.MaxUint64, 1}, {1 << 30, math.MaxInt}} {
		if _, err := ExtensionWorksetBytes(input.bytes, input.members); err == nil {
			t.Fatalf("invalid workset accepted: %+v", input)
		}
	}
	small, err := ExtensionWorksetBytes(1<<20, 1)
	if err != nil {
		t.Fatal(err)
	}
	large, err := ExtensionWorksetBytes(1<<20, 3)
	if err != nil || large <= small {
		t.Fatalf("all-source charge: %d %d %v", small, large, err)
	}
}

func TestExtensionsRejectChangingGeneratedWalk(t *testing.T) {
	value, err := jsonsafe.Parse(json.RawMessage(`{"x":1}`))
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	_, err = ExtractExtensions(rpc.SourceRef{ID: "a"}, value, func(v jsonsafe.Value, visit func([]string, jsonsafe.Value) error) error {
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
