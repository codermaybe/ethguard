package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

const (
	equivTimeout = 2 * time.Second
	equivHeight  = 100
)

// Use the complete, self-consistent Header shape from the block policy
// fixtures. Changing the parent produces a distinct valid head; malformed
// cases start from these bytes and corrupt only the field under test.
func equivHeader(t *testing.T, height uint64, parent string) (json.RawMessage, string) {
	t.Helper()
	header := &types.Header{
		ParentHash: common.HexToHash(parent), UncleHash: types.EmptyUncleHash,
		Root: common.HexToHash("0x2"), TxHash: types.EmptyTxsHash,
		ReceiptHash: common.HexToHash("0x3"), Difficulty: new(big.Int),
		Number: new(big.Int).SetUint64(height), GasLimit: 1, Time: 1,
	}
	raw, err := header.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	// Synthetic pre-fork headers omit optional fields that are not active.
	for key, value := range object {
		if string(value) == "null" {
			delete(object, key)
		}
	}
	raw, err = json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	return raw, header.Hash().Hex()
}

type headHandler = rpctest.Handler

func equivFleet(t *testing.T, serve ...headHandler) []*rpctest.Node {
	t.Helper()
	raw, _ := equivHeader(t, equivHeight, "0x1")
	common := rpctest.Value(raw)
	if len(serve) == 0 {
		serve = []headHandler{common, common, common}
	}
	nodes := make([]*rpctest.Node, len(serve))
	for i, handler := range serve {
		node := rpctest.NewNode(1)
		t.Cleanup(node.Close)
		if handler == nil {
			handler = common
		}
		node.Handle("eth_getBlockByNumber", handler)
		nodes[i] = node
	}
	return nodes
}

