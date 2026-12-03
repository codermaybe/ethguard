package adjudication

import "github.com/codermaybe/ethguard/rpc"

// SourceFacts projects material-bearing input after its owner has checked the
// Response contract. The projection borrows immutable causes and owns no body.
func SourceFacts(item rpc.Observation) rpc.SourceSummary {
	a := item.Response.Answer
	return rpc.SourceSummary{Attempted: item.Attempted, Source: item.Source, Exchange: item.Response.Exchange,
		Answer: rpc.AnswerSummary{Kind: a.Kind, Cause: a.Cause, Interpretation: a.Interpretation}}
}

func sourceFacts(items []rpc.Observation) []rpc.SourceSummary {
	facts := make([]rpc.SourceSummary, len(items))
	for i, item := range items {
		facts[i] = SourceFacts(item)
	}
	return facts
}

// SourceCause projects a saved refusal without requiring released material.
// Protocol errors become candidates only for an explicitly opted-in resolver.
// Passing false also gives the final health/diagnostic cause of a source.
func SourceCause(source rpc.SourceSummary, includeProtocolError bool) error {
	a := source.Answer
	if err := a.Validate(source.Exchange); err != nil {
		return err
	}
	if source.Exchange.Cause != nil {
		return source.Exchange.Cause
	}
	if a.Interpretation.Cause != nil {
		return a.Interpretation.Cause
	}
	if a.Kind == rpc.AnswerResult || includeProtocolError && a.Kind == rpc.AnswerProtocolError {
		return nil
	}
	if a.Cause != nil {
		return a.Cause
	}
	return rpc.ErrNoResponse
}
