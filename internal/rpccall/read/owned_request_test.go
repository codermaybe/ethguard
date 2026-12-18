package read

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

type namedRequestTag string

type ownedReferenceObject struct {
	BlockNumber string `json:"blockNumber"`
}

type changingOwnedReference struct {
	raw   string
	calls int
	gate  *readProcessingGate
	held  bool
}

func (v *changingOwnedReference) MarshalJSON() ([]byte, error) {
	v.calls++
	v.held = v.held || len(v.gate.permits) != 0
	if v.calls > 1 {
		return []byte(`"pending"`), nil
	}
	return []byte(v.raw), nil
}

func ownedRequestFleet(t *testing.T, plan adjudication.ReadPlan, gate *readProcessingGate, body string) (*Aggregator, []*rpctest.Node, *limitsReferenceStage) {
	t.Helper()
	nodes := make([]*rpctest.Node, 2)
	members := make([]pool.Member, len(nodes))
	for i := range nodes {
		nodes[i] = rpctest.NewNode(1)
		t.Cleanup(nodes[i].Close)
		nodes[i].ReturnRaw(plan.Method, json.RawMessage(body))
		members[i] = pool.Member{Name: string(rune('a' + i)), URL: nodes[i].URL(), Dialer: nativehttp.NewDialer()}
	}
	p := fixedPoolWith(t, 1, nil, members...)
	stage := &limitsReferenceStage{scriptedStage: scriptedStage{ref: rpc.ReferenceEvidence{Hash: "0x" + strings.Repeat("ab", 32), Height: 16, Status: rpc.Corroborated}}}
	a := New(p, mustMajorityRule(t), WithReferenceStage(stage), WithDecodeGate(gate))
	return a, nodes, stage
}

func TestOwnedRequestReferenceRepresentations(t *testing.T) {
	for _, bounded := range []bool{false, true} {
		for _, tag := range []string{"safe", "latest"} {
			for _, form := range []string{"string", "raw", "named-string", "typed-map", "struct", "custom-string", "custom-object"} {
				t.Run(tag+"/"+form+map[bool]string{false: "/ordinary", true: "/bounded"}[bounded], func(t *testing.T) {
					gate := newReadProcessingGate()
					custom := &changingOwnedReference{raw: `"` + tag + `"`, gate: gate}
					var reference any = tag
					switch form {
					case "raw":
						reference = json.RawMessage(`"` + tag + `"`)
					case "named-string":
						reference = namedRequestTag(tag)
					case "typed-map":
						reference = map[string]string{"blockNumber": tag}
					case "struct":
						reference = ownedReferenceObject{BlockNumber: tag}
					case "custom-string":
						reference = custom
					case "custom-object":
						custom.raw = `{"blockNumber":"` + tag + `"}`
						reference = custom
					}
					spec := probeSpec()
					spec.Workload = adjudication.WorkloadDynamic
					plan := spec
					err := plan.ValidateExecution()
					if err != nil {
						t.Fatal(err)
					}
					var hookReference any
					plan.ValidateRequest = func(_ context.Context, view adjudication.RequestView) error {
						req := view.Request()
						_ = req
						hookReference = req.Params[1]
						if req.Params[0].(map[string]any)["n"] != json.Number("9007199254740993") {
							t.Fatalf("hook lost exact numeric semantics: %#v", req.Params[0])
						}
						return nil
					}
					a, nodes, stage := ownedRequestFleet(t, plan, gate, `"0x64"`)
					req := rpc.Request{Method: plan.Method, Params: []any{json.RawMessage(`{"n":9007199254740993}`), reference}}
					limits := receiveLimitsForTests()
					if bounded {
						limits = declaredReadLimits()
					}
					d, err := a.ExecutePlan(t.Context(), req, plan, bounded, limits)
					if err != nil || d.Status != rpc.Corroborated || len(stage.rounds) != 1 || stage.rounds[0].Kind != rpc.ReferenceKindForTag(tag) {
						t.Fatalf("reference semantics: decision=%+v err=%v rounds=%+v", d, err, stage.rounds)
					}
					if (form == "custom-string" || form == "custom-object") && (custom.calls != 1 || custom.held) {
						t.Fatalf("callback calls=%d held processing permit=%v", custom.calls, custom.held)
					}
					if form == "typed-map" || form == "struct" || form == "custom-object" {
						if !reflect.DeepEqual(hookReference, map[string]any{"blockNumber": tag}) {
							t.Fatalf("hook reference=%#v", hookReference)
						}
					} else if hookReference != tag {
						t.Fatalf("hook reference=%#v", hookReference)
					}
					assertOwnedWire(t, d, nodes)
					if got := preparedParams(t, d.Prepared)[1]; !reflect.DeepEqual(got, map[string]any{"blockHash": stage.ref.Hash}) {
						t.Fatalf("reference and prepared disagree: %#v", got)
					}
				})
			}
		}
	}
}