func equivPool(t *testing.T, nodes []*rpctest.Node) *pool.Pool {
	t.Helper()
	members := make([]pool.Member, 0, len(nodes))
	for i, node := range nodes {
		members = append(members, pool.Member{Name: fmt.Sprintf("node-%d", i), URL: node.URL()})
	}
	p, err := pool.NewWithMembers(0, members, pool.WithDialer(nativehttp.NewDialer()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func establishService(t *testing.T, nodes []*rpctest.Node, rule adjudication.Corroboration, tag string) (rpc.ReferenceEvidence, error) {
	t.Helper()
	stage := NewReferenceStage(ReferenceStageConfig{
		Pool: equivPool(t, nodes), Timeout: equivTimeout, Recorder: observe.Nop,
	})
	return NewReferenceService(stage, rule).Establish(context.Background(), tag, testReceiveLimits())
}

func referenceSourceNames(refs []rpc.SourceRef) []string {
	names := make([]string, len(refs))
	for i, ref := range refs {
		names[i] = ref.Name
	}
	return names
}

// Pin the service's concrete evidence contract, including the error path.
// Agreement with another call through the same stage would not prove that
// either call actually established the expected reference.
func TestReferenceServiceStrictEvidence(t *testing.T) {
	raw, hash := equivHeader(t, equivHeight, "0x1")
	dissenting, _ := equivHeader(t, equivHeight, "0x4")
	malformed := bytes.Replace(raw, []byte(`"number":"0x64"`), []byte(`"number":"wrong"`), 1)
	if bytes.Equal(raw, malformed) {
		t.Fatal("malformed-number fixture did not change the header")
	}
	all := []string{"node-0", "node-1", "node-2"}
	pair := []string{"node-0", "node-1"}
	for _, tc := range []struct {
		name       string
		serve      []headHandler
		down       bool
		tag        string
		mode       rpc.CorroborationMode
		floor      int
		status     rpc.Status
		err        error
		support    []string
		reject     []string
		faults     int
		candidates int
		reason     rpc.DecisionReason
	}{
		{name: "unanimous-latest", floor: 3, status: rpc.Corroborated, support: all, candidates: 1, reason: rpc.ReasonAccepted},
		{name: "one-provider-down", down: true, floor: 2, status: rpc.Corroborated, support: pair, faults: 1, candidates: 1, reason: rpc.ReasonAccepted},
		{name: "one-dissenting-head", serve: []headHandler{nil, nil, rpctest.Value(dissenting)}, floor: 2, status: rpc.Corroborated, support: pair, reject: []string{"node-2"}, candidates: 2, reason: rpc.ReasonAccepted},
		{name: "encode-failure-stays-in-denominator", serve: []headHandler{nil, nil, rpctest.Value(malformed)}, floor: 2, status: rpc.Corroborated, support: pair, faults: 1, candidates: 1, reason: rpc.ReasonAccepted},
		{name: "unanimity-floor-with-one-failure", down: true, mode: rpc.CorroborationUnanimity, floor: 3, status: rpc.Unknown, err: rpc.ErrInsufficientSupport, support: pair, faults: 1, candidates: 1, reason: rpc.ReasonInsufficientSupport},
		{name: "safe-tag", tag: "safe", floor: 3, status: rpc.Corroborated, support: all, candidates: 1, reason: rpc.ReasonAccepted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes := equivFleet(t, tc.serve...)
			if tc.down {
				nodes[2].Close()
			}
			p := equivPool(t, nodes)
			if tc.floor == 2 {
				waitForThirdHead(t, p, nodes[0], raw, tc.down)
			}
			stage := NewReferenceStage(ReferenceStageConfig{Pool: p, Timeout: equivTimeout, Recorder: observe.Nop})
			ref, err := NewReferenceService(stage, adjudication.Corroboration{Mode: tc.mode, Floor: tc.floor}).Establish(context.Background(), tc.tag, testReceiveLimits())
			if !errors.Is(err, tc.err) || ref.Status != tc.status {
				t.Fatalf("status/error = %s / %v, want %s / %v", ref.Status, err, tc.status, tc.err)
			}
			wantHash, wantHeight := hash, uint64(equivHeight)
			if tc.err != nil {
				wantHash, wantHeight = "", 0
			}
			if ref.Hash != wantHash || ref.Height != wantHeight {
				t.Fatalf("reference = %s at %d, want %s at %d", ref.Hash, ref.Height, wantHash, wantHeight)
			}
			if ref.Adjudication.Basis != 3 || ref.Adjudication.Required != tc.floor || ref.Adjudication.Reason != tc.reason || len(ref.Adjudication.Candidates) != tc.candidates {
				t.Fatalf("adjudication = %+v, want basis 3, required %d, reason %v, candidates %d", ref.Adjudication, tc.floor, tc.reason, tc.candidates)
			}
			if !slices.Equal(referenceSourceNames(ref.Support), tc.support) || !slices.Equal(referenceSourceNames(ref.Reject), tc.reject) || !slices.Equal(referenceSourceNames(ref.Participants), all) {
				t.Fatalf("support/reject/participants = %v / %v / %v, want %v / %v / %v", ref.Support, ref.Reject, ref.Participants, tc.support, tc.reject, all)
			}
			if !slices.Equal(referenceSourceNames(ref.Adjudication.Candidates[0].Sources), tc.support) || (tc.candidates == 2 && !slices.Equal(referenceSourceNames(ref.Adjudication.Candidates[1].Sources), tc.reject)) {
				t.Fatalf("candidate membership = %+v, want support %v and reject %v", ref.Adjudication.Candidates, tc.support, tc.reject)
			}
			if len(ref.Sources) != 3 || len(ref.SourceFaults) != tc.faults || len(ref.Faults) != tc.faults || len(ref.CollectionFaults) != 0 {
				t.Fatalf("source/fault evidence = %+v", ref)
			}
			if tc.faults != 0 && (ref.SourceFaults[0].Source.Name != "node-2" || ref.SourceFaults[0].Err == nil || ref.Sources[2].Relation != rpc.VerdictUnusable) {
				t.Fatalf("failed source lost its attribution: %+v", ref)
			}
			origin := "strict-head"
			if tc.tag == "safe" {
				origin = "tagged-head"
			}
			if ref.ObservedAt.IsZero() || ref.Tag != tc.tag || ref.Origin != origin {
				t.Fatalf("reference timestamp/tag/origin = %v / %q / %q", ref.ObservedAt, ref.Tag, ref.Origin)
			}
		})
	}
}

func TestReferenceServiceCollectionFailureKeepsPartialEvidence(t *testing.T) {
	nodes := equivFleet(t)
	for _, node := range nodes {
		node.Close()
	}
	ref, err := establishService(t, nodes, adjudication.Corroboration{Floor: 2}, "latest")
	if !errors.Is(err, rpc.ErrNoValidResponse) {
		t.Fatalf("collection failure = %v, want the round's no-valid-response conclusion", err)
	}
	if ref.Status != rpc.Unknown || ref.Hash != "" || ref.Height != 0 || ref.ObservedAt.IsZero() || ref.Tag != "" || ref.Origin != "strict-head" {
		t.Fatalf("failed reference = %+v", ref)
	}
	if ref.Adjudication.Basis != 3 || ref.Adjudication.Required != 2 || len(ref.Adjudication.Candidates) != 0 || len(ref.Support) != 0 || len(ref.Reject) != 0 {
		t.Fatalf("collection failure lost its basis or acquired votes: %+v", ref)
	}
	if len(ref.Participants) != 3 || len(ref.Sources) != 3 || len(ref.SourceFaults) != 3 || len(ref.CollectionFaults) != 0 {
		t.Fatalf("collection failure lost its source evidence or acquired a collection fault: %+v", ref)
	}
}

// Genesis tips have no fetchable parent: these rounds exercise real no-common
// completion rather than relying on a failed purpose gate after selection.
func TestReferenceNoCommonConclusions(t *testing.T) {
	first, _ := equivHeader(t, 0, "0x1")
	second, _ := equivHeader(t, 0, "0x2")
	third, _ := equivHeader(t, 0, "0x3")
	limit := int64(max(len(first), len(second), len(third)) + 512)
	large := largeReferenceReply(t, first, limit)
	protocol := func(rpctest.Call) (any, error) { return nil, rpctest.RPCError(-32000, "no head") }
	for _, tc := range []struct {
		name                    string
		serve                   []headHandler
		cause                   error
		reason                  rpc.DecisionReason
		groups, support, reject int
	}{
		{"protocol-only", []headHandler{protocol, protocol, protocol}, rpc.ErrNoValidResponse, rpc.ReasonNoCandidate, 0, 0, 0},
		{"single-cluster-shortage", []headHandler{rpctest.Value(first), protocol, protocol}, rpc.ErrInsufficientSupport, rpc.ReasonInsufficientSupport, 1, 1, 0},
		{"genesis-conflict", []headHandler{rpctest.Value(first), rpctest.Value(second), protocol}, rpc.ErrConflict, rpc.ReasonConflictingCandidates, 2, 1, 1},
		{"resource-unknown", []headHandler{rpctest.Value(first), rpctest.Value(second), rpctest.Value(large)}, rpc.ErrMemoryBudget, rpc.ReasonResourceLimit, 2, 1, 1},
		{"resource-cannot-repair-split", []headHandler{rpctest.Value(first), rpctest.Value(second), rpctest.Value(third), rpctest.Value(large), protocol}, rpc.ErrConflict, rpc.ReasonConflictingCandidates, 3, 1, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes := equivFleet(t, tc.serve...)
			p := equivPool(t, nodes)
			recorder := &cutoffRecorder{}
			e := NewStrictHeadEstablishment(p, recorder, 0)
			e.responseLimit, e.identityResponseLimit = limit, 512
			round, err := e.establish(t.Context(), p.VotingMembers(), read.FreezeBasis(p.VotingMembers(), adjudication.Corroboration{Floor: 2}), "latest", adjudication.ReferencePurposeBusiness)
			ref := round.reference
			if !errors.Is(err, tc.cause) || ref.Status != rpc.Unknown || ref.Hash != "" || ref.Adjudication.Reason != tc.reason || ref.Adjudication.Basis != len(nodes) || ref.Adjudication.Required != len(nodes)/2+1 || len(ref.Adjudication.Candidates) != tc.groups || len(ref.Support) != tc.support || len(ref.Reject) != tc.reject || len(ref.Sources) != len(nodes) || len(ref.Participants) != len(nodes) {
				t.Fatalf("no-common conclusion: %+v / %v", ref, err)
			}
			for _, node := range nodes {
				assertReferenceCallCount(t, node, "eth_getBlockByNumber", 1)
				assertReferenceCallCount(t, node, "eth_getBlockByHash", 0)
				assertReferenceCallCount(t, node, "eth_getBalance", 0)
			}
			if len(recorder.events) != 1 || recorder.events[0].Status != "failed" {
				t.Fatalf("round conclusion was not recorded once: %+v", recorder.events)
			}
		})
	}
}

func TestReferenceMissingParentsKeepTipConflict(t *testing.T) {
	first, _ := equivHeader(t, 1, "0x11")
	second, _ := equivHeader(t, 1, "0x22")
	third, _ := equivHeader(t, 1, "0x33")
	nodes := equivFleet(t, rpctest.Value(first), rpctest.Value(second), rpctest.Value(third))
	for _, node := range nodes {
		node.Handle("eth_getBlockByHash", func(rpctest.Call) (any, error) {
			return nil, rpctest.RPCError(-32000, "missing parent")
		})
	}
	p := equivPool(t, nodes)
	recorder := &cutoffRecorder{}
	round, err := NewStrictHeadEstablishment(p, recorder, 0).establish(t.Context(), p.VotingMembers(), read.FreezeBasis(p.VotingMembers(), adjudication.Corroboration{Floor: 2}), "latest", adjudication.ReferencePurposeBusiness)
	ref := round.reference
	if !errors.Is(err, rpc.ErrConflict) || ref.Status != rpc.Unknown || ref.Hash != "" || ref.Adjudication.Reason != rpc.ReasonConflictingCandidates || len(ref.Adjudication.Candidates) != 3 || len(ref.Support) != 1 || len(ref.Reject) != 2 || len(ref.Paths) != 0 || len(ref.CollectionFaults) != 0 {
		t.Fatalf("ordinary parent omissions replaced tip conclusion: %+v / %v", ref, err)
	}
	for _, node := range nodes {
		assertReferenceCallCount(t, node, "eth_getBlockByNumber", 1)
		assertReferenceCallCount(t, node, "eth_getBlockByHash", 3)
		assertReferenceCallCount(t, node, "eth_getBalance", 0)
	}
	if len(recorder.events) != 1 {
		t.Fatalf("parent waves duplicated round events: %+v", recorder.events)
	}
}

// Inject a broken internal handoff at the transport boundary, after a real
// response. Both initial admission and parent supply must preserve that cause
// rather than manufacture an all-down sentinel or accept another source's tip.
type referenceContractFaultDialer struct {
	transport.Dialer
	method   string
	endpoint string
}

func (d referenceContractFaultDialer) DialContext(ctx context.Context, endpoint string) (transport.Transport, error) {
	conn, err := d.Dialer.DialContext(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	if d.endpoint != "" && endpoint != d.endpoint {
		return conn, nil
	}
	return referenceContractFaultTransport{Transport: conn, method: d.method}, nil
}

type referenceContractFaultTransport struct {
	transport.Transport
	method string
}

func (c referenceContractFaultTransport) Call(ctx context.Context, method string, params ...any) rpc.Response {
	response := c.Transport.Call(ctx, method, params...)
	if method == c.method {
		return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: rpc.ErrInvalidOutcome}}
	}
	return response
}

