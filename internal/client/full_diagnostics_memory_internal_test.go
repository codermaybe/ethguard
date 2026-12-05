package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

const clientFullEvidenceLimit = 64 << 10

func fullEvidenceContext(t *testing.T, parent context.Context) (context.Context, *ResultCapture) {
	t.Helper()
	ctx, err := WithSourceEvidence(parent, clientFullEvidenceLimit)
	if err != nil {
		t.Fatal(err)
	}
	return WithResult(ctx)
}

func clientFullLimits() adjudication.FieldAggregationLimits {
	return adjudication.FieldAggregationLimits{MaxPathBytes: 256 << 10, MaxLeaves: 2048, MaxValueBytes: 256 << 10, MaxSourceRefs: 4096, MaxProjectionBytes: 32 << 10}
}

func clientFullAmount(t *testing.T, work runtime.Workset) uint64 {
	t.Helper()
	extra, err := adjudication.FieldAggregationWorksetBytes(work.Limits.FieldAggregation, 3, max(work.Limits.ResponseLimit, work.Limits.MaxRetainedResponseBytes))
	if err != nil {
		t.Fatal(err)
	}
	return work.FixedBytes + 3*work.PerMemberBytes + extra
}

func clientFullPolicy(t *testing.T, roots, evidenceRoots int) (*runtime.CallMemoryPolicy, uint64) {
	t.Helper()
	policy := nativeMemoryPolicy(3)
	policy.BaselineBytes = 1 << 20
	policy.MaxCalls, policy.MaxWaiters = 4, 2
	for _, work := range []*runtime.Workset{&policy.Small, &policy.Dynamic, &policy.Heavy} {
		work.Limits.ResponseLimit, work.Limits.ReferenceResponseLimit, work.Limits.DependencyResponseLimit = 32<<10, 32<<10, 32<<10
		work.Limits.MaxRetainedResponseBytes = 64 << 10
		work.Limits.FieldAggregation = clientFullLimits()
	}
	evidence, err := sourcecapture.ControlledWorksetBytes(sourcecapture.Config{BudgetBytes: clientFullEvidenceLimit})
	if err != nil {
		t.Fatal(err)
	}
	policy.EvidenceBytes = uint64(evidenceRoots) * evidence
	policy.CapacityBytes = policy.BaselineBytes + policy.EvidenceBytes + uint64(roots)*clientFullAmount(t, policy.Heavy)
	return policy, evidence
}

// This test-only facade uses the actual internal composition switch and
// production registry. The public Config and production client constructor
// do not gain diagnostic settings just to exercise the private experiment.
func fullDiagnosticsClient(t *testing.T, nodes []*rpctest.Node, policy *runtime.CallMemoryPolicy, full bool, recorder observe.Recorder) *Client {
	t.Helper()
	in := runtime.Composition{ChainID: 1, CallMemory: policy, FullCoreDiagnostics: full, Recorder: recorder}
	for i, node := range nodes {
		in.Upstreams = append(in.Upstreams, Upstream{ID: fmt.Sprintf("full-%d", i), Endpoint: node.URL()})
	}
	engine, err := runtime.Compose(in)
	if err != nil {
		t.Fatal(err)
	}
	life, cancel := context.WithCancelCause(context.Background())
	c := &Client{owner: &owner{runtime: engine, lifeCtx: life, cancelLife: cancel}}
	t.Cleanup(c.Close)
	return c
}

func fullDiagnosticsNodes(t *testing.T, variants bool) ([]*rpctest.Node, ethapi.Hash) {
	t.Helper()
	head, hash := nativeMemoryHeader(t)
	nodes := make([]*rpctest.Node, 3)
	for i := range nodes {
		node := rpctest.NewNode(1)
		nodes[i] = node
		t.Cleanup(node.Close)
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(head, &fields); err != nil {
			t.Fatal(err)
		}
		// This field is outside the production block schema; its canonical
		// core and block hash are identical across all three real suppliers.
		vendor := "common"
		if variants && i == 2 {
			vendor = "other"
		}
		fields["vendor"] = json.RawMessage(fmt.Sprintf(`{"large":%q,"vote":%q}`, strings.Repeat("x", 1024), vendor))
		raw, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		node.ReturnRaw(methods.MethodGetBlockByHash, raw)
		node.ReturnRaw(methods.MethodGetBlockByNumber, raw)
		node.ReturnRaw(methods.MethodCreateAccessList, json.RawMessage(`{"accessList":[],"gasUsed":"0x5208"}`))
	}
	return nodes, hash
}

