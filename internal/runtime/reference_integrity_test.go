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
	release  chan struct{}
	calls    atomic.Int32
}

func (c *integrityTransport) ChainID(context.Context) (*big.Int, error) { return big.NewInt(1), nil }
func (c *integrityTransport) Close()                                    {}
func (c *integrityTransport) Call(_ context.Context, _ string, _ ...any) rpc.Response {
	c.calls.Add(1)
	<-c.release
	return c.response.Clone()
}

type integrityDialer map[string]*integrityTransport

func (d integrityDialer) DialContext(_ context.Context, endpoint string) (transport.Transport, error) {
	return d[endpoint], nil
}

func TestReferenceInternalMinorityCannotHideBehindMajority(t *testing.T) {
	raw, _ := equivHeader(t, 100, "0x1")
	for _, broken := range []rpc.Response{
		{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: rpc.ErrInvalidOutcome}},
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
						if ref := round.reference; ref.Status != rpc.Unknown || ref.Hash != "" || ref.Adjudication.Reason != rpc.ReasonInternalFailure || len(ref.Sources) != 3 {
							t.Errorf("corruption hidden: %+v / %v", ref, err)
						}
						done <- err
					}()
					for _, i := range order {
						close(dialer[members[i].URL].release)
						synctest.Wait()
					}
					want := error(rpc.ErrInvalidOutcome)
					if broken.Answer.Kind == rpc.AnswerResult {
						want = rpc.ErrInvalidResponseState
					}
					if err := <-done; !errors.Is(err, want) {
						t.Fatalf("internal cause lost: %v", err)
					}
					if len(recorder.events) != 1 || recorder.events[0].Status != "failed" {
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
