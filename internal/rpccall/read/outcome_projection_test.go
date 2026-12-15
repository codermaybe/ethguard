package read

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/verification/testkit/adjudicationfixture"

	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// decoratedOutcomePolicy forwards the mandatory Outcome and corroboration
// contract through a decorator without reinterpreting source responses.
type decoratedOutcomePolicy struct{ adjudication.ReadEngine }

// Direct and decorated resolvers preserve the same public evidence and
// per-source events across support, dissent and method-domain exclusion.
func TestDecoratedMandatoryOutcomeParity(t *testing.T) {
	corrob := mustCorroboration(t, rpc.CorroborationMajority, 2)
	nodes := []*rpctest.Node{rpctest.NewNode(1), rpctest.NewNode(1), rpctest.NewNode(1), rpctest.NewNode(1), rpctest.NewNode(1)}
	defer func() {
		for _, node := range nodes {
			node.Close()
		}
	}()
	for i := 0; i < 3; i++ {
		nodes[i].Return("eth_chainId", "0x64")
	}
	nodes[3].Return("eth_chainId", "0x65") // dissent: loses the cluster
	nodes[4].Fail("eth_chainId", -32000, "boom")

	for _, variant := range []struct {
		name      string
		decorated bool
	}{
		{name: "direct resolver"},
		{name: "decorated resolver", decorated: true},
	} {
		t.Run(variant.name, func(t *testing.T) {
			members := make([]pool.Member, 0, len(nodes))
			// Early completion waits for every member before the representative.
			for _, i := range []int{3, 4, 0, 1, 2} {
				members = append(members, pool.Member{Name: fmt.Sprintf("node-%d", i), URL: nodes[i].URL()})
			}
			p := collectedResponsePool(t, 0, "eth_chainId", members, nil)
			policy := quantityPlan().Engine
			if variant.decorated {
				policy = decoratedOutcomePolicy{ReadEngine: policy}
			}
			rec := &captureRecorder{}
			aggregate := New(p, corrob, WithPlans(map[string]adjudication.ReadPlan{"eth_chainId": {Method: "eth_chainId", Workload: adjudication.WorkloadSmall, Engine: policy}}), WithRecorder(rec), WithCollectTimeout(2*time.Second))
			decision, err := aggregate.Aggregate(context.Background(), rpc.Request{Method: "eth_chainId"}, TestReceiveLimits())
			if err != nil {
				t.Fatalf("Aggregate: %v", err)
			}
			if decision.Status != rpc.Corroborated {
				t.Fatalf("status = %s, want corroborated", decision.Status)
			}
			if len(decision.Support) != 3 || len(decision.Reject) != 1 {
				t.Fatalf("support %v reject %v, want three supporters and one dissenter", decision.Support, decision.Reject)
			}
			if len(rec.events) != 1 {
				t.Fatalf("expected one decision event, got %d", len(rec.events))
			}
			attempts := rec.events[0].Attempts
			if len(attempts) != 5 {
				t.Fatalf("expected five attempted sources, got %+v", attempts)
			}
			failed := map[string]bool{}
			for _, attempt := range attempts {
				failed[attempt.Source] = attempt.Failed
			}
			for _, name := range []string{"node-0", "node-1", "node-2"} {
				if failed[name] {
					t.Fatalf("%s supported but was marked failed", name)
				}
			}
			if failed["node-3"] {
				t.Fatal("a valid dissenting answer must not count as failed")
			}
			if failed["node-4"] {
				t.Fatal("a legal protocol answer excluded by this policy must not blame the source")
			}
		})
	}
}

// Scheduling and communication progress are independent facts.
func TestRoundSeparatesDialFailureFromSchedulingAbsence(t *testing.T) {
	sources := namedSources(t, "dial", "gated")
	dialErr := errors.New("dial failed")
	emissions := []pool.Emission{
		{Src: sources[0], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Cause: dialErr}}},
		{Src: sources[1], Response: rpc.Response{Exchange: rpc.Exchange{Cause: pool.ErrSourceGated}}},
	}
	outcome := adjudication.UnassessedOutcome(roundObservations(emissions))
	if outcome.Verdicts[0].Kind != rpc.VerdictUnusable || outcome.Verdicts[1].Kind != rpc.VerdictAbsent {
		t.Fatalf("relations: %+v", outcome.Verdicts)
	}
	if !outcome.Decision.Sources[0].Attempted || outcome.Decision.Sources[1].Attempted {
		t.Fatalf("attempts: %+v", outcome.Decision.Sources)
	}
	if len(outcome.Decision.SourceFaults) != 2 || len(outcome.Decision.Faults) != 1 {
		t.Fatalf("faults: %+v", outcome.Decision)
	}
}

