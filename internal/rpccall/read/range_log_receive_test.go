package read

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

func rangeReceiveChain(t *testing.T) (map[string]json.RawMessage, [3]string) {
	t.Helper()
	headers := make(map[string]json.RawMessage)
	var hashes [3]string
	var parent common.Hash
	for i := range hashes {
		h := &types.Header{Number: big.NewInt(int64(i + 1)), ParentHash: parent, UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash, Difficulty: new(big.Int), GasLimit: 100, GasUsed: 50, BaseFee: big.NewInt(10)}
		raw, err := h.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		hashes[i] = h.Hash().Hex()
		headers[hashes[i]] = processingHeaderWire(t, raw)
		parent = h.Hash()
	}
	return headers, hashes
}

func rangeReceiveRow(height int, hash, vendor string) string {
	return fmt.Sprintf(`{"address":"0x0000000000000000000000000000000000000000","topics":[],"data":"0x","blockNumber":"0x%x","blockHash":%q,"transactionHash":"0x%s","transactionIndex":"0x0","logIndex":"0x0","removed":false,"vendor":%s}`, height, hash, strings.Repeat("01", 32), vendor)
}

// The port fixture permits an exact 32 MiB result token. A real HTTP body also
// contains its envelope, so HTTP cannot supply that result at its 32 MiB wire
// ceiling. Smaller safety/value/failure cases additionally use native HTTP.
type rangeReceivePeer struct {
	receiveLimitsPeer
	headers         map[string]json.RawMessage
	chunks          map[string]json.RawMessage
	logs            []string
	beforeLog       func(context.Context, string)
	httpFailure     bool
	protocolFailure bool
}

func (p *rangeReceivePeer) Call(ctx context.Context, method string, params ...any) rpc.Response {
	var raw json.RawMessage
	if method == methods.MethodGetBlockByHash {
		raw = p.headers[params[0].(string)]
	} else {
		hash := params[0].(map[string]any)["blockHash"].(string)
		if p.beforeLog != nil {
			p.beforeLog(ctx, hash)
		}
		p.mu.Lock()
		p.logs = append(p.logs, hash)
		p.mu.Unlock()
		raw = p.chunks[hash]
		if raw == nil {
			raw = json.RawMessage("[ \n ]")
		}
	}
	return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}
}

func (p *rangeReceivePeer) logCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.logs)
}

func (p *rangeReceivePeer) CallBounded(ctx context.Context, limit int64, method string, params ...any) rpc.Response {
	r := p.Call(ctx, method, params...)
	if int64(len(r.Answer.Result)) > limit {
		return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 200, Cause: &transport.BodyLimitError{Source: transport.LocalMethodCap, Limit: limit}}}
	}
	return r
}

type rangeReceiveDialer struct{ peer *rangeReceivePeer }

func (d rangeReceiveDialer) SupportsBoundedReads() bool { return true }
func (d rangeReceiveDialer) DialContext(context.Context, string) (transport.Transport, error) {
	return d.peer, nil
}

