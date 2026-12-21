package read

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"

	objectreceipt "github.com/codermaybe/ethguard/internal/ethobject/receipt"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/sources/transport"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

const blockReceiptsRouteMethod = methods.MethodGetBlockReceipts

func blockReceiptsRouteArray(tb testing.TB, rows ...json.RawMessage) json.RawMessage {
	tb.Helper()
	if rows == nil {
		return json.RawMessage(`[]`)
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		tb.Fatal(err)
	}
	return raw
}

func blockReceiptsRouteRequest(tb testing.TB, receipt json.RawMessage) rpc.Request {
	tb.Helper()
	var fields struct {
		BlockHash string `json:"blockHash"`
	}
	if err := json.Unmarshal(receipt, &fields); err != nil || fields.BlockHash == "" {
		tb.Fatalf("fixture block hash: %v", err)
	}
	return rpc.Request{Method: blockReceiptsRouteMethod, Params: []any{fields.BlockHash}}
}

func blockReceiptsRoutePlan(tb testing.TB) adjudication.ReadPlan {
	tb.Helper()
	spec, lookupErr := methods.PlanFor(blockReceiptsRouteMethod)
	if lookupErr != nil {
		tb.Fatal("block receipts spec missing")
	}
	plan := spec
	err := plan.ValidateExecution()
	if err != nil {
		tb.Fatal(err)
	}

	return plan
}

func blockReceiptsRouteNodes(tb testing.TB, bodies []json.RawMessage) ([]pool.Member, []*rpctest.Node) {
	tb.Helper()
	members := make([]pool.Member, len(bodies))
	nodes := make([]*rpctest.Node, len(bodies))
	for i, body := range bodies {
		nodes[i] = rpctest.NewNode(0)
		nodes[i].ReturnRaw(blockReceiptsRouteMethod, body)
		tb.Cleanup(nodes[i].Close)
		members[i] = pool.Member{Name: fmt.Sprintf("block-receipts-%d", i), URL: nodes[i].URL()}
	}
	return members, nodes
}

func assertBlockReceiptsRouteRequests(t *testing.T, nodes []*rpctest.Node, req rpc.Request, perNode int) {
	t.Helper()
	want, err := json.Marshal(req.Params)
	if err != nil {
		t.Fatal(err)
	}
	for i, node := range nodes {
		calls := node.Calls()
		if len(calls) != perNode {
			t.Fatalf("source %d requests = %d, want %d", i, len(calls), perNode)
		}
		for _, call := range calls {
			params, err := json.Marshal(call.Params)
			if err != nil || call.Method != req.Method || !bytes.Equal(params, want) {
				t.Fatalf("source %d request = %s %s, want %s %s: %v", i, call.Method, params, req.Method, want, err)
			}
		}
	}
}

type blockReceiptsRouteRun struct {
	receiptRouteRun
}

func blockReceiptsRouteAggregate(t *testing.T, plan adjudication.ReadPlan, members []pool.Member, req rpc.Request, options ...Option) blockReceiptsRouteRun {
	t.Helper()
	p := collectedResponsePool(t, 0, req.Method, members, nil)
	shared, err := adjudication.NewCorroboration(rpc.CorroborationMajority, 2)
	if err != nil {
		t.Fatal(err)
	}
	recorder := &captureRecorder{}
	fixture := receiptRouteFixture(t)
	var fields struct {
		BlockHash   string `json:"blockHash"`
		BlockNumber string `json:"blockNumber"`
	}
	if err := json.Unmarshal(fixture, &fields); err != nil {
		t.Fatal(err)
	}
	height, err := strconv.ParseUint(strings.TrimPrefix(fields.BlockNumber, "0x"), 16, 64)
	if err != nil {
		t.Fatal(err)
	}
	stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: fields.BlockHash, Height: height, Status: rpc.Corroborated}}
	opts := []Option{WithReferenceStage(stage), WithRecorder(recorder)}
	agg := New(p, shared, append(opts, options...)...)
	sourceCapture := sourcecapture.New(sourcecapture.Config{BudgetBytes: 1 << 20})
	decision, err := agg.ExecutePlan(sourcecapture.WithCapture(context.Background(), sourceCapture), req, plan, false, receiveLimitsForTests())
	if event := oneEvent(t, recorder); event.Faults != len(decision.Faults) {
		t.Fatalf("event faults = %d, decision faults = %d", event.Faults, len(decision.Faults))
	}
	run := blockReceiptsRouteRun{receiptRouteRun: receiptRouteRun{decision: decision, err: err, raw: sourceCapture.Snapshot().Raw, health: map[string]receiptRouteHealth{}}}
	for _, src := range p.VotingMembers() {
		h := src.Health()
		lastError := ""
		if h.LastError != nil {
			lastError = h.LastError.Error()
		}
		run.health[src.ID()] = receiptRouteHealth{Successes: h.Successes, Failures: h.Failures, ConsecutiveFailures: h.ConsecutiveFailures, LastError: lastError}
	}
	return run
}