func fullDiagnosticsResult(t *testing.T, c *Client, hash ethapi.Hash) CallResult {
	t.Helper()
	ctx, capture := fullEvidenceContext(t, t.Context())
	header, result, err := c.HeaderByHash(ctx, hash)
	if err != nil || header == nil || result.Decision == nil || result.Decision.Status != rpc.Corroborated || result.Decision.Extensions == nil || result.Decision.Diagnostics == nil {
		t.Fatalf("full native header failed: header=%v result=%+v err=%v", header != nil, result, err)
	}
	if captured := evidenceCapture(t, capture); !reflect.DeepEqual(captured, result) || captured.Decision == result.Decision {
		t.Fatal("full direct and captured delivery differ or alias")
	}
	return result
}

func fullDiagnosticsBusinessCount(node *rpctest.Node, method string) int {
	count := 0
	for _, call := range node.Calls() {
		if call.Method == method {
			count++
		}
	}
	return count
}

func fullDiagnosticsBusiness(t *testing.T, nodes []*rpctest.Node, method string) {
	t.Helper()
	for i, node := range nodes {
		if fullDiagnosticsBusinessCount(node, method) == 0 {
			t.Fatalf("full mode did not observe supplier %d for %s", i, method)
		}
	}
}

func TestFullDiagnosticsMemoryHTTPHeaderMatchesOrdinaryAndOwnsDelivery(t *testing.T) {
	nodes, hash := fullDiagnosticsNodes(t, true)
	ordinary := fullDiagnosticsClient(t, nodes, nil, true, nil)
	want := fullDiagnosticsResult(t, ordinary, hash)
	policy, evidence := clientFullPolicy(t, 1, 1)
	amount := clientFullAmount(t, policy.Heavy)
	var c *Client
	var callbacks atomic.Int32
	recorder := memoryRecorder(func(event observe.DecisionEvent) {
		if event.Method != methods.MethodGetBlockByHash {
			return
		}
		callbacks.Add(1)
		if usage := c.runtime.CallMemoryUsage(); usage.Entries != 1 || usage.ReservedBytes != amount || usage.EvidenceReservedBytes != evidence {
			t.Errorf("full event lost complete A/E: %+v", usage)
		}
	})
	c = fullDiagnosticsClient(t, nodes, policy, true, recorder)
	before := make([]int, len(nodes))
	for i, node := range nodes {
		before[i] = fullDiagnosticsBusinessCount(node, methods.MethodGetBlockByHash)
	}
	ctx, capture := fullEvidenceContext(t, t.Context())
	header, got, err := c.HeaderByHash(ctx, hash)
	if err != nil || header == nil || got.Decision == nil {
		t.Fatalf("controlled full root: %+v / %v", got, err)
	}
	a, b := got.Decision, want.Decision
	if a.Status != b.Status || string(a.Value) != string(b.Value) || !reflect.DeepEqual(a.Extensions, b.Extensions) || !reflect.DeepEqual(a.Diagnostics, b.Diagnostics) || !reflect.DeepEqual(a.Participants, b.Participants) || !reflect.DeepEqual(a.Sources, b.Sources) || !reflect.DeepEqual(a.Adjudication, b.Adjudication) {
		t.Fatal("controlled full changed ordinary semantic result or field source ordering")
	}
	if callbacks.Load() != 1 || a.Diagnostics == nil || len(a.Diagnostics.Residuals) == 0 || a.Extensions == nil || len(a.Extensions.Fields) == 0 {
		t.Fatal("fixture did not exercise full residuals and production extensions")
	}
	for i, node := range nodes {
		if after := fullDiagnosticsBusinessCount(node, methods.MethodGetBlockByHash); after != before[i]+1 {
			t.Fatalf("controlled full root supplier %d business calls: before=%d after=%d", i, before[i], after)
		}
	}
	captured := evidenceCapture(t, capture)
	if !reflect.DeepEqual(captured, got) || captured.Decision == got.Decision || captured.SourceEvidence == got.SourceEvidence {
		t.Fatal("full capture is not independent")
	}
	a.Extensions.Fields[0].Value[0] = '!'
	a.Diagnostics.Residuals[0].Value[0] = '!'
	a.Extensions.Fields[0].Sources[0].Name = "mutated"
	next := evidenceCapture(t, capture)
	if next.Decision.Extensions.Fields[0].Value[0] == '!' || next.Decision.Diagnostics.Residuals[0].Value[0] == '!' || next.Decision.Extensions.Fields[0].Sources[0].Name == "mutated" {
		t.Fatal("full output/capture shares mutable fields")
	}
	assertEvidenceIdle(t, c)
	if c.runtime.CallMemoryUsage().PeakReservedBytes != amount {
		t.Fatal("full root grew after admission")
	}
}