func runRangeReceive(t *testing.T, hashes [3]string, peers []*rangeReceivePeer, limits ReceiveLimits, useHTTP bool, inspect func(jsonsafe.Value)) (*invocationState, rpc.Decision, []int, error) {
	t.Helper()
	members := make([]pool.Member, len(peers))
	for i, peer := range peers {
		members[i] = pool.Member{Name: fmt.Sprintf("range-%d", i), URL: fmt.Sprintf("http://range.test/%d", i), Dialer: rangeReceiveDialer{peer}}
		if useHTTP {
			// Write result tokens directly: json.Marshal of a RawMessage
			// compacts its unknown values before the receiver can observe them.
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params []any           `json:"params"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if req.Method == methods.MethodGetLogs && peer.httpFailure {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				field := "result"
				var answer json.RawMessage
				switch {
				case req.Method == "eth_chainId":
					answer = json.RawMessage(`"0x1"`)
				case req.Method == methods.MethodGetLogs && peer.protocolFailure:
					field = "error"
					answer = json.RawMessage(`{"code":-32602,"message":"invalid filter","data":{"detail":"original"}}`)
				default:
					answer = peer.Call(r.Context(), req.Method, req.Params...).Answer.Result
				}
				if _, err := fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"%s":%s}`, req.ID, field, answer); err != nil && r.Context().Err() == nil {
					t.Errorf("write range response: %v", err)
				}
			}))
			t.Cleanup(server.Close)
			members[i].URL, members[i].Dialer = server.URL, nativehttp.NewDialer()
		}
	}
	p := fixedPoolWith(t, 1, nil, members...)
	plan, err := methods.PlanFor(methods.MethodGetLogs)
	if err != nil {
		t.Fatal(err)
	}
	counts := make([]int, len(peers))
	plan.Engine = observedEngine{ReadEngine: plan.Engine, SlotInterner: plan.Engine.(adjudication.SlotInterner), observe: func(v jsonsafe.Value, slot adjudication.SlotObservation) {
		for i, src := range p.VotingMembers() {
			if src.Ref() == slot.Source.Source {
				counts[i]++
			}
		}
		if inspect != nil {
			inspect(v)
		}
	}}
	snap := adjudication.Corroboration{Floor: 1}
	if len(peers) > 1 {
		snap = mustCorroboration(t, rpc.CorroborationMajority, 2)
	}
	req := rpc.Request{Method: methods.MethodGetLogs, Params: []any{map[string]any{"fromBlock": "0x1", "toBlock": "0x3"}}}
	state := &invocationState{ctx: t.Context(), plan: &plan, basis: testInvocation(snap, p.VotingMembers()), admissionRequest: req, preparedMethod: req.Method, reference: &rpc.ReferenceEvidence{Height: 3, Hash: hashes[2]}, limits: limits}
	a := New(p, snap)
	a.observe(state, p.VotingMembers())
	if exit := a.resolvePhase(state, time.Now()); exit != nil {
		state.finalizeHealth()
		return state, exit.decision, counts, exit.err
	}
	d, err := state.resolveValue()
	d, err = a.projectPhase(state, time.Now(), d, err)
	state.finalizeHealth()
	return state, d, counts, err
}

func TestFrozenLogsRangeChecksCombinedValueLimit(t *testing.T) {
	for _, extra := range []int{0, 1} {
		t.Run(fmt.Sprintf("extra-%d", extra), func(t *testing.T) {
			headers, hashes := rangeReceiveChain(t)
			// Root + two rows, each with nine official values and one vendor
			// array: 23 containers/scalars before the vendor null elements.
			n := jsonsafe.MaxValues - 23 + extra
			nulls := func(n int) string { return "[" + strings.Repeat("null,", n-1) + "null]" }
			peer := &rangeReceivePeer{headers: headers, chunks: map[string]json.RawMessage{
				hashes[0]: json.RawMessage("[" + rangeReceiveRow(1, hashes[0], nulls(n/2)) + "]"),
				hashes[1]: json.RawMessage("[" + rangeReceiveRow(2, hashes[1], nulls(n-n/2)) + "]"),
			}}
			state, d, processed, err := runRangeReceive(t, hashes, []*rangeReceivePeer{peer}, ReceiveLimits{}, true, nil)
			if peer.logCount() != 3 {
				t.Fatalf("range omitted a chunk: %v", peer.logCount())
			}
			if extra == 0 {
				if err != nil || len(d.Value) == 0 || processed[0] != 1 {
					t.Fatalf("exact value boundary: %v processed=%v", err, processed)
				}
			} else {
				cause := adjudication.SourceCause(state.slots[0].sourceFacts(), false)
				facts := state.slots[0].sourceFacts()
				if !errors.Is(err, rpc.ErrNoValidResponse) || !errors.Is(cause, rpc.ErrMalformedResponse) || !errors.Is(cause, jsonsafe.ErrTooManyValues) || processed[0] != 0 || len(d.Value) != 0 || facts.Exchange.Progress != rpc.ExchangeCompleted || facts.Exchange.HTTPStatus != 200 || facts.Exchange.Cause != nil || facts.Answer.Kind != rpc.AnswerResult {
					t.Fatalf("combined values entered Process or lost real exchange: %v / %v processed=%v facts=%+v", err, cause, processed, facts)
				}
			}
		})
	}
}

