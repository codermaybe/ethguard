package rpc

import (
	"encoding/json"
	"testing"
)

func TestSourceEvidenceCloneOwnsValues(t *testing.T) {
	original := SourceEvidence{
		Fields: []CapturedField{{Path: "number", Value: json.RawMessage(`"0x1"`)}},
		Raw:    []CapturedResponse{{Value: json.RawMessage(`{"number":"0x1"}`)}},
		Bytes:  12, Limit: 32, Dropped: 2, Truncated: true,
	}
	cloned := original.Clone()
	cloned.Fields[0].Value[1] = '9'
	cloned.Raw[0].Value[2] = 'X'
	cloned.Fields[0].Path = "other"
	if string(original.Fields[0].Value) != `"0x1"` || string(original.Raw[0].Value) != `{"number":"0x1"}` || original.Fields[0].Path != "number" {
		t.Fatal("clone shares field, response, or nested byte storage")
	}
	if cloned.Bytes != original.Bytes || cloned.Limit != original.Limit || cloned.Dropped != original.Dropped || cloned.Truncated != original.Truncated {
		t.Fatal("clone changed retention counters")
	}
}

func TestSourceEvidenceFieldsForOwnsValues(t *testing.T) {
	evidence := SourceEvidence{Fields: []CapturedField{
		{Path: "number", Value: json.RawMessage(`1`)},
		{Path: "other", Value: json.RawMessage(`2`)},
		{Path: "number", Value: json.RawMessage(`3`)},
	}}
	for _, path := range []string{"", "number"} {
		fields := evidence.FieldsFor(path)
		want := 3
		if path != "" {
			want = 2
		}
		if len(fields) != want {
			t.Fatalf("FieldsFor(%q) returned %d entries, want %d", path, len(fields), want)
		}
		fields[0].Value[0] = '9'
		fields[0].Path = "changed"
		if string(evidence.Fields[0].Value) != "1" || evidence.Fields[0].Path != "number" {
			t.Fatalf("FieldsFor(%q) shares storage", path)
		}
	}
	if len(evidence.FieldsFor("missing")) != 0 {
		t.Fatal("unmatched path returned fields")
	}
}
