package read

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

type bindingSafetyRun struct {
	decision        rpc.Decision
	err             error
	members         []rpc.SourceRef
	nodes           []*rpctest.Node
	firstProcessErr error
	firstProcesses  int
	firstBinds      int
}

func bindingSafetyHeader(t *testing.T, height uint64) (json.RawMessage, string) {
	t.Helper()
	h := &types.Header{
		Number: new(big.Int).SetUint64(height), ParentHash: common.HexToHash("0x1"),
		UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash,
		Difficulty: new(big.Int), GasLimit: 100, GasUsed: 50, BaseFee: big.NewInt(10), Time: 1,
	}
	raw, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	fields := receiptRouteFields(t, raw)
	for key, value := range fields {
		if string(value) == "null" {
			delete(fields, key)
		}
	}
	raw, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return raw, h.Hash().Hex()
}

// Only the first frozen member may deliver its business response initially.
// Its real processor releases the other HTTP handlers before Bind runs; the
// coordinator's serial processor -> Bind path must finish that member before
// observing a good majority. This does not wait for all sources or disable
// early completion, and malformed input can release the barrier without Bind.
func bindingSafetyAggregate(t *testing.T, req rpc.Request, bodies []json.RawMessage, ref rpc.ReferenceEvidence) bindingSafetyRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ready := make(chan struct{})
	var release sync.Once
	var run bindingSafetyRun
	spec, lookupErr := methods.PlanFor(req.Method)
	interner, canonical := spec.Engine.(adjudication.SlotInterner)
	if lookupErr != nil || !canonical || spec.Bind == nil {
		t.Fatalf("%s lacks its registered processor/binding", req.Method)
	}
	bind := spec.Bind
	var processed json.RawMessage
	var processOK bool
	spec.Engine = observedEngine{
		ReadEngine: spec.Engine, SlotInterner: interner,
		observe: func(raw jsonsafe.Value, slot adjudication.SlotObservation) {
			processed, processOK = raw.Raw(), slot.Value != nil
			if bytes.Equal(raw.Raw(), bodies[0]) {
				run.firstProcesses++
				run.firstProcessErr = slot.Source.Answer.Interpretation.Cause
			}
			release.Do(func() { close(ready) })
		},
	}
	spec.Bind = func(ctx context.Context, req rpc.Request, ref *rpc.ReferenceEvidence, raw jsonsafe.Value, call rpc.AdmissionCaller) error {
		if !processOK || !bytes.Equal(processed, raw.Raw()) {
			t.Errorf("Bind ran before successful processing: %s", raw.Raw())
		}
		if bytes.Equal(raw.Raw(), bodies[0]) {
			run.firstBinds++
		}
		return bind(ctx, req, ref, raw, call)
	}
	plan := spec
	err := plan.ValidateExecution()
	if err != nil {
		t.Fatal(err)
	}
	headers := make(map[string]json.RawMessage, 3)
	for _, height := range []uint64{1, 2, ref.Height} {
		key := fmt.Sprintf("0x%x", height)
		if _, exists := headers[key]; !exists {
			headers[key], _ = bindingSafetyHeader(t, height)
		}
	}
	members := make([]pool.Member, len(bodies))
	nodesByURL := make(map[string]*rpctest.Node, len(bodies))
	for i := range bodies {
		node := rpctest.NewNode(0)
		t.Cleanup(node.Close)
		members[i] = pool.Member{Name: fmt.Sprintf("binding-%d", i), URL: node.URL()}
		nodesByURL[node.URL()] = node
	}
	p := fixedPoolWith(t, 0, []pool.PoolOption{pool.WithDialer(nativehttp.NewDialer())}, members...)
	for i, src := range p.VotingMembers() {
		// Install the bad body on the actual first frozen member, independent
		// of the pool's endpoint identity/order convention.
		node, body := nodesByURL[src.URL()], bodies[i]
		run.members = append(run.members, src.Ref())
		run.nodes = append(run.nodes, node)
		if i == 0 {
			node.ReturnRaw(req.Method, body)
		} else {
			node.Handle(req.Method, func(call rpctest.Call) (any, error) {
				select {
				case <-ready:
					return body, nil
				case <-call.Context.Done():
					return nil, call.Context.Err()
				}
			})
		}
		node.Handle(methods.MethodGetBlockByNumber, func(call rpctest.Call) (any, error) {
			var height string
			if len(call.Params) != 2 || json.Unmarshal(call.Params[0], &height) != nil {
				return nil, fmt.Errorf("unexpected header parameters: %s", call.Params)
			}
			raw, ok := headers[height]
			if !ok {
				return nil, fmt.Errorf("unexpected historical height: %s", height)
			}
			return raw, nil
		})
		node.Handle(methods.MethodGetBlockByHash, func(call rpctest.Call) (any, error) {
			var hash string
			if len(call.Params) != 2 || json.Unmarshal(call.Params[0], &hash) != nil || !strings.EqualFold(hash, ref.Hash) {
				return nil, fmt.Errorf("unexpected frozen header: %s", call.Params)
			}
			return headers[fmt.Sprintf("0x%x", ref.Height)], nil
		})
	}
	mode, floor := rpc.CorroborationMajority, 2
	if len(bodies) == 1 {
		mode, floor = rpc.CorroborationForwarded, 0
	}
	shared, err := adjudication.NewCorroboration(mode, floor)
	if err != nil {
		t.Fatal(err)
	}
	ref.Status = rpc.Corroborated
	if mode == rpc.CorroborationForwarded {
		ref.Status = rpc.Forwarded
	}
	ref.Adjudication = rpc.Adjudication{Basis: len(run.members), Required: shared.Required(len(run.members)), Reason: rpc.ReasonAccepted}
	ref.Participants = run.members
	ref.Support = run.members
	stage := &scriptedStage{ref: ref}
	agg := New(p, shared, WithReferenceStage(stage))
	run.decision, run.err = agg.ExecutePlan(ctx, req, plan, false, receiveLimitsForTests())
	if ctx.Err() != nil {
		t.Fatalf("binding fixture reached its fault deadline: %v", ctx.Err())
	}
	return run
}

