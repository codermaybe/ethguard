package ethadapter

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	ethereum "github.com/ethereum/go-ethereum"
)

func TestObservationBridgeKeepsWholeResidentThroughTerminalAudit(t *testing.T) {
	core, err := ethguard.Dial("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	native := newIndependentBridgeNative()
	auditEntered, auditGate := make(chan struct{}), make(chan struct{})
	allowAudit := sync.OnceFunc(func() { close(auditGate) })
	t.Cleanup(func() { allowAudit(); native.unblockClose(); core.Close() })
	c := New(core, WithAudit(func(_ context.Context, event AuditEvent) {
		if event.Subscription != nil && event.Subscription.Phase == "terminal" {
			close(auditEntered)
			<-auditGate
		}
	}))
	var subscription ethereum.Subscription
	core.ObserveAdapterSubscription(adapterbridge.SubscriptionDeclaration{Kind: adapterbridge.SubscriptionHeads}, func(_ *ethguard.Client, observation adapterbridge.SubscriptionObservation) {
		subscription, err = startChannelObserved(c, t.Context(), "eth_subscribe:newHeads", make(chan int), nil, func(context.Context) (nativeSubscription[int], error) { return native, nil }, func(n int) ([]int, ConversionReport, error) { return []int{n}, ConversionReport{}, nil }, func(int) *SubscriptionAudit { return &SubscriptionAudit{} }, observation)
	})
	if err != nil {
		t.Fatal(err)
	}
	s := subscription.(*channelSubscription[int])
	independentBridgeWait(t, native.nextEntered)
	if u := core.Status().Memory; u.ObservedRoots != 0 || u.ResidentOwners != 1 || u.ResidentBytes != bridgeMemoryLimit {
		t.Fatalf("bridge after setup: %+v", u)
	}
	s.Stop()
	independentBridgeWait(t, native.closeEntered)
	if u := core.Status().Memory; u.ResidentBytes != bridgeMemoryLimit {
		t.Fatalf("Close entry refunded bridge: %+v", u)
	}
	native.unblockClose()
	independentBridgeWait(t, auditEntered)
	if u := core.Status().Memory; u.ResidentBytes != bridgeMemoryLimit {
		t.Fatalf("terminal audit unowned: %+v", u)
	}
	select {
	case <-s.Done():
		t.Fatal("bridge completed before terminal audit")
	default:
	}
	allowAudit()
	independentBridgeWait(t, s.Done())
	if u := core.Status().Memory; u.ResidentOwners != 0 || u.ResidentBytes != 0 || u.ActiveBytes != 0 || u.ObservedRoots != 0 {
		t.Fatalf("bridge tail leaked: %+v", u)
	}
}

func TestObservationBridgeSetupFailurePreservesFromPrecedence(t *testing.T) {
	core, err := ethguard.Dial("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	c := New(core)
	var ch chan int
	core.ObserveAdapterSubscription(adapterbridge.SubscriptionDeclaration{Kind: adapterbridge.SubscriptionHeads}, func(_ *ethguard.Client, observation adapterbridge.SubscriptionObservation) {
		subscription, err := startChannelObserved(c, t.Context(), "observed failure", ch, conversionError("fixture", "input", "first", nil), func(context.Context) (nativeSubscription[int], error) {
			t.Fatal("failed setup ran native")
			return nil, nil
		}, func(int) ([]int, ConversionReport, error) { return nil, ConversionReport{}, nil }, func(int) *SubscriptionAudit { return nil }, observation)
		if err == nil || subscription != nil {
			t.Fatal("lost original From failure")
		}
		if u := core.Status().Memory; u.ObservedRoots != 1 || u.ResidentBytes != 0 {
			t.Fatalf("failure acquired stream or lost setup: %+v", u)
		}
	})
	if u := core.Status().Memory; u.ObservedRoots != 0 || u.ActiveBytes != 0 || u.ResidentBytes != 0 {
		t.Fatalf("failed setup leaked: %+v", u)
	}
}

func TestSubscriptionObservationMutationCannotChangeLoggingOrBasis(t *testing.T) {
	for _, phase := range []string{"event", "terminal", "setup"} {
		t.Run(phase, func(t *testing.T) {
			var logs bytes.Buffer
			basis := ethguard.HeadEvidenceBasis{Members: []string{"source"}, Quorum: 1}
			c := &Client{
				logger: slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
				audit: func(_ context.Context, event AuditEvent) {
					event.Subscription.Basis.Members[0] = "modified"
					if phase == "setup" {
						event.Subscription.Phase = "terminal"
					} else {
						event.Subscription.Phase = "setup"
					}
				},
			}
			c.observeSubscription(t.Context(), "eth_subscribe:newHeads", time.Now(), &SubscriptionAudit{Phase: phase, Basis: basis}, ConversionReport{}, nil, errors.New("failed"))
			if basis.Members[0] != "source" {
				t.Fatal("observer changed the basis retained for later observations")
			}
			if logged := logs.Len() != 0; logged != (phase == "setup") {
				t.Fatalf("observer changed logger routing: phase=%s logs=%s", phase, logs.Bytes())
			}
			if phase == "setup" && !bytes.Contains(logs.Bytes(), []byte(`"phase":"setup"`)) {
				t.Fatalf("failed setup lost its original log phase: %s", logs.Bytes())
			}
		})
	}
}
