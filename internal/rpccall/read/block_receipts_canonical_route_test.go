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

	"github.com/codermaybe/ethguard/internal/rpccall/fieldprojection"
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
	spec, ok := methods.SpecFor(blockReceiptsRouteMethod)
	if !ok {
		tb.Fatal("block receipts spec missing")
	}
	plan, err := methods.CompilePlan(spec)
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

func blockReceiptsRouteProjector(tb testing.TB) adjudication.ObservationProjector {
	tb.Helper()
	projector, err := fieldprojection.NewSchemaProjector(blockReceiptsRouteMethod)
	if err != nil {
		tb.Fatal(err)
	}
	return projector
}

type blockReceiptsRouteRun struct {
	receiptRouteRun
	evaluation *adjudication.Evaluation
}

func blockReceiptsRouteAggregate(t *testing.T, plan adjudication.ReadPlan, members []pool.Member, req rpc.Request, options ...Option) blockReceiptsRouteRun {
	t.Helper()
	p := collectedResponsePool(t, 0, req.Method, members, nil)
	shared, err := adjudication.NewCorroboration(rpc.CorroborationMajority, 2)
	if err != nil {
		t.Fatal(err)
	}
	recorder := &captureRecorder{}
	projector := &recordingEvaluationProjector{delegate: blockReceiptsRouteProjector(t)}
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
	opts := []Option{WithReferenceStage(stage), WithRecorder(recorder), WithPlans(map[string]adjudication.ReadPlan{req.Method: plan}), WithProjectors(map[string]adjudication.ObservationProjector{methods.ProjectorBlockReceipts: projector})}
	agg := New(p, shared, append(opts, options...)...)
	sourceCapture := sourcecapture.New(sourcecapture.Config{BudgetBytes: 1 << 20})
	decision, err := agg.Aggregate(sourcecapture.WithCapture(context.Background(), sourceCapture), req)
	if event := oneEvent(t, recorder); event.Faults != len(decision.Faults) {
		t.Fatalf("event faults = %d, decision faults = %d", event.Faults, len(decision.Faults))
	}
	run := blockReceiptsRouteRun{receiptRouteRun: receiptRouteRun{decision: decision, err: err, raw: sourceCapture.Snapshot().Raw, health: map[string]receiptRouteHealth{}}}
	if projector.calls > 0 {
		run.evaluation = &projector.evaluation
	}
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
		{"all-malformed", []json.RawMessage{bad, bad, bad}, rpc.Unknown, rpc.ErrMalformedResponse, 0, 3},
		{"first-binding-before-next-shape", []json.RawMessage{valid, valid, blockReceiptsRouteArray(t, foreign, receiptRouteDelete(t, receipt, "logs"))}, rpc.Corroborated, nil, 2, 1},
		{"second-binding", []json.RawMessage{valid, valid, blockReceiptsRouteArray(t, receipt, foreign)}, rpc.Corroborated, nil, 2, 1},
		{"bloom-mismatch", []json.RawMessage{valid, valid, wrongBloom}, rpc.Corroborated, nil, 2, 1},
		{"log-binding", []json.RawMessage{valid, valid, wrongLogBinding}, rpc.Corroborated, nil, 2, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// This matrix inspects every source fault and complete Core residuals.
			run := blockReceiptsRouteExecute(t, tc.bodies, req, WithFullCoreDiagnostics())
			if run.decision.Status != tc.want || !errors.Is(run.err, tc.class) || len(run.decision.Support) != tc.support || len(run.decision.SourceFaults) != tc.faults {
				t.Fatalf("decision = %+v, err=%v", run.decision, run.err)
			}
			if run.decision.Adjudication.Basis != len(tc.bodies) || run.decision.Adjudication.Required != len(tc.bodies)/2+1 {
				t.Fatalf("fixed basis changed: %+v", run.decision.Adjudication)
			}
			if tc.name == "fixed-five-member-basis" {
				if run.decision.Extensions != nil || run.decision.Diagnostics == nil || len(run.decision.Diagnostics.Residuals) == 0 {
					t.Fatalf("minority evidence = %+v", run.decision)
				}
				for _, field := range run.decision.Diagnostics.Residuals {
					if len(field.Sources) != 2 {
						t.Fatalf("minority lost fixed-denominator raw votes: %+v", field)
					}
				}
			}
		})
	}
}