func bindingSafetyAliases(raw json.RawMessage, aliases string, first bool) json.RawMessage {
	if first {
		return json.RawMessage("{" + aliases + "," + string(raw[1:]))
	}
	return json.RawMessage(string(raw[:len(raw)-1]) + "," + aliases + "}")
}

func bindingSafetyExtension(t *testing.T, d rpc.Decision, path, value string, names ...string) {
	t.Helper()
	if d.Extensions == nil {
		t.Fatalf("missing extension %s=%s", path, value)
	}
	for _, field := range d.Extensions.Fields {
		if field.Path != path || string(field.Value) != value {
			continue
		}
		want := make(map[string]bool, len(names))
		for _, name := range names {
			want[name] = true
		}
		if len(field.Sources) != len(want) {
			t.Fatalf("extension %s source count = %+v, want %v", path, field.Sources, names)
		}
		for _, src := range field.Sources {
			if !want[src.Name] {
				t.Fatalf("extension %s attributed to %s, want %v", path, src.Name, names)
			}
		}
		return
	}
	t.Fatalf("missing raw extension %s=%s in %+v", path, value, d.Extensions)
}

func bindingSafetyRejected(t *testing.T, run bindingSafetyRun, cause error) {
	t.Helper()
	d, bad := run.decision, run.members[0]
	if d.Adjudication.Basis != 3 || d.Adjudication.Required != 2 {
		t.Fatalf("changed frozen N/Q: %+v", d.Adjudication)
	}
	for _, src := range d.Support {
		if src.ID == bad.ID {
			t.Fatalf("rejected source contributed support: %+v", d)
		}
	}
	found := false
	for _, src := range d.Sources {
		if src.Source.ID == bad.ID {
			found = true
			if src.Answer.Interpretation.State != rpc.InterpretationRejected || !errors.Is(src.Answer.Interpretation.Cause, cause) {
				t.Fatalf("bad source lost rejection/original cause: %+v, want %v", src, cause)
			}
		}
	}
	if !found {
		t.Fatalf("bad source missing from summaries: %+v", d.Sources)
	}
	if d.Extensions != nil {
		for _, field := range d.Extensions.Fields {
			if field.Path == "/badOnly" {
				t.Fatalf("rejected source delivered unknown value: %+v", field)
			}
			for _, src := range field.Sources {
				if src.ID == bad.ID {
					t.Fatalf("rejected source contributed extension: %+v", field)
				}
			}
		}
	}
}

