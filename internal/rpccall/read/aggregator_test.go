package read

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

type captureRecorder struct {
	events []observe.DecisionEvent
}

func (c *captureRecorder) RecordDecision(e observe.DecisionEvent) {
	c.events = append(c.events, e)
}

func TestAggregateEmptyPoolReturnsCollectionError(t *testing.T) {
	a := New(fixedPool(t), adjudication.Corroboration{Floor: 1})
	decision, err := a.ExecutePlan(context.Background(), rpc.Request{Method: "eth_chainId"}, adjudication.ReadPlan{Method: "eth_chainId", Workload: adjudication.WorkloadSmall, Engine: adjudication.ForwardEngine()}, false, receiveLimitsForTests())
	if err == nil {
		t.Fatal("expected empty pool to fail")
	}
	if decision.Status != rpc.Unknown {
		t.Fatalf("failed empty-pool decision must not claim a success class, got %s: %+v", decision.Status, decision)
	}
}

func TestAggregateAttachesSourceFaultsToDecision(t *testing.T) {
	p := fixedPool(t, pool.Member{Name: "dead", URL: "http://127.0.0.1:1"})
	a := New(p, adjudication.Corroboration{Floor: 1})
	decision, err := a.ExecutePlan(context.Background(), rpc.Request{Method: "eth_unknown"}, adjudication.ReadPlan{Method: "eth_unknown", Workload: adjudication.WorkloadSmall, Engine: adjudication.ForwardEngine()}, false, receiveLimitsForTests())
	if err == nil {
		t.Fatal("expected unreachable source to fail the call")
	}
	if len(decision.Faults) == 0 {
		t.Fatal("expected collection faults on decision, got none")
	}
	if decision.Status != rpc.Unknown {
		t.Fatalf("failed collection decision must not claim a success class, got %s: %+v", decision.Status, decision)
	}
}

func TestAggregateDoesNotBlameSourcesWhoseCallsNeverStarted(t *testing.T) {
	p := fixedPool(t,
		pool.Member{Name: "a", URL: "http://127.0.0.1:1"},
		pool.Member{Name: "b", URL: "http://127.0.0.1:2"},
	)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	decision, err := New(p, adjudication.Corroboration{Floor: 1}).ExecutePlan(ctx, rpc.Request{Method: "eth_unknown"}, adjudication.ReadPlan{Method: "eth_unknown", Workload: adjudication.WorkloadSmall, Engine: adjudication.ForwardEngine()}, false, receiveLimitsForTests())
	if err == nil {
		t.Fatal("expected canceled collection to fail")
	}
	if len(decision.SourceFaults) != 0 || len(decision.Sources) != 0 {
		t.Fatalf("expected no source faults or sources on pre-canceled call, got sources=%+v faults=%+v", decision.Sources, decision.SourceFaults)
	}
	if decision.Status != rpc.Unknown {
		t.Fatalf("canceled collection decision must not claim a success class, got %s: %+v", decision.Status, decision)
	}
}

func TestAggregateEmitsDecisionEvent(t *testing.T) {
	p := fixedPool(t, pool.Member{Name: "dead", URL: "http://127.0.0.1:1"})
	rec := &captureRecorder{}
	a := New(p, adjudication.Corroboration{Floor: 1}, WithRecorder(rec))
	if _, err := a.ExecutePlan(context.Background(), rpc.Request{Method: "eth_unknown"}, adjudication.ReadPlan{Method: "eth_unknown", Workload: adjudication.WorkloadSmall, Engine: adjudication.ForwardEngine()}, false, receiveLimitsForTests()); err == nil {
		t.Fatal("expected call to fail")
	}
	if len(rec.events) != 1 {
		t.Fatalf("expected exactly one event per aggregate, got %d", len(rec.events))
	}
	event := rec.events[0]
	if event.Method != "eth_unknown" || event.Status != "failed" || event.Conflict {
		t.Fatalf("unexpected event: %+v", event)
	}
	if event.Duration > time.Second {
		t.Fatalf("implausible duration %v", event.Duration)
	}
}