func TestBlockReceiptsCanonicalRouteExtensions(t *testing.T) {
	receipt := receiptRouteFixture(t)
	base := receiptRouteReplace(t, receipt, "vendor", `{"fee":"0x1"}`)
	a := blockReceiptsRouteArray(t, receiptRouteReplace(t, base, "minority", `1`))
	b := blockReceiptsRouteArray(t, receiptRouteFoldHex(t, base))
	c := blockReceiptsRouteArray(t, base)
	run := blockReceiptsRouteExecute(t, []json.RawMessage{a, b, c}, blockReceiptsRouteRequest(t, receipt), WithFullCoreDiagnostics())
	if run.err != nil || run.evaluation == nil || run.decision.Extensions == nil || len(run.decision.Extensions.Fields) != 1 {
		t.Fatalf("projection = %+v, %v", run.decision, run.err)
	}
	field := run.decision.Extensions.Fields[0]
	wantFingerprint, err := rpc.CoreObjectFingerprint(run.decision.Value)
	if err != nil || field.Path != "/0/vendor/fee" || string(field.Value) != `"0x1"` || len(field.Sources) != 3 || field.CoreObjectFingerprint != wantFingerprint {
		t.Fatalf("extension = %+v, fingerprint=%s, %v", field, wantFingerprint, err)
	}
	var coreAccepted, minorityResidual, spellingResidual bool
	for _, field := range run.evaluation.Accepted {
		coreAccepted = coreAccepted || field.Path == "/0/transactionHash"
	}
	for _, field := range run.decision.Diagnostics.Residuals {
		minorityResidual = minorityResidual || field.Path == "/0/minority"
		spellingResidual = spellingResidual || field.Path == "/0/transactionHash"
	}
	if !coreAccepted || !minorityResidual || !spellingResidual {
		t.Fatalf("raw core votes/residuals lost: accepted=%+v diagnostics=%+v", run.evaluation.Accepted, run.decision.Diagnostics)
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

type blockReceiptsSafetyDialer struct{ transport *blockReceiptsSafetyTransport }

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
			if plan.Canonical.Process == nil {
				t.Fatal("processor is not registered")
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
			agg := New(p, shared, WithReferenceStage(stage), WithRecorder(recorder), WithPlans(map[string]adjudication.ReadPlan{blockReceiptsRouteMethod: plan}))
			d, err := agg.Aggregate(context.Background(), blockReceiptsRouteRequest(t, receipt))
			if !errors.Is(err, rpc.ErrMalformedResponse) || !strings.Contains(err.Error(), tc.cause.Error()) || d.Status != rpc.Unknown || len(d.SourceFaults) != 1 {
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
			{
				name := "canonical"
				b.Run(name, func(b *testing.B) {
					plan := blockReceiptsRoutePlan(b)

					b.ReportAllocs()
					b.SetBytes(int64(len(raw)))
					b.ResetTimer()
					for range b.N {

						if _, err := plan.Canonical.Process(context.Background(), req, raw, nil); err != nil {
							b.Fatal(err)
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
					shared, err := adjudication.NewCorroboration(rpc.CorroborationMajority, 2)
					if err != nil {
						b.Fatal(err)
					}
					agg := New(p, shared, WithPlans(map[string]adjudication.ReadPlan{req.Method: plan}), WithProjectors(map[string]adjudication.ObservationProjector{methods.ProjectorBlockReceipts: blockReceiptsRouteProjector(b)}))
					if d, err := agg.Aggregate(context.Background(), req); err != nil || d.Status != rpc.Corroborated || len(d.Support) != 3 {
						b.Fatalf("warm-up: %+v, %v", d, err)
					}
					b.ReportAllocs()
					b.SetBytes(int64(len(raw)))
					b.ReportMetric(float64(rows), "receipts/op")
					b.ResetTimer()
					for range b.N {
						if d, err := agg.Aggregate(context.Background(), req); err != nil || d.Status != rpc.Corroborated || len(d.Support) != 3 {
							b.Fatalf("aggregate: %+v, %v", d, err)
						}
					}
				})
			}
		})
	}
}