func blockReceiptsRouteExecute(t *testing.T, bodies []json.RawMessage, req rpc.Request, options ...Option) blockReceiptsRouteRun {
	t.Helper()
	members, nodes := blockReceiptsRouteNodes(t, bodies)
	run := blockReceiptsRouteAggregate(t, blockReceiptsRoutePlan(t), members, req, options...)
	if run.decision.Prepared != nil {
		var params []any
		if err := json.Unmarshal(run.decision.Prepared.Params, &params); err != nil {
			t.Fatal(err)
		}
		req.Params = params
	}
	assertBlockReceiptsRouteRequests(t, nodes, req, 1)
	return run
}

// Registered block receipts are exercised through real HTTP collection.
func TestBlockReceiptsCanonicalRoute(t *testing.T) {
	receipt := receiptRouteFixture(t)
	req := blockReceiptsRouteRequest(t, receipt)
	valid := blockReceiptsRouteArray(t, receipt)
	dissent := blockReceiptsRouteArray(t, receiptRouteReplace(t, receipt, "gasUsed", `"0x1"`))
	ordered := blockReceiptsRouteArray(t, receipt, receiptRouteReplace(t, receipt, "gasUsed", `"0x1"`))
	reversed := blockReceiptsRouteArray(t, receiptRouteReplace(t, receipt, "gasUsed", `"0x1"`), receipt)
	bad := blockReceiptsRouteArray(t, receiptRouteDelete(t, receipt, "logs"))
	foreign := receiptRouteReplace(t, receipt, "blockHash", `"0x`+strings.Repeat("22", 32)+`"`)
	withLogs := receiptRouteWithLogs(t, receipt, receiptRouteHash(t, receipt))
	wrongBloom := blockReceiptsRouteArray(t, receiptRouteReplace(t, withLogs, "logsBloom", `"0x`+strings.Repeat("00", 256)+`"`))
	wrongLogBinding := blockReceiptsRouteArray(t, receiptRouteWithLogs(t, receipt, "0x"+strings.Repeat("11", 32)))
	cases := []struct {
		name            string
		bodies          []json.RawMessage
		want            rpc.Status
		class           error
		support, faults int
	}{
		{"identical", []json.RawMessage{valid, valid, valid}, rpc.Corroborated, nil, 3, 0},
		{"spellings", []json.RawMessage{valid, blockReceiptsRouteArray(t, receiptRouteFoldHex(t, receipt)), blockReceiptsRouteArray(t, receiptRouteReorder(t, receipt))}, rpc.Corroborated, nil, 3, 0},
		{"null", []json.RawMessage{json.RawMessage(`null`), json.RawMessage(` null `), json.RawMessage(`null`)}, rpc.Corroborated, nil, 3, 0},
		{"empty", []json.RawMessage{json.RawMessage(`[]`), json.RawMessage(`[ ]`), json.RawMessage(`[]`)}, rpc.Corroborated, nil, 3, 0},
		{"null-is-not-empty", []json.RawMessage{json.RawMessage(`null`), json.RawMessage(`[]`), json.RawMessage(`[]`)}, rpc.Corroborated, nil, 2, 0},
		{"null-row", []json.RawMessage{valid, valid, json.RawMessage(`[null]`)}, rpc.Corroborated, nil, 2, 1},
		{"second-row-invalid", []json.RawMessage{valid, valid, blockReceiptsRouteArray(t, receipt, json.RawMessage(`null`))}, rpc.Corroborated, nil, 2, 1},
		{"dissent", []json.RawMessage{valid, valid, dissent}, rpc.Corroborated, nil, 2, 0},
		{"array-order", []json.RawMessage{ordered, reversed, ordered}, rpc.Corroborated, nil, 2, 0},
		{"fixed-five-member-basis", []json.RawMessage{valid, valid, bad, bad, bad}, rpc.Unknown, rpc.ErrInsufficientSupport, 2, 3},
		{"all-malformed", []json.RawMessage{bad, bad, bad}, rpc.Unknown, rpc.ErrNoValidResponse, 0, 3},
		{"binding-and-shape-invalid", []json.RawMessage{valid, valid, blockReceiptsRouteArray(t, foreign, receiptRouteDelete(t, receipt, "logs"))}, rpc.Corroborated, nil, 2, 1},
		{"second-binding", []json.RawMessage{valid, valid, blockReceiptsRouteArray(t, receipt, foreign)}, rpc.Corroborated, nil, 2, 1},
		{"bloom-mismatch", []json.RawMessage{valid, valid, wrongBloom}, rpc.Corroborated, nil, 2, 1},
		{"log-binding", []json.RawMessage{valid, valid, wrongLogBinding}, rpc.Corroborated, nil, 2, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Put known invalid or dissenting sources before the winning
			// representative so early completion must observe them.
			if tc.support < len(tc.bodies) && tc.want == rpc.Corroborated && tc.name != "null-is-not-empty" && tc.name != "array-order" {
				tc.bodies = append([]json.RawMessage{tc.bodies[len(tc.bodies)-1]}, tc.bodies[:len(tc.bodies)-1]...)
			}
			run := blockReceiptsRouteExecute(t, tc.bodies, req)
			if run.decision.Status != tc.want || !errors.Is(run.err, tc.class) || (len(run.decision.Support) != tc.support && !(tc.support == len(tc.bodies) && len(run.decision.Support) >= len(tc.bodies)/2+1)) || len(run.decision.SourceFaults) != tc.faults {
				t.Fatalf("decision = %+v, err=%v", run.decision, run.err)
			}
			if run.decision.Adjudication.Basis != len(tc.bodies) || run.decision.Adjudication.Required != len(tc.bodies)/2+1 {
				t.Fatalf("fixed basis changed: %+v", run.decision.Adjudication)
			}
			if tc.name == "fixed-five-member-basis" && run.decision.Extensions != nil {
				t.Fatalf("failed Core delivered unknown fields: %+v", run.decision)
			}

		})
	}
}

