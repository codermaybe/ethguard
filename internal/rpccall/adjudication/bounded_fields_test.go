package adjudication

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

type extensionTestClassifier struct{}

func (extensionTestClassifier) IsCorePath(path string) bool { return path == "/core" }

func TestExtractExtensionsBoundedDeterministic(t *testing.T) {
	limits := DefaultExtensionLimits()
	limits.Paths = 1
	source := rpc.SourceRef{ID: "a"}
	for _, raw := range []string{`{"q":2,"core":3,"p":1}`, `{"p":1,"q":2,"core":3}`} {
		sample, err := ExtractExtensions(source, json.RawMessage(raw), extensionTestClassifier{}, limits)
		if err != nil || sample.State != FieldsTruncated || len(sample.Fields) != 1 || sample.Fields[0].Path != "/p" || string(sample.Fields[0].Value) != "1" {
			t.Fatalf("sample=%+v err=%v", sample, err)
		}
	}
	// Pointer byte order is not object-key order: the NUL sibling sorts before
	// the nested slash even though its key is longer than the parent key.
	sample, err := ExtractExtensions(source, json.RawMessage(`{"a":{"x":1},"a\u0000":2}`), extensionTestClassifier{}, limits)
	if err != nil || len(sample.Fields) != 1 || sample.Fields[0].Path != "/a\x00" {
		t.Fatalf("pointer order: %+v %v", sample, err)
	}
}

func TestExtractExtensionsSkippedOversizeAndTotalStop(t *testing.T) {
	source := rpc.SourceRef{ID: "a"}
	limits := DefaultExtensionLimits()
	limits.ValueBytes = 3
	limits.Bytes = 260
	sample, err := ExtractExtensions(source, json.RawMessage(`{"a":"oversize","b":1,"c":2,"d":3}`), extensionTestClassifier{}, limits)
	if err != nil || sample.State != FieldsTruncated || len(sample.Fields) != 1 || sample.Fields[0].Path != "/b" {
		t.Fatalf("sample=%+v err=%v", sample, err)
	}
	limits = DefaultExtensionLimits()
	sample, err = ExtractExtensions(source, json.RawMessage(`{"core":1,"empty":{},"null":null,"a/b":[]}`), extensionTestClassifier{}, limits)
	if err != nil || sample.State != FieldsComplete || len(sample.Fields) != 3 || sample.Fields[0].Path != "/a~1b" {
		t.Fatalf("sample=%+v err=%v", sample, err)
	}
}

func TestEvaluateExtensionsUnknownVotes(t *testing.T) {
	members := []rpc.SourceRef{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}, {ID: "e"}}
	cases := []struct {
		name                 string
		mode                 rpc.CorroborationMode
		values               []string
		states               []FieldObservationState
		accepted, incomplete bool
	}{
		{"three votes two unknown", rpc.CorroborationMajority, []string{"1", "1", "1", "", ""}, []FieldObservationState{FieldsComplete, FieldsComplete, FieldsComplete, FieldsUnknown, FieldsUnknown}, true, true},
		{"two votes two unknown", rpc.CorroborationMajority, []string{"1", "1", "", "", ""}, []FieldObservationState{FieldsComplete, FieldsComplete, FieldsComplete, FieldsUnknown, FieldsUnknown}, false, true},
		{"unanimity unknown", rpc.CorroborationUnanimity, []string{"1", "1", "1", "", ""}, []FieldObservationState{FieldsComplete, FieldsComplete, FieldsComplete, FieldsUnknown, FieldsUnknown}, false, true},
		{"complete absence", rpc.CorroborationMajority, []string{"1", "", "1", "1", ""}, []FieldObservationState{FieldsComplete, FieldsComplete, FieldsComplete, FieldsComplete, FieldsExcluded}, true, false},
		{"truncated explicit votes", rpc.CorroborationMajority, []string{"1", "1", "1", "", ""}, []FieldObservationState{FieldsTruncated, FieldsTruncated, FieldsTruncated, FieldsUnknown, FieldsUnknown}, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			basis := FreezeBasis(members, Corroboration{Mode: tc.mode, Floor: 1})
			samples := make([]FieldSample, len(members))
			for i, member := range members {
				samples[i] = FieldSample{Source: member, State: tc.states[i]}
				if tc.values[i] != "" {
					samples[i].Fields = []rpc.FieldObservation{{Path: "/p", Value: json.RawMessage(tc.values[i])}}
				}
			}
			result, err := EvaluateExtensions(samples, basis)
			if err != nil || (len(result.Accepted) == 1) != tc.accepted || result.Diagnostics.Incomplete != tc.incomplete {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			for i, j := 0, len(samples)-1; i < j; i, j = i+1, j-1 {
				samples[i], samples[j] = samples[j], samples[i]
			}
			reversed, err := EvaluateExtensions(samples, basis)
			if err != nil || !reflect.DeepEqual(result, reversed) {
				t.Fatalf("arrival order changed result: %+v vs %+v (%v)", result, reversed, err)
			}
		})
	}
}

func TestEvaluateExtensionsRejectsDuplicateSource(t *testing.T) {
	source := rpc.SourceRef{ID: "a"}
	basis := FreezeBasis([]rpc.SourceRef{source}, Corroboration{Mode: rpc.CorroborationMajority, Floor: 1})
	sample := FieldSample{Source: source, State: FieldsComplete}
	if _, err := EvaluateExtensions([]FieldSample{sample, sample}, basis); err == nil {
		t.Fatal("duplicate source accepted")
	}
}

// The bounded default keeps the established diagnostic distinction: values
// below Q are residuals, even when there is more than one spelling.
func TestEvaluateExtensionsPreservesResidualAttribution(t *testing.T) {
	members := []rpc.SourceRef{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}
	basis := FreezeBasis(members, Corroboration{Mode: rpc.CorroborationMajority, Floor: 1})
	samples := make([]FieldSample, len(members))
	for i, member := range members {
		samples[i] = FieldSample{Source: member, State: FieldsComplete}
		if i < 3 {
			value := json.RawMessage(`"common"`)
			if i == 2 {
				value = json.RawMessage(`"other"`)
			}
			samples[i].Fields = []rpc.FieldObservation{{Path: "/vendor", Value: value}}
		}
	}
	got, err := EvaluateExtensions(samples, basis)
	if err != nil || len(got.Accepted) != 0 || len(got.Diagnostics.Conflicts) != 0 || len(got.Diagnostics.Residuals) != 2 {
		t.Fatalf("below-quorum values: %+v, %v", got, err)
	}
	if len(got.Diagnostics.Residuals[0].Sources) != 2 || len(got.Diagnostics.Residuals[1].Sources) != 1 || got.Diagnostics.Residuals[1].Sources[0] != members[2] {
		t.Fatalf("lost source attribution: %+v", got.Diagnostics.Residuals)
	}
}
