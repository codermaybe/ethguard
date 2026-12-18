package adjudication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func resourceObservations(pattern string) []rpc.Observation {
	var items []rpc.Observation
	for i, kind := range pattern {
		item := rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: fmt.Sprintf("member-%d", i)}}
		switch kind {
		case 'L':
			item.Response.Exchange = rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 200, Cause: &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}}
		case 'U':
			item.Response.Exchange = rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("upstream unavailable")}
		default:
			item.Response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(fmt.Sprintf("%q", string(kind)))}}
		}
		items = append(items, item)
	}
	return items
}

func TestResourceStrictMatrix(t *testing.T) {
	cases := []struct {
		pattern             string
		majority, unanimity rpc.DecisionReason
		support, reject     int
	}{
		{"AAAAL", rpc.ReasonAccepted, rpc.ReasonResourceLimit, 4, 0},
		{"AAABL", rpc.ReasonAccepted, rpc.ReasonConflictingCandidates, 3, 1},
		{"AABLU", rpc.ReasonResourceLimit, rpc.ReasonConflictingCandidates, 2, 1},
		{"ABLUU", rpc.ReasonConflictingCandidates, rpc.ReasonConflictingCandidates, 1, 1},
		{"AALUU", rpc.ReasonResourceLimit, rpc.ReasonResourceLimit, 2, 0},
		{"ALUUU", rpc.ReasonResourceLimit, rpc.ReasonResourceLimit, 1, 0},
		{"LUUUU", rpc.ReasonResourceLimit, rpc.ReasonResourceLimit, 0, 0},
		{"LLLLL", rpc.ReasonResourceLimit, rpc.ReasonResourceLimit, 0, 0},
		{"AAUUU", rpc.ReasonInsufficientSupport, rpc.ReasonInsufficientSupport, 2, 0},
		{"ABUUU", rpc.ReasonConflictingCandidates, rpc.ReasonConflictingCandidates, 1, 1},
		{"AAAUU", rpc.ReasonAccepted, rpc.ReasonAccepted, 3, 0},
		{"AAABU", rpc.ReasonAccepted, rpc.ReasonConflictingCandidates, 3, 1},
		{"LAAAU", rpc.ReasonAccepted, rpc.ReasonResourceLimit, 3, 0},
	}
	for _, tc := range cases {
		for _, mode := range []rpc.CorroborationMode{rpc.CorroborationMajority, rpc.CorroborationUnanimity} {
			t.Run(fmt.Sprintf("%s/%d", tc.pattern, mode), func(t *testing.T) {
				items := resourceObservations(tc.pattern)
				c := Corroboration{Mode: mode, Floor: 2}
				want := tc.majority
				if mode == rpc.CorroborationUnanimity {
					want = tc.unanimity
				}
				raw, rawErr := ResolveObservations(context.Background(), strictJSONEngine(), &c, false, rpc.Request{}, items)
				saved := make([]SlotObservation, len(items))
				for i, item := range items {
					var result CanonicalResult
					if item.Response.Answer.Kind == rpc.AnswerResult {
						var err error
						result, err = NewCanonicalResult(item.Response.Answer.Result, nil)
						if err != nil {
							t.Fatal(err)
						}
					}
					var err error
					saved[i], err = NewCanonicalSlot(item, result)
					if err != nil {
						t.Fatal(err)
					}
				}
				canonical := NewCanonicalEngine(nil, "fixture")
				final, finalErr := Resolve(canonical, &c, false, saved)
				evaluate, evalErr := canonical.Evaluate(&c, saved)
				for _, run := range []struct {
					name     string
					decision rpc.Decision
					err      error
				}{{"raw", raw.Decision, rawErr}, {"canonical", final.Decision, finalErr}, {"evaluate", evaluate, evalErr}} {
					d := run.decision
					if d.Adjudication.Reason != want || d.Adjudication.Basis != 5 || d.Adjudication.Required != 3 || len(d.Support) != tc.support || len(d.Reject) != tc.reject {
						t.Fatalf("%s: decision=%+v error=%v want reason=%v", run.name, d, run.err, want)
					}
					if (want == rpc.ReasonAccepted) != (run.err == nil) || errors.Is(run.err, rpc.ErrMemoryBudget) != (want == rpc.ReasonResourceLimit) || errors.Is(run.err, rpc.ErrConflict) != (want == rpc.ReasonConflictingCandidates) {
						t.Fatalf("%s: error class %v", run.name, run.err)
					}
					if want == rpc.ReasonResourceLimit {
						var limit *transport.BodyLimitError
						if !errors.As(run.err, &limit) || !errors.Is(run.err, transport.ErrBodyTooLarge) || d.Value != nil || d.Status != rpc.Unknown {
							t.Fatalf("%s: resource material/cause lost: %+v %v", run.name, d, run.err)
						}
					}
					if run.name == "evaluate" && (d.Value != nil || d.Provenance != nil) {
						t.Fatal("evaluation constructed material")
					}
				}
				if err := raw.Validate(items); err != nil {
					t.Fatal(err)
				}
				if err := final.ValidateSources(sourceFacts(items)); err != nil {
					t.Fatal(err)
				}
				for i, item := range items {
					if tc.pattern[i] == 'L' && (raw.Decision.Sources[i].Answer.Kind != rpc.AnswerUnassessed || raw.Decision.Sources[i].Relation != rpc.VerdictUnusable) {
						t.Fatalf("resource source acquired fabricated interpretation: %+v", item)
					}
				}
			})
		}
	}
}

