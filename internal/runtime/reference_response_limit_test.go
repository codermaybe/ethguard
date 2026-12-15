package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// The added extension leaves the complete header and its hash valid. Only the
// local wire ceiling can reject this fixture.
func largeReferenceReply(t *testing.T, raw json.RawMessage, limit int64) json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	fields["vendor"], _ = json.Marshal(strings.Repeat("x", int(limit)))
	large, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return large
}

func assertReferenceCallCount(t *testing.T, node *rpctest.Node, method string, want int) {
	t.Helper()
	calls := 0
	for _, call := range node.Calls() {
		if call.Method == method {
			calls++
		}
	}
	if calls != want {
		t.Fatalf("%s called %d times, want %d", method, calls, want)
	}
}

func assertReferenceLimitNeutral(t *testing.T, before, after observe.HealthSnapshot) {
	t.Helper()
	if after.Successes != before.Successes || after.Failures != before.Failures || after.ConsecutiveFailures != before.ConsecutiveFailures ||
		after.LatencyEWMA != before.LatencyEWMA || after.LatencyP95 != before.LatencyP95 || after.LatencyP99 != before.LatencyP99 ||
		after.LastSuccess != before.LastSuccess || after.LastFailure != before.LastFailure || after.LastError != before.LastError { //nolint:errorlint // Health neutrality must preserve the original stored error object, not just its class.
		t.Fatalf("local response limit changed health: before=%+v after=%+v", before, after)
	}
}

func assertReferenceLimitSource(t *testing.T, ref rpc.ReferenceEvidence, source rpc.SourceRef) {
	t.Helper()
	found := false
	for _, item := range ref.Sources {
		if item.Source == source {
			found = true
			if !item.Attempted || item.Answer.Kind != rpc.AnswerUnassessed || !errors.Is(item.Exchange.Cause, rpc.ErrMemoryBudget) || errors.Is(item.Exchange.Cause, rpc.ErrMalformedResponse) {
				t.Fatalf("local limit lost its source facts: %+v", item)
			}
		}
	}
	if !found {
		t.Fatalf("local limit removed a frozen source: %+v", ref.Sources)
	}
	for _, fault := range ref.SourceFaults {
		if fault.Source == source && errors.Is(fault.Err, rpc.ErrMemoryBudget) {
			return
		}
	}
	t.Fatalf("local limit lost its attributed cause: %+v", ref.SourceFaults)
}

func TestReferenceResponseLimitPreservesFleetFacts(t *testing.T) {
	raw, hash := equivHeader(t, 100, "0x1")
	// ResponseLimit counts the entire HTTP JSON-RPC body, not just result.
	// Leave room for the ordinary envelope; the vendor extension exceeds it.
	limit := int64(len(raw) + 512)
	large := largeReferenceReply(t, raw, limit)
	largeLimit := int64(len(large) + 512)
	for _, cap := range []int64{largeLimit, limit} {
		t.Run(fmt.Sprint(cap), func(t *testing.T) {
			nodes := equivFleet(t, rpctest.Value(large), rpctest.Value(raw), rpctest.Value(raw))
			p := equivPool(t, nodes)
			stage := NewReferenceStage(ReferenceStageConfig{Pool: p, Recorder: observe.Nop, Timeout: equivTimeout})
			members := p.VotingMembers()
			before := members[0].Health()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			// A three-vote floor ensures that no early cancellation can hide
			// whether the oversized source actually hit its local limit.
			limits := read.ReceiveLimits{ResponseLimit: cap, IdentityResponseLimit: 512, ReferenceResponseLimit: cap}
			ref, err := NewReferenceService(stage, adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 3}).Establish(ctx, "", limits)
			if ctx.Err() != nil || ref.Adjudication.Basis != 3 || ref.Adjudication.Required != 3 || len(ref.Participants) != 3 || len(ref.Sources) != 3 || ref.ObservedAt.IsZero() {
				t.Fatalf("reference lost frozen facts: %+v err=%v ctx=%v", ref, err, ctx.Err())
			}
			for i, member := range members {
				if ref.Participants[i] != member.Ref() {
					t.Fatal("response cap changed the frozen members")
				}
				assertReferenceCallCount(t, nodes[i], "eth_getBlockByNumber", 1)
			}
			if cap == largeLimit {
				if err != nil || ref.Status != rpc.Corroborated || ref.Hash != hash || ref.Height != 100 || len(ref.Support) != 3 || len(ref.SourceFaults) != 0 {
					t.Fatalf("large limit rejected the reference: %+v %v", ref, err)
				}
				for _, member := range members {
					if h := member.Health(); h.Successes != 1 || h.Failures != 0 {
						t.Fatalf("default successful exchange health: %+v", h)
					}
				}
				return
			}
			if err == nil || ref.Status != rpc.Unknown || ref.Hash != "" || len(ref.Support) != 2 || len(ref.Reject) != 0 || len(ref.Adjudication.Candidates) != 1 {
				t.Fatalf("local limit erased admitted evidence or weakened quorum: %+v %v", ref, err)
			}
			assertReferenceLimitSource(t, ref, members[0].Ref())
			assertReferenceLimitNeutral(t, before, members[0].Health())
			for _, source := range ref.Support {
				if source != members[1].Ref() && source != members[2].Ref() {
					t.Fatalf("unobserved response gained support: %+v", ref.Support)
				}
			}
		})
	}
}

