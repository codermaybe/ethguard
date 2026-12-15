package pool

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/rpc"
)

// drainReadStream keeps completion order and leaves per-source errors on the
// emissions. Tests that defer health still own the final accounting.
func (p *Pool) drainReadStream(ctx context.Context, method string, params []any, opts CollectOptions) ([]Emission, error) {
	stream, err := p.StreamMemberResponses(ctx, method, params, opts)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	emissions := make([]Emission, 0, cap(stream.Results()))
	for emission := range stream.Results() {
		emissions = append(emissions, emission)
	}
	return emissions, stream.Err()
}

func emissionForSource(t testing.TB, emissions []Emission, src *Source) Emission {
	t.Helper()
	var found Emission
	for _, em := range emissions {
		if em.Src == src {
			if found.Src != nil {
				t.Fatalf("duplicate result for %s", src.ID())
			}
			found = em
		}
	}
	if found.Src == nil {
		t.Fatalf("missing result for %s", src.ID())
	}
	return found
}

func TestReadStreamReturnsOneEmissionPerMember(t *testing.T) {
	f := newBenchFleet(t, 3)
	ems, err := f.p.drainReadStream(t.Context(), "eth_blockNumber", nil, CollectOptions{})
	if err != nil || len(ems) != len(f.members) {
		t.Fatalf("emissions=%+v err=%v", ems, err)
	}
	for _, src := range f.members {
		em := emissionForSource(t, ems, src)
		if em.Response.Err() != nil || !em.Attempted {
			t.Fatalf("member not attempted cleanly: %+v", em)
		}
	}
}

func TestBlockNumbersDoNotChangeMemberScheduling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		heights := []string{`"0x1"`, `"0x64"`, `"0x65"`}
		fleet := newBenchFleet(t, len(heights))
		for index, height := range heights {
			fleet.transports[index].result = json.RawMessage(height)
		}
		ctx := t.Context()
		emissions, err := fleet.p.Collect(ctx, "eth_blockNumber", nil, CollectOptions{})
		if err != nil || len(emissions) != len(heights) {
			t.Fatalf("block numbers: %+v, err=%v", emissions, err)
		}
		time.Sleep(time.Minute)
		for index, src := range fleet.members {
			if emissions[index].Src != src || string(emissions[index].Response.Answer.Result) != heights[index] {
				t.Fatalf("wrong block number for %s: %+v", src.ID(), emissions[index])
			}
			if calls := fleet.transports[index].requests.Load(); calls != 1 {
				t.Fatalf("%s made %d calls for one request", src.ID(), calls)
			}
			if health := src.Health(); health.Successes != 1 || health.Failures != 0 || health.TipHeight != 0 || !health.TipObservedAt.IsZero() {
				t.Fatalf("unexpected health for %s: %+v", src.ID(), health)
			}
		}
		for _, tag := range []string{"latest", "safe", "finalized"} {
			emissions, err := fleet.p.drainReadStream(ctx, "eth_getBlockByNumber", []any{tag, false}, CollectOptions{Sources: fleet.members, MaxConcurrent: 1})
			if err != nil || len(emissions) != len(fleet.members) {
				t.Fatalf("%s basis: %+v, err=%v", tag, emissions, err)
			}
			for _, src := range fleet.members {
				if emission := emissionForSource(t, emissions, src); !emission.Attempted || emission.Response.Err() != nil {
					t.Fatalf("%s member %s: %+v", tag, src.ID(), emission)
				}
			}
		}
		emissions, err = fleet.p.Forward(ctx, "eth_blockNumber", nil, CollectOptions{})
		if err != nil || len(emissions) != 1 || emissions[0].Src != fleet.members[0] || !emissions[0].Attempted {
			t.Fatalf("forward skipped the first member: %+v, err=%v", emissions, err)
		}
	})
}

// The caller's budget expires before the next half-open attempt. Each cooling
// member keeps its slot without a wire request or a new health observation.
func TestReadStreamKeepsCoolingMemberInBasis(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newBenchFleet(t, 2)
		for _, src := range f.members {
			for range eligibleFailureThreshold {
				src.stats.observeFailure(errors.New("down"))
			}
		}
		ems, err := f.p.drainReadStream(t.Context(), "eth_blockNumber", nil, CollectOptions{Timeout: 500 * time.Millisecond})
		if !errors.Is(err, context.DeadlineExceeded) || len(ems) != len(f.members) {
			t.Fatalf("emissions=%+v err=%v", ems, err)
		}
		for i, src := range f.members {
			em := emissionForSource(t, ems, src)
			if em.Attempted || !errors.Is(em.Response.Err(), context.DeadlineExceeded) || f.transports[i].requests.Load() != 0 {
				t.Fatalf("cooldown bypassed: %+v", em)
			}
			if h := src.Health(); h.Failures != eligibleFailureThreshold || h.Successes != 0 {
				t.Fatalf("waiting changed health: %+v", h)
			}
		}
	})
}