func TestBlockReceiptsCanonicalRouteExtensions(t *testing.T) {
	receipt := receiptRouteFixture(t)
	base := receiptRouteReplace(t, receipt, "vendor", `{"fee":"0x1"}`)
	a := blockReceiptsRouteArray(t, receiptRouteReplace(t, base, "singleton", `1`))
	b := blockReceiptsRouteArray(t, base)
	// The first source always participates before a representative can freeze.
	run := blockReceiptsRouteExecute(t, []json.RawMessage{a, b, b}, blockReceiptsRouteRequest(t, receipt))
	if run.err != nil || run.decision.Extensions == nil || len(run.decision.Extensions.Fields) != 2 {
		t.Fatalf("whole unknown fields: %+v %v", run.decision, run.err)
	}
	for _, field := range run.decision.Extensions.Fields {
		switch field.Path {
		case "/0/vendor":
			if string(field.Value) != `{"fee":"0x1"}` || len(field.Sources) != len(run.decision.Support) {
				t.Fatalf("vendor source provenance: %+v", field)
			}
		case "/0/singleton":
			if string(field.Value) != "1" || len(field.Sources) != 1 || field.Sources[0].Name != "block-receipts-0" {
				t.Fatalf("singleton field: %+v", field)
			}
		default:
			t.Fatalf("unknown value was split: %+v", field)
		}
	}
}