func TestFullDiagnosticsMemoryHTTPLimitsPreserveReferenceAndHealthySources(t *testing.T) {
	for name, limit := range map[string]func(*adjudication.FieldAggregationLimits){
		"path":       func(l *adjudication.FieldAggregationLimits) { l.MaxPathBytes = 1 },
		"leaf":       func(l *adjudication.FieldAggregationLimits) { l.MaxLeaves = 1 },
		"value":      func(l *adjudication.FieldAggregationLimits) { l.MaxValueBytes = 1 },
		"sources":    func(l *adjudication.FieldAggregationLimits) { l.MaxSourceRefs = 1 },
		"projection": func(l *adjudication.FieldAggregationLimits) { l.MaxProjectionBytes = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			nodes, _ := fullDiagnosticsNodes(t, true)
			policy, _ := clientFullPolicy(t, 1, 1)
			limit(&policy.Heavy.Limits.FieldAggregation)
			c := fullDiagnosticsClient(t, nodes, policy, true, nil)
			ctx, capture := fullEvidenceContext(t, t.Context())
			header, result, err := c.HeaderByNumber(ctx, nil)
			var local *adjudication.FieldAggregationLimitError
			if header != nil || !errors.Is(err, rpc.ErrMemoryBudget) || !errors.As(err, &local) || result.Err != err || result.Decision == nil { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
				t.Fatalf("full %s exhaustion did not fail locally: %+v / %v", name, result, err)
			}
			d := result.Decision
			if d.Status != rpc.Unknown || d.Value != nil || d.Adjudication.Reason != rpc.ReasonResourceLimit || d.Adjudication.Basis != 3 || d.Adjudication.Required != 2 || d.Prepared == nil || d.Reference == nil || d.Reference.Hash == "" || len(d.Participants) != 3 || len(d.Sources) != 3 || len(d.SourceFaults) != 0 {
				t.Fatalf("local cap erased or invented source/reference facts: %+v", d)
			}
			localFaults := 0
			for _, fault := range d.Faults {
				if errors.Is(fault, rpc.ErrMemoryBudget) {
					localFaults++
				}
			}
			if localFaults != 1 {
				t.Fatalf("local resource fault appears %d times", localFaults)
			}
			for i, source := range d.Sources {
				if !source.Attempted || source.Exchange.Progress != rpc.ExchangeCompleted || source.Answer.Kind != rpc.AnswerResult || errors.Is(adjudication.SourceCause(source, false), rpc.ErrMemoryBudget) || errors.Is(adjudication.SourceCause(source, false), rpc.ErrMalformedResponse) {
					t.Fatalf("source %d blamed for aggregate cap: %+v", i, source)
				}
			}
			for _, source := range c.Sources() {
				if source.Health.Failures != 0 || source.Health.Successes == 0 {
					t.Fatalf("local cap damaged healthy provider: %+v", source)
				}
			}
			if captured := evidenceCapture(t, capture); captured.Err != err || !reflect.DeepEqual(captured, result) || captured.Decision == result.Decision { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
				t.Fatal("local full failure capture lost facts or isolation")
			}
			if result.SourceEvidence == nil || len(result.SourceEvidence.Raw) == 0 {
				t.Fatal("local aggregate cap discarded prior raw evidence")
			}
			fullDiagnosticsBusiness(t, nodes, methods.MethodGetBlockByHash)
			assertEvidenceIdle(t, c)
		})
	}
}

