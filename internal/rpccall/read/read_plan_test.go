package read

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// The plan-execution fixtures. probeMethod is a synthetic default-block
// state read with the full reference and pending shape: hash anchored at
// position 1, the EIP-1898 object form at the same position, and pending
// observed node-locally. The plan is the only assembly under test.
const probeMethod = "eth_planProbe"

// probeNormalize and probeEncode are the probe's synthetic value domain: a
// JSON string compared by its own spelling, and committed as delivered.
func probeNormalize(value json.RawMessage) (string, error) {
	var s string
	if err := json.Unmarshal(value, &s); err != nil {
		return "", err
	}
	return s, nil
}

func probeEncode(value json.RawMessage) (json.RawMessage, error) {
	return value, nil
}

func probeSpec() methods.MethodSpec {
	return methods.MethodSpec{
		Method:      probeMethod,
		Resolver:    methods.ResolverStrict,
		Normalize:   probeNormalize,
		Encode:      probeEncode,
		KeySource:   adjudication.RuleKeyCanonicalBytes,
		CompareKind: adjudication.RuleCompareQuantity,
		Reference:   methods.ReferenceSpec{Kind: methods.ReferenceShapeHashAt, Positions: []int{1}, EIP1898: true},
		Pending:     methods.PendingSpec{Mode: methods.PendingObserve, Pos: 1},
	}
}

// scriptedStage is the establishment double: one fixed, corroborated
// evidence value served once per Establish call, with the rounds recorded
// for the zero-fan-out assertions. failEvidence scripts the partial evidence
// a failed establishment keeps beside its error; noEvidence scripts the
// broken stage that reports success without forming anything.
type scriptedStage struct {
	ref          rpc.ReferenceEvidence
	err          error
	failEvidence *rpc.ReferenceEvidence
	noEvidence   bool
	rounds       []rpc.ReferenceRequest
}

func (s *scriptedStage) Establish(ctx context.Context, invocation adjudication.Invocation, request rpc.ReferenceRequest) (*rpc.ReferenceEvidence, error) {
	s.rounds = append(s.rounds, request)
	if s.err != nil {
		if s.failEvidence != nil {
			return s.failEvidence, s.err
		}
		return nil, s.err
	}
	if s.noEvidence {
		return nil, nil
	}
	ref := s.ref
	if ref.Tag == "" && request.Kind != rpc.ReferenceLatest {
		ref.Tag = request.Spelling()
	}
	return &ref, nil
}

func probeNodes(t *testing.T, value string, n int) ([]*rpctest.Node, *pool.Pool) {
	t.Helper()
	nodes := make([]*rpctest.Node, n)
	members := make([]pool.Member, 0, n)
	for i := range nodes {
		node := rpctest.NewNode(1)
		t.Cleanup(node.Close)
		node.Return(probeMethod, value)
		nodes[i] = node
		members = append(members, pool.Member{Name: string(rune('a' + i)), URL: node.URL()})
	}
	p := collectedResponsePool(t, 1, probeMethod, members, nil)
	return nodes, p
}

func probeAggregator(t *testing.T, p *pool.Pool, stage *scriptedStage) *Aggregator {
	t.Helper()
	shared, err := adjudication.NewCorroboration(rpc.CorroborationMajority, 2)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := methods.CompilePlan(probeSpec())
	if err != nil {
		t.Fatal(err)
	}
	return New(p, shared, WithCollectTimeout(2*time.Second), WithReferenceStage(stage), WithPlans(map[string]adjudication.ReadPlan{probeMethod: plan}))
}

func probePlanWithoutResolver(t *testing.T) adjudication.ReadPlan {
	t.Helper()
	plan, err := methods.CompilePlan(probeSpec())
	if err != nil {
		t.Fatal(err)
	}
	plan.Resolver = nil
	return plan
}

func probeHealthSnapshots(p *pool.Pool) []observe.HealthSnapshot {
	members := p.VotingMembers()
	snapshots := make([]observe.HealthSnapshot, len(members))
	for i, member := range members {
		snapshots[i] = member.Health()
	}
	return snapshots
}

func assertProbeHealthUnchanged(t *testing.T, p *pool.Pool, before []observe.HealthSnapshot) {
	t.Helper()
	members := p.VotingMembers()
	if len(members) != len(before) {
		t.Fatalf("voting members changed from %d to %d", len(before), len(members))
	}
	for i, member := range members {
		if after := member.Health(); after != before[i] {
			t.Fatalf("source %d health changed: before=%+v after=%+v", i, before[i], after)
		}
	}
}

