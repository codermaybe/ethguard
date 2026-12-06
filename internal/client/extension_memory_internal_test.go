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

const clientExtensionEvidenceLimit = 64 << 10

func extensionEvidenceContext(t *testing.T, parent context.Context) (context.Context, *ResultCapture) {
	t.Helper()
	ctx, err := WithSourceEvidence(parent, clientExtensionEvidenceLimit)
	if err != nil {
		t.Fatal(err)
	}
	return WithResult(ctx)
}

func clientExtensionAmount(t *testing.T, work runtime.Workset) uint64 {
	t.Helper()
	return clientWorksetAmount(work, 3)
}

func clientExtensionPolicy(t *testing.T, roots, evidenceRoots int) (*runtime.CallMemoryPolicy, uint64) {
	t.Helper()
	policy := nativeMemoryPolicy(3)
	policy.BaselineBytes = 1 << 20
	policy.MaxCalls, policy.MaxWaiters = 4, 2
	for _, work := range []*runtime.Workset{&policy.Small, &policy.Dynamic, &policy.Heavy} {
		work.Limits.ResponseLimit, work.Limits.ReferenceResponseLimit, work.Limits.DependencyResponseLimit = 32<<10, 32<<10, 32<<10
		work.Limits.MaxRetainedResponseBytes = 64 << 10
	}
	evidence, err := sourcecapture.ControlledWorksetBytes(sourcecapture.Config{BudgetBytes: clientExtensionEvidenceLimit})
	if err != nil {
		t.Fatal(err)
	}
	policy.EvidenceBytes = uint64(evidenceRoots) * evidence
	policy.CapacityBytes = policy.BaselineBytes + policy.EvidenceBytes + uint64(roots)*clientExtensionAmount(t, policy.Heavy)
	return policy, evidence
}