func TestReadStreamRejectsEmptyBasisAndSourceIDs(t *testing.T) {
	p := testPool(t, 0)
	if _, err := p.drainReadStream(t.Context(), "eth_blockNumber", nil, CollectOptions{}); !errors.Is(err, ErrNoEligibleSource) {
		t.Fatalf("empty basis: %v", err)
	}
	src, err := p.join("a", "https://a.example")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.drainReadStream(t.Context(), "eth_blockNumber", nil, CollectOptions{SourceIDs: []string{src.ID()}}); err == nil {
		t.Fatal("accepted SourceIDs instead of a frozen voting basis")
	}
}

func TestReadStreamPreservesIdentityGate(t *testing.T) {
	peer := &contractTransport{chainID: big.NewInt(1)}
	p := testPool(t, 5, WithDialer(&contractDialer{transport: peer}))
	src, err := p.join("a", "https://a.example")
	if err != nil {
		t.Fatal(err)
	}
	for _, attempted := range []bool{true, false} {
		ems, err := p.drainReadStream(t.Context(), "eth_blockNumber", nil, CollectOptions{})
		if err != nil || len(ems) != 1 || ems[0].Src != src || ems[0].Attempted != attempted || !errors.Is(ems[0].Response.Err(), ErrChainIDMismatch) {
			t.Fatalf("want identity rejection attempted=%v, got %+v err=%v", attempted, ems, err)
		}
	}
	if calls, probes, _ := peer.counts(); calls != 0 || probes != 1 {
		t.Fatalf("identity failure allowed repeated contact: calls=%d probes=%d", calls, probes)
	}
}

func TestReadStreamTimeoutPreservesCompletedAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fast := &recoveryPeer{call: func(context.Context, string, ...any) rpc.Response { return recoveredAnswer() }}
		slow := &recoveryPeer{call: func(ctx context.Context, _ string, _ ...any) rpc.Response {
			<-ctx.Done()
			return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: ctx.Err()}}
		}}
		p, err := NewWithMembers(0, []Member{
			{Name: "fast", URL: "https://fast.example", Dialer: &contractDialer{transport: fast}},
			{Name: "slow", URL: "https://slow.example", Dialer: &contractDialer{transport: slow}},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		members := p.VotingMembers()
		ems, err := p.drainReadStream(t.Context(), "eth_blockNumber", nil, CollectOptions{Timeout: 150 * time.Millisecond})
		if !errors.Is(err, context.DeadlineExceeded) || len(ems) != 2 {
			t.Fatalf("emissions=%+v err=%v", ems, err)
		}
		if em := emissionForSource(t, ems, members[0]); !em.Attempted || em.Response.Err() != nil || string(em.Response.Answer.Result) != `"0x1"` {
			t.Fatalf("lost fast answer: %+v", em)
		}
		if em := emissionForSource(t, ems, members[1]); !em.Attempted || !errors.Is(em.Response.Err(), context.DeadlineExceeded) {
			t.Fatalf("lost slow deadline: %+v", em)
		}
	})
}

func TestReadStreamClosedMemberKeepsItsSlotAndFailsClosed(t *testing.T) {
	f := newBenchFleet(t, 2)
	f.members[0].close()
	ems, err := f.p.drainReadStream(t.Context(), "eth_blockNumber", nil, CollectOptions{Sources: f.members})
	if err != nil || len(ems) != 2 {
		t.Fatalf("emissions=%+v err=%v", ems, err)
	}
	if em := emissionForSource(t, ems, f.members[0]); em.Attempted || !errors.Is(em.Response.Err(), ErrClosed) {
		t.Fatalf("closed member: %+v", em)
	}
	if em := emissionForSource(t, ems, f.members[1]); em.Response.Err() != nil || !em.Attempted {
		t.Fatalf("live member: %+v", em)
	}
}