func assertOwnedWire(t *testing.T, d rpc.Decision, nodes []*rpctest.Node) {
	t.Helper()
	var recorded []json.RawMessage
	if d.Prepared == nil {
		t.Fatal("missing prepared request")
	}
	if err := json.Unmarshal(d.Prepared.Params, &recorded); err != nil {
		t.Fatal(err)
	}
	for _, node := range nodes {
		business := 0
		for _, call := range node.Calls() {
			if call.Method != d.Prepared.Method {
				continue
			}
			business++
			if !reflect.DeepEqual(call.Params, recorded) {
				t.Fatalf("wire/prepared mismatch: %s / %s", call.Params, d.Prepared.Params)
			}
		}
		if business != 1 {
			t.Fatalf("business calls=%d", business)
		}
	}
}

func TestOwnedRequestDefaultsAndPending(t *testing.T) {
	var typedNull *string
	hash := "0x" + strings.Repeat("cd", 32)
	for _, bounded := range []bool{false, true} {
		for _, method := range []string{methods.MethodCreateAccessList, methods.MethodEstimateGas, methods.MethodSimulateV1} {
			for _, form := range []string{"omitted", "nil", "typed-null", "json-null", "pending", "raw-pending", "height", "hash", "canonical-hash"} {
				t.Run(method+"/"+form+map[bool]string{false: "/ordinary", true: "/bounded"}[bounded], func(t *testing.T) {
					if method == methods.MethodSimulateV1 && form == "canonical-hash" {
						return // The official simulate reference schema has no EIP-1898 object branch.
					}
					plan := planFor(t, method)
					body := `"0x5208"`
					var payload any = map[string]any{}
					if method == methods.MethodCreateAccessList {
						body = `{"accessList":[],"gasUsed":"0x5208"}`
					} else if method == methods.MethodSimulateV1 {
						body = `[]`
						payload = map[string]any{"blockStateCalls": []any{}}
					}
					params := []any{payload}
					var reference any
					switch form {
					case "typed-null":
						reference = typedNull
					case "json-null":
						reference = json.RawMessage(`null`)
					case "pending":
						reference = "pending"
					case "raw-pending":
						reference = json.RawMessage(`"pending"`)
					case "height":
						reference = "0x10"
					case "hash":
						reference = hash
					case "canonical-hash":
						reference = map[string]any{"blockHash": hash, "requireCanonical": true}
					}
					if form != "omitted" {
						params = append(params, reference)
					}
					a, nodes, stage := ownedRequestFleet(t, plan, newReadProcessingGate(), body)
					limits := receiveLimitsForTests()
					if bounded {
						limits = declaredReadLimits()
					}
					d, err := a.ExecutePlan(t.Context(), rpc.Request{Method: method, Params: params}, plan, bounded, limits)
					pending := form == "pending" || form == "raw-pending"
					wantReference := !pending && form != "hash" && form != "canonical-hash"
					if err != nil || d.Prepared == nil || (len(stage.rounds) == 1) != wantReference {
						t.Fatalf("default/pending decision=%+v err=%v rounds=%+v", d, err, stage.rounds)
					}
					if wantReference && stage.rounds[0].Kind != map[bool]rpc.ReferenceKind{false: rpc.ReferenceLatest, true: rpc.ReferenceHeight}[form == "height"] {
						t.Fatalf("reference=%+v", stage.rounds[0])
					}
					if pending {
						if d.Status != rpc.Selected || preparedParams(t, d.Prepared)[1] != "pending" {
							t.Fatalf("pending no longer local: %+v", d)
						}
					} else {
						assertOwnedWire(t, d, nodes)
					}
					if form == "canonical-hash" && !reflect.DeepEqual(preparedParams(t, d.Prepared)[1], reference) {
						t.Fatalf("explicit canonical hash changed: %s", d.Prepared.Params)
					}
				})
			}
		}
	}
}

