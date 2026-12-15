package ethguard_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/verification/testkit/adjudicationfixture"
	"github.com/codermaybe/ethguard/rpc"
)

// Regression counterexamples added during T01 acceptance review.
func TestReviewDecoratedMethods(t *testing.T) {
	cases := []struct {
		name   string
		params []any
	}{
		{methods.MethodGetBlockReceipts, []any{"0x1"}},
		{methods.MethodGetLogs, []any{map[string]any{"fromBlock": "0x1", "toBlock": "0x1"}}},
		{methods.MethodFeeHistory, []any{"0x1", "0x1", []float64{}}},
	}
	for _, tc := range cases {
		t.Run(tc.name+"/runtime-mode", func(t *testing.T) {
			c, nodes := fleet(t, 1, 0, 3)
			for _, n := range nodes {
				n.Return(tc.name, []any{})
			}
			nodes[2].Return(tc.name, []any{map[string]any{"different": true}})
			d, err := callDecision(c.Call(context.Background(), tc.name, tc.params...))
			if err == nil && d.Status == rpc.Corroborated && len(d.Faults) == 0 && !errors.Is(d.Sources[2].Exchange.Cause, rpc.ErrDecisionComplete) && !errors.Is(d.Sources[2].Answer.Interpretation.Cause, rpc.ErrDecisionComplete) {
				t.Fatalf("malformed source was not recorded: %+v", d)
			}
		})
		t.Run(tc.name+"/fixed-members", func(t *testing.T) {
			c, nodes := fleet(t, 1, 0, 5)
			for _, n := range nodes {
				n.Return(tc.name, []any{})
			}
			for _, n := range nodes[:3] {
				n.Fail(methods.MethodChainID, -32700, "outage")
			}
			for i := 0; i < 3; i++ {
				_, _ = c.Call(context.Background(), methods.MethodChainID)
			}
			for _, n := range nodes[:3] {
				n.Fail(tc.name, -32603, "continued outage")
				n.Fail(methods.MethodGetBlockByNumber, -32603, "continued outage")
			}
			d, err := callDecision(c.Call(context.Background(), tc.name, tc.params...))
			participants := d.Participants
			if d.Reference != nil {
				participants = d.Reference.Participants
			}
			if len(participants) != 5 || (err == nil && d.Status == rpc.Corroborated && len(d.Faults) == 0) {
				t.Fatalf("2-of-5 basis lost: %+v %v", d, err)
			}
		})
	}
}

func TestReviewDuplicateObservationCannotCorroborate(t *testing.T) {
	p := adjudicationfixture.Strict(rpc.EncodeCanonicalJSON)
	source := rpc.SourceRef{ID: "same", Name: "same", URL: "https://same.example"}
	obs := rpc.Observation{Attempted: true, Source: source, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"0x1"`)}}}
	d, err := adjudication.ResolveObservations(context.Background(), p, &adjudication.Corroboration{Floor: 2}, false, rpc.Request{}, []rpc.Observation{obs, obs})
	if err == nil && d.Decision.Status == rpc.Corroborated {
		t.Fatalf("one source counted twice: %+v", d)
	}
}

func TestReviewAllGatedKeepsEvidence(t *testing.T) {
	c, nodes := fleet(t, 1, 0, 3)
	for _, n := range nodes {
		n.Fail(methods.MethodChainID, -32700, "outage")
	}
	for i := 0; i < 3; i++ {
		_, _ = c.Call(context.Background(), methods.MethodChainID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	d, err := callDecision(c.Call(ctx, methods.MethodChainID))
	if err == nil || len(d.Participants) != 3 || d.Adjudication.Required != 2 || d.Status == rpc.Corroborated {
		t.Fatalf("all-gated basis disappeared: %+v %v", d, err)
	}
}