func assertNoProbeBusinessCalls(t *testing.T, nodes []*rpctest.Node) {
	t.Helper()
	for i, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method == probeMethod {
				t.Fatalf("node %d received business call %+v", i, call)
			}
		}
	}
}

// TestPlannedReadExecutesTheFleetFixture drives the probe method through
// the plan path over a scripted fleet and verifies the outcome directly:
// the decision corroborates on a fixed three-member basis, the prepared
// request is pinned to the established hash, and establishment runs once.
// The fixture completes every HTTP response before returning any to read;
// pure evaluation may still freeze admission after the first stable majority.
func TestPlannedReadExecutesTheFleetFixture(t *testing.T) {
	nodes, p := probeNodes(t, "0x64", 3)
	stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: "0xabc", Height: 16, Status: rpc.Corroborated}}
	decision, aggErr := probeAggregator(t, p, stage).Aggregate(context.Background(),
		rpc.Request{Method: probeMethod, Params: []any{"0x1", "latest"}})
	if aggErr != nil {
		t.Fatalf("planned read failed: %v", aggErr)
	}

	if decision.Status != rpc.Corroborated {
		t.Fatalf("status = %v, want Corroborated", decision.Status)
	}
	if string(decision.Value) != `"0x64"` {
		t.Fatalf("value = %s, want the fleet's unanimous answer", decision.Value)
	}
	if decision.BlockRef != "0xabc" {
		t.Fatalf("block pin = %q, want the established hash", decision.BlockRef)
	}
	members := p.VotingMembers()
	if len(decision.Participants) != 3 || len(decision.Sources) != 3 || decision.Adjudication.Basis != 3 || decision.Adjudication.Required != 2 {
		t.Fatalf("majority changed the frozen fleet or threshold: %+v", decision)
	}
	for i, member := range members {
		if decision.Participants[i] != member.Ref() {
			t.Fatalf("participant %d changed: %+v", i, decision.Participants)
		}
	}
	if len(decision.Support) < 2 || len(decision.Support) > 3 || decision.Representative != members[0].Ref() {
		t.Fatalf("support/representative = %v/%+v, want a stable majority led by the first member", decision.Support, decision.Representative)
	}
	if len(decision.Reject) != 0 || len(decision.SourceFaults) != 0 {
		t.Fatalf("identical answers or an unobserved tail became dissent/faults: %+v", decision)
	}
	supported := make(map[string]rpc.SourceRef, len(decision.Support))
	for _, source := range decision.Support {
		if _, duplicate := supported[source.ID]; duplicate {
			t.Fatalf("duplicate support: %+v", decision.Support)
		}
		supported[source.ID] = source
	}
	for _, source := range decision.Sources {
		if ref, ok := supported[source.Source.ID]; ok {
			if source.Source != ref || !source.Attempted || source.Relation != rpc.VerdictSupported || source.Answer.Kind != rpc.AnswerResult || source.Answer.Interpretation.State != rpc.InterpretationValidated {
				t.Fatalf("support lacks a processed source answer: %+v", source)
			}
			delete(supported, source.Source.ID)
		} else if source.Answer.Kind != rpc.AnswerUnassessed || source.Answer.Interpretation.State != rpc.InterpretationUnassessed || !errors.Is(source.Exchange.Cause, rpc.ErrDecisionComplete) {
			t.Fatalf("unobserved tail did not remain neutral: %+v", source)
		}
	}
	if len(supported) != 0 {
		t.Fatalf("support has no source facts: %+v", supported)
	}
	for _, member := range members {
		if health := member.Health(); health.Failures != 0 {
			t.Fatalf("successful fleet/canceled tail penalized %s: %+v", member.Name(), health)
		}
	}
	if got, ok := preparedParams(t, decision.Prepared)[1].(map[string]any); !ok || got["blockHash"] != "0xabc" {
		t.Fatalf("prepared request param = %#v, want the established hash", got)
	}
	// One establishment round per read.
	if len(stage.rounds) != 1 {
		t.Fatalf("establishment rounds = %d, want one", len(stage.rounds))
	}
	// This fixture's receive barrier guarantees exactly one probe call per
	// node, even if not all responses enter admission before the cutoff.
	// The pool's own chain-id handshake does not count.
	for i, node := range nodes {
		probeCalls := 0
		for _, call := range node.Calls() {
			if call.Method == probeMethod {
				probeCalls++
				params := call.Params
				if len(params) != 2 || string(params[1]) != `{"blockHash":"0xabc"}` {
					t.Fatalf("node %d was asked %v, want the established hash", i, params)
				}
			}
		}
		if probeCalls != 1 {
			t.Fatalf("node %d answered %d probe calls, want one", i, probeCalls)
		}
	}
}

