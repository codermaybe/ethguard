package pool

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestResponseLimitStopsLocalRecoveryAndKeepsHealthNeutral(t *testing.T) {
	for _, tc := range []struct {
		route     string
		wireLimit int64
	}{
		{"stream", 0}, {"forward", 0}, {"dependency", 0},
		{"stream", 128}, {"forward", 128}, {"dependency", 128},
	} {
		t.Run(fmt.Sprintf("%s/wire=%d", tc.route, tc.wireLimit), func(t *testing.T) {
			first, second := rpctest.NewNode(0), rpctest.NewNode(0)
			t.Cleanup(first.Close)
			t.Cleanup(second.Close)
			first.Return("m", strings.Repeat("x", 4096))
			second.Return("m", "ok")
			p, err := NewWithMembers(0, []Member{{Name: "first", URL: first.URL()}, {Name: "second", URL: second.URL()}}, WithDialer(nativehttp.Dialer{BodyLimit: tc.wireLimit}))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)
			src := p.VotingMembers()[0]
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			opts := CollectOptions{ResponseLimit: 128, DeferHealth: true}
			var callErr error
			switch tc.route {
			case "stream":
				opts.Sources = []*Source{src}
				stream, err := p.StreamMemberResponses(ctx, "m", nil, opts)
				if err != nil {
					t.Fatal(err)
				}
				defer stream.Close()
				count := 0
				for emission := range stream.Results() {
					count++
					callErr = emission.Response.Err()
					emission.FinalizeHealth(callErr)
				}
				if count != 1 {
					t.Fatalf("got %d source emissions", count)
				}
			case "forward":
				emissions, err := p.Forward(ctx, "m", nil, opts)
				callErr = err
				if len(emissions) != 1 {
					t.Fatalf("local limit caused failover: %d emissions", len(emissions))
				}
				for _, emission := range emissions {
					emission.FinalizeHealth(emission.Response.Err())
				}
			case "dependency":
				callErr = p.CallSourceWithLimits(ctx, src, "m", nil, 128, 0).Err()
			}
			if !errors.Is(callErr, rpc.ErrMemoryBudget) {
				t.Fatalf("lost local budget cause: %v", callErr)
			}
			firstCalls, secondCalls := 0, 0
			for _, call := range first.Calls() {
				if call.Method == "m" {
					firstCalls++
				}
			}
			for _, call := range second.Calls() {
				if call.Method == "m" {
					secondCalls++
				}
			}
			if firstCalls != 1 || secondCalls != 0 {
				t.Fatalf("local cap retried or failed over: first=%d second=%d", firstCalls, secondCalls)
			}
			if h := src.Health(); h.Successes != 0 || h.Failures != 0 {
				t.Fatalf("local cap changed upstream health: %+v", h)
			}
		})
	}
}

func TestResponseLimitDoesNotExcludeAnotherSource(t *testing.T) {
	for _, wireLimit := range []int64{0, 128} {
		t.Run(fmt.Sprintf("wire=%d", wireLimit), func(t *testing.T) {
			large, valid := rpctest.NewNode(0), rpctest.NewNode(0)
			t.Cleanup(large.Close)
			t.Cleanup(valid.Close)
			large.Return("m", strings.Repeat("x", 4096))
			valid.Return("m", "ok")
			p, err := NewWithMembers(0, []Member{{Name: "large", URL: large.URL()}, {Name: "valid", URL: valid.URL()}}, WithDialer(nativehttp.Dialer{BodyLimit: wireLimit}))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)
			members := p.VotingMembers()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			stream, err := p.StreamMemberResponses(ctx, "m", nil, CollectOptions{Sources: members, ResponseLimit: 128, DeferHealth: true})
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			seen := make(map[*Source]bool)
			for emission := range stream.Results() {
				if seen[emission.Src] {
					t.Fatal("duplicate source emission")
				}
				seen[emission.Src] = true
				callErr := emission.Response.Err()
				emission.FinalizeHealth(callErr)
				switch emission.Src {
				case members[0]:
					if !errors.Is(callErr, rpc.ErrMemoryBudget) {
						t.Fatalf("large source error=%v", callErr)
					}
				case members[1]:
					if callErr != nil || string(emission.Response.Answer.Result) != `"ok"` {
						t.Fatalf("valid source response=%+v", emission.Response)
					}
				default:
					t.Fatal("unexpected source emission")
				}
			}
			if err := stream.Err(); err != nil || len(seen) != 2 {
				t.Fatalf("stream error=%v sources=%d", err, len(seen))
			}
			if h := members[0].Health(); h.Successes != 0 || h.Failures != 0 {
				t.Fatalf("local cap changed source health: %+v", h)
			}
			if h := members[1].Health(); h.Successes != 1 || h.Failures != 0 {
				t.Fatalf("valid source health=%+v", h)
			}
			for i, node := range []*rpctest.Node{large, valid} {
				calls := 0
				for _, call := range node.Calls() {
					if call.Method == "m" {
						calls++
					}
				}
				if calls != 1 {
					t.Fatalf("source %d calls=%d, want 1", i, calls)
				}
			}
		})
	}
}