func TestReferenceInternalFailurePreservesRoundEvidence(t *testing.T) {
	first, _ := equivHeader(t, 1, "0x11")
	second, _ := equivHeader(t, 1, "0x22")
	third, _ := equivHeader(t, 1, "0x33")
	for _, method := range []string{"eth_getBlockByNumber", "eth_getBlockByHash"} {
		t.Run(method, func(t *testing.T) {
			nodes := equivFleet(t, rpctest.Value(first), rpctest.Value(second), rpctest.Value(third))
			members := make([]pool.Member, len(nodes))
			for i, node := range nodes {
				members[i] = pool.Member{Name: fmt.Sprintf("node-%d", i), URL: node.URL()}
				node.Handle("eth_getBlockByHash", func(rpctest.Call) (any, error) { return nil, rpctest.RPCError(-32000, "missing parent") })
			}
			p, err := pool.NewWithMembers(0, members, pool.WithDialer(referenceContractFaultDialer{Dialer: nativehttp.NewDialer(), method: method}))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)
			recorder := &cutoffRecorder{}
			round, err := NewStrictHeadEstablishment(p, recorder, 0).establish(t.Context(), p.VotingMembers(), read.FreezeBasis(p.VotingMembers(), adjudication.Corroboration{Floor: 2}), "latest", adjudication.ReferencePurposeBusiness)
			ref := round.reference
			if !errors.Is(err, rpc.ErrInvalidOutcome) || errors.Is(err, pool.ErrAllSourcesDown) || ref.Status != rpc.Unknown || ref.Hash != "" || ref.Adjudication.Reason != rpc.ReasonInternalFailure || ref.Adjudication.Basis != 3 || ref.Adjudication.Required != 2 || len(ref.Sources) != 3 || len(ref.Participants) != 3 {
				t.Fatalf("internal failure lost round facts: %+v / %v", ref, err)
			}
			parents, candidates := 0, 0
			if method == "eth_getBlockByHash" {
				parents, candidates = 3, 3
				if len(ref.Support) != 1 || len(ref.Reject) != 2 || len(ref.SourceFaults) != 0 || len(ref.Faults) != 9 {
					t.Fatalf("parent failure erased tips or internal fault diagnostics: %+v", ref)
				}
				for _, fault := range ref.Faults {
					if !errors.Is(fault, rpc.ErrInvalidOutcome) {
						t.Fatalf("parent internal cause was lost: %+v", ref.Faults)
					}
				}
			}
			if len(ref.Adjudication.Candidates) != candidates || len(recorder.events) != 1 {
				t.Fatalf("internal failure changed candidates/events: %+v / %+v", ref, recorder.events)
			}
			for _, node := range nodes {
				assertReferenceCallCount(t, node, "eth_getBlockByNumber", 1)
				assertReferenceCallCount(t, node, "eth_getBlockByHash", parents)
				assertReferenceCallCount(t, node, "eth_getBalance", 0)
			}
		})
	}
}

