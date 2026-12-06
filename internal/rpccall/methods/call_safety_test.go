package methods

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

func callSafetyResult(id, payload string) rpc.Observation {
	return rpc.Observation{
		Attempted: true,
		Source:    rpc.SourceRef{ID: id, Name: id},
		Response: rpc.Response{
			Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted},
			Answer:   rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(payload)},
		},
	}
}

func resolveCallSafety(t *testing.T, route string, obs []rpc.Observation) (adjudication.Outcome, error) {
	t.Helper()
	plan, err := CompilePlan(callSpec())
	if err != nil {
		t.Fatal(err)
	}
	var outcome adjudication.Outcome
	switch route {
	case "direct":
		outcome, err = plan.Resolver.(adjudication.CorroboratingResolver).ResolveCorroborated(invocationSnap(), obs)
	case "saved":
		resolver := plan.Resolver.(adjudication.ProcessedCallResolver)
		saved := make([]adjudication.CallObservation, len(obs))
		for i, item := range obs {
			saved[i] = resolver.ProcessCall(item)
		}
		outcome, err = resolver.ResolveCall(invocationSnap(), saved)
	case "forwarded":
		outcome, err = plan.Resolver.(adjudication.CorroboratingResolver).ResolveCorroborated(adjudication.Corroboration{Mode: rpc.CorroborationForwarded}, obs)
	case "pending":
		outcome, err = adjudication.ResolveLocalObservation(plan.Normalize, plan.Resolver, obs)
	default:
		t.Fatalf("unknown route %q", route)
	}
	if validationErr := outcome.Validate(obs); validationErr != nil {
		t.Fatalf("%s outcome contract: %v", route, validationErr)
	}
	return outcome, err
}

func TestCallRejectsResultErrorImpersonation(t *testing.T) {
	for _, payload := range []string{
		`{"code":3,"message":"execution reverted","data":"0xdead"}`,
		`{"code":3,"message":"execution reverted","data":"0x1111","Data":"0xdeadbeef"}`,
		`{"Code":3,"Message":"execution reverted","Data":"0xdeadbeef"}`,
	} {
		for _, route := range []string{"direct", "saved", "forwarded", "pending"} {
			for _, scenario := range []string{"all-malformed", "insufficient", "good-majority"} {
				t.Run(fmt.Sprintf("%s/%s/%s", payload, route, scenario), func(t *testing.T) {
					bad := callSafetyResult("a", payload)
					obs := []rpc.Observation{bad, rpcErrorObs("b", 3, "execution reverted", `"0xdead"`), {Source: rpc.SourceRef{ID: "c", Name: "c"}}}
					switch scenario {
					case "all-malformed":
						obs[1], obs[2] = callSafetyResult("b", payload), callSafetyResult("c", payload)
					case "good-majority":
						obs[2] = rpcErrorObs("c", 3, "execution reverted", `"0xdead"`)
					}
					outcome, err := resolveCallSafety(t, route, obs)
					d := outcome.Decision
					if d.Adjudication.Basis != 3 || d.Adjudication.Reason == rpc.ReasonInternalFailure || d.Adjudication.Reason == rpc.ReasonResourceLimit {
						t.Fatalf("malformed result changed basis or refusal class: %+v, %v", d.Adjudication, err)
					}
					verdict, ok := outcome.VerdictFor("a")
					if !ok || verdict.Kind != rpc.VerdictUnusable || verdict.Method.State != rpc.InterpretationRejected || !errors.Is(verdict.Method.Cause, rpc.ErrMalformedResponse) {
						t.Fatalf("impersonation was not provider-malformed: %+v", verdict)
					}
					for _, source := range d.Support {
						if source.ID == "a" {
							t.Fatal("malformed result contributed support")
						}
					}
					wantAccepted := scenario == "good-majority" || scenario == "insufficient" && (route == "forwarded" || route == "pending")
					if !wantAccepted {
						wantErr := rpc.ErrInsufficientSupport
						if scenario == "all-malformed" {
							wantErr = rpc.ErrNoValidResponse
						}
						if !errors.Is(err, wantErr) || d.Status != rpc.Unknown {
							t.Fatalf("unusable source formed a revert quorum: %+v, %v", d, err)
						}
						return
					}
					if err != nil || d.Adjudication.Reason != rpc.ReasonAccepted {
						t.Fatalf("real protocol errors were rejected: %+v, %v", d, err)
					}
					if route == "direct" || route == "saved" {
						if d.Status != rpc.Corroborated || d.Adjudication.Required != 2 || len(d.Support) != 2 || string(d.Value) != `{"data":"0xdead"}` || d.Revert == nil || d.Revert.Code != 3 {
							t.Fatalf("good majority lost corroborated revert: %+v", d)
						}
					} else {
						wantStatus := rpc.Forwarded
						if route == "pending" {
							wantStatus = rpc.Selected
						}
						wantSupport := 1
						if route == "forwarded" && scenario == "good-majority" {
							wantSupport = 2
						}
						if d.Status != wantStatus || len(d.Support) != wantSupport || d.Support[0].ID != "b" || string(d.Value) != string(obs[1].Response.Answer.RPCError.Raw()) {
							t.Fatalf("forwarded/local selection changed envelope or observed supporters: %+v", d)
						}
					}
				})
			}
		}
	}
}

