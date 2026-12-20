package runtime

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

type integrityTransport struct {
	response rpc.Response
	head     *rpc.Response
	release  chan struct{}
	calls    atomic.Int32
}

func (c *integrityTransport) ChainID(context.Context) (*big.Int, error) { return big.NewInt(1), nil }
func (c *integrityTransport) Close()                                    {}
func (c *integrityTransport) Call(_ context.Context, method string, _ ...any) rpc.Response {
	if method == "eth_getBlockByNumber" && c.head != nil {
		return c.head.Clone()
	}
	c.calls.Add(1)
	<-c.release
	return c.response.Clone()
}

type integrityDialer map[string]*integrityTransport

func (d integrityDialer) DialContext(_ context.Context, endpoint string) (transport.Transport, error) {
	return d[endpoint], nil
}

func TestManagedSourceStructuralFailurePreservesInternalCause(t *testing.T) {
	released := make(chan struct{})
	close(released)
	url := "http://direct-integrity.test"
	original := errors.New("adapter-original")
	dialer := integrityDialer{url: &integrityTransport{release: released, response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200, Cause: original}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: []byte(`null`), RPCError: &rpc.RPCError{Code: -32000}}}}}
	p, err := pool.NewWithMembers(0, []pool.Member{{Name: "a", URL: url}}, pool.WithDialer(dialer))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	source := p.VotingMembers()[0]
	response := source.Call(t.Context(), "eth_getBlockByHash")
	if response.Validate() != nil || !errors.Is(response.Err(), rpc.ErrInvalidOutcome) || !errors.Is(response.Err(), rpc.ErrInvalidResponseState) || !errors.Is(response.Err(), original) || response.Exchange.Progress != rpc.ExchangeCompleted || response.Exchange.HTTPStatus != 200 {
		t.Fatalf("direct handoff: %+v / %v", response, response.Err())
	}
	if h := source.Health(); h.Failures != 0 || h.Successes != 0 || h.RequestInFlight != 0 {
		t.Fatalf("internal handoff health: %+v", h)
	}
}

type referenceProtocolCause struct{ code int }

func (e referenceProtocolCause) Error() string  { return "original protocol cause" }
func (e referenceProtocolCause) ErrorCode() int { return e.code }

func TestReferenceParentStructuralFailureCannotHideBehindSupplier(t *testing.T) {
	root, hash := equivHeader(t, 0, "0x1")
	parent, parentHash := equivHeader(t, 1, hash)
	child, _ := equivHeader(t, 2, parentHash)
	synctest.Test(t, func(t *testing.T) {
		result := func(raw []byte) rpc.Response {
			return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}
		}
		dialer := integrityDialer{}
		members := make([]pool.Member, 3)
		for i := range members {
			url := fmt.Sprintf("http://parent-integrity-%d.test", i)
			members[i] = pool.Member{Name: fmt.Sprint(i), URL: url}
			head := result(child)
			if i == 0 {
				head = result(root)
			} else if i == 2 {
				head = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerInvalid, Cause: rpc.ErrMalformedResponse}}
			}
			dialer[url] = &integrityTransport{head: &head, release: make(chan struct{}), response: result(parent)}
		}
		// This is a shape-valid transport result with an internal adapter
		// sentinel mixed with a protocol cause; protocol detection must not
		// downgrade the structural failure.
		original := referenceProtocolCause{code: -32000}
		dialer[members[0].URL].response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.Join(rpc.ErrInvalidResponseState, original)}}
		p, err := pool.NewWithMembers(0, members, pool.WithDialer(dialer))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		type parentRoundResult struct {
			reference rpc.ReferenceEvidence
			err       error
		}
		done := make(chan parentRoundResult, 1)
		go func() {
			round, err := NewStrictHeadEstablishment(p, nil, 0).establish(t.Context(), p.VotingMembers(), read.FreezeBasis(p.VotingMembers(), adjudication.Corroboration{Floor: 2}), "latest", adjudication.ReferencePurposeBusiness)
			if ref := round.reference; ref.Status != rpc.Unknown || ref.Hash != "" || ref.Adjudication.Reason != rpc.ReasonInternalFailure {
				t.Errorf("parent corruption hidden: %+v / %v", ref, err)
			}
			done <- parentRoundResult{reference: round.reference, err: err}
		}()
		// A supplier waiting for its pacing timer is already quiescent. Hand
		// the failure to the transport before letting a success cancel peers.
		broken := dialer[members[0].URL]
		broken.release <- struct{}{}
		close(broken.release)
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("first supplier failure ended round: %v", err)
		default:
		}
		close(dialer[members[1].URL].release)
		close(dialer[members[2].URL].release)
		roundResult := <-done
		if !errors.Is(roundResult.err, rpc.ErrInvalidResponseState) || !errors.Is(roundResult.err, original) {
			t.Fatalf("parent internal cause lost: %v", roundResult.err)
		}
		for _, fault := range roundResult.reference.SourceFaults {
			if fault.Source.ID == members[0].URL && errors.Is(fault.Err, rpc.ErrInvalidOutcome) {
				t.Fatalf("parent supplier corruption blamed provider: %+v", fault)
			}
		}
		if len(roundResult.reference.Faults) == 0 {
			t.Fatalf("parent internal cause missing from decision faults: %+v", roundResult.reference)
		}
		if calls := dialer[members[0].URL].calls.Load(); calls != 1 {
			t.Fatalf("broken supplier calls: %d", calls)
		}
		for _, conn := range dialer {
			if conn.calls.Load() > 1 {
				t.Fatalf("parent supplier retried: %d", conn.calls.Load())
			}
		}
		for i, source := range p.VotingMembers() {
			wantFailures := uint64(0)
			if i == 2 {
				wantFailures = 1
			}
			if h := source.Health(); h.Failures != wantFailures || h.RequestInFlight != 0 {
				t.Fatalf("parent health/work: %+v", h)
			}
		}
	})
}

