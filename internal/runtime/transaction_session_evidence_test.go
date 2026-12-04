package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/rpc"
)

func TestTransactionSessionEvidenceIsOneRootGrantAcrossAllRounds(t *testing.T) {
	for _, mode := range []string{"off", "zero", "full", "funded"} {
		t.Run(mode, func(t *testing.T) {
			cfg := sourcecapture.Config{BudgetBytes: 4096}
			amount, err := sourcecapture.ControlledWorksetBytes(cfg)
			if err != nil {
				t.Fatal(err)
			}
			p := transactionSessionPolicy(t)
			if mode == "full" || mode == "funded" {
				p.EvidenceBytes = amount
			}
			transactionSessionReprice(t, &p)
			small, _ := worksetBytes(p.Small, 1)
			p.CapacityBytes += small
			r := callMemoryRuntime(t, 1, &p)
			var holder *CallReservation
			if mode == "full" {
				holder, _, err = r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
				if err != nil {
					t.Fatal(err)
				}
				defer holder.Release()
				if _, err := holder.PrepareEvidence(t.Context(), cfg); err != nil {
					t.Fatal(err)
				}
			}
			root := transactionSessionRoot(t, r)
			ctx := t.Context()
			var collector *sourcecapture.Capture
			if mode != "off" {
				collector, err = root.PrepareEvidence(ctx, cfg)
				if err != nil || collector == nil {
					t.Fatal("root evidence preparation", err)
				}
				ctx = sourcecapture.WithCollector(ctx, collector)
				if _, err := root.PrepareEvidence(ctx, cfg); !errors.Is(err, errCallReservation) {
					t.Fatal("root prepared collector twice", err)
				}
			}
			if holder != nil {
				holder.Release()
			}
			wantEvidence := uint64(0)
			if mode == "funded" {
				wantEvidence = amount
			}
			foreign := sourcecapture.NewCollector(cfg)
			var previous *CallReservation
			for i, kind := range []CallEntry{CallEntryBroadcast, CallEntryNativeRead, CallEntryNativeRead} {
				if i == 1 {
					if err := r.beginTransactionWait(root); err != nil {
						t.Fatal(err)
					}
				}
				_, err := root.WithTransactionRound(ctx, kind, func(token *CallReservation) {
					if token.collector != collector {
						t.Fatal("child did not inherit exact grant")
					}
					before := r.CallMemoryUsage()
					if _, err := token.PrepareEvidence(ctx, cfg); !errors.Is(err, errCallReservation) {
						t.Fatal("child created another collector", err)
					}
					if _, err := token.TryReserveEvidence(amount); !errors.Is(err, errCallReservation) {
						t.Fatal("child tried another E grant", err)
					}
					if r.CallMemoryUsage() != before {
						t.Fatal("child evidence rejection changed root ownership")
					}
					release, err := token.AcquireProcessing(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer release()
					var params []any
					if kind == CallEntryNativeRead {
						params = []any{transactionReceiptProbeHash}
						if _, err := token.CheckInput(token.method, params); err != nil {
							t.Fatal(err)
						}
					}
					req := rpc.Request{Method: token.method, Params: params}
					if _, err := r.consumeEntry(sourcecapture.WithCollector(t.Context(), foreign), req, token, kind); !errors.Is(err, errCallReservation) || token.consumed {
						t.Fatal("foreign collector consumed child", err)
					}
					limits, err := r.consumeEntry(ctx, req, token, kind)
					if err != nil || limits.EvidenceCollector != collector {
						t.Fatal("exact grant failed to reach consumer", err)
					}
					if collector != nil {
						collector.Record("session", token.method, rpc.SourceRef{}, json.RawMessage(`null`), "")
					}
					previous = token
				})
				if err != nil {
					t.Fatal(err)
				}
				if previous.collector != nil || previous.limits.EvidenceCollector != nil || root.collector != collector {
					t.Fatal("round finish retained child grant or cleared root grant")
				}
				if got := r.CallMemoryUsage(); got.ReservedBytes != 0 || got.EvidenceReservedBytes != wantEvidence || got.Entries != 1 {
					t.Fatalf("round interval changed E: %+v", got)
				}
				if _, err := root.PrepareEvidence(ctx, cfg); !errors.Is(err, errCallReservation) {
					t.Fatal("idle root retried optional evidence", err)
				}
			}
			if root.lease.evidenceAttempted != (mode != "off") {
				t.Fatal("evidence attempt was repeated or created by a child")
			}
			if collector != nil {
				release, err := root.AcquireProcessing(context.WithoutCancel(ctx))
				if err != nil {
					t.Fatal(err)
				}
				snapshot := collector.Snapshot()
				release()
				if mode == "funded" {
					if len(snapshot.Raw) != 3 || snapshot.Dropped != 0 {
						t.Fatalf("funded root evidence lost rounds: %+v", snapshot)
					}
				} else if len(snapshot.Raw) != 0 || snapshot.Dropped != 3 || !snapshot.Truncated {
					t.Fatalf("unfunded collector upgraded after E became available: %+v", snapshot)
				}
			}
			root.Release()
			if root.collector != nil {
				t.Fatal("final root kept grant after refund")
			}
			transactionSessionAssertIdle(t, r)
		})
	}
}