func TestFrozenLogsRangeReceiveByteAndRetainedBoundaries(t *testing.T) {
	for _, kind := range []string{"byte-exact", "byte-plus-one", "retained"} {
		t.Run(kind, func(t *testing.T) {
			headers, hashes := rangeReceiveChain(t)
			peer := &rangeReceivePeer{headers: headers, chunks: make(map[string]json.RawMessage)}
			switch kind {
			case "byte-exact":
				padding := int(jsonsafe.MaxBodyBytes) - len(rangeReceiveRow(1, hashes[0], `""`)) - 2
				peer.chunks[hashes[0]] = json.RawMessage("[" + rangeReceiveRow(1, hashes[0], `"`+strings.Repeat("x", padding)+`"`) + "]")
			case "byte-plus-one":
				padding := int(jsonsafe.MaxBodyBytes) - len(rangeReceiveRow(1, hashes[0], `""`)) - len(rangeReceiveRow(2, hashes[1], `""`)) - 3 + 1
				peer.chunks[hashes[0]] = json.RawMessage("[" + rangeReceiveRow(1, hashes[0], `"`+strings.Repeat("x", padding/2)+`"`) + "]")
				peer.chunks[hashes[1]] = json.RawMessage("[" + rangeReceiveRow(2, hashes[1], `"`+strings.Repeat("x", padding-padding/2)+`"`) + "]")
			case "retained":
				for i := range 2 {
					peer.chunks[hashes[i]] = json.RawMessage(strings.Repeat(" ", int(jsonsafe.MaxBodyBytes)/2) + "[" + rangeReceiveRow(i+1, hashes[i], `0`) + "]")
				}
			}
			state, d, processed, err := runRangeReceive(t, hashes, []*rangeReceivePeer{peer}, ReceiveLimits{}, false, func(v jsonsafe.Value) {
				if kind == "byte-exact" && int64(len(v.Raw())) != jsonsafe.MaxBodyBytes {
					t.Fatalf("exact bytes=%d", len(v.Raw()))
				}
			})
			facts := state.slots[0].sourceFacts()
			h := state.slots[0].Src.Health()
			if kind == "byte-exact" {
				if err != nil || processed[0] != 1 || len(d.Value) == 0 || peer.logCount() != 3 {
					t.Fatalf("exact byte boundary: %v processed=%v chunks=%v", err, processed, peer.logCount())
				}
			} else {
				cause := adjudication.SourceCause(facts, false)
				want := rpc.ErrMalformedResponse
				if kind == "retained" {
					want = rpc.ErrMemoryBudget
				}
				if !errors.Is(cause, want) || processed[0] != 0 || len(d.Value) != 0 || facts.Exchange.Progress != rpc.ExchangeCompleted || facts.Exchange.HTTPStatus != 200 || facts.Exchange.Cause != nil || facts.Answer.Kind != rpc.AnswerResult {
					t.Fatalf("range failure lost ownership: %v facts=%+v processed=%v", err, facts, processed)
				}
				if kind == "retained" && (h.Failures != 0 || h.Successes != 0) || kind == "byte-plus-one" && h.Failures != 1 {
					t.Fatalf("failure health=%+v", h)
				}
			}
		})
	}
}

func TestFrozenLogsRangeReceivePreservesTokensAndOrder(t *testing.T) {
	headers, hashes := rangeReceiveChain(t)
	tokens := []string{`{ "n":1.0, "s":"\u0061", "a":[ true, { "x":2 } ] }`, `{"n":1.0,"s":"a","a":[true,{"x":2}]}`}
	var official json.RawMessage
	for _, token := range tokens {
		peer := &rangeReceivePeer{headers: headers, chunks: map[string]json.RawMessage{hashes[0]: json.RawMessage("[" + rangeReceiveRow(1, hashes[0], token) + "]"), hashes[2]: json.RawMessage("[" + rangeReceiveRow(3, hashes[2], token) + "]")}}
		_, d, counts, err := runRangeReceive(t, hashes, []*rangeReceivePeer{peer}, ReceiveLimits{}, true, func(v jsonsafe.Value) {
			var heights []string
			if err := v.Elements(func(_ int, row jsonsafe.Value) error {
				return row.Members(func(name string, value jsonsafe.Value) error {
					switch name {
					case "blockNumber":
						heights = append(heights, string(value.Raw()))
					case "vendor":
						if !bytes.Equal(value.Raw(), []byte(token)) {
							t.Fatalf("receiver changed unknown token: %s", value.Raw())
						}
					}
					return nil
				})
			}); err != nil {
				t.Fatal(err)
			}
			if strings.Join(heights, ",") != `"0x1","0x3"` {
				t.Fatalf("receiver changed range order or empty-block semantics: %v", heights)
			}
		})
		if err != nil || counts[0] != 1 || peer.logCount() != 3 || d.Extensions == nil {
			t.Fatalf("token range: %v counts=%v", err, counts)
		}
		if official == nil {
			official = d.Value
		} else if !bytes.Equal(official, d.Value) {
			t.Fatal("unknown token spelling changed the canonical official result")
		}
		for _, path := range []string{"/0/vendor", "/1/vendor"} {
			found := false
			for _, field := range d.Extensions.Fields {
				if field.Path == path && bytes.Equal(field.Value, []byte(token)) {
					found = true
				}
			}
			if !found {
				t.Fatalf("lost exact extension %s", path)
			}
		}
	}
	peer := &rangeReceivePeer{headers: headers}
	_, d, counts, err := runRangeReceive(t, hashes, []*rangeReceivePeer{peer}, ReceiveLimits{}, true, nil)
	if err != nil || string(d.Value) != "[]" || counts[0] != 1 || peer.logCount() != 3 {
		t.Fatalf("empty range: %s %v %v", d.Value, err, counts)
	}
}

