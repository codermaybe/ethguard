package rpcsample_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/diagnostics/rpcsample"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/runtime"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
	"github.com/ethereum/go-ethereum/core/types"
)

var replayHeadHash = replayFixtureHeader(16).Hash().Hex()
var replaySafeHash = replayFixtureHeader(14).Hash().Hex()

const sampleBatchID = "2026-09-23"

// featureBatchIDs pins each capture feature's authoritative batch id, in the
// same correspondence as the in-package copy in replay_test.go. The three
// historical batches keep sampleBatchID; a new capture batch adds its own
// entry and never moves sampleBatchID (method-verification-pipeline capture contract).
var featureBatchIDs = map[string]string{
	"read-local":    "2026-10-19",
	"read-volatile": "2026-10-21",
	"read-blockref": "2026-10-21",
}

func batchDir(feature string) string {
	if id, ok := featureBatchIDs[feature]; ok {
		return filepath.Join("testdata", feature, id)
	}
	return filepath.Join("testdata", feature, sampleBatchID)
}

func TestCapturedContentProcessorsAgreeWithResolvers(t *testing.T) {
	revert := loadBatch(t, "revert-data")
	objects := loadBatch(t, "block-receipt-tx")

	callPlan, err := methods.PlanFor(methods.MethodCall)
	if err != nil {
		t.Fatal(err)
	}
	txPlan, err := methods.PlanFor(methods.MethodGetTransactionByHash)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("revert hex agrees", func(t *testing.T) {
		records := recordsByID(revert, "revert-hex")
		assertCapturedContent(t, records, callPlan)
	})
	t.Run("revert empty withholds data", func(t *testing.T) {
		records := recordsByID(revert, "revert-empty-1")
		policy := callPlan.Resolver
		assertCapturedContent(t, records, callPlan)
		assertDataStatesDiffer(t, callPlan.Normalize, records)
		obs := []rpc.Observation{observationFromRecord(t, records[0]), observationFromRecord(t, records[1])}
		decision, err := policy.Resolve(obs)
		if err != nil || decision.Decision.Status != rpc.Corroborated {
			t.Fatalf("status %v err %v, want a corroborated revert", decision.Decision.Status, err)
		}
		if present, _ := dataField(t, decision.Decision.Value); present {
			t.Fatalf("short data cluster returned data: %s", decision.Decision.Value)
		}
		if len(decision.Decision.DeletedFields) != 1 || decision.Decision.DeletedFields[0] != "data" {
			t.Fatalf("deleted = %v", decision.Decision.DeletedFields)
		}
	})
	t.Run("transaction admits and agrees", func(t *testing.T) {
		records := recordsByID(objects, "tx-one")
		assertCapturedContent(t, records, txPlan)
	})
}

func TestReplayErrorDataStatesStayDistinct(t *testing.T) {
	policy := callPlan(t)
	plan, err := methods.PlanFor(methods.MethodCall)
	if err != nil {
		t.Fatal(err)
	}
	normalize := plan.Normalize
	states := []struct {
		name    string
		present bool
		data    string
	}{
		{name: "missing", present: false},
		{name: "null", present: true, data: "null"},
		{name: "empty", present: true, data: `"0x"`},
		{name: "hex", present: true, data: `"0xdeadbeef"`},
	}
	seen := map[string]string{}
	for _, state := range states {
		t.Run(state.name, func(t *testing.T) {
			raw := errorRaw(t, 3, "execution reverted", json.RawMessage(state.data), state.present)
			left := observationFromError("s1", raw)
			right := observationFromError("s2", raw)
			policyDecision, policyErr := policy.Resolve([]rpc.Observation{left, right})
			if policyErr != nil || policyDecision.Decision.Status != rpc.Corroborated {
				t.Fatalf("policy status %v err %v", policyDecision.Decision.Status, policyErr)
			}
			agg, nodes := newReplayAggregator(t, 2)
			scriptLatest(nodes)
			for _, node := range nodes {
				node.FailWithData(methods.MethodCall, 3, "execution reverted", json.RawMessage(state.data), state.present)
			}
			aggDecision, aggErr := aggregateCall(t, agg, false)
			sameDecision(t, policyDecision.Decision, policyErr, aggDecision, aggErr)
			present, data := dataField(t, aggDecision.Value)
			if state.name == "missing" || state.name == "null" {
				if present {
					t.Fatalf("abstained %s data was returned: %s", state.name, aggDecision.Value)
				}
			} else {
				if present != state.present {
					t.Fatalf("aggregator data present = %v, want %v (%s)", present, state.present, aggDecision.Value)
				}
				if present && data != state.data {
					t.Fatalf("aggregator data = %s, want %s", data, state.data)
				}
			}
			for _, node := range nodes {
				if tags := callTags(node, methods.MethodCall, 1); len(tags) != 1 || tags[0] != replayHeadHash {
					t.Fatalf("eth_call block args = %#v, want the latest anchor hash", tags)
				}
				if tags := callTags(node, methods.MethodGetBlockByNumber, 0); len(tags) == 0 || tags[0] != "latest" {
					t.Fatalf("anchor tags = %#v, want latest", tags)
				}
			}
			key, err := normalize(left.Response.Answer.RPCError.Raw())
			if err != nil {
				t.Fatal(err)
			}
			if previous, ok := seen[key]; ok {
				t.Fatalf("state %s collapsed into %s (%s)", state.name, previous, key)
			}
			seen[key] = state.name
		})
	}
	if len(seen) != len(states) {
		t.Fatalf("distinct states = %d, want %d", len(seen), len(states))
	}
}