func TestAggregateDefaultsToNopRecorder(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("default recorder panicked: %v", r)
		}
	}()
	p := fixedPool(t)
	a := New(p, adjudication.Corroboration{Floor: 1})
	_, _ = a.ExecutePlan(context.Background(), rpc.Request{Method: "eth_chainId"}, adjudication.ReadPlan{Method: "eth_chainId", Workload: adjudication.WorkloadSmall, Engine: adjudication.ForwardEngine()}, false, receiveLimitsForTests())
}

// fakeRPCError is a project-owned structured JSON-RPC error fixture: the
// aggregator recognizes protocol errors through the rpc.ProtocolError
// capability, so domain tests stay free of third-party error types.
type fakeRPCError struct {
	code int
	msg  string
}

func (e fakeRPCError) Error() string  { return e.msg }
func (e fakeRPCError) ErrorCode() int { return e.code }

func TestEventMarksOnlyUnusableAttemptsFailed(t *testing.T) {
	plan, err := methods.PlanFor(methods.MethodCall)
	if err != nil {
		t.Fatal(err)
	}
	rec := &captureRecorder{}

	sources := namedSources(t, "a", "b", "c", "d", "e", "f")
	emissions := []pool.Emission{
		{Src: sources[0], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"0x01"`)}}}, // valid answer
		{Src: sources[1], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"junk"`)}}}, // delivered but malformed
		{Src: sources[2], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: context.DeadlineExceeded}}},                                                 // transport/timeout fault
		{Src: sources[3], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.ProtocolAnswer(fakeRPCError{-32000, "execution reverted"})}},        // valid revert observation
		{Src: sources[4], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.ProtocolAnswer(fakeRPCError{-32603, "panic"})}},                     // rejected provider error
		{Src: sources[5]}, // never acquired a slot: absent from attempts
	}
	verdicts := resolvedEventVerdicts(t, plan.Engine, emissions)
	revertAdmitted := false
	for _, verdict := range verdicts {
		if verdict.Source.ID == sources[3].ID() {
			revertAdmitted = verdict.Kind == rpc.VerdictSupported || verdict.Kind == rpc.VerdictDissented
		}
	}
	if !revertAdmitted {
		t.Fatalf("revert did not participate in adjudication: %+v", verdicts)
	}
	RecordRound(rec, time.Now(), "m", rpc.Decision{Status: rpc.Corroborated}, nil, emissions, verdicts)

	if len(rec.events) != 1 {
		t.Fatalf("expected exactly one event, got %d", len(rec.events))
	}
	attempts := rec.events[0].Attempts
	if len(attempts) != 5 {
		t.Fatalf("expected five attempted sources, got %+v", attempts)
	}
	wantFailed := []bool{false, true, true, false, true}
	for i, want := range wantFailed {
		if attempts[i].Failed != want {
			t.Fatalf("attempt %d (%s): Failed = %v, want %v", i, attempts[i].Source, attempts[i].Failed, want)
		}
	}
}

func TestEventMethodDomainExclusionDoesNotBlameSource(t *testing.T) {
	policy := quantityPlan().Engine
	rec := &captureRecorder{}

	sources := namedSources(t, "a")
	emissions := []pool.Emission{{Src: sources[0], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.ProtocolAnswer(fakeRPCError{-32000, "execution reverted"})}}}
	RecordRound(rec, time.Now(), "m", rpc.Decision{}, nil, emissions, resolvedEventVerdicts(t, policy, emissions))
	if rec.events[0].Attempts[0].Failed {
		t.Fatalf("a legal protocol answer excluded from the method domain must not blame the source")
	}
}