func TestBlockReceiptsCanonicalRouteHeightBinding(t *testing.T) {
	receipt := receiptRouteFixture(t)
	var fields struct {
		BlockNumber string `json:"blockNumber"`
	}
	if err := json.Unmarshal(receipt, &fields); err != nil || fields.BlockNumber == "" {
		t.Fatalf("fixture block height: %v", err)
	}
	valid := blockReceiptsRouteArray(t, receipt)
	foreign := blockReceiptsRouteArray(t, receipt, receiptRouteReplace(t, receipt, "blockNumber", `"0x1"`))
	for _, reference := range []any{fields.BlockNumber, map[string]any{"blockNumber": fields.BlockNumber}} {
		run := blockReceiptsRouteExecute(t, []json.RawMessage{foreign, valid, valid}, rpc.Request{Method: blockReceiptsRouteMethod, Params: []any{reference}})
		if run.err != nil || len(run.decision.SourceFaults) != 1 || !errors.Is(run.decision.SourceFaults[0].Err, rpc.ErrMalformedResponse) {
			t.Fatalf("height binding = %+v, %v", run.decision, run.err)
		}
	}
}

func TestBlockReceiptsCanonicalRouteWorkCounts(t *testing.T) {
	receipt := receiptRouteFixture(t)
	valid := blockReceiptsRouteArray(t, receipt)
	req := blockReceiptsRouteRequest(t, receipt)
	members, nodes := blockReceiptsRouteNodes(t, []json.RawMessage{valid, valid, valid})
	{
		counts := &workCounters{}
		plan := instrumentedPlan(t, blockReceiptsRouteMethod, counts)

		// Full work accounting deliberately waits for every member.
		run := blockReceiptsRouteAggregate(t, plan, members, req, func(a *Aggregator) {
			a.corrob.Mode = rpc.CorroborationUnanimity
		})
		assertBlockReceiptsRouteRequests(t, nodes, req, 1)
		if run.err != nil || run.decision.Status != rpc.Corroborated {
			t.Fatalf("aggregate = %+v, %v", run.decision, run.err)
		}

		if counts.process.Load() != 3 || counts.admit.Load() != 0 || counts.encode.Load() != 0 || counts.normalize.Load() != 0 {
			t.Fatalf("canonical hooks: process=%d admit=%d encode=%d normalize=%d", counts.process.Load(), counts.admit.Load(), counts.encode.Load(), counts.normalize.Load())
		}

	}
}

// This independent adapter hands a complete result to the real pool and
// coordinator. HTTP correctly rejects oversized envelopes earlier; the adapter
// lets this contract identify RejectUnsafeJSON's own gate without that earlier
// transport limit hiding it.
type blockReceiptsSafetyTransport struct {
	raw   json.RawMessage
	calls atomic.Int64
}

func (tr *blockReceiptsSafetyTransport) Call(_ context.Context, _ string, _ ...any) rpc.Response {
	tr.calls.Add(1)
	return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: tr.raw}}
}

func (*blockReceiptsSafetyTransport) ChainID(context.Context) (*big.Int, error) {
	return big.NewInt(1), nil
}

func (*blockReceiptsSafetyTransport) Close() {}
func (t *blockReceiptsSafetyTransport) CallBounded(ctx context.Context, _ int64, method string, params ...any) rpc.Response {
	return t.Call(ctx, method, params...)
}
func (t *blockReceiptsSafetyTransport) ChainIDBounded(ctx context.Context, _ int64) (*big.Int, error) {
	return t.ChainID(ctx)
}