// TestPlannedValidationFailsBeforeAnyFanOut pins the Prepare phase's
// contract: a method-owned rejection fails the read locally, no source is
// contacted, and the decision is Unknown with the failure.
func TestPlannedValidationFailsBeforeAnyFanOut(t *testing.T) {
	nodes, p := probeNodes(t, "0x64", 2)
	stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: "0xabc", Status: rpc.Corroborated}}
	plan, err := methods.CompilePlan(probeSpec())
	if err != nil {
		t.Fatal(err)
	}
	plan.Prepare = func(_ context.Context, req rpc.Request) (rpc.Request, error) {
		return req, errors.New("rpc: probe rejects everything: rpc invalid request")
	}
	agg := New(p, mustMajorityRule(t), WithReferenceStage(stage), WithPlans(map[string]adjudication.ReadPlan{probeMethod: plan}))
	decision, aggErr := agg.Aggregate(context.Background(), rpc.Request{Method: probeMethod, Params: []any{"0x1", "latest"}})
	if aggErr == nil || decision.Status != rpc.Unknown {
		t.Fatalf("validation failure did not fail the read: %+v %v", decision, aggErr)
	}
	for _, node := range nodes {
		if len(node.Calls()) != 0 {
			t.Fatalf("rejected read fanned out: %+v", node.Calls())
		}
	}
	if len(stage.rounds) != 0 {
		t.Fatalf("rejected read established a reference: %+v", stage.rounds)
	}
}

// TestPlannedPendingRejectFailsBeforeEstablishment pins the pending-reject
// phase: the declared local rejection fires before the reference stage, so a
// pending read contacts nothing and establishes nothing.
func TestPlannedPendingRejectFailsBeforeEstablishment(t *testing.T) {
	nodes, p := probeNodes(t, "0x64", 2)
	stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: "0xabc", Status: rpc.Corroborated}}
	plan, err := methods.CompilePlan(probeSpec())
	if err != nil {
		t.Fatal(err)
	}
	// The probe switches to a method-owned rejection only by declaration;
	// without a validate hook the pipeline owns the rejection.
	plan.Pending.Mode = methods.PendingRefuse
	plan.PendingReject = adjudication.PendingRejectAt(plan.Pending.Pos, plan.Method)
	agg := New(p, mustMajorityRule(t), WithReferenceStage(stage), WithPlans(map[string]adjudication.ReadPlan{probeMethod: plan}))
	decision, aggErr := agg.Aggregate(context.Background(), rpc.Request{Method: probeMethod, Params: []any{"0x1", "pending"}})
	if aggErr == nil || decision.Status != rpc.Unknown {
		t.Fatalf("pending rejection did not fail the read: %+v %v", decision, aggErr)
	}
	if !errors.Is(aggErr, rpc.ErrInvalidRequest) {
		t.Fatalf("pending rejection error is not ErrInvalidRequest: %v", aggErr)
	}
	for _, node := range nodes {
		if len(node.Calls()) != 0 {
			t.Fatalf("rejected pending read fanned out: %+v", node.Calls())
		}
	}
	if len(stage.rounds) != 0 {
		t.Fatalf("rejected pending read established a reference: %+v", stage.rounds)
	}
}

