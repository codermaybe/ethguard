package adjudication

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestCallAdmissionPreservesProtocolKindWithoutEncoder(t *testing.T) {
	for _, tc := range []struct {
		name       string
		protocol   bool
		comparison string
		accepted   bool
	}{
		{name: "generic-object-success", comparison: "ok|custom", accepted: true},
		{name: "result-cannot-be-revert", comparison: "reverted|missing"},
		{name: "protocol-error-cannot-be-success", protocol: true, comparison: "ok|custom"},
		{name: "protocol-revert", protocol: true, comparison: "reverted|missing", accepted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewCallRevertEngine(func(json.RawMessage) (string, error) {
				return tc.comparison, nil
			}, WithRPCErrorBodies()).(callRevertFunc)
			item := obs(`{"custom":true}`)
			if tc.protocol {
				item.Response.Answer = rpc.ProtocolAnswer(rpctest.RPCError(3, "execution reverted"))
			}
			saved := p.Process(context.Background(), rpc.Request{}, item, parsedView(t, item), nil)
			if tc.accepted {
				if callSlotValue(saved) == nil || saved.Source.Answer.Interpretation.State != rpc.InterpretationValidated {
					t.Fatalf("optional-encoder contract was narrowed: %+v", saved)
				}
			} else if callSlotValue(saved) != nil || saved.Source.Answer.Interpretation.State != rpc.InterpretationRejected || !errors.Is(saved.Source.Answer.Interpretation.Cause, rpc.ErrMalformedResponse) {
				t.Fatalf("kind mismatch was not provider-malformed: %+v", saved)
			}
			outcome, err := ResolveObservations(context.Background(), p, nil, false, rpc.Request{}, []rpc.Observation{item})
			if tc.accepted {
				value, candidateErr := item.Response.Candidate(true)
				if candidateErr != nil || err != nil || outcome.Decision.Status != rpc.Selected || string(outcome.Decision.Value) != string(value) {
					t.Fatalf("generic accepted candidate changed: %+v, %v", outcome.Decision, err)
				}
				if tc.protocol && (outcome.Decision.Revert == nil || outcome.Decision.Revert.Code != 3 || outcome.Decision.Revert.Message != "execution reverted") {
					t.Fatalf("real protocol context was not preserved: %+v", outcome.Decision.Revert)
				}
			} else if !errors.Is(err, rpc.ErrNoValidResponse) || len(outcome.Decision.Support) != 0 {
				t.Fatalf("protocol kind mismatch contributed support: %+v, %v", outcome.Decision, err)
			}
		})
	}
}

func TestCallRevertCoreDropsUnadjudicatedAliases(t *testing.T) {
	for _, returned := range []bool{false, true} {
		name := "withheld"
		want := `{}`
		if returned {
			name, want = "returned", `{"data":"0xaa"}`
		}
		t.Run(name, func(t *testing.T) {
			var saved []SlotObservation
			p := NewCallRevertEngine(nil).(callRevertFunc)
			for i, id := range []string{"a", "b"} {
				item := obs(`null`)
				item.Source = rpc.SourceRef{ID: id, Name: id}
				item.Response.Answer = rpc.ProtocolAnswer(rpctest.RPCError(3, "execution reverted"))
				raw := json.RawMessage(`{"code":3,"message":"execution reverted","Code":999,"Message":"alias context","data":"0xAA","Data":"0xdeadbeef","vendor":{"data":"0xbad"}}`)
				key := "reverted|hex:0xaa"
				if i == 1 && !returned {
					raw = json.RawMessage(`{"code":3,"message":"execution reverted","Data":"0xdeadbeef","vendor":true}`)
					key = "reverted|missing"
				}
				// Exercise the saved kernel with a generic resolver's classified
				// material, including context outside the protected data domain.
				view, err := jsonsafe.Parse(raw)
				if err != nil {
					t.Fatal(err)
				}
				answer, err := classifyCall(item.Source, view, nil, key, nil)
				if err != nil {
					t.Fatal(err)
				}
				saved = append(saved, SlotObservation{Source: SourceFacts(item), Value: callSlot{result: &answer.CallResult}})
			}
			outcome, err := Resolve(p, &Corroboration{Floor: 2}, false, saved)
			d := outcome.Decision
			if err != nil || d.Status != rpc.Corroborated || string(d.Value) != want {
				t.Fatalf("unadjudicated context leaked into Core: %s, %v", d.Value, err)
			}
			if len(d.Dimensions) != 2 || d.Dimensions[1].Returned != returned {
				t.Fatalf("data returnability changed: %+v", d.Dimensions)
			}
		})
	}
}