type blockReceiptsSafetyDialer struct{ transport *blockReceiptsSafetyTransport }

func (blockReceiptsSafetyDialer) SupportsBoundedReads() bool { return true }

func (d blockReceiptsSafetyDialer) DialContext(context.Context, string) (transport.Transport, error) {
	return d.transport, nil
}

func TestBlockReceiptsCanonicalRouteSafetyBeforeProcessor(t *testing.T) {
	receipt := receiptRouteFixture(t)
	// The receipt object plus 31 nested vendor arrays fits exactly 32 levels.
	// Wrapping that otherwise valid receipt in its response list adds level 33.
	nested := strings.Repeat("[", jsonsafe.MaxNestingDepth-1) + "0" + strings.Repeat("]", jsonsafe.MaxNestingDepth-1)
	row := receiptRouteReplace(t, receipt, "vendor", nested)
	if err := jsonsafe.Validate(row); err != nil {
		t.Fatalf("standalone row must fit the depth budget: %v", err)
	}
	if _, err := objectreceipt.Decode(row); err != nil {
		t.Fatalf("standalone row must pass receipt admission: %v", err)
	}
	tooDeep := blockReceiptsRouteArray(t, row)
	tooLarge := make(json.RawMessage, int(jsonsafe.MaxBodyBytes)+1)
	for i := range tooLarge {
		tooLarge[i] = ' '
	}
	copy(tooLarge, blockReceiptsRouteArray(t, receipt))
	for _, tc := range []struct {
		name  string
		raw   json.RawMessage
		cause error
	}{
		{"outer-list-depth", tooDeep, jsonsafe.ErrTooDeep},
		{"whole-list-size", tooLarge, jsonsafe.ErrTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := jsonsafe.Validate(tc.raw); !errors.Is(err, tc.cause) {
				t.Fatalf("unsafe fixture: %v, want %v", err, tc.cause)
			}
			tr := &blockReceiptsSafetyTransport{raw: tc.raw}
			p := fixedPoolWith(t, 0, []pool.PoolOption{pool.WithDialer(blockReceiptsSafetyDialer{tr})}, pool.Member{Name: "unsafe", URL: "http://block-receipts-safety.invalid"})
			counts := &workCounters{}
			plan := instrumentedPlan(t, blockReceiptsRouteMethod, counts)
			if plan.Engine == nil {
				t.Fatal("engine is not registered")
			}
			shared, err := adjudication.NewCorroboration(rpc.CorroborationMajority, 1)
			if err != nil {
				t.Fatal(err)
			}
			recorder := &captureRecorder{}
			fixture := receiptRouteFixture(t)
			var fields struct {
				BlockHash   string `json:"blockHash"`
				BlockNumber string `json:"blockNumber"`
			}
			if err := json.Unmarshal(fixture, &fields); err != nil {
				t.Fatal(err)
			}
			height, err := strconv.ParseUint(strings.TrimPrefix(fields.BlockNumber, "0x"), 16, 64)
			if err != nil {
				t.Fatal(err)
			}
			stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: fields.BlockHash, Height: height, Status: rpc.Corroborated}}
			agg := New(p, shared, WithReferenceStage(stage), WithRecorder(recorder))
			req := blockReceiptsRouteRequest(t, receipt)
			d, err := agg.ExecutePlan(context.Background(), req, plan, false, receiveLimitsForTests())
			if !errors.Is(err, rpc.ErrNoValidResponse) || d.Status != rpc.Unknown || len(d.SourceFaults) != 1 || !errors.Is(d.SourceFaults[0].Err, rpc.ErrMalformedResponse) || !strings.Contains(d.SourceFaults[0].Err.Error(), tc.cause.Error()) {
				t.Fatalf("unsafe response outcome = %+v, %v", d, err)
			}
			if counts.process.Load() != 0 || counts.admit.Load() != 0 || counts.encode.Load() != 0 || counts.normalize.Load() != 0 || tr.calls.Load() != 1 {
				t.Fatalf("unsafe response reached method hooks: process=%d admit=%d encode=%d normalize=%d requests=%d", counts.process.Load(), counts.admit.Load(), counts.encode.Load(), counts.normalize.Load(), tr.calls.Load())
			}
			if event := oneEvent(t, recorder); event.Faults != len(d.Faults) {
				t.Fatalf("event fault count = %d, want %d", event.Faults, len(d.Faults))
			}
		})
	}
}

