package adjudication

import (
	"container/heap"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

// ExtensionClassifier supplies the method's standard-field boundary. Only
// registered projectors implement it; the generic evaluator knows no fields.
type ExtensionClassifier interface{ IsCorePath(string) bool }

// ExtensionLimits bound retained diagnostics per source. These are internal
// implementation parameters, never caller configuration.
type ExtensionLimits struct{ Paths, PathBytes, ValueBytes, Bytes int }

func DefaultExtensionLimits() ExtensionLimits {
	return ExtensionLimits{Paths: 64, PathBytes: 1024, ValueBytes: 16 << 10, Bytes: 64 << 10}
}

type FieldObservationState uint8

const (
	FieldsUnknown FieldObservationState = iota
	FieldsExcluded
	FieldsComplete
	FieldsTruncated
)

// FieldSample owns only bounded nonstandard leaves. Unknown and truncated
// samples may supply a vote for any path they did not explicitly record.
type FieldSample struct {
	Source rpc.SourceRef
	State  FieldObservationState
	Fields []rpc.FieldObservation
}

// ExtractExtensions inspects one admitted result while its decode slot is
// held. Traversal borrows the validated input and decodes only leaves that may
// enter the bounded result. A max-heap keeps the first Paths+1 leaves in
// escaped JSON Pointer byte order; sorting this
// small set then applies the total-byte stopping rule. The extra leaf tells
// whether the path limit truncated an otherwise complete observation.
func ExtractExtensions(source rpc.SourceRef, raw json.RawMessage, classifier ExtensionClassifier, limits ExtensionLimits) (FieldSample, error) {
	sample := FieldSample{Source: source, State: FieldsComplete}
	if classifier == nil || limits.Paths <= 0 || limits.PathBytes <= 0 || limits.ValueBytes <= 0 || limits.Bytes <= 0 {
		return sample, fmt.Errorf("invalid extension extraction limits or classifier")
	}
	value, err := jsonsafe.Parse(raw)
	if err != nil {
		return FieldSample{Source: source, State: FieldsExcluded}, err
	}
	selected := &extensionHeap{}
	var visit func(string, jsonsafe.Value) error
	visit = func(path string, value jsonsafe.Value) error {
		children := false
		child := func(token string, value jsonsafe.Value) error {
			children = true
			size, fits := fieldPointerBytes(path, token)
			if !fits || size > uint64(limits.PathBytes) {
				sample.State = FieldsTruncated
				return nil
			}
			return visit(joinJSONPointer(path, token), value)
		}
		switch value.Kind() {
		case '{':
			if err := value.Members(child); err != nil {
				return err
			}
		case '[':
			if err := value.Elements(func(index int, item jsonsafe.Value) error {
				return child(strconv.Itoa(index), item)
			}); err != nil {
				return err
			}
		}
		if children || classifier.IsCorePath(path) {
			return nil
		}
		// A full heap already proves truncation. A later path cannot enter
		// the retained prefix, so neither its string nor encoding is needed.
		if selected.Len() > limits.Paths && path >= (*selected)[0].Path {
			return nil
		}
		if fieldValueMinimumBytes(value) > uint64(limits.ValueBytes) {
			sample.State = FieldsTruncated
			return nil
		}
		leaf := decodeFieldLeaf(value)
		size, fits := fieldValueBytes(leaf)
		if !fits || size > uint64(limits.ValueBytes) {
			sample.State = FieldsTruncated
			return nil
		}
		field := rpc.FieldObservation{Path: path, Value: mustMarshal(leaf)}
		if selected.Len() <= limits.Paths {
			heap.Push(selected, field)
		} else {
			heap.Pop(selected)
			heap.Push(selected, field)
		}
		return nil
	}
	if err := visit("", value); err != nil {
		return FieldSample{Source: source, State: FieldsExcluded}, err
	}
	sort.Slice(*selected, func(i, j int) bool { return (*selected)[i].Path < (*selected)[j].Path })
	used, count := 0, 0
	for _, field := range *selected {
		// The retained-data allowance includes field/source metadata and
		// byte capacity. Decode and allocator overhead belong to the work
		// reservation, not this diagnostic retention allowance.
		charge := len(field.Path) + cap(field.Value) + 128
		if count >= limits.Paths || charge > limits.Bytes-used {
			sample.State = FieldsTruncated
			break
		}
		used += charge
		count++
	}
	// Allocate the final field slice once. Append growth must not retain
	// spare field slots outside the explicit retention allowance.
	if count > 0 {
		sample.Fields = make([]rpc.FieldObservation, count)
		for i := range sample.Fields {
			field := (*selected)[i]
			field.Sources = []rpc.SourceRef{source}
			sample.Fields[i] = field
		}
	}
	return sample, nil
}

type extensionHeap []rpc.FieldObservation

func (h extensionHeap) Len() int { return len(h) }

func (h extensionHeap) Less(i, j int) bool { return h[i].Path > h[j].Path }

func (h extensionHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }

func (h *extensionHeap) Push(v any) { *h = append(*h, v.(rpc.FieldObservation)) }

func (h *extensionHeap) Pop() any {
	old := *h
	n := len(old) - 1
	v := old[n]
	old[n] = rpc.FieldObservation{}
	*h = old[:n]
	return v
}

// EvaluateExtensions merges bounded source samples using the frozen basis.
// Eligible dissenters may vote. Missing observations never lower Required.
// T(p) includes only unknown/truncated members without an explicit p vote.
func EvaluateExtensions(samples []FieldSample, basis Basis) (Evaluation, error) {
	result := Evaluation{}
	if basis.Required() <= 0 {
		return result, fmt.Errorf("invalid extension support threshold")
	}
	members := make(map[string]rpc.SourceRef, len(basis.Members))
	for _, member := range basis.Members {
		if member.ID == "" {
			return result, fmt.Errorf("extension member has no identity")
		}
		if _, exists := members[member.ID]; exists {
			return result, fmt.Errorf("duplicate extension member %q", member.ID)
		}
		members[member.ID] = member
	}
	recorded := make(map[string]FieldSample, len(samples))
	groups := make(map[string]map[string]*fieldCandidate)
	for _, sample := range samples {
		member, ok := members[sample.Source.ID]
		if !ok || member != sample.Source {
			return result, fmt.Errorf("extension sample changed frozen member")
		}
		if _, exists := recorded[sample.Source.ID]; exists {
			return result, fmt.Errorf("duplicate extension sample")
		}
		if sample.State > FieldsTruncated {
			return result, fmt.Errorf("invalid extension observation state")
		}
		if (sample.State == FieldsExcluded || sample.State == FieldsUnknown) && len(sample.Fields) != 0 {
			return result, fmt.Errorf("unobserved source has extension fields")
		}
		recorded[sample.Source.ID] = sample
		paths := make(map[string]bool, len(sample.Fields))
		for _, field := range sample.Fields {
			if paths[field.Path] {
				return result, fmt.Errorf("duplicate source extension path")
			}
			paths[field.Path] = true
			byValue := groups[field.Path]
			if byValue == nil {
				byValue = make(map[string]*fieldCandidate)
				groups[field.Path] = byValue
			}
			key := string(field.Value)
			candidate := byValue[key]
			if candidate == nil {
				candidate = &fieldCandidate{value: field.Value}
				byValue[key] = candidate
			}
			candidate.sources = append(candidate.sources, sample.Source)
		}
	}
	for _, member := range basis.Members {
		sample, exists := recorded[member.ID]
		if !exists || sample.State == FieldsUnknown || sample.State == FieldsTruncated {
			result.Diagnostics.Incomplete = true
		}
	}
	for path, byValue := range groups {
		unknown := 0
		for _, member := range basis.Members {
			sample, exists := recorded[member.ID]
			if exists && sample.State != FieldsUnknown && sample.State != FieldsTruncated {
				continue
			}
			explicit := false
			for _, field := range sample.Fields {
				if field.Path == path {
					explicit = true
					break
				}
			}
			if !explicit {
				unknown++
			}
		}
		var winner *fieldCandidate
		qualifying := 0
		for _, candidate := range byValue {
			if len(candidate.sources) >= basis.Required() {
				winner = candidate
				qualifying++
			}
		}
		accepted := qualifying == 1
		if accepted && unknown > 0 {
			accepted = basis.Corroboration.Mode != rpc.CorroborationUnanimity
			second := 0
			for _, candidate := range byValue {
				if candidate != winner && len(candidate.sources) > second {
					second = len(candidate.sources)
				}
			}
			accepted = accepted && second+unknown < basis.Required()
		}
		var conflicts []rpc.FieldObservation
		for _, candidate := range byValue {
			sortSourceRefs(candidate.sources)
			field := rpc.FieldObservation{Path: path, Value: candidate.value, Sources: candidate.sources}
			switch {
			case accepted && candidate == winner:
				result.Accepted = append(result.Accepted, field)
			case qualifying > 1 && len(candidate.sources) >= basis.Required():
				conflicts = append(conflicts, field)
			default:
				// Below-quorum observations remain residual evidence. Distinct
				// spellings alone do not turn them into qualified conflicts.
				result.Diagnostics.Residuals = append(result.Diagnostics.Residuals, field)
			}
		}
		if len(conflicts) > 0 {
			sortFieldObservations(conflicts)
			result.Diagnostics.Conflicts = append(result.Diagnostics.Conflicts, rpc.ConflictField{Path: path, Values: conflicts})
		}
	}
	sortFieldObservations(result.Accepted)
	sortFieldObservations(result.Diagnostics.Residuals)
	sort.Slice(result.Diagnostics.Conflicts, func(i, j int) bool {
		return result.Diagnostics.Conflicts[i].Path < result.Diagnostics.Conflicts[j].Path
	})
	return result, nil
}
