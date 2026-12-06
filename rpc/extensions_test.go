package rpc

import (
	"encoding/json"
	"testing"
)

func TestExtensionClonePreservesRawVariantsAndIsolation(t *testing.T) {
	original := ExtensionSet{Fields: []ExtensionField{
		{Path: "/vendor", Value: json.RawMessage(` { "b": 1.0, "a": "\u0061" } `), Sources: []SourceRef{{ID: "a"}}},
		{Path: "/vendor", Value: json.RawMessage(`{"a":"a","b":1}`), Sources: []SourceRef{{ID: "b"}}},
	}}
	clone := original.Clone()
	for i := range original.Fields {
		if string(clone.Fields[i].Value) != string(original.Fields[i].Value) {
			t.Fatal("clone changed original token")
		}
	}
	clone.Fields[0].Value[0] = '!'
	clone.Fields[0].Sources[0].ID = "changed"
	if original.Fields[0].Value[0] != ' ' || original.Fields[0].Sources[0].ID != "a" {
		t.Fatal("clone shared mutable storage")
	}
	if (ExtensionSet{}).Clone().Fields != nil {
		t.Fatal("clone materialized nil fields")
	}
}
