package adjudication

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestProcessedCallEvaluateDoesNotReplayHooks(t *testing.T) {
	for _, tc := range []struct {
		name           string
		success        bool
		data           []string // empty means absent; "null" is an explicit abstention
		representative int
		dataReturned   bool
		value          string
	}{
		{name: "success", success: true, representative: 0, value: `"0xaa"`},
		{name: "data-quorum", data: []string{"", `"0xaa"`, `"0xaa"`}, representative: 1, dataReturned: true, value: `{"data":"0xaa"}`},
		{name: "withheld-concrete", data: []string{"", `"0xbb"`, `"0xaa"`}, representative: 2, value: `{}`},
		{name: "all-abstain", data: []string{"", "null", ""}, representative: 0, value: `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			normalized, encoded := 0, 0
			resolver := NewCallRevertEngine(func(raw json.RawMessage) (string, error) {
				normalized++
				var scalar string
				if json.Unmarshal(raw, &scalar) == nil {
					return "ok|" + strings.ToLower(scalar), nil
				}
				var envelope map[string]json.RawMessage
				if err := json.Unmarshal(raw, &envelope); err != nil {
					return "", err
				}
				data, present := envelope["data"]
				if !present {
					return "reverted|missing", nil
				}
				key, err := rpc.CanonicalJSON(data)
				return "reverted|" + key, err
			}, WithRPCErrorBodies(), WithCanonicalValue(func(raw json.RawMessage) (json.RawMessage, error) {
				encoded++
				var scalar string
				if json.Unmarshal(raw, &scalar) != nil {
					return nil, rpc.ErrNotCanonicalScalar
				}
				return json.Marshal(strings.ToLower(scalar))
			}))
			savedResolver := resolver.(callRevertFunc)
			var saved []SlotObservation
			for i, id := range []string{"a", "b", "c"} {
				item := obs(`"0xAA"`)
				item.Source = rpc.SourceRef{ID: id, Name: id}
				item.Evidence = json.RawMessage(`"from-` + id + `"`)
				if !tc.success {
					item.Response.Answer = rpc.ProtocolAnswer(rpctest.RPCErrorWithData(3, "execution reverted", json.RawMessage(tc.data[i]), tc.data[i] != ""))
				}
				processed := processCall(savedResolver, item)
				if callSlotValue(processed) == nil || processed.Source.Answer.Interpretation.State != rpc.InterpretationValidated {
					t.Fatalf("processing refused fixture: %+v", processed.Source)
				}
				if !tc.success {
					var protocol rpc.ProtocolError
					if !errors.As(processed.Source.Answer.Cause, &protocol) || protocol.ErrorCode() != 3 || processed.Source.Exchange != item.Response.Exchange {
						t.Fatal("processed revert lost protocol capability or communication facts")
					}
				}
				saved = append(saved, processed)
			}
			if normalized != len(saved) || encoded != len(saved) {
				t.Fatalf("processing hooks: normalize=%d encode=%d", normalized, encoded)
			}
			var evaluated rpc.Decision
			for range 4 {
				decision, err := savedResolver.Evaluate(&Corroboration{Floor: 2}, saved)
				if err != nil || decision.Status != rpc.Corroborated || decision.Representative != saved[tc.representative].Source.Source || len(decision.Support) != 3 {
					t.Fatalf("saved call evaluation: %+v %v", decision, err)
				}
				if decision.Value != nil || decision.Provenance != nil || decision.Revert != nil || len(decision.DeletedFields) != 0 {
					t.Fatalf("Evaluate constructed delivery material: %+v", decision)
				}
				if normalized != len(saved) || encoded != len(saved) {
					t.Fatalf("Evaluate replayed hooks: normalize=%d encode=%d", normalized, encoded)
				}
				wantDimensions := 1
				if !tc.success {
					wantDimensions = 2
				}
				if len(decision.Dimensions) != wantDimensions || !decision.Dimensions[0].Returned {
					t.Fatalf("execution dimension changed: %+v", decision.Dimensions)
				}
				if !tc.success && (decision.Dimensions[1].Name != "data" || decision.Dimensions[1].Returned != tc.dataReturned) {
					t.Fatalf("data returnability changed: %+v", decision.Dimensions)
				}
				evaluated = decision
			}
			outcome, err := Resolve(savedResolver, &Corroboration{Floor: 2}, false, saved)
			decision := outcome.Decision
			if err != nil || string(decision.Value) != tc.value || decision.Representative != evaluated.Representative || !reflect.DeepEqual(decision.Dimensions, evaluated.Dimensions) {
				t.Fatalf("Resolve disagrees with saved evaluation: %+v %v", decision, err)
			}
			if normalized != len(saved) || encoded != len(saved) {
				t.Fatalf("Resolve replayed hooks: normalize=%d encode=%d", normalized, encoded)
			}
			if !tc.success && (decision.Revert == nil || decision.Revert.Code != 3 || decision.Revert.Message != "execution reverted") {
				t.Fatalf("final delivery lost representative error context: %+v", decision)
			}
			if tc.name == "withheld-concrete" {
				var evidence struct {
					Withheld []struct {
						Source string          `json:"source"`
						Data   json.RawMessage `json:"data"`
					} `json:"withheld_revert_data"`
				}
				if err := json.Unmarshal(decision.Provenance, &evidence); err != nil || len(evidence.Withheld) != 1 || evidence.Withheld[0].Source != "c" || string(evidence.Withheld[0].Data) != `"0xaa"` {
					t.Fatalf("withheld data changed provenance source: %s %v", decision.Provenance, err)
				}
			} else if string(decision.Provenance) != `"from-`+saved[tc.representative].Source.Source.ID+`"` {
				t.Fatalf("delivery mixed source evidence: %s", decision.Provenance)
			}
		})
	}
}