func TestOwnedRequestChecksDefaultAndRewrittenReferenceBudgets(t *testing.T) {
	spec := probeSpec()
	spec.Reference.DefaultTag = "latest"
	plan := spec
	err := plan.ValidateExecution()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		bytes      int64
		items      uint64
		wantRounds int
	}{
		{"default bytes", 12, 32, 0},
		{"default items", 128, 1, 0},
		{"pin bytes", 32, 32, 1},
		{"pin items", 128, 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, nodes, stage := ownedRequestFleet(t, plan, newReadProcessingGate(), `"0x1"`)
			limits := declaredReadLimits()
			limits.Request.MaxBytes, limits.Request.MaxItems = tc.bytes, tc.items
			d, err := a.ExecutePlan(t.Context(), rpc.Request{Method: plan.Method, Params: []any{"x"}}, plan, true, limits)
			if !errors.Is(err, rpc.ErrMemoryBudget) || d.Prepared != nil || len(stage.rounds) != tc.wantRounds {
				t.Fatalf("request exceeded its budget: decision=%+v err=%v rounds=%+v", d, err, stage.rounds)
			}
			for _, node := range nodes {
				if len(node.Calls()) != 0 {
					t.Fatalf("over-budget request contacted source: %+v", node.Calls())
				}
			}
		})
	}
}

func TestOwnedRequestRejectsUnsafeWholeDocumentBeforeSources(t *testing.T) {
	for _, bounded := range []bool{false, true} {
		for _, tc := range []struct {
			name string
			raw  string
			ref  any
		}{
			{"escaped-duplicate", `{"vendor":{"key":1,"k\u0065y":2}}`, "safe"},
			{"decoded-invalid-utf8-duplicate", "{\"vendor\":{\"\xff\":1,\"\\ufffd\":2}}", "safe"},
			{"invalid-whitespace", "\v{}", "safe"},
			{"trailing-data", `{} true`, "safe"},
			{"deep-unknown", `{"vendor":` + strings.Repeat("[", jsonsafe.MaxNestingDepth) + `0` + strings.Repeat("]", jsonsafe.MaxNestingDepth) + `}`, "safe"},
			{"invalid-eip1898", `{}`, map[string]string{"blockNumber": "safe", "blockHash": "0x" + strings.Repeat("ab", 32)}},
			{"duplicate-eip1898", `{}`, json.RawMessage(`{"blockNumber":"safe","block\u004eumber":"pending"}`)},
		} {
			t.Run(tc.name+map[bool]string{false: "/ordinary", true: "/bounded"}[bounded], func(t *testing.T) {
				spec := probeSpec()
				spec.Workload = adjudication.WorkloadDynamic
				plan := spec
				err := plan.ValidateExecution()
				if err != nil {
					t.Fatal(err)
				}
				a, nodes, stage := ownedRequestFleet(t, plan, newReadProcessingGate(), `"0x1"`)
				limits := receiveLimitsForTests()
				if bounded {
					limits = declaredReadLimits()
				}
				d, err := a.ExecutePlan(t.Context(), rpc.Request{Method: plan.Method, Params: []any{json.RawMessage(tc.raw), tc.ref}}, plan, bounded, limits)
				if (!errors.Is(err, rpc.ErrInvalidRequest) && !errors.Is(err, rpc.ErrMemoryBudget)) || d.Prepared != nil || len(stage.rounds) != 0 {
					t.Fatalf("unsafe input escaped: decision=%+v err=%v rounds=%+v", d, err, stage.rounds)
				}
				for _, node := range nodes {
					if len(node.Calls()) != 0 {
						t.Fatalf("unsafe input contacted source: %+v", node.Calls())
					}
				}
			})
		}
	}
}