func TestReplayCallFixedBasisPrecedesTypedGate(t *testing.T) {
	plan, err := methods.PlanFor(methods.MethodCall)
	if err != nil {
		t.Fatal(err)
	}
	policy := plan.Resolver
	success := rpc.Observation{Attempted: true, Source: rpc.SourceRef{Name: "s1", ID: "s1"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"0x01"`)}}}
	fault := rpc.Observation{Attempted: true,
		Source: rpc.SourceRef{Name: "s2", ID: "s2"}, Response: rpc.Response{
			Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted},
			Answer:   rpc.Answer{Kind: rpc.AnswerProtocolError, RPCError: &rpc.RPCError{Code: -32603, Message: "panic"}, Cause: rpctest.RPCError(-32603, "panic")},
		},
	}
	// eth_call uses the raw execution/data resolver. Production resolution
	// applies the fixed basis before the typed gate.
	if plan.Canonical != nil {
		t.Fatal("eth_call plan changed from the raw execution/data contract")
	}
	policyDecision, policyErr := policy.Resolve([]rpc.Observation{success, fault})
	if policyErr != nil || policyDecision.Decision.Status != rpc.Selected {
		t.Fatalf("policy status %v err %v, want Selected", policyDecision.Decision.Status, policyErr)
	}

	agg, nodes := newReplayAggregator(t, 2)
	scriptLatest(nodes)
	nodes[0].Return(methods.MethodCall, "0x01")
	nodes[1].Fail(methods.MethodCall, -32603, "panic")

	openDecision, openErr := aggregateCall(t, agg, false)
	configured, configuredErr := policy.(adjudication.CorroboratingResolver).ResolveCorroborated(adjudication.Corroboration{Floor: 1}, []rpc.Observation{success, fault})
	if !errors.Is(configuredErr, rpc.ErrInsufficientSupport) || configured.Decision.Status != rpc.Unknown || configured.Decision.Adjudication.Required != 2 {
		t.Fatalf("configured policy lost its bound: %+v, %v", configured, configuredErr)
	}
	if !errors.Is(openErr, rpc.ErrInsufficientSupport) || openDecision.Status != rpc.Unknown || openDecision.Adjudication.Basis != 2 || openDecision.Adjudication.Required != 2 || len(openDecision.Support) != 1 {
		t.Fatalf("failed member shrank the fixed basis: %+v, %v", openDecision, openErr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	gated, gatedErr := agg.AggregateStrict(ctx, callRequest(), read.ReceiveLimits{})
	// The fixed-basis resolver already rejects the lone supporter. The typed
	// gate must preserve that failure instead of replacing it with a weaker
	// Selected decision or a guarantee-only error.
	if !errors.Is(gatedErr, rpc.ErrInsufficientSupport) || gated.Status != rpc.Unknown || gated.Adjudication.Reason != rpc.ReasonInsufficientSupport {
		t.Fatalf("gated status %v err %v", gated.Status, gatedErr)
	}
	if errors.Is(gatedErr, rpc.ErrConflict) || errors.Is(gatedErr, rpc.ErrGuaranteeNotMet) || len(gated.Adjudication.Candidates) != 1 || len(gated.Support) != 1 {
		t.Fatalf("typed gate changed the formed candidate: %+v, err %v", gated, gatedErr)
	}
	if err := compareReplaySources(openDecision, gated); err != nil {
		t.Fatal(err)
	}
	before := methodCount(nodes[0], methods.MethodGetBlockByNumber)
	if before < 1 {
		t.Fatal("first call did not establish latest")
	}
	if _, err := agg.AggregateStrict(ctx, callRequest(), read.ReceiveLimits{}); !errors.Is(err, rpc.ErrInsufficientSupport) {
		t.Fatalf("second typed call err = %v", err)
	}
	if methodCount(nodes[0], methods.MethodGetBlockByNumber) <= before {
		t.Fatal("typed call reused the previous anchor")
	}
}

func TestReplayChainIDAgreesWithoutAnchor(t *testing.T) {
	chainPlan, err := methods.PlanFor(methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	policy := chainPlan.Resolver
	value := json.RawMessage(`"0x1"`)
	obs := []rpc.Observation{
		{Attempted: true, Source: rpc.SourceRef{Name: "s1", ID: "s1"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: value}}},
		{Attempted: true, Source: rpc.SourceRef{Name: "s2", ID: "s2"}, Response: rpc.Response{
			Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted},
			Answer:   rpc.Answer{Kind: rpc.AnswerResult, Result: append(json.RawMessage(nil), value...)},
		},
		},
	}
	if _, err := chainPlan.Normalize(value); err != nil {
		t.Fatal(err)
	}
	policyDecision, policyErr := policy.Resolve(obs)
	agg, nodes := newReplayAggregator(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	aggDecision, aggErr := agg.Aggregate(ctx, rpc.Request{Method: methods.MethodChainID})
	sameDecision(t, policyDecision.Decision, policyErr, aggDecision, aggErr)
	if aggDecision.Status != rpc.Corroborated {
		t.Fatalf("status = %v", aggDecision.Status)
	}
	for _, node := range nodes {
		if methodCount(node, methods.MethodGetBlockByNumber) != 0 {
			t.Fatal("chain id established an anchor")
		}
	}
}

func assertCapturedContent(t *testing.T, records []rpcsample.Record, plan adjudication.ReadPlan) {
	t.Helper()
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2", len(records))
	}
	obs := []rpc.Observation{observationFromRecord(t, records[0]), observationFromRecord(t, records[1])}
	req := requestOf(t, records[0])
	// This loop checks the standalone comparison contract. Canonical
	// processing runs once below and its saved result feeds the resolver.
	for _, item := range obs {
		if item.Response.Err() == nil {
			if _, err := plan.Normalize(item.Response.Answer.Result); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if item.Response.Answer.RPCError == nil {
			t.Fatal("error observation lost RPCError")
		}
		if _, err := plan.Normalize(item.Response.Answer.RPCError.Raw()); err != nil {
			t.Fatal(err)
		}
	}
	var policyDecision adjudication.Outcome
	var policyErr error
	if plan.Canonical != nil {
		processed := make([]adjudication.CanonicalObservation, len(obs))
		for i, item := range obs {
			view, err := jsonsafe.Parse(item.Response.Answer.Result)
			if err != nil {
				t.Fatal(err)
			}
			result, err := plan.Canonical.Process(context.Background(), req, view, refuseCaller(t))
			if err != nil {
				t.Fatal(err)
			}
			processed[i], err = adjudication.NewCanonicalObservation(item, result)
			if err != nil {
				t.Fatal(err)
			}
		}
		policyDecision, policyErr = plan.Canonical.Resolver.ResolveCanonicalCorroborated(adjudication.Corroboration{Floor: 1}, processed)
	} else {
		policyDecision, policyErr = plan.Resolver.Resolve(obs)
	}

	// These captured payloads have no complete historical reference context.
	// Their content processors and resolver are exercised above; inclusion and
	// current reference execution are covered by self-consistent facade fixtures.
	if policyErr != nil || policyDecision.Decision.Status != rpc.Corroborated {
		t.Fatalf("captured content: %s, %v", policyDecision.Decision.Status, policyErr)
	}
}

func assertDataStatesDiffer(t *testing.T, normalize func(json.RawMessage) (string, error), records []rpcsample.Record) {
	t.Helper()
	left := observationFromRecord(t, records[0])
	right := observationFromRecord(t, records[1])
	leftKey, err := normalize(left.Response.Answer.RPCError.Raw())
	if err != nil {
		t.Fatal(err)
	}
	rightKey, err := normalize(right.Response.Answer.RPCError.Raw())
	if err != nil {
		t.Fatal(err)
	}
	if leftKey == rightKey {
		t.Fatal("missing data and 0x collapsed to one comparison")
	}
}

func sameDecision(t *testing.T, left rpc.Decision, leftErr error, right rpc.Decision, rightErr error) {
	t.Helper()
	if left.Status != right.Status {
		t.Fatalf("status policy %v aggregator %v", left.Status, right.Status)
	}
	if (leftErr == nil) != (rightErr == nil) || !errors.Is(leftErr, rightErr) && !errors.Is(rightErr, leftErr) {
		if leftErr == nil || rightErr == nil || !errors.Is(leftErr, rpc.ErrConflict) || !errors.Is(rightErr, rpc.ErrConflict) {
			t.Fatalf("policy err %v, aggregator err %v", leftErr, rightErr)
		}
	}
	if leftErr == nil && compact(t, left.Value) != compact(t, right.Value) {
		t.Fatalf("value policy %s aggregator %s", left.Value, right.Value)
	}
}

func aggregateCall(t *testing.T, agg *read.Aggregator, typed bool) (rpc.Decision, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if typed {
		// The typed gate rides the invocation (AggregateStrict), not the
		// context and not the request.
		return agg.AggregateStrict(ctx, callRequest(), read.ReceiveLimits{})
	}
	return agg.Aggregate(ctx, callRequest())
}

func callRequest() rpc.Request {
	return rpc.Request{
		Method: methods.MethodCall,
		Params: []any{map[string]any{"to": "0x0000000000000000000000000000000000000001"}, "latest"},
	}
}

func newReplayAggregator(t *testing.T, count int) (*read.Aggregator, []*rpctest.Node) {
	t.Helper()
	names := make([]string, count)
	for i := range names {
		names[i] = fmt.Sprintf("s%d", i+1)
	}
	return newNamedReplayAggregator(t, names, adjudication.Corroboration{Floor: 1})
}

func newNamedReplayAggregator(t *testing.T, names []string, corrob adjudication.Corroboration) (*read.Aggregator, []*rpctest.Node) {
	t.Helper()
	agg, nodes, _ := newSharedReplayAggregator(t, names, corrob)
	return agg, nodes
}

// newSharedReplayAggregator builds one pool-backed reference resolver and
// returns its tag-explicit evidence reader next to the aggregator. Both replay
// layers (Policy Prepare and Aggregate) take this one resolver, so a moving
// tag resolves to the same reference in both layers, against the same member
// order and the same pool.
func newSharedReplayAggregator(t *testing.T, names []string, corrob adjudication.Corroboration) (*read.Aggregator, []*rpctest.Node, func(string) (rpc.ReferenceEvidence, error)) {
	t.Helper()
	nodes := make([]*rpctest.Node, 0, len(names))
	members := make([]pool.Member, 0, len(names))
	for _, name := range names {
		node := rpctest.NewNode(1)
		t.Cleanup(node.Close)
		nodes = append(nodes, node)
		members = append(members, pool.Member{Name: name, URL: node.URL()})
	}
	sources, err := pool.NewWithMembers(1, members, pool.WithDialer(nativehttp.NewDialer()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sources.Close)
	var opts []read.Option
	stage := runtime.NewReferenceStage(runtime.ReferenceStageConfig{Pool: sources, Recorder: observe.Nop})
	service := runtime.NewReferenceService(stage, corrob)
	reference := func(ctx context.Context, tag string) (rpc.ReferenceEvidence, error) {
		if tag == "" {
			tag = "latest"
		}
		return service.ReferenceForTag(ctx, tag)
	}
	opts = append(opts, read.WithReferenceStage(stage))
	tagged := func(tag string) (rpc.ReferenceEvidence, error) {
		return reference(context.Background(), tag)
	}
	return read.New(sources, corrob, append([]read.Option{read.WithPlans(replayPlans(t))}, opts...)...), nodes, tagged
}

// callPlan compiles the eth_call plan for the replay assertions.
func callPlan(t *testing.T) adjudication.Resolver {
	t.Helper()
	plan, err := methods.PlanFor(methods.MethodCall)
	if err != nil {
		t.Fatal(err)
	}
	return plan.Resolver
}

// replayPlans compiles the full registered plan inventory: the replay layer
// drives exactly the plans the runtime registry installs.
func replayPlans(t *testing.T) map[string]adjudication.ReadPlan {
	t.Helper()
	plans := make(map[string]adjudication.ReadPlan, len(methods.RegisteredNames()))
	for _, name := range methods.RegisteredNames() {
		plan, err := methods.PlanFor(name)
		if err != nil {
			t.Fatalf("%s: compile plan: %v", name, err)
		}
		plans[name] = plan
	}
	return plans
}

func scriptLatest(nodes []*rpctest.Node) { scriptTaggedHeads(nodes) }

func replayFixtureHeader(height uint64) *types.Header {
	h := &types.Header{Number: new(big.Int).SetUint64(height), Difficulty: new(big.Int), GasLimit: 30_000_000, Time: height * 12, UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash}
	if height > 0 {
		h.ParentHash = replayFixtureHeader(height - 1).Hash()
	}
	return h
}

func scriptTaggedHeads(nodes []*rpctest.Node) {
	for _, node := range nodes {
		node.Handle(methods.MethodGetBlockByNumber, func(call rpctest.Call) (any, error) {
			tag := "latest"
			if len(call.Params) > 0 {
				_ = json.Unmarshal(call.Params[0], &tag)
			}
			height := uint64(16)
			switch tag {
			case "latest":
			case "safe":
				height = 14
			case "finalized":
				height = 12
			default:
				var err error
				height, err = strconv.ParseUint(strings.TrimPrefix(tag, "0x"), 16, 64)
				if err != nil || height > 32 {
					return nil, rpctest.RPCError(-32602, "unscripted height")
				}
			}
			raw, err := json.Marshal(replayFixtureHeader(height))
			if err != nil {
				return nil, err
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				return nil, err
			}
			for key, value := range fields {
				if string(value) == "null" {
					delete(fields, key)
				}
			}
			return fields, nil
		})
	}
}

func observationFromRecord(t *testing.T, record rpcsample.Record) rpc.Observation {
	t.Helper()
	source := rpc.SourceRef{Name: record.Source.ID, ID: record.Source.ID}
	if strings.TrimSpace(record.Response.Body) == "" {
		return rpc.Observation{Attempted: true, Source: source, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New(transportFault(record))}}}
	}
	isError, body, err := rpcsample.BodyOf(record)
	if err != nil {
		return rpc.Observation{Attempted: true, Source: source, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("non-JSON response body")}}}
	}
	var doc struct {
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	if !isError {
		return rpc.Observation{Attempted: true, Source: source, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: doc.Result}}}
	}
	return observationFromError(record.Source.ID, doc.Error)
}

func transportFault(record rpcsample.Record) string {
	for _, item := range record.Errors {
		if item.Kind == "transport" && item.Message != "" {
			return item.Message
		}
	}
	return "transport fault"
}

func observationFromError(id string, raw json.RawMessage) rpc.Observation {
	code, message, data, present, ok := errorObject(raw)
	if !ok {
		return rpc.Observation{Attempted: true,
			Source: rpc.SourceRef{Name: id, ID: id}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("non-object error body")}},
		}
	}
	return rpc.Observation{Attempted: true,
		Source: rpc.SourceRef{Name: id, ID: id}, Response: rpc.Response{
			Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted},
			Answer:   rpc.ProtocolAnswer(rpctest.RPCErrorWithData(code, message, data, present)),
		},
	}
}

func errorRaw(t *testing.T, code int, message string, data json.RawMessage, present bool) json.RawMessage {
	t.Helper()
	object := map[string]any{"code": code, "message": message}
	if present {
		if len(data) == 0 {
			data = json.RawMessage("null")
		}
		object["data"] = data
	}
	raw, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func errorObject(raw json.RawMessage) (int, string, json.RawMessage, bool, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return 0, "", nil, false, false
	}
	var code int
	if err := json.Unmarshal(fields["code"], &code); err != nil {
		return 0, "", nil, false, false
	}
	var message string
	if err := json.Unmarshal(fields["message"], &message); err != nil {
		return 0, "", nil, false, false
	}
	data, present := fields["data"]
	if present {
		data = append(json.RawMessage(nil), data...)
	}
	return code, message, data, present, true
}

func requestOf(t *testing.T, record rpcsample.Record) rpc.Request {
	t.Helper()
	var wire struct {
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal([]byte(record.Request), &wire); err != nil {
		t.Fatal(err)
	}
	params, err := decodeParams(wire.Params)
	if err != nil {
		t.Fatal(err)
	}
	return rpc.Request{Method: record.Method, Params: params}
}

// decodeParams preserves JSON numbers as json.Number so a recorded numeric
// parameter stays an exact integer instead of becoming float64.
func decodeParams(raw json.RawMessage) ([]any, error) {
	if len(raw) == 0 {
		return []any{}, nil
	}
	var params []any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&params); err != nil {
		return nil, err
	}
	if params == nil {
		params = []any{}
	}
	return params, nil
}

func dataField(t *testing.T, raw json.RawMessage) (bool, string) {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	data, present := fields["data"]
	return present, string(data)
}

func compact(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	if len(raw) == 0 {
		return ""
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		t.Fatalf("compact %s: %v", raw, err)
	}
	return buf.String()
}

func callTags(node *rpctest.Node, method string, index int) []string {
	var tags []string
	for _, call := range node.Calls() {
		if call.Method != method || len(call.Params) <= index {
			continue
		}
		var tag string
		if json.Unmarshal(call.Params[index], &tag) == nil {
			tags = append(tags, tag)
		} else {
			var obj struct {
				Hash string `json:"blockHash"`
			}
			if json.Unmarshal(call.Params[index], &obj) == nil && obj.Hash != "" {
				tags = append(tags, obj.Hash)
			}
		}
	}
	return tags
}

func methodCount(node *rpctest.Node, method string) int {
	count := 0
	for _, call := range node.Calls() {
		if call.Method == method {
			count++
		}
	}
	return count
}

func loadBatch(t *testing.T, name string) []rpcsample.Record {
	t.Helper()
	_, records, err := rpcsample.LoadBatch(batchDir(name))
	if err != nil {
		t.Fatal(err)
	}
	return records
}

func recordsByID(records []rpcsample.Record, id string) []rpcsample.Record {
	var out []rpcsample.Record
	for _, record := range records {
		if record.RequestID == id {
			out = append(out, record)
		}
	}
	return out
}

func refuseCaller(t *testing.T) rpc.AdmissionCaller {
	t.Helper()
	return func(context.Context, string, []any) (json.RawMessage, error) {
		t.Fatal("admission issued a dependent call")
		return nil, nil
	}
}

// compareReplaySources compares the resolver's default Outcome projection with
// the coordinator's projection. Recorded exchanges may lack HTTP status/timing
// details supplied by the replay server; those are not invented for parity.
func compareReplaySources(policy, aggregated rpc.Decision) error {
	if len(policy.Sources) != policy.Adjudication.Basis || len(aggregated.Sources) != len(policy.Sources) {
		return fmt.Errorf("sources coverage: policy %d basis %d aggregator %d", len(policy.Sources), policy.Adjudication.Basis, len(aggregated.Sources))
	}
	if policy.Adjudication.Basis != aggregated.Adjudication.Basis || policy.Adjudication.Required != aggregated.Adjudication.Required ||
		len(policy.Adjudication.Candidates) != len(aggregated.Adjudication.Candidates) {
		return fmt.Errorf("adjudication basis, required support or candidate groups diverged: policy %+v aggregator %+v", policy.Adjudication, aggregated.Adjudication)
	}
	for i, group := range policy.Adjudication.Candidates {
		if strings.Join(namesOf(group.Sources), ",") != strings.Join(namesOf(aggregated.Adjudication.Candidates[i].Sources), ",") {
			return fmt.Errorf("candidate group %d membership diverged", i)
		}
	}
	seen := make(map[string]bool, len(policy.Sources))
	for i, left := range policy.Sources {
		right := aggregated.Sources[i]
		name := left.Source.Name
		if name == "" || seen[name] || right.Source.Name != name {
			return fmt.Errorf("sources[%d]: duplicate or mismatched identity %q/%q", i, name, right.Source.Name)
		}
		seen[name] = true
		if left.Attempted != right.Attempted || left.Relation != right.Relation ||
			left.Answer.Kind != right.Answer.Kind || left.Answer.Interpretation.State != right.Answer.Interpretation.State ||
			(left.Exchange.Cause == nil) != (right.Exchange.Cause == nil) ||
			replayCauseClass(left.Answer.Cause) != replayCauseClass(right.Answer.Cause) ||
			replayCauseClass(left.Answer.Interpretation.Cause) != replayCauseClass(right.Answer.Interpretation.Cause) {
			return fmt.Errorf("source %s facts diverged: policy %+v aggregator %+v", name, left, right)
		}
	}
	faults := make(map[string]string, len(policy.SourceFaults))
	for _, fault := range policy.SourceFaults {
		name := fault.Source.Name
		if _, duplicate := faults[name]; duplicate || !seen[name] || fault.Err == nil {
			return fmt.Errorf("policy source fault: duplicate, unknown or empty cause for %q", name)
		}
		faults[name] = replayCauseClass(fault.Err)
	}
	for _, fault := range aggregated.SourceFaults {
		name := fault.Source.Name
		cause, exists := faults[name]
		if !exists || fault.Err == nil || cause != replayCauseClass(fault.Err) {
			return fmt.Errorf("aggregator source fault: duplicate, unexpected or changed cause for %q: %v", name, fault.Err)
		}
		delete(faults, name)
	}
	if len(faults) != 0 {
		return fmt.Errorf("aggregator omitted source faults: %v", faults)
	}
	if len(policy.Faults) != len(aggregated.Faults) || len(policy.CollectionFaults) != len(aggregated.CollectionFaults) {
		return fmt.Errorf("fault views diverged: policy %d/%d aggregator %d/%d", len(policy.Faults), len(policy.CollectionFaults), len(aggregated.Faults), len(aggregated.CollectionFaults))
	}
	return nil
}

func replayCauseClass(err error) string {
	var protocol rpc.ProtocolError
	if errors.As(err, &protocol) {
		return fmt.Sprintf("rpc %d: %s", protocol.ErrorCode(), protocol.Error())
	}
	return decisionError(err)
}

func TestReplaySourceEvidenceDetectsTampering(t *testing.T) {
	obs := []rpc.Observation{
		{Source: rpc.SourceRef{ID: "s1", Name: "s1"}, Attempted: true, Response: rpc.Response{
			Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"0x1"`)}}},
		{Source: rpc.SourceRef{ID: "s2", Name: "s2"}, Attempted: true, Response: rpc.Response{
			Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: context.DeadlineExceeded}}},
		{Source: rpc.SourceRef{ID: "s3", Name: "s3"}, Attempted: true, Response: rpc.Response{
			Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"0x2"`),
				Interpretation: rpc.Interpretation{State: rpc.InterpretationRejected, Cause: rpc.ErrMalformedResponse}}}},
	}
	outcome, err := adjudication.Strict(rpc.CanonicalJSON).Resolve(obs)
	if err != nil || len(outcome.Decision.SourceFaults) != 2 {
		t.Fatalf("outcome=%+v err=%v", outcome, err)
	}
	if err := compareReplaySources(outcome.Decision, outcome.Decision.Clone()); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		mutate func(*rpc.Decision)
	}{
		{"omitted source", func(d *rpc.Decision) { d.Sources = d.Sources[:2] }},
		{"changed relation", func(d *rpc.Decision) { d.Sources[1].Relation = rpc.VerdictExcluded }},
		{"lost method rejection", func(d *rpc.Decision) { d.Sources[2].Answer.Interpretation = rpc.Interpretation{} }},
		{"duplicated fault", func(d *rpc.Decision) { d.SourceFaults[1] = d.SourceFaults[0] }},
		{"swapped causes", func(d *rpc.Decision) {
			d.SourceFaults[0].Err, d.SourceFaults[1].Err = d.SourceFaults[1].Err, d.SourceFaults[0].Err
		}},
		{"omitted fault", func(d *rpc.Decision) { d.SourceFaults = d.SourceFaults[:1] }},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := outcome.Decision.Clone()
			test.mutate(&changed)
			if err := compareReplaySources(outcome.Decision, changed); err == nil {
				t.Fatal("tampered source facts matched")
			}
		})
	}
}
