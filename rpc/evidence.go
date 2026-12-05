package rpc

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
)

// FieldObservation is one JSON path/value pair observed from one or more
// upstreams. Value is copied and remains valid after the input observations
// are released.
type FieldObservation struct {
	Path    string
	Value   json.RawMessage
	Sources []SourceRef
}

// Clone isolates one field observation's value bytes and source list.
func (f FieldObservation) Clone() FieldObservation {
	f.Value = cloneRaw(f.Value)
	f.Sources = cloneSourceRefs(f.Sources)
	return f
}

// ConflictField retains all values observed for a path when no single value
// can be selected as the common value. It is intentionally semantic-free: the
// rpc package does not decide whether a field is standard or Ethereum-specific.
type ConflictField struct {
	Path   string
	Values []FieldObservation
}

// Clone isolates one conflict entry and every value it retains.
func (c ConflictField) Clone() ConflictField {
	c.Values = cloneFieldObservations(c.Values)
	return c
}

// FieldDiagnostics contains source-backed observations that were not eligible
// for the accepted field set. It is an audit view, not a protocol verdict.
type FieldDiagnostics struct {
	// Incomplete reports unknown source observations or bounded extraction.
	Incomplete bool
	Residuals  []FieldObservation
	Conflicts  []ConflictField
}

// Clone isolates the diagnostics arrays: residuals and every conflict's
// values are independent after the call.
func (d FieldDiagnostics) Clone() FieldDiagnostics {
	d.Residuals = cloneFieldObservations(d.Residuals)
	if d.Conflicts == nil {
		return d
	}
	conflicts := make([]ConflictField, len(d.Conflicts))
	for i, conflict := range d.Conflicts {
		conflicts[i] = conflict.Clone()
	}
	d.Conflicts = conflicts
	return d
}

// ExtensionKind describes the evidence level of a field outside a method's
// compile-time standard projection.
type ExtensionKind string

const (
	AcceptedExtension ExtensionKind = "accepted_extension"
)

// ExtensionField is source-backed data attached to a selected core object.
// It carries no protocol semantic claim. CoreObjectFingerprint prevents an
// extension from being detached from the object under which it was observed.
type ExtensionField struct {
	Kind                  ExtensionKind
	Path                  string
	Value                 json.RawMessage
	Sources               []SourceRef
	CoreObjectFingerprint string
}

// Clone isolates one extension field's value bytes and source list.
func (e ExtensionField) Clone() ExtensionField {
	e.Value = cloneRaw(e.Value)
	e.Sources = cloneSourceRefs(e.Sources)
	return e
}

// ExtensionSet is a read-only-by-convention collection of non-core fields.
// Values and source slices are copied when built by NewExtensionSet.
type ExtensionSet struct {
	Fields []ExtensionField
}

// Clone isolates the extension set's fields.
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

// NewExtensionSet binds fields to the canonical fingerprint of coreValue.
func NewExtensionSet(coreValue json.RawMessage, accepted []FieldObservation) (ExtensionSet, error) {
	if len(accepted) == 0 {
		if err := jsonsafe.Validate(coreValue); err != nil {
			return ExtensionSet{}, err
		}
		return ExtensionSet{}, nil
	}
	fingerprint, err := CoreObjectFingerprint(coreValue)
	if err != nil {
		return ExtensionSet{}, err
	}
	set := ExtensionSet{}
	for _, field := range accepted {
		set.Fields = append(set.Fields, cloneExtension(AcceptedExtension, field, fingerprint))
	}
	return set, nil
}

// CoreObjectFingerprint returns a stable SHA-256 fingerprint of a JSON core
// object. CanonicalJSON removes object key ordering and formatting differences.
func CoreObjectFingerprint(value json.RawMessage) (string, error) {
	view, err := jsonsafe.Parse(value)
	if err != nil {
		return "", err
	}
	digest := sha256.New()
	// The fixed buffer batches scalar writes without retaining canonical output.
	out := bufio.NewWriterSize(digest, 1024)
	if err := writeCanonicalJSON(out, view); err != nil {
		return "", err
	}
	if err := out.Flush(); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func cloneExtension(kind ExtensionKind, field FieldObservation, fingerprint string) ExtensionField {
	return ExtensionField{
		Kind:                  kind,
		Path:                  field.Path,
		Value:                 append(json.RawMessage(nil), field.Value...),
		Sources:               append([]SourceRef(nil), field.Sources...),
		CoreObjectFingerprint: fingerprint,
	}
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

func cloneFieldObservations(fields []FieldObservation) []FieldObservation {
	if fields == nil {
		return nil
	}
	out := make([]FieldObservation, len(fields))
	for i, field := range fields {
		out[i] = field.Clone()
	}
	return out
}
