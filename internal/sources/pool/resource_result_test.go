package pool

import (
	"context"
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

func TestResourceFanoutPreservesCauseAndPrecedence(t *testing.T) {
	local := &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}
	response := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 200, Cause: local}}
	for _, first := range []bool{false, true} {
		got := fanoutVerdict([]Emission{{Response: response}}, context.Background(), first)
		var limit *transport.BodyLimitError
		if got != local || !errors.As(got, &limit) || !errors.Is(got, rpc.ErrMemoryBudget) { //nolint:errorlint // Fanout must preserve the exact local refusal object as well as its capabilities.
			t.Fatalf("resource cause lost: %v", got)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if got := fanoutVerdict([]Emission{{Response: response}}, ctx, first); !errors.Is(got, context.Canceled) {
			t.Fatalf("caller priority: %v", got)
		}
	}
	for _, tc := range []struct {
		name   string
		cause  error
		status int
		want   error
	}{
		{"wire", &transport.BodyLimitError{Limit: 64, Source: transport.WireLimit}, 200, ErrAllSourcesDown},
		{"http", local, 503, ErrAllSourcesDown},
		{"completed mixed", errors.Join(local, rpc.ErrDecisionComplete), 200, ErrAllSourcesDown},
		{"canceled mixed", errors.Join(local, context.Canceled), 200, ErrAllSourcesDown},
		{"internal mixed", errors.Join(local, rpc.ErrInvalidOutcome), 200, rpc.ErrInvalidOutcome},
		{"capability mixed", errors.Join(local, transport.ErrBoundedReadUnsupported), 200, transport.ErrBoundedReadUnsupported},
		{"chain mismatch", errors.Join(local, ErrChainIDMismatch), 200, ErrChainIDMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := response
			r.Exchange.Cause, r.Exchange.HTTPStatus = tc.cause, tc.status
			got := fanoutVerdict([]Emission{{Response: r}}, context.Background(), false)
			if !errors.Is(got, tc.want) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
	healthy := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: []byte(`"0x1"`)}}
	if err := fanoutVerdict([]Emission{{Response: response}, {Response: healthy}}, context.Background(), false); err != nil {
		t.Fatal("source resource refusal suppressed usable sibling")
	}
	if d := Disposition(response, nil, nil); !d.LocalExcluded || d.Retryable || d.HealthDelta != 0 {
		t.Fatalf("resource disposition %+v", d)
	}
}
