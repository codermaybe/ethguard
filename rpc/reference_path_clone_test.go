package rpc

import "testing"

func TestReferenceCloneOwnsPathWitnesses(t *testing.T) {
	original := ReferenceEvidence{Paths: []ReferencePath{{Source: SourceRef{ID: "a"}, TipHeight: 3, Hashes: []string{"three", "two"}}}}
	original.RangeEnd = &ReferenceEvidence{Paths: []ReferencePath{{Hashes: []string{"four"}}}, Support: []SourceRef{{ID: "b"}}}
	copy := original.Clone()
	copy.Paths[0].Source.ID = "b"
	copy.Paths[0].Hashes[1] = "fork"
	copy.RangeEnd.Paths[0].Hashes[0] = "foreign"
	copy.RangeEnd.Support[0].ID = "c"
	if original.Paths[0].Source.ID != "a" || original.Paths[0].Hashes[1] != "two" {
		t.Fatal("reference witness aliases its published clone")
	}
	if original.RangeEnd.Paths[0].Hashes[0] != "four" || original.RangeEnd.Support[0].ID != "b" {
		t.Fatal("mixed range endpoint evidence aliases its clone")
	}
}
