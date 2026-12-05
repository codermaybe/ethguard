package adjudication

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func TestExtractExtensionsMatchesDecodedReference(t *testing.T) {
	for _, raw := range []string{
		`null`, `{}`, `[]`, `true`, `42`, `1e400`, `"hello"`,
		`{"z":[1,2,3],"a":{"y":false},"core":"ignored"}`,
		`{"a/b":{"~x":1},"":[],"\u0061":true}`,
		`{"a":{"x":1},"a\u0000":2,"empty":{},"null":null}`,
		`{"x":"<>&\u2028\u2029","y":"\ud800","z":"\u0061\u0062"}`,
		"{\"x\":\"\xff\xfe\",\"z\":\"\ufffd\"}",
		`{"z":"oversized","a":1,"b":2,"c":3}`,
		`{"a":1,"nested":{"x":2,"\u0078":3}}`, `{"a":1} []`,
	} {
		for _, limits := range []ExtensionLimits{
			DefaultExtensionLimits(),
			{Paths: 1, PathBytes: 1024, ValueBytes: 16 << 10, Bytes: 64 << 10},
			{Paths: 4, PathBytes: 3, ValueBytes: 8, Bytes: 270},
			{Paths: 4, PathBytes: 1024, ValueBytes: 1, Bytes: 1024},
		} {
			assertExtensionsMatchReference(t, []byte(raw), limits)
		}
	}
}