// TestPlanWithoutResolverFailsBeforeReferenceAndFanOut proves that a
// prepare-only plan remains installed after its local checks pass, but fails
// closed before either establishment variant can contact reference or business
// providers.
func TestPlanWithoutResolverFailsBeforeReferenceAndFanOut(t *testing.T) {
	for _, withStage := range []bool{false, true} {
		name := "without-reference-stage"
		if withStage {
			name = "with-reference-stage"
		}
		t.Run(name, func(t *testing.T) {
			nodes, p := probeNodes(t, "0x64", 2)
			before := probeHealthSnapshots(p)
			plan := probePlanWithoutResolver(t)
			plan.Prepare = func(_ context.Context, req rpc.Request) (rpc.Request, error) {
				return req, nil
			}
			opts := []Option{
				WithPlans(map[string]adjudication.ReadPlan{probeMethod: plan}),
			}
			var stage *scriptedStage
			if withStage {
				stage = &scriptedStage{ref: rpc.ReferenceEvidence{Hash: "0xabc", Status: rpc.Corroborated}}
				opts = append(opts, WithReferenceStage(stage))
			}
			decision, aggErr := New(p, mustMajorityRule(t), opts...).Aggregate(context.Background(),
				rpc.Request{Method: probeMethod, Params: []any{"0x1", "latest"}})
			if decision.Status != rpc.Unknown {
				t.Fatalf("status = %v, want Unknown", decision.Status)
			}
			if !errors.Is(aggErr, rpc.ErrInvalidReadPlan) {
				t.Fatalf("error = %v, want ErrInvalidReadPlan", aggErr)
			}
			if aggErr == nil || !strings.Contains(aggErr.Error(), probeMethod) {
				t.Fatalf("error lacks method context: %v", aggErr)
			}
			if stage != nil && len(stage.rounds) != 0 {
				t.Fatalf("invalid plan established a reference: %+v", stage.rounds)
			}
			assertNoProbeBusinessCalls(t, nodes)
			assertProbeHealthUnchanged(t, p, before)
		})
	}
}

// TestPendingRejectionPrecedesMissingResolver keeps the local pending error
// authoritative: the absent resolver is never allowed to replace it.
func TestPendingRejectionPrecedesMissingResolver(t *testing.T) {
	nodes, p := probeNodes(t, "0x64", 2)
	before := probeHealthSnapshots(p)
	stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: "0xabc", Status: rpc.Corroborated}}
	plan := probePlanWithoutResolver(t)
	plan.Pending.Mode = methods.PendingRefuse
	plan.PendingReject = adjudication.PendingRejectAt(plan.Pending.Pos, plan.Method)
	agg := New(p, mustMajorityRule(t), WithReferenceStage(stage), WithPlans(map[string]adjudication.ReadPlan{probeMethod: plan}))
	decision, aggErr := agg.Aggregate(context.Background(),
		rpc.Request{Method: probeMethod, Params: []any{"0x1", "pending"}})
	if decision.Status != rpc.Unknown || !errors.Is(aggErr, rpc.ErrInvalidRequest) {
		t.Fatalf("pending rejection = %+v %v, want Unknown and ErrInvalidRequest", decision, aggErr)
	}
	if errors.Is(aggErr, rpc.ErrInvalidReadPlan) {
		t.Fatalf("pending rejection was replaced by plan configuration error: %v", aggErr)
	}
	if len(stage.rounds) != 0 {
		t.Fatalf("rejected pending read established a reference: %+v", stage.rounds)
	}
	assertNoProbeBusinessCalls(t, nodes)
	assertProbeHealthUnchanged(t, p, before)
}

// TestPrepareRejectionPrecedesMissingResolver keeps a method-owned local
// rejection intact even though the installed plan cannot execute remotely.
func TestPrepareRejectionPrecedesMissingResolver(t *testing.T) {
	nodes, p := probeNodes(t, "0x64", 2)
	before := probeHealthSnapshots(p)
	stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: "0xabc", Status: rpc.Corroborated}}
	prepareErr := errors.New("probe prepare rejected request")
	plan := probePlanWithoutResolver(t)
	plan.Prepare = func(_ context.Context, _ rpc.Request) (rpc.Request, error) {
		return rpc.Request{}, prepareErr
	}
	agg := New(p, mustMajorityRule(t), WithReferenceStage(stage), WithPlans(map[string]adjudication.ReadPlan{probeMethod: plan}))
	decision, aggErr := agg.Aggregate(context.Background(),
		rpc.Request{Method: probeMethod, Params: []any{"0x1", "latest"}})
	if decision.Status != rpc.Unknown || !errors.Is(aggErr, prepareErr) {
		t.Fatalf("prepare rejection = %+v %v, want Unknown and original error", decision, aggErr)
	}
	if errors.Is(aggErr, rpc.ErrInvalidReadPlan) {
		t.Fatalf("prepare rejection was replaced by plan configuration error: %v", aggErr)
	}
	if len(stage.rounds) != 0 {
		t.Fatalf("rejected request established a reference: %+v", stage.rounds)
	}
	assertNoProbeBusinessCalls(t, nodes)
	assertProbeHealthUnchanged(t, p, before)
}