// When verdicts are stated, the observability seam consumes them instead of
// re-running the policy's normalizer: a second Normalize on the resolve path
// is exactly the double semantics the outcome statement exists to remove.
func TestStatedVerdictsSkipSecondNormalize(t *testing.T) {
	normalizeCalls := 0
	policy := adjudicationfixture.Strict(func(v json.RawMessage) (json.RawMessage, error) {
		normalizeCalls++
		return rpc.EncodeCanonicalJSON(v)
	})
	rec := &captureRecorder{}
	sources := namedSources(t, "a")
	obs := []rpc.Observation{
		{Attempted: true, Source: rpc.SourceRef{Name: sources[0].Name(), ID: sources[0].ID()}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"1"`)}}},
	}
	outcome, err := adjudication.ResolveObservations(context.Background(), policy, nil, false, rpc.Request{}, obs)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(outcome.Verdicts) != 1 || outcome.Verdicts[0].Kind != rpc.VerdictSupported {
		t.Fatalf("verdicts = %+v, want the delivered answer supported", outcome.Verdicts)
	}
	before := normalizeCalls
	RecordRound(rec, time.Now(), "m", rpc.Decision{Status: rpc.Unknown}, errors.New("failed"),
		[]pool.Emission{{Src: sources[0], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"1"`)}}}}, outcome.Verdicts)
	if normalizeCalls != before {
		t.Fatalf("observation classification re-ran Normalize %d times", normalizeCalls-before)
	}
	if len(rec.events) != 1 || len(rec.events[0].Attempts) != 1 || rec.events[0].Attempts[0].Failed {
		t.Fatalf("a delivered usable answer must not count as failed: %+v", rec.events)
	}
}

func mustCorroboration(t *testing.T, mode rpc.CorroborationMode, floor int) adjudication.Corroboration {
	t.Helper()
	shared, err := adjudication.NewCorroboration(mode, floor)
	if err != nil {
		t.Fatal(err)
	}
	return shared
}