func TestCallRevertCandidateSafetyLimits(t *testing.T) {
	keys := func(count int) string {
		var out strings.Builder
		out.WriteByte('{')
		for i := range count {
			if i != 0 {
				out.WriteByte(',')
			}
			fmt.Fprintf(&out, `"k%d":0`, i)
		}
		out.WriteByte('}')
		return out.String()
	}
	values := func(count int) string {
		return "[" + strings.Repeat("0,", count-1) + "0]"
	}
	// The candidate includes the root object, code, message, and data's root.
	// Scalar leaves at depth 32 remain legal; containers at depth 32 do not.
	for _, tc := range []struct {
		name  string
		legal string
		bad   string
		cause error
	}{
		{name: "duplicate", legal: `{"a":1,"b":2}`, bad: `{"a":1,"a":2}`, cause: jsonsafe.ErrDuplicateKey},
		{name: "escaped-duplicate", legal: `{"a":1,"b":2}`, bad: `{"a":1,"\u0061":2}`, cause: jsonsafe.ErrDuplicateKey},
		{name: "depth", legal: strings.Repeat("[", jsonsafe.MaxNestingDepth-1) + "0" + strings.Repeat("]", jsonsafe.MaxNestingDepth-1), bad: strings.Repeat("[", jsonsafe.MaxNestingDepth) + "0" + strings.Repeat("]", jsonsafe.MaxNestingDepth), cause: jsonsafe.ErrTooDeep},
		{name: "keys", legal: keys(jsonsafe.MaxObjectKeys), bad: keys(jsonsafe.MaxObjectKeys + 1), cause: jsonsafe.ErrTooManyKeys},
		{name: "values", legal: values(jsonsafe.MaxValues - 4), bad: values(jsonsafe.MaxValues - 3), cause: jsonsafe.ErrTooManyValues},
	} {
		for _, route := range []string{"direct", "saved", "forwarded", "pending"} {
			t.Run(tc.name+"/"+route, func(t *testing.T) {
				bad := rpcErrorObs("a", 3, "execution reverted", tc.bad)
				good := rpcErrorObs("b", 3, "execution reverted", `"0xdead"`)
				outcome, err := resolveCallSafety(t, route, []rpc.Observation{bad, good})
				verdict, ok := outcome.VerdictFor("a")
				if !ok || verdict.Kind != rpc.VerdictUnusable || verdict.Method.State != rpc.InterpretationRejected || !errors.Is(verdict.Method.Cause, tc.cause) || !errors.Is(verdict.Method.Cause, rpc.ErrMalformedResponse) {
					t.Fatalf("unsafe candidate participated in adjudication: %+v", verdict)
				}
				if len(outcome.Decision.Support) != 1 || outcome.Decision.Support[0] != good.Source || outcome.Decision.Adjudication.Basis != 2 {
					t.Fatalf("unsafe candidate changed support/basis: %+v", outcome.Decision)
				}
				if route == "direct" || route == "saved" {
					if !errors.Is(err, rpc.ErrInsufficientSupport) || outcome.Decision.Adjudication.Required != 2 || outcome.Decision.Adjudication.Reason != rpc.ReasonInsufficientSupport {
						t.Fatalf("unsafe data formed a quorum or became a local resource refusal: %+v, %v", outcome.Decision, err)
					}
				} else if err != nil || string(outcome.Decision.Value) != string(good.Response.Answer.RPCError.Raw()) {
					t.Fatalf("unsafe first source prevented next valid selection: %+v, %v", outcome.Decision, err)
				}

				if route == "direct" || route == "saved" {
					allBad, allBadErr := resolveCallSafety(t, route, []rpc.Observation{bad, rpcErrorObs("b", 3, "execution reverted", tc.bad)})
					if !errors.Is(allBadErr, rpc.ErrNoValidResponse) || len(allBad.Decision.Support) != 0 || allBad.Decision.Adjudication.Reason != rpc.ReasonNoCandidate {
						t.Fatalf("all malformed data did not fail as provider refusals: %+v, %v", allBad.Decision, allBadErr)
					}
					majority, majorityErr := resolveCallSafety(t, route, []rpc.Observation{bad, good, rpcErrorObs("c", 3, "execution reverted", `"0xdead"`)})
					if majorityErr != nil || majority.Decision.Status != rpc.Corroborated || len(majority.Decision.Support) != 2 || majority.Decision.Adjudication.Basis != 3 || majority.Decision.Adjudication.Required != 2 || string(majority.Decision.Value) != `{"data":"0xdead"}` {
						t.Fatalf("malformed data blocked or contaminated the good majority: %+v, %v", majority.Decision, majorityErr)
					}
				}

				legal := rpcErrorObs("a", 3, "execution reverted", tc.legal)
				plan, compileErr := CompilePlan(callSpec())
				if compileErr != nil {
					t.Fatal(compileErr)
				}
				if _, normalizeErr := plan.Normalize(legal.Response.Answer.RPCError.Raw()); normalizeErr != nil {
					t.Fatalf("exact structural boundary was refused: %v", normalizeErr)
				}
				if route == "direct" {
					outcome, err = plan.Resolver.Resolve([]rpc.Observation{legal})
				} else if route == "saved" {
					resolver := plan.Resolver.(adjudication.ProcessedCallResolver)
					outcome, err = resolver.ResolveCall(adjudication.Corroboration{Floor: 1}, []adjudication.CallObservation{resolver.ProcessCall(legal)})
				} else {
					outcome, err = resolveCallSafety(t, route, []rpc.Observation{legal})
				}
				if err != nil || len(outcome.Decision.Support) != 1 || string(outcome.Decision.Value) != string(legal.Response.Answer.RPCError.Raw()) {
					t.Fatalf("legal boundary did not retain its selected envelope: status=%v, support=%v, err=%v", outcome.Decision.Status, outcome.Decision.Support, err)
				}
			})
		}
	}
}

func TestCallPendingPreservesLegalRevertDataStates(t *testing.T) {
	for _, data := range []string{"", "null", `"0x"`, `"0XDEAD"`, `""`, `{"reason":"nope","number":1.0}`, `[true,0,"text"]`} {
		t.Run(data, func(t *testing.T) {
			item := rpcErrorObs("a", 3, "execution reverted", data)
			outcome, err := resolveCallSafety(t, "pending", []rpc.Observation{item})
			if err != nil || outcome.Decision.Status != rpc.Selected || string(outcome.Decision.Value) != string(item.Response.Answer.RPCError.Raw()) {
				t.Fatalf("pending altered legal protocol envelope: %+v, %v", outcome.Decision, err)
			}
		})
	}
}