func TestFieldLeafPreflightMatchesDecodedEncoding(t *testing.T) {
	raws := []string{`null`, `{ }`, `[ ]`, `true`, `false`, `1`, `1.00`, `1e400`, `-900719925474099312345`, `""`, `"<>&\u2028\u2029"`, `"\ud800"`, `"\udc00"`, `"\ud83d\ude00"`, `"\u0061\u0062\u0063"`}
	for i := 0; i < 256; i++ {
		encoded, err := json.Marshal(string([]byte{byte(i)}))
		if err != nil {
			t.Fatal(err)
		}
		raws = append(raws, string(encoded))
	}
	raws = append(raws, "\"\xff\xfe\"", "\"\xc0\xaf\"", "\"\xed\xa0\x80\"")
	for _, raw := range raws {
		value, err := jsonsafe.Parse([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := decodeObservedJSONReference([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		want := mustMarshalReference(decoded)
		minimum := fieldValueMinimumBytes(value)
		if minimum > uint64(len(want)) {
			t.Fatalf("preflight %q = %d, exceeds actual encoding %q", raw, minimum, want)
		}
		if got := mustMarshal(decodeFieldLeaf(value)); !bytes.Equal(got, want) {
			t.Fatalf("leaf %q = %q, want %q", raw, got, want)
		}
		limits := DefaultExtensionLimits()
		limits.ValueBytes = len(want)
		assertExtensionsMatchReference(t, []byte(raw), limits)
		if limits.ValueBytes > 1 {
			limits.ValueBytes--
			assertExtensionsMatchReference(t, []byte(raw), limits)
		}
	}
}

func TestFieldDiagnosticsValidateWholeSourceBeforeLimitRefusal(t *testing.T) {
	// The first leaf already exceeds the local value limit, but the source
	// must first be excluded for its malformed suffix without a partial vote.
	raw := `{"first":"` + strings.Repeat("a", 1024) + `","late":{"x":1,"x":2}}`
	limits := fullFieldLimits()
	limits.MaxValueBytes = 1
	result, err := AggregateFieldsWithLimits([]rpc.Observation{aggregateObservation("bad", raw), aggregateObservation("good", `0`)}, 1, limits)
	if err != nil || len(result.Accepted) != 1 || len(result.Malformed) != 1 || !errors.Is(result.Malformed[0].Err, jsonsafe.ErrDuplicateKey) {
		t.Fatalf("malformed suffix lost source attribution: %+v/%v", result, err)
	}
	sample, err := ExtractExtensions(rpc.SourceRef{ID: "bad"}, []byte(raw), extensionTestClassifier{}, DefaultExtensionLimits())
	if !errors.Is(err, jsonsafe.ErrDuplicateKey) || sample.State != FieldsExcluded || sample.Fields != nil {
		t.Fatalf("extension source produced partial output: %+v/%v", sample, err)
	}
}

func TestFieldDiagnosticsKeepLimitPriorityBeforeLeafDecode(t *testing.T) {
	raw := `[0,"` + strings.Repeat("a", 1024) + `"]`
	limits := fullFieldLimits()
	limits.MaxLeaves, limits.MaxValueBytes, limits.MaxSourceRefs = 1, 1, 1
	_, err := AggregateFieldsWithLimits([]rpc.Observation{aggregateObservation("a", raw)}, 1, limits)
	requireFieldLimit(t, err, "leaves")

	limits.MaxLeaves = 2
	_, err = AggregateFieldsWithLimits([]rpc.Observation{aggregateObservation("a", raw)}, 1, limits)
	requireFieldLimit(t, err, "value bytes")

	limits.MaxValueBytes = 2048
	_, err = AggregateFieldsWithLimits([]rpc.Observation{aggregateObservation("a", raw)}, 1, limits)
	requireFieldLimit(t, err, "source refs")
}

func TestFieldDiagnosticsRefusalDoesNotAllocateArrayElements(t *testing.T) {
	limits := fullFieldLimits()
	limits.MaxLeaves = 1
	measure := func(count int) float64 {
		raw := `[` + strings.Repeat(`1234567,`, count-1) + `1234567]`
		observations := []rpc.Observation{aggregateObservation("a", raw)}
		return testing.AllocsPerRun(3, func() {
			_, err := AggregateFieldsWithLimits(observations, 1, limits)
			requireFieldLimit(t, err, "leaves")
		})
	}
	small, large := measure(8), measure(65536)
	if large > small+8 {
		t.Fatalf("rejected array allocated with element count: small=%.0f large=%.0f", small, large)
	}
}

func TestExtractExtensionsOwnsDeliveredLeafBytes(t *testing.T) {
	raw := []byte(`{"first":"same","second":"same","nested":[null,{}]}`)
	sample, err := ExtractExtensions(rpc.SourceRef{ID: "a"}, raw, extensionTestClassifier{}, DefaultExtensionLimits())
	if err != nil {
		t.Fatal(err)
	}
	before, err := json.Marshal(sample)
	if err != nil {
		t.Fatal(err)
	}
	for i := range raw {
		raw[i] = '!'
	}
	after, err := json.Marshal(sample)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("borrowed input escaped into extension output: %s/%v", after, err)
	}
	for i := range sample.Fields {
		if cap(sample.Fields[i].Value) > 64 {
			t.Fatalf("small leaf retained input capacity: %d", cap(sample.Fields[i].Value))
		}
	}
	sample.Fields[0].Value[1] = '!'
	if string(sample.Fields[len(sample.Fields)-1].Value) != `"same"` {
		t.Fatal("distinct leaves share mutable encoding")
	}
}

func FuzzExtractExtensionsMatchesDecodedReference(f *testing.F) {
	for _, seed := range []string{`null`, `{"z":1,"a":2}`, `{"a/b":[1,"<>&"],"~":{}}`, `{"x":1,"x":2}`, `"\ud800"`, `1e400`} {
		f.Add([]byte(seed), uint8(4), uint8(32), uint8(64), uint16(1024))
	}
	f.Fuzz(func(t *testing.T, raw []byte, paths, pathBytes, valueBytes uint8, total uint16) {
		if len(raw) > 64<<10 {
			t.Skip()
		}
		limits := ExtensionLimits{Paths: int(paths) + 1, PathBytes: int(pathBytes) + 1, ValueBytes: int(valueBytes) + 1, Bytes: int(total) + 1}
		assertExtensionsMatchReference(t, raw, limits)
	})
}

func assertExtensionsMatchReference(t *testing.T, raw []byte, limits ExtensionLimits) {
	t.Helper()
	source := rpc.SourceRef{ID: "source", Name: "source name"}
	want, wantErr := extractExtensionsReference(source, raw, extensionTestClassifier{}, limits)
	got, err := ExtractExtensions(source, raw, extensionTestClassifier{}, limits)
	if aggregationErrorText(err) != aggregationErrorText(wantErr) || !reflect.DeepEqual(got, want) {
		t.Fatalf("extensions for %q with %+v = %+v/%v, want %+v/%v", raw, limits, got, err, want, wantErr)
	}
}

// This oracle deliberately decodes and flattens the complete tree. Filtering
// then sorting all leaves independently checks the bounded heap traversal.
func extractExtensionsReference(source rpc.SourceRef, raw []byte, classifier ExtensionClassifier, limits ExtensionLimits) (FieldSample, error) {
	value, err := decodeObservedJSONReference(raw)
	if err != nil {
		return FieldSample{Source: source, State: FieldsExcluded}, err
	}
	all := make(map[string]json.RawMessage)
	flattenJSONReference("", value, all)
	sample := FieldSample{Source: source, State: FieldsComplete}
	var fields []rpc.FieldObservation
	for path, encoded := range all {
		if len(path) > limits.PathBytes {
			sample.State = FieldsTruncated
			continue
		}
		if classifier.IsCorePath(path) {
			continue
		}
		if len(encoded) > limits.ValueBytes {
			sample.State = FieldsTruncated
			continue
		}
		fields = append(fields, rpc.FieldObservation{Path: path, Value: encoded, Sources: []rpc.SourceRef{source}})
	}
	sort.Slice(fields, func(i, j int) bool { return fields[i].Path < fields[j].Path })
	used := 0
	for _, field := range fields {
		charge := len(field.Path) + cap(field.Value) + 128
		if len(sample.Fields) >= limits.Paths || charge > limits.Bytes-used {
			sample.State = FieldsTruncated
			break
		}
		used += charge
		sample.Fields = append(sample.Fields, field)
	}
	return sample, nil
}