func TestResourceDirectStrictKeepsValidAnswerRule(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		reason  rpc.DecisionReason
	}{{"ALUUU", rpc.ReasonResourceLimit}, {"AAAAL", rpc.ReasonResourceLimit}, {"ABLUU", rpc.ReasonConflictingCandidates}, {"AUUUU", rpc.ReasonAccepted}} {
		t.Run(tc.pattern, func(t *testing.T) {
			o, err := ResolveObservations(context.Background(), strictJSONEngine(), nil, false, rpc.Request{}, resourceObservations(tc.pattern))
			if o.Decision.Adjudication.Required != 1 || o.Decision.Adjudication.Reason != tc.reason || errors.Is(err, rpc.ErrMemoryBudget) != (tc.reason == rpc.ReasonResourceLimit) {
				t.Fatalf("direct contract: %+v %v", o, err)
			}
			if tc.reason != rpc.ReasonAccepted && o.Decision.Value != nil {
				t.Fatal("local-sensitive rejection committed a value")
			}
		})
	}
}

func TestResourceStrictLocalProcessingAndInternalPriority(t *testing.T) {
	local := &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}
	items := resourceObservations("AAAAA")
	items[4].Response.Answer.Result = json.RawMessage(`"large"`)
	engine := NewCheckedStrictEngine(func(view jsonsafe.Value) (ProcessedValue, error) {
		if string(view.Raw()) == `"large"` {
			return ProcessedValue{}, local
		}
		canonical, err := jsonsafe.EncodeCanonicalJSON(view)
		return ProcessedValue{Canonical: canonical}, err
	}, RuleCompareObject)
	observed := processSlots(items, engine)
	snapshot := &Corroboration{Mode: rpc.CorroborationUnanimity, Floor: 2}
	evaluation, err := engine.Evaluate(snapshot, observed)
	if !errors.Is(err, rpc.ErrMemoryBudget) || evaluation.Adjudication.Reason != rpc.ReasonResourceLimit || evaluation.Value != nil {
		t.Fatalf("evaluation ignored resource refusal: %+v %v", evaluation, err)
	}
	out, err := Resolve(engine, snapshot, false, observed)
	if !errors.Is(err, rpc.ErrMemoryBudget) || out.Decision.Adjudication.Reason != rpc.ReasonResourceLimit || out.Decision.Value != nil {
		t.Fatalf("processing resource refusal ignored: %+v %v", out, err)
	}
	items = resourceObservations("AAAAL")
	items[0].Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: rpc.ErrInvalidCanonicalResult}
	o, err := ResolveObservations(context.Background(), strictJSONEngine(), &Corroboration{Floor: 2}, false, rpc.Request{}, items)
	if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || errors.Is(err, rpc.ErrMemoryBudget) || o.Decision.Adjudication.Reason != rpc.ReasonInternalFailure {
		t.Fatalf("internal failure masked: %+v %v", o, err)
	}
}