func TestFullDiagnosticsMemoryProjectionChecksExactCoreInput(t *testing.T) {
	nodes, hash := fullDiagnosticsNodes(t, true)
	ordinary := fullDiagnosticsClient(t, nodes, nil, true, nil)
	want := fullDiagnosticsResult(t, ordinary, hash)
	length := len(want.Decision.Value)
	for _, shortage := range []int{0, 1} {
		t.Run(fmt.Sprint(shortage), func(t *testing.T) {
			policy, _ := clientFullPolicy(t, 1, 1)
			policy.Heavy.Limits.FieldAggregation.MaxProjectionBytes = uint64(length - shortage)
			c := fullDiagnosticsClient(t, nodes, policy, true, nil)
			ctx, capture := fullEvidenceContext(t, t.Context())
			header, result, err := c.HeaderByHash(ctx, hash)
			if shortage == 0 {
				if err != nil || header == nil || string(result.Decision.Value) != string(want.Decision.Value) || !reflect.DeepEqual(result.Decision.Extensions, want.Decision.Extensions) {
					t.Fatalf("exact projection boundary failed: %+v / %v", result, err)
				}
			} else if header != nil || !errors.Is(err, rpc.ErrMemoryBudget) || result.Decision.Status != rpc.Unknown || result.Decision.Value != nil || result.Decision.Extensions != nil || result.Decision.Adjudication.Reason != rpc.ReasonResourceLimit {
				t.Fatalf("short projection boundary published success: %+v / %v", result, err)
			}
			if captured := evidenceCapture(t, capture); !reflect.DeepEqual(captured, result) {
				t.Fatal("projection boundary changed capture result")
			}
			assertEvidenceIdle(t, c)
		})
	}
}

func TestFullDiagnosticsMemoryOneByteShortSkipsInputIdentityAndBusiness(t *testing.T) {
	for _, shortage := range []uint64{1, 0} {
		t.Run(fmt.Sprint(shortage), func(t *testing.T) {
			nodes, _ := fullDiagnosticsNodes(t, false)
			policy, _ := clientFullPolicy(t, 1, 1)
			policy.Dynamic.FixedBytes += 1 << 20
			amount := clientFullAmount(t, policy.Dynamic)
			policy.CapacityBytes = policy.BaselineBytes + policy.EvidenceBytes + amount - shortage
			c := fullDiagnosticsClient(t, nodes, policy, true, nil)
			param := &nativeMemoryMarshaler{value: `{}`}
			ctx, capture := fullEvidenceContext(t, t.Context())
			value, result, err := c.CreateAccessList(ctx, param)
			if shortage != 0 {
				if value != nil || !errors.Is(err, rpc.ErrMemoryBudget) || param.calls.Load() != 0 || result.SourceEvidence != nil || result.Decision == nil || result.Decision.Prepared != nil || result.Decision.Adjudication.Reason != rpc.ReasonResourceLimit || c.runtime.CallMemoryUsage().PeakReservedBytes != 0 {
					t.Fatalf("short full root prepared or admitted: %+v / %v", result, err)
				}
				for _, node := range nodes {
					if len(node.Calls()) != 0 {
						t.Fatal("impossible full root performed identity/reference/business I/O")
					}
				}
			} else if err != nil || value == nil || param.calls.Load() != 1 || c.runtime.CallMemoryUsage().PeakReservedBytes != amount {
				t.Fatalf("exact full A did not execute once: %+v / %v", result, err)
			}
			if captured := evidenceCapture(t, capture); !reflect.DeepEqual(captured, result) {
				t.Fatal("root admission outcome differs from capture")
			}
			assertEvidenceIdle(t, c)
		})
	}
}

