package read

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"sync/atomic"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

func TestPendingResourceSelectionRawAndCanonical(t *testing.T) {
	for _, canonical := range []bool{false, true} {
		for _, tc := range []struct {
			pattern  string
			resource bool
			selected int
		}{
			{"LA", true, -1}, {"ULA", true, -1}, {"AL", false, 0}, {"UAL", false, 1}, {"LL", true, -1}, {"UU", false, -1},
		} {
			t.Run(fmt.Sprintf("%s/canonical=%t", tc.pattern, canonical), func(t *testing.T) {
				dialer := slotScriptDialer{}
				members := make([]pool.Member, len(tc.pattern))
				known := 0
				for i, kind := range tc.pattern {
					name := fmt.Sprintf("selection-%d", i)
					url := "http://" + name + ".test"
					members[i] = pool.Member{Name: name, URL: url}
					if kind == 'A' {
						known++
					}
					dialer[url] = func(context.Context, string) rpc.Response {
						switch kind {
						case 'L':
							return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 200, Cause: &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}}}
						case 'U':
							return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("source unavailable")}}
						default:
							return slotResult(`"0x7"`)
						}
					}
				}
				p := fixedPoolWith(t, 1, []pool.PoolOption{pool.WithDialer(dialer)}, members...)
				var processed atomic.Int32
				normalize := func(raw json.RawMessage) (string, error) { processed.Add(1); return rpc.CanonicalJSON(raw) }
				plan := adjudication.ReadPlan{Method: "m", Normalize: normalize, Resolver: adjudication.Strict(normalize), Pending: adjudication.PendingSpec{Mode: adjudication.PendingObserve, Pos: 0}}
				if canonical {
					plan.Resolver = nil
					plan.Canonical = &adjudication.CanonicalRead{Process: func(_ context.Context, _ rpc.Request, raw jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
						processed.Add(1)
						return adjudication.NewCanonicalResult(raw.Raw(), nil)
					}, Resolver: adjudication.CanonicalStrict("quantity")}
				}
				a := New(p, adjudication.Corroboration{Floor: 2}, WithPlans(map[string]adjudication.ReadPlan{"m": plan}))
				d, err := a.Aggregate(t.Context(), rpc.Request{Method: "m", Params: []any{"pending"}})
				if errors.Is(err, rpc.ErrMemoryBudget) != tc.resource || d.Adjudication.Basis != len(members) || d.Reference != nil || len(d.Participants) != len(members) {
					t.Fatalf("pending selection facts changed: %+v %v", d, err)
				}
				if tc.resource {
					var limit *transport.BodyLimitError
					if d.Status != rpc.Unknown || d.Value != nil || d.Adjudication.Reason != rpc.ReasonResourceLimit || !errors.As(err, &limit) {
						t.Fatalf("pending resource cause lost: %+v %v", d, err)
					}
				} else if tc.selected >= 0 {
					if err != nil || d.Status != rpc.Selected || string(d.Value) != `"0x7"` || len(d.Support) != 1 || d.Support[0].Name != fmt.Sprintf("selection-%d", tc.selected) || d.Adjudication.Required != 1 {
						t.Fatalf("stable pending selection changed: %+v %v", d, err)
					}
				} else if !errors.Is(err, pool.ErrAllSourcesDown) {
					t.Fatalf("ordinary no-source error changed: %v", err)
				}
				wantProcessed := 0
				if canonical {
					wantProcessed = known
				} else if tc.selected >= 0 {
					wantProcessed = 1
				}
				if int(processed.Load()) != wantProcessed {
					t.Fatalf("processing replay/late normalization: got=%d want=%d", processed.Load(), wantProcessed)
				}
			})
		}
	}
}

func TestPendingResourceMethodProcessingRawAndCanonical(t *testing.T) {
	for _, canonical := range []bool{false, true} {
		t.Run(fmt.Sprintf("canonical=%t", canonical), func(t *testing.T) {
			local := &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}
			dialer := slotScriptDialer{}
			members := make([]pool.Member, 2)
			for i := range members {
				url := fmt.Sprintf("http://pending-process-%d.test", i)
				members[i] = pool.Member{Name: fmt.Sprintf("pending-%d", i), URL: url}
				dialer[url] = func(context.Context, string) rpc.Response {
					if i == 0 {
						return slotResult(`"large"`)
					}
					return slotResult(`"0x7"`)
				}
			}
			p := fixedPoolWith(t, 1, []pool.PoolOption{pool.WithDialer(dialer)}, members...)
			var processed atomic.Int32
			normalize := func(raw json.RawMessage) (string, error) {
				processed.Add(1)
				if string(raw) == `"large"` {
					return "", local
				}
				return rpc.CanonicalJSON(raw)
			}
			plan := adjudication.ReadPlan{Method: "m", Normalize: normalize, Resolver: adjudication.Strict(normalize), Pending: adjudication.PendingSpec{Mode: adjudication.PendingObserve, Pos: 0}}
			if canonical {
				plan.Resolver = nil
				plan.Canonical = &adjudication.CanonicalRead{Process: func(_ context.Context, _ rpc.Request, raw jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
					processed.Add(1)
					if string(raw.Raw()) == `"large"` {
						return adjudication.CanonicalResult{}, local
					}
					return adjudication.NewCanonicalResult(raw.Raw(), nil)
				}, Resolver: adjudication.CanonicalStrict("fixture")}
			}
			a := New(p, adjudication.Corroboration{Floor: 2}, WithPlans(map[string]adjudication.ReadPlan{"m": plan}))
			d, err := a.Aggregate(t.Context(), rpc.Request{Method: "m", Params: []any{"pending"}})
			if !errors.Is(err, local) || d.Status != rpc.Unknown || d.Value != nil || d.Adjudication.Reason != rpc.ReasonResourceLimit || len(d.Sources) != 2 || !errors.Is(d.Sources[0].Answer.Interpretation.Cause, local) {
				t.Fatalf("pending processing local lost: %+v %v", d, err)
			}
			want := int32(1)
			if canonical {
				want = 2
			}
			if processed.Load() != want {
				t.Fatalf("processing repeated or crossed raw selection cutoff: %d", processed.Load())
			}
		})
	}
}