func bindingSafetyMajority(t *testing.T, run bindingSafetyRun, want json.RawMessage) {
	t.Helper()
	if run.err != nil || run.decision.Status != rpc.Corroborated || !bytes.Equal(run.decision.Value, want) || len(run.decision.Support) != 2 {
		t.Fatalf("correct majority not delivered: status=%v value=%s support=%+v err=%v; want %s", run.decision.Status, run.decision.Value, run.decision.Support, run.err, want)
	}
	bindingSafetyRejected(t, run, rpc.ErrAnchorMismatch)
	if run.firstProcesses != 1 || run.firstProcessErr != nil || run.firstBinds != 1 {
		t.Fatalf("mismatch did not reach Bind after successful processing: processes=%d err=%v binds=%d", run.firstProcesses, run.firstProcessErr, run.firstBinds)
	}
	bindingSafetyExtension(t, run.decision, "/goodOnly", `{"kept":[1.00e0,2]}`, run.members[1].Name, run.members[2].Name)
}

func bindingSafetyFeeRequest(t *testing.T) (rpc.Request, rpc.ReferenceEvidence, json.RawMessage) {
	t.Helper()
	_, hash := bindingSafetyHeader(t, 1)
	return rpc.Request{Method: methods.MethodFeeHistory, Params: []any{"0x1", "latest", []float64{}}},
		rpc.ReferenceEvidence{Hash: hash, Height: 1, Status: rpc.Corroborated},
		json.RawMessage(`{"oldestBlock":"0x1","baseFeePerGas":["0xa","0xb"],"gasUsedRatio":[0.5]}`)
}

func TestReferenceBindingFeeHistoryAliases(t *testing.T) {
	req, ref, clean := bindingSafetyFeeRequest(t)
	baseline := bindingSafetyAggregate(t, req, []json.RawMessage{clean}, ref)
	if baseline.err != nil || baseline.decision.Status != rpc.Forwarded {
		t.Fatalf("clean single-source fee history: %+v err=%v", baseline.decision, baseline.err)
	}
	for _, tc := range []struct {
		name, aliases string
	}{
		{"empty-base", `"BaseFeePerGas":[]`},
		{"null", `"BaseFeePerGas":null,"GasUsedRatio":null,"OldestBlock":null`},
		{"wrong-types", `"BaseFeePerGas":{"raw":[1,2]},"GasUsedRatio":"not a ratio","OldestBlock":[]`},
		{"different", `"BaseFeePerGas":["0xf","0xf"],"GasUsedRatio":[0.75],"OldestBlock":"0x2"`},
	} {
		for _, first := range []bool{false, true} {
			position := "after"
			if first {
				position = "before"
			}
			t.Run(tc.name+"/"+position, func(t *testing.T) {
				raw := bindingSafetyAliases(clean, tc.aliases, first)
				run := bindingSafetyAggregate(t, req, []json.RawMessage{raw}, ref)
				if run.err != nil || run.decision.Status != rpc.Forwarded || !bytes.Equal(run.decision.Value, baseline.decision.Value) {
					t.Fatalf("unknown aliases altered single-source Core/status: %+v err=%v", run.decision, run.err)
				}
				var aliases map[string]json.RawMessage
				if run.decision.Adjudication.Basis != 1 || run.decision.Adjudication.Required != 1 || len(run.decision.Support) != 1 {
					t.Fatalf("single-source answer upgraded its guarantee: %+v", run.decision)
				}
				if err := json.Unmarshal([]byte("{"+tc.aliases+"}"), &aliases); err != nil {
					t.Fatal(err)
				}
				for name, value := range aliases {
					bindingSafetyExtension(t, run.decision, "/"+name, string(value), run.members[0].Name)
				}
			})
		}
	}
	t.Run("escaped-official-key", func(t *testing.T) {
		raw := json.RawMessage(strings.Replace(string(clean), `"baseFeePerGas"`, `"base\u0046eePerGas"`, 1))
		raw = bindingSafetyAliases(raw, `"BaseFeePerGas":[]`, false)
		run := bindingSafetyAggregate(t, req, []json.RawMessage{raw}, ref)
		if run.err != nil || run.decision.Status != rpc.Forwarded || !bytes.Equal(run.decision.Value, baseline.decision.Value) {
			t.Fatalf("escaped official member lost exact identity: %+v err=%v", run.decision, run.err)
		}
		bindingSafetyExtension(t, run.decision, "/BaseFeePerGas", `[]`, run.members[0].Name)
	})
}