// TestPlannedPendingObservationStaysSelected pins the pending-local route: a
// pending request resolves as a node-local observation with Selected status,
// never Corroborated, even under unanimous agreement.
func TestPlannedPendingObservationStaysSelected(t *testing.T) {
	nodes, p := probeNodes(t, "0x64", 3)
	stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: "0xabc", Status: rpc.Corroborated}}
	plan, err := methods.CompilePlan(probeSpec())
	if err != nil {
		t.Fatal(err)
	}
	agg := New(p, mustMajorityRule(t), WithReferenceStage(stage), WithPlans(map[string]adjudication.ReadPlan{probeMethod: plan}))
	decision, aggErr := agg.Aggregate(context.Background(), rpc.Request{Method: probeMethod, Params: []any{"0x1", "pending"}})
	if aggErr != nil {
		t.Fatalf("pending observation failed: %v", aggErr)
	}
	if decision.Status != rpc.Selected {
		t.Fatalf("pending observation claimed %v, want Selected", decision.Status)
	}
	if string(decision.Value) != `"0x64"` || len(decision.Support) != 1 {
		t.Fatalf("pending observation did not stand on the first usable source: %+v", decision)
	}
	// Pending rides the wire untouched: no establishment, no rewrite.
	if len(stage.rounds) != 0 {
		t.Fatalf("pending observation established a reference: %+v", stage.rounds)
	}
	if got := preparedParams(t, decision.Prepared)[1]; got != "pending" {
		t.Fatalf("pending request was rewritten: %#v", got)
	}
	// The pending shape still fans out under the collection mode; resolution
	// stands on the first usable source.
	for i, node := range nodes {
		probeCalls := 0
		for _, call := range node.Calls() {
			if call.Method == probeMethod {
				probeCalls++
			}
		}
		if probeCalls != 1 {
			t.Fatalf("node %d answered %d probe calls, want one", i, probeCalls)
		}
	}
}

// TestPlannedEstablishmentFailureKeepsZeroBusinessFanOut pins the
// establishment contract: a failed establishment fails the read with the
// anchor cause, the partial evidence stays visible, and the business round
// never starts.
func TestPlannedEstablishmentFailureKeepsZeroBusinessFanOut(t *testing.T) {
	nodes, p := probeNodes(t, "0x64", 2)
	stage := &scriptedStage{err: errors.New("reference: fleet disagreed")}
	plan, err := methods.CompilePlan(probeSpec())
	if err != nil {
		t.Fatal(err)
	}
	agg := New(p, mustMajorityRule(t), WithReferenceStage(stage), WithPlans(map[string]adjudication.ReadPlan{probeMethod: plan}))
	decision, aggErr := agg.Aggregate(context.Background(), rpc.Request{Method: probeMethod, Params: []any{"0x1", "latest"}})
	if aggErr == nil || decision.Status != rpc.Unknown {
		t.Fatalf("failed establishment did not fail the read: %+v %v", decision, aggErr)
	}
	if !errors.Is(aggErr, errors.New("reference: fleet disagreed")) && aggErr.Error() != "anchor: reference: fleet disagreed" {
		t.Fatalf("establishment cause lost: %v", aggErr)
	}
	for _, node := range nodes {
		if len(node.Calls()) != 0 {
			t.Fatalf("failed establishment still fanned out: %+v", node.Calls())
		}
	}
}

// TestPlannedReadRequiresAnEstablishmentStage pins the no-stage rule: a read
// that declares a moving-tag position fails before any fan-out when no
// establishment seam is installed.
func TestPlannedReadRequiresAnEstablishmentStage(t *testing.T) {
	nodes, p := probeNodes(t, "0x64", 2)
	plan, err := methods.CompilePlan(probeSpec())
	if err != nil {
		t.Fatal(err)
	}
	agg := New(p, mustMajorityRule(t), WithPlans(map[string]adjudication.ReadPlan{probeMethod: plan}))
	decision, aggErr := agg.Aggregate(context.Background(), rpc.Request{Method: probeMethod, Params: []any{"0x1", "latest"}})
	if aggErr == nil || decision.Status != rpc.Unknown {
		t.Fatalf("missing stage did not fail the read: %+v %v", decision, aggErr)
	}
	if aggErr.Error() != "reference: no establishment stage for a read that requires one: rpc: reference required for moving-tag read" {
		t.Fatalf("unexpected no-stage error: %v", aggErr)
	}
	for _, node := range nodes {
		if len(node.Calls()) != 0 {
			t.Fatalf("stageless read fanned out: %+v", node.Calls())
		}
	}
}