func TestOwnedPendingRefusalUsesWireSemantics(t *testing.T) {
	for _, bounded := range []bool{false, true} {
		for _, form := range []string{"raw", "named-string", "typed-map", "struct", "custom"} {
			t.Run(form+map[bool]string{false: "/ordinary", true: "/bounded"}[bounded], func(t *testing.T) {
				gate := newReadProcessingGate()
				custom := &changingOwnedReference{raw: `"pending"`, gate: gate}
				var reference any
				switch form {
				case "raw":
					reference = json.RawMessage(`"pending"`)
				case "named-string":
					reference = namedRequestTag("pending")
				case "typed-map":
					reference = map[string]string{"blockNumber": "pending"}
				case "struct":
					reference = ownedReferenceObject{BlockNumber: "pending"}
				default:
					reference = custom
				}
				plan := planFor(t, methods.MethodGetBlockReceipts)
				a, nodes, stage := ownedRequestFleet(t, plan, gate, `[]`)
				limits := receiveLimitsForTests()
				if bounded {
					limits = declaredReadLimits()
				}
				d, err := a.ExecutePlan(t.Context(), rpc.Request{Method: plan.Method, Params: []any{reference}}, plan, bounded, limits)
				if !errors.Is(err, rpc.ErrInvalidRequest) || d.Prepared != nil || len(stage.rounds) != 0 {
					t.Fatalf("pending bypass: decision=%+v err=%v rounds=%+v", d, err, stage.rounds)
				}
				if form == "custom" && (custom.calls != 1 || custom.held) {
					t.Fatalf("pending callback calls=%d held=%v", custom.calls, custom.held)
				}
				for _, node := range nodes {
					if len(node.Calls()) != 0 {
						t.Fatalf("pending contacted source: %+v", node.Calls())
					}
				}
			})
		}
	}
}

func TestOwnedRequestBudgetAndGatePrecedeCallbacks(t *testing.T) {
	for _, mode := range []string{"budget", "ordinary-canceled", "bounded-canceled"} {
		t.Run(mode, func(t *testing.T) {
			spec := probeSpec()
			spec.Workload = adjudication.WorkloadDynamic
			plan := spec
			err := plan.ValidateExecution()
			if err != nil {
				t.Fatal(err)
			}
			gate := newReadProcessingGate()
			custom := &changingOwnedReference{raw: `"safe"`, gate: gate}
			a, nodes, stage := ownedRequestFleet(t, plan, gate, `"0x1"`)
			params := []any{map[string]any{}, custom}
			ctx := t.Context()
			want := rpc.ErrMemoryBudget
			if mode == "budget" {
				params[0] = strings.Repeat("x", 8192)
			} else {
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = canceled
				want = context.Canceled
			}
			var d rpc.Decision
			if mode == "ordinary-canceled" {
				d, err = a.ExecutePlan(ctx, rpc.Request{Method: plan.Method, Params: params}, plan, false, receiveLimitsForTests())
			} else {
				d, err = a.ExecutePlan(ctx, rpc.Request{Method: plan.Method, Params: params}, plan, true, declaredReadLimits())
			}
			if !errors.Is(err, want) || custom.calls != 0 || d.Prepared != nil || len(stage.rounds) != 0 {
				t.Fatalf("callback before admission: decision=%+v err=%v calls=%d rounds=%+v", d, err, custom.calls, stage.rounds)
			}
			for _, node := range nodes {
				if len(node.Calls()) != 0 {
					t.Fatalf("rejected request contacted source: %+v", node.Calls())
				}
			}
		})
	}
}