func TestReferenceBindingFeeHistoryRejectsForgedAliases(t *testing.T) {
	req, ref, clean := bindingSafetyFeeRequest(t)
	baseline := bindingSafetyAggregate(t, req, []json.RawMessage{clean}, ref)
	if baseline.err != nil {
		t.Fatal(baseline.err)
	}
	good := bindingSafetyAliases(clean, `"goodOnly":{"kept":[1.00e0,2]},"BaseFeePerGas":null`, false)
	for _, tc := range []struct {
		name, field, wrong, alias string
	}{
		{"base-fee", "baseFeePerGas", `["0xf","0xb"]`, `"BaseFeePerGas":["0xa","0xb"]`},
		{"gas-ratio", "gasUsedRatio", `[0.75]`, `"GasUsedRatio":[0.5]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := receiptRouteReplace(t, clean, tc.field, tc.wrong)
			bad = bindingSafetyAliases(bad, tc.alias+`,"badOnly":{"forged":true}`, false)
			run := bindingSafetyAggregate(t, req, []json.RawMessage{bad, good, good}, ref)
			bindingSafetyMajority(t, run, baseline.decision.Value)
			bindingSafetyExtension(t, run.decision, "/BaseFeePerGas", `null`, run.members[1].Name, run.members[2].Name)
		})
	}
	bad := receiptRouteReplace(t, clean, "baseFeePerGas", `["0xf","0xb"]`)
	bad = bindingSafetyAliases(bad, `"BaseFeePerGas":["0xa","0xb"],"badOnly":true`, false)
	for _, tc := range []struct {
		name string
		last json.RawMessage
	}{
		{"all-bad", bad},
		{"insufficient-good", good},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := bindingSafetyAggregate(t, req, []json.RawMessage{bad, bad, tc.last}, ref)
			if run.err == nil || run.decision.Status != rpc.Unknown || run.decision.Extensions != nil {
				t.Fatalf("failed binding delivered a successful Core/extensions: %+v err=%v", run.decision, run.err)
			}
			if tc.name == "insufficient-good" && !errors.Is(run.err, rpc.ErrInsufficientSupport) {
				t.Fatalf("insufficient good sources lost support failure: %v", run.err)
			}
			if tc.name == "all-bad" && len(run.decision.Value) != 0 {
				t.Fatalf("all rejected sources fabricated a candidate: %s", run.decision.Value)
			}
			bindingSafetyRejected(t, run, rpc.ErrAnchorMismatch)
		})
	}
}

func TestReferenceBindingFeeHistoryMalformedBeforeBind(t *testing.T) {
	req, ref, clean := bindingSafetyFeeRequest(t)
	for _, tc := range []struct {
		name, field, value string
	}{
		{"empty-base", "baseFeePerGas", `[]`},
		{"null-base", "baseFeePerGas", `null`},
		{"wrong-base-type", "baseFeePerGas", `{"invalid":true}`},
		{"short-base", "baseFeePerGas", `["0xa"]`},
		{"empty-ratios", "gasUsedRatio", `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := receiptRouteReplace(t, clean, tc.field, tc.value)
			bad = bindingSafetyAliases(bad, `"BaseFeePerGas":["0xa","0xb"],"GasUsedRatio":[0.5],"badOnly":true`, false)
			single := bindingSafetyAggregate(t, req, []json.RawMessage{bad}, ref)
			if !errors.Is(single.err, rpc.ErrNoValidResponse) || single.decision.Status != rpc.Unknown || len(single.decision.Value) != 0 || len(single.decision.Support) != 0 || single.decision.Extensions != nil {
				t.Fatalf("single malformed source did not resolve to no valid response: %+v err=%v", single.decision, single.err)
			}
			if len(single.decision.Sources) != 1 || single.decision.Sources[0].Answer.Interpretation.State != rpc.InterpretationRejected || !errors.Is(single.decision.Sources[0].Answer.Interpretation.Cause, rpc.ErrMalformedResponse) || len(single.decision.SourceFaults) != 1 || !errors.Is(single.decision.SourceFaults[0].Err, rpc.ErrMalformedResponse) || len(single.decision.CollectionFaults) != 0 {
				t.Fatalf("single malformed source lost its source attribution: %+v", single.decision)
			}
			if single.firstProcesses != 1 || !errors.Is(single.firstProcessErr, rpc.ErrMalformedResponse) || single.firstBinds != 0 {
				t.Fatalf("single malformed source reached Bind: processes=%d err=%v binds=%d", single.firstProcesses, single.firstProcessErr, single.firstBinds)
			}
			run := bindingSafetyAggregate(t, req, []json.RawMessage{bad, clean, clean}, ref)
			if run.err != nil || run.decision.Status != rpc.Corroborated || !bytes.Equal(run.decision.Value, clean) {
				t.Fatalf("malformed minority displaced valid fee history: %+v err=%v", run.decision, run.err)
			}
			bindingSafetyRejected(t, run, rpc.ErrMalformedResponse)
			if run.firstProcesses != 1 || !errors.Is(run.firstProcessErr, rpc.ErrMalformedResponse) || run.firstBinds != 0 {
				t.Fatalf("malformed official arrays reached Bind: processes=%d err=%v binds=%d", run.firstProcesses, run.firstProcessErr, run.firstBinds)
			}
			for _, node := range []*rpctest.Node{single.nodes[0], run.nodes[0]} {
				for _, call := range node.Calls() {
					if call.Method == methods.MethodGetBlockByHash || call.Method == methods.MethodGetBlockByNumber {
						t.Fatalf("processor-rejected source started reference I/O: %s", call.Method)
					}
				}
			}
		})
	}
}

