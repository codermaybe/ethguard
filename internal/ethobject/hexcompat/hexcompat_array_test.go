package hexcompat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
)

func TestArrayCompatibilityMatchesDecodedReference(t *testing.T) {
	unchanged := ` { "size" : "0xa", "vendor" : { "text" : "<>&", "numbers" : [ 1e400, -0, 1.00 ] } } `
	changed := ` { "size" : "0XA", "calls" : [ { "returnData" : "0XAB", "vendor" : [ 1, 2 ] } ] } `
	for _, parts := range [][]string{
		{}, {unchanged}, {changed},
		{changed, unchanged, unchanged},
		{unchanged, changed, unchanged},
		{unchanged, unchanged, changed},
		{`null`, `true`, `1e400`, unchanged, changed},
		{` { "calls" : [ { "returnData" : "0xab" }, { "returnData" : "0XAB" } ] } `},
	} {
		raw := json.RawMessage(" \n[ " + strings.Join(parts, " , ") + " ]\t")
		before := bytes.Clone(raw)
		want, err := foldDecodedReference(raw, simulateFields)
		if err != nil {
			t.Fatal(err)
		}
		got, err := SimulateResult(raw)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("array compatibility = %s/%v, want %s", got, err, want)
		}
		if !bytes.Equal(raw, before) {
			t.Fatal("array compatibility mutated source evidence")
		}
		if !bytes.Equal(got, raw) {
			for i := range raw {
				raw[i] = '!'
			}
			if !bytes.Equal(got, want) {
				t.Fatal("changed array retained input bytes")
			}
		}
	}
}

func TestUnchangedArrayCompatibilityDoesNotAllocateOutput(t *testing.T) {
	// A valid JSON array of wrong-shaped scalar rows must remain unchanged for
	// generated validation. The standard scanner may allocate a fixed shell
	// (including when race instrumentation drops pooled state), but there must
	// be no output buffer or element slice proportional to the source array.
	for _, count := range []int{8, 65536} {
		raw := json.RawMessage(" \n[" + strings.Repeat("null,", count-1) + "null]\t")
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		got, err := SimulateResult(raw)
		runtime.ReadMemStats(&after)
		if err != nil || len(got) != len(raw) || &got[0] != &raw[0] {
			t.Fatalf("unchanged array did not preserve its source view: %v", err)
		}
		if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 16<<10 {
			t.Fatalf("unchanged %d-element array allocated %d bytes", count, allocated)
		}
	}
}

func TestArrayProjectionDoesNotReserveDiscardedPayload(t *testing.T) {
	// Log projection drops undeclared fields. The final small simulation array
	// must not carry a capacity reservation based on the discarded source.
	raw := json.RawMessage(`[{"calls":[{"logs":[{"vendor":"` + strings.Repeat("a", 4<<20) + `"}]}]}]`)
	got, err := SimulateResult(raw)
	if err != nil || string(got) != `[{"calls":[{"logs":[{}]}]}]` {
		t.Fatalf("projected array = %s/%v", got, err)
	}
	if cap(got) > 1024 {
		t.Fatalf("small projection retains discarded payload capacity: len=%d cap=%d", len(got), cap(got))
	}
}

func BenchmarkArrayCompatibility(b *testing.B) {
	prefix := strings.Repeat("null,", 65535)
	for _, fixture := range []struct {
		name, tail string
	}{
		{"unchanged", "null"},
		{"changed-last", `{"size":"0XA"}`},
	} {
		raw := json.RawMessage("[" + prefix + fixture.tail + "]")
		b.Run(fixture.name, func(b *testing.B) {
			b.SetBytes(int64(len(raw)))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := SimulateResult(raw); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func FuzzArrayCompatibilityMatchesDecodedReference(f *testing.F) {
	for _, seed := range []string{`[]`, `[null,{"size":"0XA"}]`, `[ { "vendor" : [ 1, 2 ] }, { "size" : "0XA" } ]`, `[{"calls":[{"returnData":"0XAB"}]}]`} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 64<<10 || jsonsafe.Validate(raw) != nil {
			t.Skip()
		}
		want, wantErr := foldDecodedReference(raw, simulateFields)
		got, err := SimulateResult(raw)
		if fmt.Sprint(err) != fmt.Sprint(wantErr) || !bytes.Equal(got, want) {
			t.Fatalf("array compatibility = %s/%v, want %s/%v", got, err, want, wantErr)
		}
	})
}

// The former decoder-based traversal remains independent of borrowed views
// and delayed buffer construction, including its unchanged-input behavior.
func foldDecodedReference(raw json.RawMessage, tree *fieldTree) (json.RawMessage, error) {
	if tree == nil {
		return raw, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return raw, nil
	}
	switch trimmed[0] {
	case '"':
		if !tree.hex {
			return raw, nil
		}
		value := codec.FoldHexSpelling(raw)
		if tree.hexByte {
			if checked, err := ethapi.NewHexByte(value); err == nil {
				return checked.MarshalJSON()
			}
		}
		return value, nil
	case '[':
		if tree.items == nil {
			return raw, nil
		}
		var rows []json.RawMessage
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, err
		}
		changed := false
		for i := range rows {
			value, err := foldDecodedReference(rows[i], tree.items)
			if err != nil {
				return nil, err
			}
			changed = changed || !bytes.Equal(rows[i], value)
			rows[i] = value
		}
		if !changed {
			return raw, nil
		}
		return codec.MarshalNoEscape(rows)
	case '{':
		var members map[string]json.RawMessage
		if err := json.Unmarshal(raw, &members); err != nil {
			return nil, err
		}
		if tree.txBranches != nil {
			var kind string
			if err := json.Unmarshal(codec.FoldHexSpelling(members["type"]), &kind); err != nil {
				return raw, nil
			}
			branch, exists := tree.txBranches[kind]
			if !exists {
				return raw, nil
			}
			tree = branch
		}
		if tree.fields == nil {
			return raw, nil
		}
		out := members
		if tree.project {
			out = make(map[string]json.RawMessage, len(tree.fields))
		}
		changed := false
		for name, child := range tree.fields {
			if member, present := members[name]; present {
				value, err := foldDecodedReference(member, child)
				if err != nil {
					return nil, err
				}
				changed = changed || !bytes.Equal(member, value)
				out[name] = value
			}
		}
		if !changed && len(out) == len(members) {
			return raw, nil
		}
		return codec.MarshalNoEscape(out)
	default:
		return raw, nil
	}
}
