package pool

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestResponseLimitStopsLocalRecoveryAndKeepsHealthNeutral(t *testing.T) {
	for _, route := range []string{"stream", "forward", "dependency"} {
		t.Run(route, func(t *testing.T) {
			first, second := rpctest.NewNode(0), rpctest.NewNode(0)
			t.Cleanup(first.Close)
			t.Cleanup(second.Close)
			first.Return("m", strings.Repeat("x", 4096))
			second.Return("m", "ok")
			p, err := NewWithMembers(0, []Member{{Name: "first", URL: first.URL()}, {Name: "second", URL: second.URL()}}, WithDialer(nativehttp.NewDialer()))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)
			src := p.VotingMembers()[0]
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			opts := CollectOptions{ResponseLimit: 128, DeferHealth: true}
			var callErr error
			switch route {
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
				_, callErr = p.CallSourceBounded(ctx, src, "m", nil, 128)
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
