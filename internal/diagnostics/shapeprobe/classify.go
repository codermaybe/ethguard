package shapeprobe

import (
	"encoding/json"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/fieldprojection"
	"github.com/codermaybe/ethguard/rpc"
)

// FieldClassification is a report-only projection of one observation batch.
// Core fields are declared by the method's current standard projection;
// extensions are observed values outside that projection. Diagnostics retain
// values that did not meet the fixed-basis threshold or had multiple
// threshold-qualified values.
type FieldClassification struct {
	Core        []rpc.FieldObservation
	Extensions  []rpc.FieldObservation
	Diagnostics rpc.FieldDiagnostics
}

// ClassifyFields applies the same fixed-basis field evaluator used by the
// runtime observation seam, then projects accepted paths through the current
// method field declaration. This is deliberately offline/report-only.
func sourceRefs(samples []FieldSample) []rpc.SourceRef {
	refs := make([]rpc.SourceRef, len(samples))
	for i, sample := range samples {
		refs[i] = rpc.SourceRef{ID: sample.SourceID}
	}
	return refs
}
func ClassifyFields(method string, samples []FieldSample) (FieldClassification, error) {
	observations := make([]rpc.Observation, len(samples))
	for i, sample := range samples {
		observations[i] = rpc.Observation{Attempted: true,
			Source: rpc.SourceRef{ID: sample.SourceID}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: append(json.RawMessage(nil), sample.Result...)}},
		}
	}
	evaluation, err := adjudication.AggregateFieldsWithCorroboration(observations, adjudication.FreezeBasis(sourceRefs(samples), adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}))
	if err != nil {
		return FieldClassification{}, err
	}
	projected := fieldprojection.ProjectStandard(evaluation, standardFields(method))
	return FieldClassification{
		Core:        projected.Core,
		Extensions:  projected.AcceptedExtensions,
		Diagnostics: evaluation.Diagnostics,
	}, nil
}

func standardFields(method string) []fieldprojection.StandardField {
	if fields, err := fieldprojection.ExecutionAPIStandardFields(method); err == nil {
		return fields
	}
	// Scalar results use the empty JSON Pointer path. Local object methods
	// remain extension observations until their official result schema is
	// registered; this fallback never promotes nested fields to Core.
	return []fieldprojection.StandardField{{Path: "", Required: true}}
}
