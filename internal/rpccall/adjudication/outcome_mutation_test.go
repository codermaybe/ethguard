package adjudication

import (
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func validCorroboratedFixture() ([]rpc.SourceSummary, Outcome) {
	s1 := rpc.SourceRef{ID: "s1"}
	s2 := rpc.SourceRef{ID: "s2"}
	s3 := rpc.SourceRef{ID: "s3"}
	obs := []rpc.SourceSummary{
		{Source: s1, Attempted: true, Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.AnswerSummary{Kind: rpc.AnswerResult}},
		{Source: s2, Attempted: true, Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.AnswerSummary{Kind: rpc.AnswerResult}},
		{Source: s3, Attempted: true, Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.AnswerSummary{Kind: rpc.AnswerResult}},
	}
	outcome := Outcome{
		Decision: rpc.Decision{
			Status:         rpc.Corroborated,
			Value:          []byte(`"0x1"`),
			Representative: s1,
			Support:        []rpc.SourceRef{s1, s2},
			Reject:         []rpc.SourceRef{s3},
			Adjudication: rpc.Adjudication{
				Basis:    3,
				Required: 2,
				Reason:   rpc.ReasonAccepted,
				Candidates: []rpc.CandidateGroup{
					{Sources: []rpc.SourceRef{s1, s2}},
					{Sources: []rpc.SourceRef{s3}},
				},
			},
		},
		Verdicts: []SourceVerdict{
			{Source: s1, Kind: rpc.VerdictSupported, Method: rpc.Interpretation{State: rpc.InterpretationValidated}},
			{Source: s2, Kind: rpc.VerdictSupported, Method: rpc.Interpretation{State: rpc.InterpretationValidated}},
			{Source: s3, Kind: rpc.VerdictDissented, Method: rpc.Interpretation{State: rpc.InterpretationValidated}},
		},
	}
	return obs, outcome
}

func TestOutcomeValidateSourcesMutations(t *testing.T) {
	baseObs, baseOut := validCorroboratedFixture()
	if err := baseOut.ValidateSources(baseObs); err != nil {
		t.Fatalf("baseline fixture invalid: %v", err)
	}

	t.Run("invariant_breaking_mutations_rejected", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(obs []rpc.SourceSummary, o *Outcome)
		}{
			{"unknown_decision_status", func(_ []rpc.SourceSummary, o *Outcome) { o.Decision.Status = rpc.Status(99) }},
			{"unknown_adjudication_reason", func(_ []rpc.SourceSummary, o *Outcome) { o.Decision.Adjudication.Reason = rpc.DecisionReason(99) }},
			{"source_coverage_mismatch", func(_ []rpc.SourceSummary, o *Outcome) { o.Verdicts = o.Verdicts[:2] }},
			{"empty_input_source_id", func(obs []rpc.SourceSummary, _ *Outcome) { obs[0].Source.ID = "" }},
			{"duplicate_input_source_id", func(obs []rpc.SourceSummary, _ *Outcome) { obs[1].Source.ID = obs[0].Source.ID }},
			{"unattempted_with_exchange_progress", func(obs []rpc.SourceSummary, _ *Outcome) { obs[2].Attempted = false }},
			{"unknown_source_in_verdicts", func(_ []rpc.SourceSummary, o *Outcome) { o.Verdicts[2].Source.ID = "unknown" }},
			{"unknown_verdict_kind", func(_ []rpc.SourceSummary, o *Outcome) { o.Verdicts[2].Kind = rpc.VerdictKind(99) }},
			{"overwrote_prior_method_refusal", func(obs []rpc.SourceSummary, _ *Outcome) {
				obs[2].Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: errors.New("prior")}
			}},
			{"invalid_method_interpretation", func(_ []rpc.SourceSummary, o *Outcome) {
				o.Verdicts[2].Method = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: nil}
			}},
			{"support_without_validated_interpretation", func(_ []rpc.SourceSummary, o *Outcome) {
				o.Verdicts[0].Method = rpc.Interpretation{State: rpc.InterpretationUnassessed}
			}},
			{"absent_after_attempt", func(_ []rpc.SourceSummary, o *Outcome) { o.Verdicts[2].Kind = rpc.VerdictAbsent }},
			{"excluded_without_interpretation", func(_ []rpc.SourceSummary, o *Outcome) { o.Verdicts[2].Kind = rpc.VerdictExcluded }},
			{"unusable_without_cause", func(_ []rpc.SourceSummary, o *Outcome) { o.Verdicts[2].Kind = rpc.VerdictUnusable }},
			{"voting_basis_mismatch", func(_ []rpc.SourceSummary, o *Outcome) { o.Decision.Adjudication.Basis = 2 }},
			{"invalid_required_support_zero", func(_ []rpc.SourceSummary, o *Outcome) { o.Decision.Adjudication.Required = 0 }},
			{"duplicate_supporter", func(_ []rpc.SourceSummary, o *Outcome) {
				o.Decision.Support = []rpc.SourceRef{o.Verdicts[0].Source, o.Verdicts[0].Source}
			}},
			{"support_disagrees_with_verdict", func(_ []rpc.SourceSummary, o *Outcome) {
				o.Decision.Support = append(o.Decision.Support, o.Verdicts[2].Source)
				o.Decision.Reject = nil
			}},
			{"judged_candidate_missing_from_reject", func(_ []rpc.SourceSummary, o *Outcome) { o.Decision.Reject = nil }},
			{"empty_candidate_group", func(_ []rpc.SourceSummary, o *Outcome) {
				o.Decision.Adjudication.Candidates = append(o.Decision.Adjudication.Candidates, rpc.CandidateGroup{})
			}},
			{"candidate_group_mixes_support_and_dissent", func(_ []rpc.SourceSummary, o *Outcome) {
				o.Decision.Adjudication.Candidates = []rpc.CandidateGroup{
					{Sources: []rpc.SourceRef{o.Verdicts[0].Source, o.Verdicts[1].Source, o.Verdicts[2].Source}},
				}
			}},
			{"support_split_across_multiple_candidates", func(_ []rpc.SourceSummary, o *Outcome) {
				o.Decision.Adjudication.Candidates = []rpc.CandidateGroup{
					{Sources: []rpc.SourceRef{o.Verdicts[0].Source}},
					{Sources: []rpc.SourceRef{o.Verdicts[1].Source}},
					{Sources: []rpc.SourceRef{o.Verdicts[2].Source}},
				}
			}},
			{"candidate_missing_from_groups", func(_ []rpc.SourceSummary, o *Outcome) {
				o.Decision.Adjudication.Candidates = o.Decision.Adjudication.Candidates[:1]
			}},
			{"acceptance_below_required_support", func(_ []rpc.SourceSummary, o *Outcome) { o.Decision.Adjudication.Required = 3 }},
			{"corroborated_with_single_supporter", func(_ []rpc.SourceSummary, o *Outcome) {
				o.Verdicts[1].Kind = rpc.VerdictDissented
				o.Decision.Support = []rpc.SourceRef{o.Verdicts[0].Source}
				o.Decision.Reject = []rpc.SourceRef{o.Verdicts[1].Source, o.Verdicts[2].Source}
				o.Decision.Adjudication.Required = 1
				o.Decision.Adjudication.Candidates = []rpc.CandidateGroup{
					{Sources: []rpc.SourceRef{o.Verdicts[0].Source}},
					{Sources: []rpc.SourceRef{o.Verdicts[1].Source, o.Verdicts[2].Source}},
				}
			}},
			{"accepted_with_unknown_status", func(_ []rpc.SourceSummary, o *Outcome) { o.Decision.Status = rpc.Unknown }},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				obs, out := validCorroboratedFixture()
				tc.mutate(obs, &out)
				err := out.ValidateSources(obs)
				if !errors.Is(err, rpc.ErrInvalidOutcome) {
					t.Fatalf("mutation %q: expected ErrInvalidOutcome, got %v", tc.name, err)
				}
			})
		}
	})

	t.Run("valid_single_field_mutations_accepted", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(o *Outcome)
		}{
			{"reorder_verdicts", func(o *Outcome) { o.Verdicts[0], o.Verdicts[2] = o.Verdicts[2], o.Verdicts[0] }},
			{"reorder_support", func(o *Outcome) {
				o.Decision.Support[0], o.Decision.Support[1] = o.Decision.Support[1], o.Decision.Support[0]
			}},
			{"reorder_candidate_groups", func(o *Outcome) {
				o.Decision.Adjudication.Candidates[0], o.Decision.Adjudication.Candidates[1] =
					o.Decision.Adjudication.Candidates[1], o.Decision.Adjudication.Candidates[0]
			}},
			{"add_non_source_fault", func(o *Outcome) { o.Decision.Faults = []error{errors.New("diagnostic")} }},
			{"change_value_and_provenance", func(o *Outcome) {
				o.Decision.Value = []byte(`"0x2"`)
				o.Decision.Provenance = []byte(`{"block":"0x1"}`)
			}},
			{"lower_required_within_bounds", func(o *Outcome) { o.Decision.Adjudication.Required = 1 }},
			{"change_status_to_selected", func(o *Outcome) { o.Decision.Status = rpc.Selected }},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				obs, out := validCorroboratedFixture()
				tc.mutate(&out)
				if err := out.ValidateSources(obs); err != nil {
					t.Fatalf("valid mutation %q rejected: %v", tc.name, err)
				}
			})
		}
	})
}
