package rpc

import "encoding/json"

// ExtensionField is one complete unknown member from actual Core supporters.
// Value owns the original JSON value token, including its internal spelling.
// Different raw values at the same Path are separate entries, without voting.
type ExtensionField struct {
	Path    string
	Value   json.RawMessage
	Sources []SourceRef
}

// Clone isolates the value bytes and source list.
func (e ExtensionField) Clone() ExtensionField {
	e.Value = cloneRaw(e.Value)
	e.Sources = cloneSourceRefs(e.Sources)
	return e
}

// ExtensionSet holds all unknown members from observed Core supporters.
// Fields have stable order for the same observed source set. Values and source
// slices are owned by this result and need no caller-managed release.
type ExtensionSet struct{ Fields []ExtensionField }

// Clone returns an independent snapshot, preserving exact raw value bytes.
func (s ExtensionSet) Clone() ExtensionSet {
	if s.Fields == nil {
		return s
	}
	fields := make([]ExtensionField, len(s.Fields))
	for i, field := range s.Fields {
		fields[i] = field.Clone()
	}
	s.Fields = fields
	return s
}

// SourceEvidence is the retained source material and retention counters for one
// call. Each delivered snapshot owns its slices and nested value bytes.
type SourceEvidence struct {
	Fields    []CapturedField
	Raw       []CapturedResponse
	Bytes     int
	Limit     int
	Dropped   uint64
	Truncated bool
}

// Clone returns an independent copy, including every nested value byte.
func (r SourceEvidence) Clone() SourceEvidence {
	r.Fields = cloneCapturedFields(r.Fields)
	raw := make([]CapturedResponse, len(r.Raw))
	copy(raw, r.Raw)
	r.Raw = raw
	for i := range r.Raw {
		r.Raw[i].Value = append(json.RawMessage(nil), r.Raw[i].Value...)
	}
	return r
}

// FieldsFor returns independent copies of retained entries matching path.
// An empty path selects every field.
func (r SourceEvidence) FieldsFor(path string) []CapturedField {
	if path == "" {
		return cloneCapturedFields(r.Fields)
	}
	out := make([]CapturedField, 0)
	for _, item := range r.Fields {
		if item.Path == path {
			item.Value = append(json.RawMessage(nil), item.Value...)
			out = append(out, item)
		}
	}
	return out
}

// CapturedField is one source's unnormalized top-level response field.
type CapturedField struct {
	Stage  string
	Method string
	Source SourceRef
	Path   string
	Value  json.RawMessage
}

// CapturedResponse is one source's original raw response or transport error.
type CapturedResponse struct {
	Stage     string
	Method    string
	Source    SourceRef
	Value     json.RawMessage
	Error     string
	Truncated bool
}

func cloneCapturedFields(in []CapturedField) []CapturedField {
	out := make([]CapturedField, len(in))
	for i, item := range in {
		out[i] = item
		out[i].Value = append(json.RawMessage(nil), item.Value...)
	}
	return out
}