func BenchmarkBlockReceiptsCanonicalMicro(b *testing.B) {
	for _, rows := range []int{1, 16} {
		b.Run(fmt.Sprintf("Receipts%d", rows), func(b *testing.B) {
			receipt := receiptRouteFixture(b)
			items := make([]json.RawMessage, rows)
			for i := range items {
				items[i] = receipt
			}
			raw := blockReceiptsRouteArray(b, items...)
			req := blockReceiptsRouteRequest(b, receipt)
			frozen, err := adjudication.FreezeRequest(req, adjudication.RequestLimits{MaxBytes: jsonsafe.MaxBodyBytes, MaxItems: 2 * jsonsafe.MaxValues, MaxDepth: jsonsafe.MaxNestingDepth})
			if err != nil {
				b.Fatal(err)
			}
			req = frozen.Request()
			{
				name := "canonical"
				b.Run(name, func(b *testing.B) {
					plan := blockReceiptsRoutePlan(b)

					b.ReportAllocs()
					b.SetBytes(int64(len(raw)))
					b.ResetTimer()
					for range b.N {

						view, err := jsonsafe.Parse(raw)
						if err != nil {
							b.Fatal(err)
						}
						obs := rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: "bench"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}}
						if slot := plan.Engine.Process(context.Background(), req, obs, view, nil); slot.Value == nil {
							b.Fatalf("process failed: %+v", slot.Source)
						}

					}
				})
			}
		})
	}
}

// Synthetic repeated receipt lists exercise list-size costs; they do not claim
// block completeness or a new provider capture. Fixture construction, schema
// validation, servers, connections and warm-up are outside the measured loop.
func BenchmarkBlockReceiptsCanonicalAggregate(b *testing.B) {
	for _, rows := range []int{1, 16} {
		b.Run(fmt.Sprintf("Receipts%d", rows), func(b *testing.B) {
			receipt := receiptRouteFixture(b)
			items := make([]json.RawMessage, rows)
			for i := range items {
				items[i] = receipt
			}
			raw := blockReceiptsRouteArray(b, items...)
			if _, err := objectreceipt.EncodeBlock(raw); err != nil {
				b.Fatal(err)
			}
			req := blockReceiptsRouteRequest(b, receipt)
			members, _ := blockReceiptsRouteNodes(b, []json.RawMessage{raw, raw, raw})
			{
				name := "canonical"
				b.Run(name, func(b *testing.B) {
					plan := blockReceiptsRoutePlan(b)

					p := receiptRouteBenchPool(b, members)
					// Measure all three responses; a two-vote majority could stop early.
					shared, err := adjudication.NewCorroboration(rpc.CorroborationMajority, 3)
					if err != nil {
						b.Fatal(err)
					}
					agg := New(p, shared)
					if d, err := agg.ExecutePlan(context.Background(), req, plan, false, receiveLimitsForTests()); err != nil || d.Status != rpc.Corroborated || len(d.Support) != 3 {
						b.Fatalf("warm-up: %+v, %v", d, err)
					}
					b.ReportAllocs()
					b.SetBytes(int64(len(raw)))
					b.ReportMetric(float64(rows), "receipts/op")
					b.ResetTimer()
					for range b.N {
						if d, err := agg.ExecutePlan(context.Background(), req, plan, false, receiveLimitsForTests()); err != nil || d.Status != rpc.Corroborated || len(d.Support) != 3 {
							b.Fatalf("aggregate: %+v, %v", d, err)
						}
					}
				})
			}
		})
	}
}