func TestFrozenLogsRangeConcurrentClaimsAndMajorityCleanup(t *testing.T) {
	headers, hashes := rangeReceiveChain(t)
	peers := []*rangeReceivePeer{{headers: headers}, {headers: headers}, {headers: headers}}
	started := make(chan struct{}, 2)
	resume := make(chan struct{})
	late := make(chan struct{})
	joined := make(chan error, 1)
	wait := func(ctx context.Context, ch <-chan struct{}) {
		select {
		case <-ch:
		case <-ctx.Done():
			t.Errorf("range barrier canceled: %v", context.Cause(ctx))
		}
	}
	// Hold B and C in their first chunk until A enters Process. Their next
	// claims then run concurrently with the coordinator's first canStop.
	peers[0].beforeLog = func(ctx context.Context, hash string) {
		if hash == hashes[0] {
			wait(ctx, started)
			wait(ctx, started)
		}
	}
	for i := 1; i < len(peers); i++ {
		peers[i].beforeLog = func(ctx context.Context, hash string) {
			switch hash {
			case hashes[2]:
				started <- struct{}{}
				wait(ctx, resume)
			case hashes[1]:
				if i == 2 {
					close(late)
					<-ctx.Done()
					joined <- context.Cause(ctx)
				} else {
					// B can establish the majority only once C is in flight.
					wait(ctx, late)
				}
			}
		}
	}
	limits := receiveLimitsForTests()
	limits.Request.MaxDependencies = 6 // one header and one log request per height
	release := sync.OnceFunc(func() { close(resume) })
	state, d, processed, err := runRangeReceive(t, hashes, peers, limits, false, func(jsonsafe.Value) { release() })
	if err != nil || d.Status != rpc.Corroborated || string(d.Value) != "[]" || len(d.Support) != 2 || len(d.Sources) != 3 || d.Representative != state.slots[0].Src.Ref() {
		t.Fatalf("range majority: %+v, %v", d, err)
	}
	select {
	case cause := <-joined:
		if !errors.Is(cause, rpc.ErrDecisionComplete) {
			t.Fatalf("late dependency canceled by %v", cause)
		}
	default:
		t.Fatal("range returned before the late dependency exited")
	}
	for i, want := range []int{3, 3, 2} {
		if got := peers[i].logCount(); got != want || state.slots[i].dependencyUsage.calls != uint64(2*want) {
			t.Fatalf("source %d: chunks=%d claims=%d", i, got, state.slots[i].dependencyUsage.calls)
		}
	}
	if source := d.Sources[2]; processed[0] != 1 || processed[1] != 1 || processed[2] != 0 || !source.Attempted || source.Answer.Kind != rpc.AnswerUnassessed || !errors.Is(source.Exchange.Cause, rpc.ErrDecisionComplete) {
		t.Fatalf("late chunk crossed cutoff: processed=%v source=%+v", processed, source)
	}
}