func TestReferenceResponseLimitAppliesToParentLookup(t *testing.T) {
	parent, parentHash := equivHeader(t, 100, "0x1")
	childRaw, _ := equivHeader(t, 101, parentHash)
	child, err := decodeReferenceNode(childRaw)
	if err != nil {
		t.Fatal(err)
	}
	limit := int64(len(parent) + 512)
	large := largeReferenceReply(t, parent, limit)
	largeLimit := int64(len(large) + 512)
	for _, override := range []int64{0, limit} {
		t.Run(fmt.Sprint(override), func(t *testing.T) {
			nodes := equivFleet(t, rpctest.Value(childRaw))
			nodes[0].Handle("eth_getBlockByHash", func(call rpctest.Call) (any, error) {
				if len(call.Params) != 2 || string(call.Params[0]) != `"`+parentHash+`"` || string(call.Params[1]) != "false" {
					return nil, fmt.Errorf("unexpected parent request: %v", call.Params)
				}
				return large, nil
			})
			p := equivPool(t, nodes)
			stage := NewReferenceStage(ReferenceStageConfig{Pool: p, Recorder: observe.Nop})
			members := p.VotingMembers()
			before := members[0].Health()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			bounded, err := stage.boundedStage(ctx, read.ReceiveLimits{ResponseLimit: largeLimit, IdentityResponseLimit: 512, ReferenceResponseLimit: override})
			if err != nil {
				t.Fatal(err)
			}
			parent, faults, err := bounded.strict.lookupParentWithFaults(ctx, members, child)
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			if override == 0 {
				if err != nil || parent.Hash != parentHash || parent.Number != 100 || len(faults) != 0 {
					t.Fatalf("ancestor lookup with business limit: %+v %v (faults: %+v)", parent, err, faults)
				}
			} else {
				assertReferenceBodyLimit(t, err, override)
				if errors.Is(err, rpc.ErrMalformedResponse) || parent.Hash != "" || len(faults) != 1 || faults[0].Source != members[0].Ref() {
					t.Fatalf("ancestor reply lost its local limit or supplier: %+v %v (faults: %+v)", parent, err, faults)
				}
				assertReferenceBodyLimit(t, faults[0].Err, override)
			}
			assertReferenceCallCount(t, nodes[0], "eth_getBlockByHash", 1)
			// Dependency calls do not independently count successes/failures.
			assertReferenceLimitNeutral(t, before, members[0].Health())
		})
	}
}