func TestReferenceBindingInclusionAliases(t *testing.T) {
	_, inclusionHash := bindingSafetyHeader(t, 1)
	_, tipHash := bindingSafetyHeader(t, 3)
	ref := rpc.ReferenceEvidence{Hash: tipHash, Height: 3, Status: rpc.Corroborated}
	for _, method := range []string{methods.MethodGetTransactionByHash, methods.MethodGetTransactionReceipt} {
		t.Run(method, func(t *testing.T) {
			var clean json.RawMessage
			var hash string
			if method == methods.MethodGetTransactionByHash {
				clean, hash, _, _ = minedTransactionVector(t)
			} else {
				clean = receiptRouteFixture(t)
				hash = receiptRouteHash(t, clean)
				clean = receiptRouteReplace(t, clean, "logs", `[]`)
				clean = receiptRouteReplace(t, clean, "logsBloom", `"0x`+strings.Repeat("0", 512)+`"`)
			}
			clean = receiptRouteReplace(t, clean, "blockHash", fmt.Sprintf("%q", inclusionHash))
			clean = receiptRouteReplace(t, clean, "blockNumber", `"0x1"`)
			req := rpc.Request{Method: method, Params: []any{hash}}
			baseline := bindingSafetyAggregate(t, req, []json.RawMessage{clean}, ref)
			if baseline.err != nil || baseline.decision.Status != rpc.Forwarded {
				t.Fatalf("clean inclusion: %+v err=%v", baseline.decision, baseline.err)
			}
			for _, tc := range []struct {
				name, officialField, officialValue, badAlias, goodAlias string
			}{
				{"hash-null", "blockHash", fmt.Sprintf("%q", common.HexToHash("0xdead").Hex()), `"BlockHash":null`, `"BlockHash":null,"BlockNumber":null`},
				{"hash-correct-alias", "blockHash", fmt.Sprintf("%q", common.HexToHash("0xdead").Hex()), fmt.Sprintf(`"BlockHash":%q,"BlockNumber":"0x1"`, inclusionHash), `"BlockHash":{"raw":[1,2]},"BlockNumber":[]`},
				{"height-correct-alias", "blockNumber", `"0x2"`, fmt.Sprintf(`"BlockHash":%q,"BlockNumber":"0x1"`, inclusionHash), fmt.Sprintf(`"BlockHash":%q,"BlockNumber":"0x2"`, tipHash)},
			} {
				t.Run(tc.name, func(t *testing.T) {
					bad := receiptRouteReplace(t, clean, tc.officialField, tc.officialValue)
					bad = bindingSafetyAliases(bad, tc.badAlias+`,"badOnly":{"forged":true}`, false)
					good := bindingSafetyAliases(clean, tc.goodAlias+`,"goodOnly":{"kept":[1.00e0,2]}`, false)
					run := bindingSafetyAggregate(t, req, []json.RawMessage{bad, good, good}, ref)
					bindingSafetyMajority(t, run, baseline.decision.Value)
					fields := receiptRouteFields(t, run.decision.Value)
					if string(fields["blockHash"]) != fmt.Sprintf("%q", inclusionHash) || string(fields["blockNumber"]) != `"0x1"` {
						t.Fatalf("selected extension identity instead of official inclusion: %s", run.decision.Value)
					}
					var aliases map[string]json.RawMessage
					if err := json.Unmarshal([]byte("{"+tc.goodAlias+"}"), &aliases); err != nil {
						t.Fatal(err)
					}
					for name, value := range aliases {
						bindingSafetyExtension(t, run.decision, "/"+name, string(value), run.members[1].Name, run.members[2].Name)
					}
					calls := run.nodes[0].Calls()
					height := `"0x1"`
					if tc.officialField == "blockNumber" {
						height = `"0x2"`
					}
					if len(calls) != 2 || calls[1].Method != methods.MethodGetBlockByNumber || string(calls[1].Params[0]) != height {
						t.Fatalf("bad inclusion skipped its official historical height: %+v", calls)
					}
				})
			}
			t.Run("all-bad-null-alias", func(t *testing.T) {
				bad := receiptRouteReplace(t, clean, "blockHash", fmt.Sprintf("%q", common.HexToHash("0xdead").Hex()))
				bad = bindingSafetyAliases(bad, `"BlockHash":null,"badOnly":true`, false)
				run := bindingSafetyAggregate(t, req, []json.RawMessage{bad, bad, bad}, ref)
				if run.err == nil || run.decision.Status != rpc.Unknown || len(run.decision.Value) != 0 || run.decision.Extensions != nil {
					t.Fatalf("forged inclusion became corroborated: %+v err=%v", run.decision, run.err)
				}
				bindingSafetyRejected(t, run, rpc.ErrAnchorMismatch)
			})
		})
	}
}