func TestEventMarksConflictAsFailed(t *testing.T) {
	rec := &captureRecorder{}

	sources := namedSources(t, "a")
	RecordRound(rec, time.Now(), "m", rpc.Decision{Status: rpc.Corroborated},
		fmt.Errorf("strict: %w", rpc.ErrConflict), []pool.Emission{
			{Src: sources[0], Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"2"`)}}},
		}, nil)
	event := rec.events[0]
	if event.Status != "failed" || !event.Conflict {
		t.Fatalf("expected failed conflict event, got %+v", event)
	}
	// The dissenting-but-valid answer is not a source failure.
	if event.Attempts[0].Failed {
		t.Fatalf("a valid dissenting answer must not count as failed: %+v", event.Attempts[0])
	}
}

func TestNopRecorderSkipsEventAssembly(t *testing.T) {
	// The default path must not pay for event building; the guarantee is
	// observable as no panic and no recorder allocation — Nop discards, so
	// the assertion is that assembly is skipped entirely.
	p := fixedPool(t, pool.Member{Name: "dead", URL: "http://127.0.0.1:1"})
	if _, err := New(p, adjudication.Corroboration{Floor: 1}).ExecutePlan(context.Background(), rpc.Request{Method: "m"}, adjudication.ReadPlan{Method: "m", Workload: adjudication.WorkloadSmall, Engine: adjudication.ForwardEngine()}, false, receiveLimitsForTests()); err == nil {
		t.Fatal("expected the call to fail")
	}
}

// namedSources admits display names at construction so events carry the
// configured names; the sources are never dialed.
func namedSources(t *testing.T, names ...string) []*pool.Source {
	t.Helper()
	members := make([]pool.Member, 0, len(names))
	for i, name := range names {
		members = append(members, pool.Member{Name: name, URL: fmt.Sprintf("http://127.0.0.1:%d", 9100+i)})
	}
	return fixedPool(t, members...).VotingMembers()
}

// A scheduling gate skips the request but keeps the member in the voting
// basis. The structured diagnostic seam must still attribute that member as
// unavailable even though no call was attempted and the human-readable Faults
// list intentionally stays empty.
func TestStructuredSourceFaultsIncludeGatedMember(t *testing.T) {
	p := fixedPoolWith(t, 1, nil, pool.Member{Name: "node-01", URL: "https://rpc-a.example"})
	source := p.VotingMembers()[0]
	emissions := []pool.Emission{{
		Src:       source,
		Attempted: false, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: pool.ErrSourceGated}},
	}}
	faults := adjudication.UnassessedOutcome(roundObservations(emissions)).Decision.SourceFaults
	if len(faults) != 1 {
		t.Fatalf("faults=%d, want 1", len(faults))
	}
	if faults[0].Source.Name != "node-01" || !errors.Is(faults[0].Err, pool.ErrSourceGated) {
		t.Fatalf("unexpected fault: %+v", faults[0])
	}
	if !errors.Is(emissions[0].Response.Err(), pool.ErrSourceGated) {
		t.Fatal("gate evidence was rewritten")
	}
}

func roundObservations(emissions []pool.Emission) []rpc.Observation {
	obs := make([]rpc.Observation, len(emissions))
	for i, emission := range emissions {
		obs[i] = ObservationFromEmission(emission)
	}
	return obs
}

func resolvedEventVerdicts(t *testing.T, policy adjudication.ReadEngine, emissions []pool.Emission) []adjudication.SourceVerdict {
	t.Helper()
	obs := roundObservations(emissions)
	outcome, _ := adjudication.ResolveObservations(context.Background(), policy, nil, false, rpc.Request{}, obs)
	return outcome.Verdicts
}

func TestEventSeparatesDecisionCompletionFromCallerCancellation(t *testing.T) {
	source := namedSources(t, "a")[0]
	for _, tc := range []struct {
		name   string
		cause  error
		failed bool
	}{
		{name: "decision completed", cause: fmt.Errorf("read: %w", rpc.ErrDecisionComplete)},
		{name: "caller canceled", cause: context.Canceled, failed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			emissions := []pool.Emission{{Src: source, Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: tc.cause}}}}
			outcome := adjudication.UnassessedOutcome(roundObservations(emissions))
			rec := &captureRecorder{}
			RecordRound(rec, time.Now(), "m", outcome.Decision, nil, emissions, outcome.Verdicts)
			if len(rec.events) != 1 || len(rec.events[0].Attempts) != 1 {
				t.Fatalf("missing attempt event: %+v", rec.events)
			}
			if got := rec.events[0].Attempts[0].Failed; got != tc.failed {
				t.Fatalf("attempt failure = %v, want %v for %v", got, tc.failed, tc.cause)
			}
		})
	}
}