func TestReferenceResponseLimitKeepsEstablishedRangeEndpoint(t *testing.T) {
	lower, lowerHash := equivHeader(t, 100, "0x1")
	upper, _ := equivHeader(t, 101, lowerHash)
	limit := int64(max(len(lower), len(upper)) + 512)
	large := largeReferenceReply(t, upper, limit)
	nodes := equivFleet(t)
	for i, node := range nodes {
		node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
			var tag string
			if len(call.Params) != 2 || json.Unmarshal(call.Params[0], &tag) != nil || string(call.Params[1]) != "false" {
				return nil, fmt.Errorf("unexpected reference request: %v", call.Params)
			}
			switch tag {
			case "0x64":
				return lower, nil
			case "0x65":
				if i == 0 {
					return large, nil
				}
				return upper, nil
			default:
				return nil, fmt.Errorf("unexpected reference height: %s", tag)
			}
		})
	}
	p := equivPool(t, nodes)
	stage := NewReferenceStage(ReferenceStageConfig{Pool: p, Recorder: observe.Nop, Timeout: equivTimeout})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	rule := adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 3}
	invocation := facadeInvocation(ctx, stage.memberRefs(), rule)
	limits := read.ReceiveLimits{ResponseLimit: limit, IdentityResponseLimit: 512, ReferenceResponseLimit: limit}
	ref, err := stage.Establish(ctx, invocation, rpc.ReferenceRequest{Kind: rpc.ReferenceHeight, Height: 100, RangeEnd: &rpc.ReferenceRequest{Kind: rpc.ReferenceHeight, Height: 101}}, limits)
	if err == nil || ctx.Err() != nil || ref == nil || ref.Status != rpc.Corroborated || ref.Hash != lowerHash || ref.Height != 100 || len(ref.Support) != 3 || len(ref.Paths) != 3 || ref.RangeEnd == nil {
		t.Fatalf("upper endpoint failure erased established lower reference: %+v %v", ref, err)
	}
	end := ref.RangeEnd
	if end.Status != rpc.Unknown || end.Hash != "" || len(end.Support) != 2 {
		t.Fatalf("upper endpoint falsely established or lost valid observations: %+v", end)
	}
	for _, endpoint := range []*rpc.ReferenceEvidence{ref, end} {
		if endpoint.Adjudication.Basis != 3 || endpoint.Adjudication.Required != 3 || len(endpoint.Participants) != 3 || len(endpoint.Sources) != 3 {
			t.Fatalf("range endpoint changed the fixed denominator: %+v", endpoint)
		}
	}
	members := p.VotingMembers()
	assertReferenceLimitSource(t, *end, members[0].Ref())
	for i, member := range members {
		assertReferenceCallCount(t, nodes[i], "eth_getBlockByNumber", 2)
		wantSuccesses := uint64(2)
		if i == 0 {
			wantSuccesses = 1 // only the completed lower endpoint counts
		}
		if h := member.Health(); h.Successes != wantSuccesses || h.Failures != 0 {
			t.Fatalf("endpoint cap changed source %d health: %+v", i, h)
		}
	}
}

func TestReferenceParentLocalLimitsDoNotStartAnotherWave(t *testing.T) {
	parent, parentHash := equivHeader(t, 100, "0x1")
	childRaw, _ := equivHeader(t, 101, parentHash)
	child, err := decodeReferenceNode(childRaw)
	if err != nil {
		t.Fatal(err)
	}
	limit := int64(len(parent) + 512)
	large := largeReferenceReply(t, parent, limit)
	nodes := equivFleet(t)
	for _, node := range nodes {
		node.ReturnRaw("eth_getBlockByHash", large)
	}
	p := equivPool(t, nodes)
	stage := NewReferenceStage(ReferenceStageConfig{Pool: p, Recorder: observe.Nop})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	bounded, err := stage.boundedStage(ctx, read.ReceiveLimits{ResponseLimit: limit, IdentityResponseLimit: 512})
	if err != nil {
		t.Fatal(err)
	}
	members := p.VotingMembers()
	got, faults, err := bounded.strict.lookupParentWithFaults(ctx, members, child)
	if !errors.Is(err, rpc.ErrMemoryBudget) || got.Hash != "" || ctx.Err() != nil || len(faults) != len(members) {
		t.Fatalf("local parent refusal: %+v %v", got, err)
	}
	for i, source := range members {
		if faults[i].Source != source.Ref() {
			t.Fatalf("parent refusal attributed to %v, want %v", faults[i].Source, source.Ref())
		}
		assertReferenceBodyLimit(t, faults[i].Err, limit)
		assertReferenceCallCount(t, nodes[i], "eth_getBlockByHash", 1)
		if h := source.Health(); h.Successes != 0 || h.Failures != 0 {
			t.Fatalf("parent local cap changed health: %+v", h)
		}
	}
}
