package shapeprobe

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/codermaybe/ethguard/internal/diagnostics/fieldinventory"
	"github.com/codermaybe/ethguard/rpc"
)

// ObservedField is an offline inventory entry. Sources describe who supplied
// these bytes and carry no production support or quorum claim.
type ObservedField struct {
	Path    string
	Value   json.RawMessage
	Sources []rpc.SourceRef
}

// FieldClassification compares all usable source inventories, without voting.
type FieldClassification struct {
	Core       []ObservedField
	Extensions []ObservedField
	Problems   []string
}

func ClassifyFields(method string, samples []FieldSample) (FieldClassification, error) {
	var result FieldClassification
	type key struct{ path, raw string }
	core, unknown := make(map[key]*ObservedField), make(map[key]*ObservedField)
	seen := make(map[string]bool, len(samples))
	appendFields := func(dst map[key]*ObservedField, values map[string]json.RawMessage, source string) {
		for path, raw := range values {
			k := key{path: path, raw: string(raw)}
			field := dst[k]
			if field == nil {
				field = &ObservedField{Path: path, Value: raw}
				dst[k] = field
			}
			field.Sources = append(field.Sources, rpc.SourceRef{ID: source})
		}
	}
	for _, sample := range samples {
		if sample.SourceID == "" || seen[sample.SourceID] {
			return FieldClassification{}, fmt.Errorf("field inventory source missing or repeated: %q", sample.SourceID)
		}
		seen[sample.SourceID] = true
		if len(sample.Result) == 0 {
			result.Problems = append(result.Problems, sample.SourceID+": no observed result")
			continue
		}
		inventory, err := fieldinventory.Inspect(method, sample.Result)
		if err != nil {
			result.Problems = append(result.Problems, sample.SourceID+": "+err.Error())
			continue
		}
		appendFields(core, inventory.Official, sample.SourceID)
		appendFields(unknown, inventory.Unknown, sample.SourceID)
	}
	finish := func(groups map[key]*ObservedField) []ObservedField {
		out := make([]ObservedField, 0, len(groups))
		for _, field := range groups {
			sort.Slice(field.Sources, func(i, j int) bool { return field.Sources[i].ID < field.Sources[j].ID })
			out = append(out, *field)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Path != out[j].Path {
				return out[i].Path < out[j].Path
			}
			return string(out[i].Value) < string(out[j].Value)
		})
		return out
	}
	result.Core, result.Extensions = finish(core), finish(unknown)
	sort.Strings(result.Problems)
	return result, nil
}