func TestOwnedRequestKeepsJSONUTF8ReplacementSemantics(t *testing.T) {
	for _, bounded := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "bounded"}[bounded], func(t *testing.T) {
			spec := probeSpec()
			spec.Workload = adjudication.WorkloadDynamic
			plan := spec
			err := plan.ValidateExecution()
			if err != nil {
				t.Fatal(err)
			}
			plan.ValidateRequest = func(_ context.Context, view adjudication.RequestView) error {
				req := view.Request()
				_ = req
				if got := req.Params[0].(map[string]any)["vendor"]; got != "\ufffd" {
					t.Fatalf("UTF-8 replacement semantics changed: %#v", got)
				}
				return nil
			}
			a, nodes, _ := ownedRequestFleet(t, plan, newReadProcessingGate(), `"0x1"`)
			limits := receiveLimitsForTests()
			if bounded {
				limits = declaredReadLimits()
			}
			d, err := a.ExecutePlan(t.Context(), rpc.Request{Method: plan.Method, Params: []any{json.RawMessage("{\"vendor\":\"\xff\"}"), "latest"}}, plan, bounded, limits)
			if err != nil || d.Status != rpc.Corroborated {
				t.Fatalf("JSON-compatible UTF-8 was rejected: decision=%+v err=%v", d, err)
			}
			assertOwnedWire(t, d, nodes)
		})
	}
}

func TestOwnedFeeHistoryFactsUseSnapshotBeforeReference(t *testing.T) {
	type namedCount uint64
	for _, form := range []string{"raw", "named-string", "named-number", "custom"} {
		t.Run(form, func(t *testing.T) {
			plan := planFor(t, methods.MethodFeeHistory)
			gate := newReadProcessingGate()
			custom := &changingOwnedReference{raw: `"0x2"`, gate: gate}
			var count any
			switch form {
			case "raw":
				count = json.RawMessage(`"0x2"`)
			case "named-string":
				count = namedRequestTag("0x2")
			case "named-number":
				count = namedCount(2)
			default:
				count = custom
			}
			a, nodes, stage := ownedRequestFleet(t, plan, gate, `{}`)
			snap := mustMajorityRule(t)
			state := &invocationState{ctx: t.Context(), plan: &plan, limits: declaredReadLimits(), basis: testInvocation(snap, a.pool.VotingMembers())}
			req := rpc.Request{Method: plan.Method, Params: []any{count, json.RawMessage(`"latest"`), []any{}}}
			if exit := a.planPreparePhase(state, time.Now(), req); exit != nil {
				t.Fatalf("equivalent fee count rejected: %v", exit.err)
			}
			if len(stage.rounds) != 1 || stage.rounds[0].Kind != rpc.ReferenceLatest || state.admissionRequest.Params[1] != "0x10" {
				t.Fatalf("fee reference drift: rounds=%+v prepared=%s", stage.rounds, state.preparedJSON)
			}
			facts, err := plan.RequestFacts(state.admissionRequest)
			if err != nil || facts.Dependencies != 2 || facts.Items != 4 {
				t.Fatalf("post-freeze facts=%+v err=%v", facts, err)
			}
			if form == "custom" && (custom.calls != 1 || custom.held) {
				t.Fatalf("count callback calls=%d held=%v", custom.calls, custom.held)
			}
			for _, node := range nodes {
				if len(node.Calls()) != 0 {
					t.Fatalf("preparation performed business I/O: %+v", node.Calls())
				}
			}
		})
	}
	for _, limit := range []string{"dependencies", "items"} {
		t.Run("bounded/"+limit, func(t *testing.T) {
			plan := planFor(t, methods.MethodFeeHistory)
			a, nodes, stage := ownedRequestFleet(t, plan, newReadProcessingGate(), `{}`)
			limits := declaredReadLimits()
			if limit == "dependencies" {
				limits.Request.MaxDependencies = 0
			} else {
				limits.Request.MaxItems = 16
			}
			count := json.RawMessage(`"0x2"`)
			if limit == "items" {
				count = json.RawMessage(`"0x10"`)
			}
			d, err := a.ExecutePlan(t.Context(), rpc.Request{Method: plan.Method, Params: []any{count, "latest", []any{}}}, plan, true, limits)
			if !errors.Is(err, rpc.ErrMemoryBudget) || d.Prepared != nil || len(stage.rounds) != 0 {
				t.Fatalf("fee facts escaped pre-reference gate: decision=%+v err=%v rounds=%+v", d, err, stage.rounds)
			}
			for _, node := range nodes {
				if len(node.Calls()) != 0 {
					t.Fatalf("over-budget fee request contacted source: %+v", node.Calls())
				}
			}
		})
	}
}