// TestUnregisteredMethodForwardsBesidePlans pins the explicit forward
// branch beside installed plans: a method outside the registry rides the
// forward plan — one bounded attempt, no agreement claim — while the
// registered plans keep driving their own methods.
func TestUnregisteredMethodForwardsBesidePlans(t *testing.T) {
	a, b := rpctest.NewNode(1), rpctest.NewNode(1)
	defer a.Close()
	defer b.Close()
	a.Return(probeMethod, "0x64")
	b.Return("eth_other", "0x64")
	p := fixedPoolWith(t, 1, []pool.PoolOption{pool.WithDialer(nativehttp.NewDialer())},
		pool.Member{Name: "a", URL: a.URL()},
		pool.Member{Name: "b", URL: b.URL()},
	)
	shared := mustMajorityRule(t)
	plan, err := methods.CompilePlan(probeSpec())
	if err != nil {
		t.Fatal(err)
	}
	agg := New(p, shared, WithPlans(map[string]adjudication.ReadPlan{probeMethod: plan}))
	decision, aggErr := agg.Aggregate(context.Background(), rpc.Request{Method: probeMethod, Params: []any{"0x1", "pending"}})
	if aggErr != nil || decision.Status != rpc.Selected {
		t.Fatalf("planned read broken beside the forward branch: %+v %v", decision, aggErr)
	}
	forwarded, forwardErr := agg.Aggregate(context.Background(), rpc.Request{Method: "eth_other"})
	if forwardErr == nil || forwarded.Status == rpc.Corroborated {
		t.Fatalf("unregistered method claimed agreement: %+v %v", forwarded, forwardErr)
	}
}

func mustMajorityRule(t *testing.T) adjudication.Corroboration {
	t.Helper()
	shared, err := adjudication.NewCorroboration(rpc.CorroborationMajority, 2)
	if err != nil {
		t.Fatal(err)
	}
	return shared
}

// preparedParams decodes the frozen parameter JSON recorded on the prepared
// request; the record is bytes now, and position checks read the array.
func preparedParams(t *testing.T, prepared *rpc.PreparedRequest) []any {
	t.Helper()
	if prepared == nil {
		t.Fatal("prepared request was not observed")
	}
	var params []any
	if prepared.Params != nil {
		if err := json.Unmarshal(prepared.Params, &params); err != nil {
			t.Fatalf("prepared params are not a JSON array: %v", err)
		}
	}
	return params
}

// TestPendingLocalShapeRecognizesEveryDocumentedSpelling pins the observe
// mode to the single pending-grammar authority: every spelling the refuse
// path rejects locally (raw, padded, upper-case, JSON string, EIP-1898
// object) must route as a local pending observation too, so one spelling
// cannot be pending in one mode and a remote fan-out in another.
func TestPendingLocalShapeRecognizesEveryDocumentedSpelling(t *testing.T) {
	positives := []any{
		"pending",
		" pending ",
		"PENDING",
		json.RawMessage(`"pending"`),
		map[string]any{"blockNumber": "pending"},
		map[string]any{"blockNumber": json.RawMessage(`"pending"`)},
	}
	for _, spelling := range positives {
		prepared := rpc.Request{Method: "eth_test", Params: []any{"addr", spelling}}
		if !pendingLocalShape(1, prepared) {
			t.Fatalf("documented pending spelling not recognized locally: %#v", spelling)
		}
	}
	negatives := []any{
		"latest",
		"0x5",
		"earliest",
		map[string]any{"blockNumber": "latest"},
		map[string]any{"blockHash": "0x" + strings.Repeat("ab", 32)},
		nil,
	}
	for _, spelling := range negatives {
		prepared := rpc.Request{Method: "eth_test", Params: []any{"addr", spelling}}
		if pendingLocalShape(1, prepared) {
			t.Fatalf("non-pending reference treated as local pending: %#v", spelling)
		}
	}
	if pendingLocalShape(-1, rpc.Request{Params: []any{"pending"}}) {
		t.Fatal("out-of-range position must not be local pending")
	}
	if pendingLocalShape(3, rpc.Request{Params: []any{"pending"}}) {
		t.Fatal("missing position must not be local pending")
	}
}