func TestFullDiagnosticsMemoryD1ConcurrentCallbacksKeepRootsUntilExit(t *testing.T) {
	for _, closeOwner := range []bool{false, true} {
		t.Run(map[bool]string{false: "caller", true: "owner"}[closeOwner], func(t *testing.T) {
			nodes, hash := fullDiagnosticsNodes(t, true)
			policy, evidence := clientFullPolicy(t, 2, 2)
			amount := clientFullAmount(t, policy.Heavy)
			entered := make(chan int, 2)
			proceed := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
			unblock := [2]func(){sync.OnceFunc(func() { close(proceed[0]) }), sync.OnceFunc(func() { close(proceed[1]) })}
			defer unblock[0]()
			defer unblock[1]()
			var callbacks atomic.Int32
			recorder := memoryRecorder(func(event observe.DecisionEvent) {
				if event.Method != methods.MethodGetBlockByHash {
					return
				}
				i := int(callbacks.Add(1)) - 1
				if i >= len(proceed) {
					t.Error("unexpected extra business callback")
					return
				}
				entered <- i
				<-proceed[i]
			})
			c := fullDiagnosticsClient(t, nodes, policy, true, recorder)
			caller, cancel := context.WithCancel(t.Context())
			defer cancel()
			firstCtx, firstCapture := fullEvidenceContext(t, caller)
			secondCtx, secondCapture := fullEvidenceContext(t, t.Context())
			type completed struct {
				header *ethapi.Header
				result CallResult
				err    error
			}
			first, second := make(chan completed, 1), make(chan completed, 1)
			go func() { header, result, err := c.HeaderByHash(firstCtx, hash); first <- completed{header, result, err} }()
			if memoryReceive(t, entered) != 0 {
				t.Fatal("first callback order")
			}
			go func() {
				header, result, err := c.HeaderByHash(secondCtx, hash)
				second <- completed{header, result, err}
			}()
			if memoryReceive(t, entered) != 1 {
				t.Fatal("second root could not use D while Recorder blocked")
			}
			if closeOwner {
				closed := make(chan struct{})
				go func() { c.Close(); close(closed) }()
				memoryReceive(t, closed)
			} else {
				cancel()
			}
			if usage := c.runtime.CallMemoryUsage(); usage.Entries != 2 || usage.ReservedBytes != 2*amount || usage.EvidenceReservedBytes != 2*evidence || len(first)+len(second) != 0 {
				t.Fatalf("cancellation/Close refunded blocked callback roots: %+v", usage)
			}
			unblock[0]()
			a := memoryReceive(t, first)
			if a.header != nil || !errors.Is(a.err, context.Canceled) || errors.Is(a.err, ErrPoolClosed) != closeOwner || a.result.Decision.Status != rpc.Unknown || a.result.Decision.Value != nil || a.result.Decision.Diagnostics == nil || a.result.SourceEvidence == nil {
				t.Fatalf("first canceled full delivery: %+v", a)
			}
			if got := evidenceCapture(t, firstCapture); !reflect.DeepEqual(got, a.result) {
				t.Fatal("canceled full capture differs")
			}
			if usage := c.runtime.CallMemoryUsage(); usage.Entries != 1 || usage.ReservedBytes != amount || usage.EvidenceReservedBytes != evidence {
				t.Fatalf("first root refunded second: %+v", usage)
			}
			unblock[1]()
			b := memoryReceive(t, second)
			if closeOwner {
				if b.header != nil || !errors.Is(b.err, ErrPoolClosed) || b.result.Decision.Status != rpc.Unknown {
					t.Fatalf("owner close failed second root: %+v", b)
				}
			} else if b.err != nil || b.header == nil || b.result.Decision.Status != rpc.Corroborated {
				t.Fatalf("caller cancellation reached another root: %+v", b)
			}
			if got := evidenceCapture(t, secondCapture); !reflect.DeepEqual(got, b.result) {
				t.Fatal("second full capture differs")
			}
			assertEvidenceIdle(t, c)
		})
	}
}

