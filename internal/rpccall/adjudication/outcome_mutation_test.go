package adjudication

import (
	"errors"
	"slices"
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

func TestResolveCandidatesKeepsInternalFaultCallLevel(t *testing.T) {
	obs, _ := validCorroboratedFixture()
	cause := errors.Join(rpc.ErrInvalidOutcome, errors.New("broken response handoff"))
	obs[2].Exchange = rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: cause}
	obs[2].Answer = rpc.AnswerSummary{Kind: rpc.AnswerUnassessed}
	groups := []rpc.CandidateGroup{{Sources: []rpc.SourceRef{obs[0].Source, obs[1].Source}}}

	outcome, err := ResolveCandidates(Corroboration{Floor: 2}, obs, groups)
	if !errors.Is(err, rpc.ErrInvalidOutcome) || outcome.Decision.Status != rpc.Unknown || outcome.Decision.Adjudication.Reason != rpc.ReasonInternalFailure || len(outcome.Decision.Support) != 2 || len(outcome.Decision.SourceFaults) != 0 || len(outcome.Decision.Faults) != 1 || !errors.Is(outcome.Decision.Faults[0], rpc.ErrInvalidOutcome) || !errors.Is(outcome.Decision.Faults[0], cause) {
		t.Fatalf("internal source failure hidden or attributed to provider: %+v / %v", outcome.Decision, err)
	}
}

type outcomeProtocolCause struct{ cause error }

func (e outcomeProtocolCause) Error() string  { return "upstream protocol cause" }
func (e outcomeProtocolCause) ErrorCode() int { return -32000 }
func (e outcomeProtocolCause) Unwrap() error  { return e.cause }

func TestProtocolCauseWrappingLocalSentinelRemainsProviderFact(t *testing.T) {
	obs := []rpc.SourceSummary{{
		Attempted: true,
		Source:    rpc.SourceRef{ID: "protocol"},
		Exchange:  rpc.Exchange{Progress: rpc.ExchangeCompleted},
		Answer: rpc.AnswerSummary{
			Kind:  rpc.AnswerProtocolError,
			Cause: outcomeProtocolCause{cause: rpc.ErrInvalidResponseState},
		},
	}}
	outcome, err := ResolveCandidates(Corroboration{Floor: 1}, obs, nil)
	if !errors.Is(err, rpc.ErrNoValidResponse) || len(outcome.Decision.SourceFaults) != 1 || len(outcome.Decision.Faults) != 1 {
		t.Fatalf("protocol answer was not preserved as a source fact: %+v / %v", outcome.Decision, err)
	}
	var internal internalSourceFaultView
	if errors.As(outcome.Decision.Faults[0], &internal) {
		t.Fatalf("provider protocol answer became an internal fault: %+v", outcome.Decision.Faults)
	}
}

func TestResolveCandidatesKeepsSourceFactsIndependent(t *testing.T) {
	obs, original := validCorroboratedFixture()
	before := slices.Clone(obs)
	groups := original.Decision.Adjudication.Candidates
	outcome, err := ResolveCandidates(Corroboration{Floor: 2}, obs, groups)
	if err != nil || outcome.Decision.Status != rpc.Corroborated || !slices.Equal(obs, before) {
		t.Fatalf("candidate completion rewrote input facts: %+v / %v", outcome, err)
	}
	outcome.Decision.Sources[0].Source.ID = "changed-source"
	outcome.Decision.Support[0].ID = "changed-support"
	outcome.Decision.Adjudication.Candidates[1].Sources[0].ID = "changed-dissent"
	if !slices.Equal(obs, before) || groups[0].Sources[0].ID != "s1" || groups[1].Sources[0].ID != "s3" {
		t.Fatalf("delivered evidence aliases candidate inputs: %+v / %+v", obs, groups)
	}
}

func TestResolveCandidatesRejectsInvalidMembership(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func([]rpc.SourceSummary, *[]rpc.CandidateGroup)
	}{
		{"empty-group", func(_ []rpc.SourceSummary, groups *[]rpc.CandidateGroup) {
			*groups = append(*groups, rpc.CandidateGroup{})
		}},
		{"unranked-groups", func(_ []rpc.SourceSummary, groups *[]rpc.CandidateGroup) {
			(*groups)[0], (*groups)[1] = (*groups)[1], (*groups)[0]
		}},
		{"missing-candidate", func(_ []rpc.SourceSummary, groups *[]rpc.CandidateGroup) { *groups = (*groups)[:1] }},
		{"unknown-member", func(_ []rpc.SourceSummary, groups *[]rpc.CandidateGroup) { (*groups)[1].Sources[0].ID = "unknown" }},
		{"changed-member", func(_ []rpc.SourceSummary, groups *[]rpc.CandidateGroup) { (*groups)[0].Sources[0].Name = "changed" }},
		{"duplicate-supporter", func(_ []rpc.SourceSummary, groups *[]rpc.CandidateGroup) {
			(*groups)[0].Sources[1] = (*groups)[0].Sources[0]
		}},
		{"member-in-two-groups", func(_ []rpc.SourceSummary, groups *[]rpc.CandidateGroup) {
			(*groups)[1].Sources[0] = (*groups)[0].Sources[0]
		}},
		{"refused-source-votes", func(obs []rpc.SourceSummary, _ *[]rpc.CandidateGroup) { obs[0].Exchange.Cause = rpc.ErrMemoryBudget }},
		{"malformed-facts", func(obs []rpc.SourceSummary, _ *[]rpc.CandidateGroup) { obs[0].Answer.Kind = rpc.AnswerMissing }},
		{"duplicate-input", func(obs []rpc.SourceSummary, _ *[]rpc.CandidateGroup) { obs[1].Source = obs[0].Source }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			obs, original := validCorroboratedFixture()
			groups := original.Decision.Adjudication.Candidates
			tc.mutate(obs, &groups)
			outcome, err := ResolveCandidates(Corroboration{Floor: 2}, obs, groups)
			if !errors.Is(err, rpc.ErrInvalidOutcome) || outcome.Decision.Status != rpc.Unknown || outcome.Decision.Adjudication.Reason != rpc.ReasonInternalFailure || outcome.Decision.Adjudication.Basis != len(obs) || outcome.Decision.Adjudication.Required != 2 || len(outcome.Decision.Support) != 0 {
				t.Fatalf("corrupt candidates manufactured a conclusion: %+v / %v", outcome, err)
			}
		})
	}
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