func TestReferenceInternalMinorityCannotHideBehindMajority(t *testing.T) {
	raw, _ := equivHeader(t, 100, "0x1")
	for _, broken := range []rpc.Response{
		{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: rpc.ErrInvalidOutcome}},
		{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: rpc.ErrInvalidResponseState}},
		{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw, RPCError: &rpc.RPCError{Code: -32000, Message: "inconsistent"}}},
	} {
		for _, order := range [][3]int{{0, 1, 2}, {1, 0, 2}} {
			t.Run(fmt.Sprint(broken.Answer.Kind, order), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					dialer := integrityDialer{}
					members := make([]pool.Member, 3)
					for i := range members {
						url := fmt.Sprintf("http://reference-integrity-%d.test", i)
						members[i] = pool.Member{Name: fmt.Sprint(i), URL: url}
						dialer[url] = &integrityTransport{release: make(chan struct{}), response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}}
					}
					dialer[members[0].URL].response = broken
					p, err := pool.NewWithMembers(0, members, pool.WithDialer(dialer))
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(p.Close)
					recorder := &cutoffRecorder{}
					done := make(chan error, 1)
					go func() {
						round, err := NewStrictHeadEstablishment(p, recorder, 0).establish(t.Context(), p.VotingMembers(), read.FreezeBasis(p.VotingMembers(), adjudication.Corroboration{Floor: 2}), "latest", adjudication.ReferencePurposeBusiness)
						ref := round.reference
						if ref.Status != rpc.Unknown || ref.Hash != "" || ref.Adjudication.Reason != rpc.ReasonInternalFailure || len(ref.Sources) != 3 {
							t.Errorf("corruption hidden: %+v / %v", ref, err)
						}
						if len(ref.Support) != 2 || len(ref.Adjudication.Candidates) != 1 || len(ref.Adjudication.Candidates[0].Sources) != 2 {
							t.Errorf("valid initial tips were erased by internal minority: %+v", ref)
						}
						for _, fault := range round.reference.SourceFaults {
							if fault.Source.ID == members[0].URL && (errors.Is(fault.Err, rpc.ErrInvalidOutcome) || errors.Is(fault.Err, rpc.ErrInvalidResponseState)) {
								t.Errorf("internal reference response blamed provider: %+v", fault)
							}
						}
						if len(round.reference.CollectionFaults) != 0 {
							t.Errorf("single internal source error became collection failure: %+v", round.reference.CollectionFaults)
						}
						wantCause := rpc.ErrInvalidOutcome
						if errors.Is(broken.Exchange.Cause, rpc.ErrInvalidResponseState) {
							wantCause = rpc.ErrInvalidResponseState
						}
						if len(round.reference.Faults) != 1 || !errors.Is(round.reference.Faults[0], wantCause) {
							t.Errorf("internal source fault was projected more than once: %+v", round.reference.Faults)
						}
						done <- err
					}()
					for _, i := range order {
						close(dialer[members[i].URL].release)
						synctest.Wait()
					}
					want := rpc.ErrInvalidOutcome
					if errors.Is(broken.Exchange.Cause, rpc.ErrInvalidResponseState) || broken.Answer.Kind == rpc.AnswerResult {
						want = rpc.ErrInvalidResponseState
					}
					if err := <-done; !errors.Is(err, want) {
						t.Fatalf("internal cause lost: %v", err)
					}
					if len(recorder.events) != 1 || recorder.events[0].Status != "failed" || recorder.events[0].Faults != 1 {
						t.Fatalf("events: %+v", recorder.events)
					}
					for _, conn := range dialer {
						if conn.calls.Load() != 1 {
							t.Fatalf("internal response retried: %d", conn.calls.Load())
						}
					}
					for _, source := range p.VotingMembers() {
						if h := source.Health(); h.Failures != 0 || h.RequestInFlight != 0 {
							t.Fatalf("internal failure blamed provider or leaked work: %+v", h)
						}
					}
				})
			})
		}
	}
}