func TestSourceResourceCauseUsesLocalAuthoritativeFacts(t *testing.T) {
	local := &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}
	for _, tc := range []struct {
		name     string
		response rpc.Response
		local    bool
	}{
		{"local", rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 200, Cause: local}}, true},
		{"wire", rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 200, Cause: &transport.BodyLimitError{Limit: 64, Source: transport.WireLimit}}}, false},
		{"http failure", rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 503, Cause: local}}, false},
		{"capability", rpc.Response{Exchange: rpc.Exchange{Cause: transport.ErrBoundedReadUnsupported}}, false},
		{"capability mixed", rpc.Response{Exchange: rpc.Exchange{Cause: errors.Join(local, transport.ErrBoundedReadUnsupported)}}, false},
		{"completion", rpc.Response{Exchange: rpc.Exchange{Cause: rpc.ErrDecisionComplete}}, false},
		{"cancel mixed", rpc.Response{Exchange: rpc.Exchange{Cause: errors.Join(context.Canceled, local)}}, false},
		{"internal mixed", rpc.Response{Exchange: rpc.Exchange{Cause: errors.Join(rpc.ErrInvalidOutcome, local)}}, false},
		{"protocol", rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.ProtocolAnswer(rpctest.RPCError(3, "execution reverted"))}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := SourceResourceCause(SourceFacts(rpc.Observation{Response: tc.response}))
			if (got != nil) != tc.local {
				t.Fatalf("cause %v", got)
			}
			if got != nil && got != local { //nolint:errorlint // The retained local cause must be the original instance, not a rebuilt or wrapped equivalent.
				t.Fatal("cause was rebuilt")
			}
		})
	}
}

func TestInvalidResponseStateCannotHideBehindValidQuorum(t *testing.T) {
	items := resourceObservations("111")
	items[2].Response.Exchange.Cause = rpc.ErrInvalidResponseState

	out, err := ResolveObservations(context.Background(), strictJSONEngine(), &Corroboration{Floor: 2}, false, rpc.Request{}, items)
	if !errors.Is(err, rpc.ErrInvalidResponseState) {
		t.Fatalf("invalid response state was not preserved: %v", err)
	}
	if out.Decision.Status != rpc.Unknown || out.Decision.Value != nil || out.Decision.Adjudication.Reason != rpc.ReasonInternalFailure {
		t.Fatalf("corrupt source was hidden by quorum: %+v", out.Decision)
	}
	if len(out.Decision.SourceFaults) != 0 {
		t.Fatalf("internal source corruption was attributed to provider: %+v", out.Decision.SourceFaults)
	}
	if !errors.Is(out.Decision.Sources[2].Exchange.Cause, rpc.ErrInvalidResponseState) {
		t.Fatalf("source cause was not preserved: %+v", out.Decision.Sources[2])
	}
}

// A legal upstream protocol error can itself wrap an application sentinel.
// That error chain is not a local processing refusal.
type resourceProtocolError struct{ error }

func (resourceProtocolError) ErrorCode() int  { return 3 }
func (e resourceProtocolError) Unwrap() error { return e.error }

func TestSourceResourceCauseDoesNotInterpretProtocolErrorChain(t *testing.T) {
	response := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.ProtocolAnswer(resourceProtocolError{rpc.ErrMemoryBudget})}
	if err := response.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := SourceResourceCause(SourceFacts(rpc.Observation{Response: response})); got != nil {
		t.Fatalf("protocol error became resource unknown: %v", got)
	}
	response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: rpc.ErrMemoryBudget}
	if got := SourceResourceCause(SourceFacts(rpc.Observation{Response: response})); !errors.Is(got, rpc.ErrMemoryBudget) {
		t.Fatalf("actual local processing refusal lost: %v", got)
	}
}
