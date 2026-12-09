package ethapi_test

import (
	"bytes"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
)

// The canonical writer and typed constructor consume the same schema but use
// separate representations. Compare every pinned successful result, including
// nullable and array roots, without invoking method-specific protection rules.
func TestCanonicalResultMatchesTypedOfficialCorpus(t *testing.T) {
	parsers := generatedResultParsers()
	for _, vector := range readOfficialVectors(t) {
		if vector.Error != nil {
			continue
		}
		t.Run(vector.Identity(), func(t *testing.T) {
			parse, ok := parsers[vector.Method]
			if !ok {
				t.Fatalf("missing typed constructor for %s", vector.Method)
			}
			view, err := jsonsafe.Parse(vector.Result)
			if err != nil {
				t.Fatal(err)
			}
			projected, err := response.ProjectResult(vector.Method, view)
			if err != nil {
				t.Fatal(err)
			}
			typed, err := parse(projected)
			if err != nil {
				t.Fatal(err)
			}
			want, err := codec.MarshalNoEscape(typed)
			if err != nil {
				t.Fatal(err)
			}
			got, err := response.CanonicalResult(vector.Method, view)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("canonical output differs from typed constructor: lengths %d and %d", len(got), len(want))
			}
			if len(got) != cap(got) {
				t.Fatalf("canonical output retained capacity: len=%d cap=%d", len(got), cap(got))
			}
			document, err := response.CanonicalResultDocument(vector.Method, view)
			if err != nil {
				t.Fatal(err)
			}
			owned, ok := document.Take()
			if !ok || !bytes.Equal(owned, want) || len(owned) != cap(owned) {
				t.Fatal("document transfer changed canonical output or retained capacity")
			}
		})
	}
}