// This test facade supplies explicit nominal amounts through production composition.
func extensionMemoryClient(t *testing.T, nodes []*rpctest.Node, policy *runtime.CallMemoryPolicy, recorder observe.Recorder) *Client {
	t.Helper()
	in := runtime.Composition{ChainID: 1, CallMemory: policy, Recorder: recorder}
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

func extensionMemoryNodes(t *testing.T, variants bool) ([]*rpctest.Node, ethapi.Hash) {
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

func extensionMemoryResult(t *testing.T, c *Client, hash ethapi.Hash) CallResult {
	t.Helper()
	ctx, capture := extensionEvidenceContext(t, t.Context())
	header, result, err := c.HeaderByHash(ctx, hash)
	if err != nil || header == nil || result.Decision == nil || result.Decision.Status != rpc.Corroborated || result.Decision.Extensions == nil {
		t.Fatalf("full native header failed: header=%v result=%+v err=%v", header != nil, result, err)
	}
	if captured := evidenceCapture(t, capture); !reflect.DeepEqual(captured, result) || captured.Decision == result.Decision {
		t.Fatal("full direct and captured delivery differ or alias")
	}
	return result
}

func extensionMemoryBusinessCount(node *rpctest.Node, method string) int {
	count := 0
	for _, call := range node.Calls() {
		if call.Method == method {
			count++
		}
	}
	return count
}

func TestExtensionMemoryHTTPHeaderMatchesOrdinaryAndOwnsDelivery(t *testing.T) {
	nodes, hash := extensionMemoryNodes(t, true)
	ordinary := extensionMemoryClient(t, nodes, nil, nil)
	want := extensionMemoryResult(t, ordinary, hash)
	policy, evidence := clientExtensionPolicy(t, 1, 1)
	amount := clientExtensionAmount(t, policy.Heavy)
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
	c = extensionMemoryClient(t, nodes, policy, recorder)
	before := make([]int, len(nodes))
	for i, node := range nodes {
		before[i] = extensionMemoryBusinessCount(node, methods.MethodGetBlockByHash)
	}
	ctx, capture := extensionEvidenceContext(t, t.Context())
	header, got, err := c.HeaderByHash(ctx, hash)
	if err != nil || header == nil || got.Decision == nil {
		t.Fatalf("controlled full root: %+v / %v", got, err)
	}
	a, b := got.Decision, want.Decision
	if a.Status != b.Status || string(a.Value) != string(b.Value) || !reflect.DeepEqual(a.Participants, b.Participants) || a.Adjudication.Basis != b.Adjudication.Basis || a.Adjudication.Required != b.Adjudication.Required {
		t.Fatal("controlled call changed official result or fixed quorum")
	}
	if callbacks.Load() != 1 || a.Extensions == nil || len(a.Extensions.Fields) == 0 {
		t.Fatal("fixture did not exercise production extensions")
	}
	// Early stop may observe different supporter sets on separate calls.
	for _, decision := range []*rpc.Decision{a, b} {
		supporters := map[string]bool{}
		for _, source := range decision.Support {
			supporters[source.ID] = true
		}
		delivered := map[string]bool{}
		for _, field := range decision.Extensions.Fields {
			if field.Path != "/vendor" {
				t.Fatalf("unexpected extension path %q", field.Path)
			}
			for _, source := range field.Sources {
				if !supporters[source.ID] || delivered[source.ID] {
					t.Fatalf("invalid extension supplier %s", source.ID)
				}
				delivered[source.ID] = true
				vendor := "common"
				if source.URL == nodes[2].URL() {
					vendor = "other"
				}
				want := fmt.Sprintf(`{"large":%q,"vote":%q}`, strings.Repeat("x", 1024), vendor)
				if string(field.Value) != want {
					t.Fatalf("extension lost source bytes for %s", source.ID)
				}
			}
		}
		if len(delivered) != len(supporters) {
			t.Fatal("observed supporter lost its extension")
		}
	}
	calls := 0
	for i, node := range nodes {
		delta := extensionMemoryBusinessCount(node, methods.MethodGetBlockByHash) - before[i]
		if delta < 0 || delta > 1 {
			t.Fatalf("supplier %d repeated business call: %d", i, delta)
		}
		calls += delta
	}
	if calls < a.Adjudication.Required {
		t.Fatal("quorum did not reach enough suppliers")
	}

	captured := evidenceCapture(t, capture)
	if !reflect.DeepEqual(captured, got) || captured.Decision == got.Decision || captured.SourceEvidence == got.SourceEvidence {
		t.Fatal("full capture is not independent")
	}
	a.Extensions.Fields[0].Value[0] = '!'
	a.Extensions.Fields[0].Sources[0].Name = "mutated"
	next := evidenceCapture(t, capture)
	if next.Decision.Extensions.Fields[0].Value[0] == '!' || next.Decision.Extensions.Fields[0].Sources[0].Name == "mutated" {
		t.Fatal("full output/capture shares mutable fields")
	}
	assertEvidenceIdle(t, c)
	if c.runtime.CallMemoryUsage().PeakReservedBytes != amount {
		t.Fatal("full root grew after admission")
	}
}

func TestExtensionMemoryOneByteShortSkipsInputIdentityAndBusiness(t *testing.T) {
	for _, shortage := range []uint64{1, 0} {
		t.Run(fmt.Sprint(shortage), func(t *testing.T) {
			nodes, _ := extensionMemoryNodes(t, false)
			policy, _ := clientExtensionPolicy(t, 1, 1)
			policy.Dynamic.FixedBytes += 1 << 20
			amount := clientExtensionAmount(t, policy.Dynamic)
			policy.CapacityBytes = policy.BaselineBytes + policy.EvidenceBytes + amount - shortage
			c := extensionMemoryClient(t, nodes, policy, nil)
			param := &nativeMemoryMarshaler{value: `{}`}
			ctx, capture := extensionEvidenceContext(t, t.Context())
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

func TestExtensionMemoryD1ConcurrentCallbacksKeepRootsUntilExit(t *testing.T) {
	for _, closeOwner := range []bool{false, true} {
		t.Run(map[bool]string{false: "caller", true: "owner"}[closeOwner], func(t *testing.T) {
			nodes, hash := extensionMemoryNodes(t, true)
			policy, evidence := clientExtensionPolicy(t, 2, 2)
			amount := clientExtensionAmount(t, policy.Heavy)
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
			c := extensionMemoryClient(t, nodes, policy, recorder)
			caller, cancel := context.WithCancel(t.Context())
			defer cancel()
			firstCtx, firstCapture := extensionEvidenceContext(t, caller)
			secondCtx, secondCapture := extensionEvidenceContext(t, t.Context())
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
			if a.header != nil || !errors.Is(a.err, context.Canceled) || errors.Is(a.err, ErrPoolClosed) != closeOwner || a.result.Decision.Status != rpc.Unknown || a.result.Decision.Value != nil || a.result.Decision.Extensions == nil || a.result.SourceEvidence == nil {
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

func TestExtensionMemoryFinalCommitFollowsEvidenceAndFieldCopies(t *testing.T) {
	nodes, hash := extensionMemoryNodes(t, true)
	policy, _ := clientExtensionPolicy(t, 1, 1)
	c := extensionMemoryClient(t, nodes, policy, nil)
	base, cancel := context.WithCancel(t.Context())
	defer cancel()
	commit := &evidenceCommitContext{Context: base}
	ctx, capture := extensionEvidenceContext(t, commit)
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

func TestExtensionMemoryDeliversEveryUnknownKey(t *testing.T) {
	nodes, hash := extensionMemoryNodes(t, false)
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
	policy, _ := clientExtensionPolicy(t, 1, 0)
	c := extensionMemoryClient(t, nodes, policy, nil)
	header, result, err := c.HeaderByHash(t.Context(), hash)
	if err != nil || header == nil || result.Decision == nil || result.Decision.Status != rpc.Corroborated || result.Decision.Extensions == nil || len(result.Decision.Extensions.Fields) != 100 {
		t.Fatalf("complete extension delivery failed: %+v / %v", result, err)
	}
	assertEvidenceIdle(t, c)
}

// Complete production declaration used by test budgets; malformed declarations
// are exercised at construction rather than silently accepted by this helper.
func clientWorksetAmount(work runtime.Workset, members int) uint64 {
	extra, err := adjudication.ExtensionWorksetBytes(uint64(max(work.Limits.ResponseLimit, work.Limits.MaxRetainedResponseBytes)), members)
	if err != nil {
		panic(err)
	}
	return work.FixedBytes + uint64(members)*work.PerMemberBytes + 2*extra
}

// Scheduler fixtures use large nominal units so their chosen complete amounts
// include the extension allowance. No allocation is performed for these units.
const clientMemoryUnit = 1 << 30

func setClientTestAmount(work *runtime.Workset, total uint64) {
	extra, err := adjudication.ExtensionWorksetBytes(uint64(max(work.Limits.ResponseLimit, work.Limits.MaxRetainedResponseBytes)), 1)
	if err != nil || total <= 2*extra+1 {
		panic("test workset cannot fit extension storage")
	}
	work.FixedBytes, work.PerMemberBytes = total-2*extra-1, 1
}