func TestFullDiagnosticsMemoryFinalCommitFollowsEvidenceAndFieldCopies(t *testing.T) {
	nodes, hash := fullDiagnosticsNodes(t, true)
	policy, _ := clientFullPolicy(t, 1, 1)
	c := fullDiagnosticsClient(t, nodes, policy, true, nil)
	base, cancel := context.WithCancel(t.Context())
	defer cancel()
	commit := &evidenceCommitContext{Context: base}
	ctx, capture := fullEvidenceContext(t, commit)
	var observed *rpc.Decision
	var sourceCapture *sourcecapture.Capture
	var records int
	value, result, err := nativeRead(c, ctx, methods.MethodGetBlockByHash, []any{string(hash), false}, func(e *execution) (*ethapi.Header, CallResult, error) {
		header, decision, err := c.runtime.Header(e.ctx, string(hash), e.reservation)
		if err != nil || decision == nil || decision.Extensions == nil || len(decision.Extensions.Fields) == 0 {
			return header, CallResult{Decision: decision}, err
		}
		observed = decision
		sourceCapture = e.sourceCapture
		records = len(e.sourceCapture.Snapshot().Raw)
		commit.commit = func() {
			check, stop := context.WithTimeout(context.Background(), time.Second)
			defer stop()
			release, err := e.reservation.AcquireProcessing(check)
			if err != nil {
				t.Errorf("commit callback held D: %v", err)
			} else {
				e.sourceCapture.Record("after-full-prepare", methods.MethodGetBlockByHash, rpc.SourceRef{}, []byte(`"late"`), "")
				release()
			}
			observed.Extensions.Fields[0].Value[0] = '!'
			cancel()
		}
		commit.armed.Store(true)
		return header, CallResult{Decision: decision}, nil
	})
	if value != nil || !errors.Is(err, context.Canceled) || result.Decision == nil || result.Decision.Status != rpc.Unknown || result.Decision.Value != nil || observed == nil {
		t.Fatalf("full commit cancellation: %+v / %v", result, err)
	}
	captured := evidenceCapture(t, capture)
	if captured.Err != err || captured.Decision.Status != rpc.Unknown || captured.Decision.Value != nil || captured.Decision.Extensions.Fields[0].Value[0] == '!' || len(captured.SourceEvidence.Raw) != records || len(result.SourceEvidence.Raw) != records { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
		t.Fatal("full evidence/field copying ran after final commit")
	}
	if sourceCapture == nil || len(sourceCapture.Snapshot().Raw) != records+1 {
		t.Fatal("commit fixture did not retain its late marker")
	}
	assertEvidenceIdle(t, c)
}

func TestFullDiagnosticsMemoryDefaultExtensionsRemainOptional(t *testing.T) {
	nodes, hash := fullDiagnosticsNodes(t, false)
	for _, node := range nodes {
		head, _ := nativeMemoryHeader(t)
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(head, &fields); err != nil {
			t.Fatal(err)
		}
		for i := range 100 {
			fields[fmt.Sprintf("extra%d", i)] = json.RawMessage(`1`)
		}
		raw, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		node.ReturnRaw(methods.MethodGetBlockByHash, raw)
	}
	policy, _ := clientFullPolicy(t, 1, 0)
	for _, work := range []*runtime.Workset{&policy.Small, &policy.Dynamic, &policy.Heavy} {
		work.Limits.FieldAggregation = adjudication.FieldAggregationLimits{}
	}
	c := fullDiagnosticsClient(t, nodes, policy, false, nil)
	header, result, err := c.HeaderByHash(t.Context(), hash)
	if err != nil || header == nil || result.Decision == nil || result.Decision.Status != rpc.Corroborated || result.Decision.Diagnostics == nil || !result.Decision.Diagnostics.Incomplete {
		t.Fatalf("default optional truncation became full failure: %+v / %v", result, err)
	}
	assertEvidenceIdle(t, c)
}