func TestResponseHealthCompositeFailureFactsAndFixedBasis(t *testing.T) {
	for _, kind := range []string{"chunk-json", "chunk-shape", "path", "http", "protocol", "local-budget"} {
		t.Run(kind, func(t *testing.T) {
			headers, hashes := rangeReceiveChain(t)
			badHeaders := make(map[string]json.RawMessage, len(headers))
			for hash, raw := range headers {
				badHeaders[hash] = raw
			}
			bad := &rangeReceivePeer{headers: badHeaders, chunks: make(map[string]json.RawMessage)}
			limits := ReceiveLimits{}
			want := rpc.ErrMalformedResponse
			switch kind {
			case "chunk-json":
				bad.chunks[hashes[2]] = json.RawMessage(`[{"x":1,"x":2}]`)
			case "chunk-shape":
				bad.chunks[hashes[2]] = json.RawMessage(`[{"vendor":0}]`)
			case "path":
				bad.headers[hashes[1]] = headers[hashes[0]]
				want = rpc.ErrAnchorMismatch
			case "http":
				bad.httpFailure = true
			case "protocol":
				bad.protocolFailure = true
			case "local-budget":
				var budget int64 = 1024
				for _, raw := range headers {
					budget += int64(len(raw))
				}
				limits = ReceiveLimits{MaxRetainedResponseBytes: budget}
				bad.chunks[hashes[2]] = json.RawMessage("[" + rangeReceiveRow(3, hashes[2], `"`+strings.Repeat("x", int(budget))+`"`) + "]")
				want = rpc.ErrMemoryBudget
			}
			peers := []*rangeReceivePeer{bad, {headers: headers}, {headers: headers}}
			state, d, counts, err := runRangeReceive(t, hashes, peers, limits, true, nil)
			if err != nil || d.Status != rpc.Corroborated || d.Adjudication.Basis != 3 || d.Adjudication.Required != 2 || len(d.Support) != 2 || len(d.Participants) != 3 || counts[0] != 0 || counts[1] != 1 || counts[2] != 1 {
				t.Fatalf("minority failure ended round: %v decision=%+v processed=%v", err, d, counts)
			}
			facts := d.Sources[0]
			cause := adjudication.SourceCause(facts, false)
			h := state.slots[0].Src.Health()
			if kind == "http" {
				var status rpc.HTTPStatusError
				// The empty 503 body was read completely. Completed describes
				// that exchange, not a successful status or a protocol answer.
				if facts.Exchange.Progress != rpc.ExchangeCompleted || facts.Exchange.HTTPStatus != 503 || !errors.As(cause, &status) || status.HTTPStatusCode() != 503 || facts.Answer.Kind != rpc.AnswerUnassessed || h.Failures != 1 || h.Successes != 0 {
					t.Fatalf("HTTP chunk facts lost: %+v health=%+v", facts, h)
				}
			} else if kind == "protocol" {
				var protocol rpc.ProtocolError
				if facts.Exchange.Progress != rpc.ExchangeCompleted || facts.Exchange.HTTPStatus != 200 || facts.Exchange.Cause != nil || facts.Answer.Kind != rpc.AnswerProtocolError || !errors.As(cause, &protocol) || protocol.ErrorCode() != -32602 || h.Successes != 1 || h.Failures != 0 {
					t.Fatalf("protocol chunk facts lost: %+v health=%+v", facts, h)
				}
			} else if kind == "local-budget" {
				// The HTTP reader itself stopped at its local ceiling: no
				// complete answer was received, but status 200 was observed.
				if !errors.Is(cause, want) || facts.Exchange.Progress != rpc.ExchangeResponded || facts.Exchange.HTTPStatus != 200 || facts.Exchange.Cause == nil || facts.Answer.Kind != rpc.AnswerUnassessed || h.Successes != 0 || h.Failures != 0 {
					t.Fatalf("local HTTP cap facts lost: %+v health=%+v", facts, h)
				}
			} else {
				if !errors.Is(cause, want) || facts.Exchange.Progress != rpc.ExchangeCompleted || facts.Exchange.HTTPStatus != 200 || facts.Exchange.Cause != nil || facts.Answer.Kind != rpc.AnswerResult {
					t.Fatalf("method/local cause became exchange: %+v / %v", facts, cause)
				}
				if kind == "chunk-json" && !errors.Is(cause, jsonsafe.ErrDuplicateKey) {
					t.Fatalf("lost chunk safety cause: %v", cause)
				}
				if (kind == "chunk-json" || kind == "chunk-shape") && h.Failures != 1 || kind == "path" && (h.Successes != 1 || h.Failures != 0) {
					t.Fatalf("wrong composite health: %+v", h)
				}
			}
			if state.slots[0].summary == nil || state.slots[0].Response.Answer.Result != nil || state.slots[0].Emission.Summary != nil {
				t.Fatal("failure retained a body or parallel summary")
			}
		})
	}
}