func TestReferenceServiceMalformedBodyKeepsPartialEvidence(t *testing.T) {
	// Deeply nested valid JSON rejected by structural admission, before
	// reference identity comparison or Header encoding.
	var bloat bytes.Buffer
	bloat.WriteString(`{"number":"0x64","hash":"0xabc","nest":[`)
	for i := 0; i < 4000; i++ {
		bloat.WriteByte('[')
	}
	for i := 0; i < 4000; i++ {
		bloat.WriteByte(']')
	}
	bloat.WriteString("]}")
	nodes := equivFleet(t)
	for _, node := range nodes {
		node.ReturnRaw("eth_getBlockByNumber", bloat.Bytes())
	}
	ref, err := establishService(t, nodes, adjudication.Corroboration{Floor: 2}, "safe")
	if !errors.Is(err, rpc.ErrNoValidResponse) {
		t.Fatalf("service error = %v, want the round's no-valid-response conclusion", err)
	}
	if ref.Status != rpc.Unknown || ref.Hash != "" || ref.Height != 0 || ref.ObservedAt.IsZero() || ref.Tag != "safe" || ref.Origin != "tagged-head" {
		t.Fatalf("malformed reference = %+v", ref)
	}
	if ref.Adjudication.Basis != 3 || ref.Adjudication.Required != 2 || len(ref.Adjudication.Candidates) != 0 || len(ref.Support) != 0 || len(ref.Reject) != 0 {
		t.Fatalf("malformed responses lost the basis or acquired votes: %+v", ref)
	}
	if len(ref.Participants) != 3 || len(ref.Sources) != 3 || len(ref.SourceFaults) != 3 || len(ref.CollectionFaults) != 0 {
		t.Fatalf("malformed response lost its source evidence: %+v", ref)
	}
}