func TestSourceFaultsAssembledOnceFromResolverJudgments(t *testing.T) {
	sources := namedSources(t, "normalize", "transport", "good")
	badMethod, network := errors.New("normalize failed"), errors.New("connection interrupted")
	calls := 0
	policy := adjudicationfixture.Strict(func(raw json.RawMessage) (json.RawMessage, error) {
		calls++
		if string(raw) == `"bad"` {
			return nil, badMethod
		}
		return rpc.EncodeCanonicalJSON(raw)
	})
	emissions := []pool.Emission{
		{Src: sources[0], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"bad"`)}}},
		{Src: sources[1], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: network}}},
		{Src: sources[2], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"good"`)}}},
	}
	obs := make([]rpc.Observation, len(emissions))
	for i, emission := range emissions {
		obs[i] = ObservationFromEmission(emission)
	}
	outcome, err := adjudication.ResolveObservations(context.Background(), policy, nil, false, rpc.Request{}, obs)
	if err != nil {
		t.Fatal(err)
	}
	state := invocationState{slots: slotsFromEmissions(emissions)}
	state.recordVerdicts(outcome.Verdicts)
	state.attachFaults(&outcome.Decision)
	if calls != 2 || len(outcome.Decision.SourceFaults) != 2 || len(outcome.Decision.Faults) != 2 {
		t.Fatalf("reclassified or duplicated faults: calls=%d %+v", calls, outcome.Decision)
	}
	for i, cause := range []error{badMethod, network} {
		count := 0
		for _, fault := range outcome.Decision.SourceFaults {
			if fault.Source.ID == sources[i].ID() && errors.Is(fault.Err, cause) {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("source %d cause %v counted %d times", i, cause, count)
		}
		count = 0
		for _, fault := range outcome.Decision.Faults {
			if errors.Is(fault, cause) {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("human fault %v counted %d times", cause, count)
		}
	}
}

// A custom resolver owns method judgments but need not pre-render the public
// source/fault views. The coordinator must project them without parsing again.
type judgmentOnlyPolicy struct {
	adjudication.ReadEngine
	cause error
	calls *int
}

func (p judgmentOnlyPolicy) Judge(_ *adjudication.Corroboration, _ bool, slots []adjudication.SlotObservation) (adjudication.Outcome, error) {
	obs := make([]rpc.SourceSummary, len(slots))
	for i := range slots {
		obs[i] = slots[i].Source
	}
	*p.calls++
	return adjudication.Outcome{
		Decision: rpc.Decision{Status: rpc.Selected, Value: json.RawMessage(`"ok"`),
			Support: []rpc.SourceRef{obs[2].Source},
			Adjudication: rpc.Adjudication{Basis: len(obs), Required: 1, Reason: rpc.ReasonAccepted,
				Candidates: []rpc.CandidateGroup{{Sources: []rpc.SourceRef{obs[2].Source}}}}},
		Verdicts: []adjudication.SourceVerdict{
			{Source: obs[0].Source, Kind: rpc.VerdictUnusable, Method: rpc.Interpretation{State: rpc.InterpretationRejected, Cause: p.cause}},
			{Source: obs[1].Source, Kind: rpc.VerdictUnusable},
			{Source: obs[2].Source, Kind: rpc.VerdictSupported, Method: rpc.Interpretation{State: rpc.InterpretationValidated}},
		},
	}, nil
}

func (state *invocationState) verdicts() []adjudication.SourceVerdict {
	verdicts := make([]adjudication.SourceVerdict, 0, len(state.slots))
	for _, slot := range state.slots {
		if slot.judged {
			verdicts = append(verdicts, adjudication.SourceVerdict{Source: slot.Src.Ref(), Method: slot.sourceFacts().Answer.Interpretation, Kind: slot.relation})
		}
	}
	return verdicts
}

func TestCustomOutcomeGetsIdempotentSourceProjection(t *testing.T) {
	sources := namedSources(t, "method", "transport", "good")
	methodErr, networkErr := errors.New("bad method answer"), errors.New("dial failed")
	emissions := []pool.Emission{
		{Src: sources[0], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"bad"`)}}},
		{Src: sources[1], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Cause: networkErr}}},
		{Src: sources[2], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"ok"`)}}},
	}
	calls := 0
	policy := judgmentOnlyPolicy{ReadEngine: adjudication.ForwardEngine(), cause: methodErr, calls: &calls}
	engine := policy
	state := invocationState{ctx: t.Context(), plan: &adjudication.ReadPlan{Engine: engine}, engine: engine, slots: slotsFromEmissions(emissions),
		invocation: beginInvocation(adjudication.Corroboration{}, sources, nil, false)}
	(&Aggregator{}).admitBatch(&state)
	decision, err := state.resolveValue()
	if err != nil || calls != 1 || len(decision.Sources) != 3 || len(decision.Faults) != 2 || len(decision.SourceFaults) != 2 {
		t.Fatalf("custom outcome not projected: %+v, %v, calls=%d", decision, err, calls)
	}
	outcome := adjudication.Outcome{Decision: decision, Verdicts: state.verdicts()}
	outcome.ProjectSummaries(state.sourceFacts())
	outcome.ProjectSummaries(state.sourceFacts())
	if len(outcome.Decision.Faults) != 2 || len(outcome.Decision.SourceFaults) != 2 || calls != 1 {
		t.Fatalf("projection duplicated or re-resolved: %+v", outcome.Decision)
	}
	for i, cause := range []error{methodErr, networkErr} {
		if outcome.Decision.SourceFaults[i].Source.ID != sources[i].ID() || !errors.Is(outcome.Decision.SourceFaults[i].Err, cause) || !errors.Is(outcome.Decision.Faults[i], cause) {
			t.Fatalf("cause/source lost: %+v", outcome.Decision)
		}
	}
}

// A custom engine may reuse its inputs as scratch. It cannot change the
// original facts against which the coordinator checks a claimed winner.
type rewritingEngine struct{ adjudication.ReadEngine }

func (e rewritingEngine) Judge(rule *adjudication.Corroboration, pending bool, items []adjudication.SlotObservation) (adjudication.Outcome, error) {
	items[0].Source.Source.Name = "changed"
	rule.Floor = 10
	return e.ReadEngine.Judge(rule, pending, items)
}

func TestCustomJudgmentCannotChangeFrozenFacts(t *testing.T) {
	members := namedSources(t, "original")
	rule := adjudication.Corroboration{Floor: 1}
	engine := rewritingEngine{adjudication.ForwardEngine()}
	state := invocationState{ctx: t.Context(), snap: rule, engine: engine, invocation: beginInvocation(rule, members, nil, false),
		slots: slotsFromEmissions([]pool.Emission{{Src: members[0], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`1`)}}}})}
	(&Aggregator{}).admitSlot(&state, 0)
	d, err := state.resolveValue()
	if !errors.Is(err, rpc.ErrInvalidOutcome) || d.Status != rpc.Unknown || d.Value != nil || d.Adjudication.Required != 1 || d.Adjudication.Reason != rpc.ReasonInternalFailure {
		t.Fatalf("changed membership accepted or threshold lost: %+v, %v", d, err)
	}
	if len(d.Sources) != 1 || d.Sources[0].Source != members[0].Ref() || len(d.SourceFaults) != 0 || len(d.Support) != 0 {
		t.Fatalf("custom engine changed frozen evidence: %+v", d)
	}
}
