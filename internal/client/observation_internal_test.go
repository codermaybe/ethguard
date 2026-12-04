package client

import (
	"context"
	"errors"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/runtime"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/rpctest"
)

type observedBinary func() ([]byte, error)

func (f observedBinary) MarshalBinary() ([]byte, error) { return f() }
func observationClient(t *testing.T, node *rpctest.Node) *Client {
	t.Helper()
	c, err := Open(Config{Endpoints: []string{node.URL()}, ChainID: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}
func assertObservationIdle(t *testing.T, c *Client) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		u := c.runtime.MemoryUsage()
		if u.ObservedRoots == 0 && u.ActiveBytes == 0 && u.EvidenceActiveBytes == 0 && u.ResidentBytes == 0 && u.Entries == 0 && u.Waiters == 0 {
			return
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("observed ownership did not actually retire: %+v", u)
		}
	}
}
func TestObservationNativeEncodingCaptureReentryAndClose(t *testing.T) {
	n := rpctest.NewNode(1)
	defer n.Close()
	c := observationClient(t, n)
	raw, _ := clientWriteTransaction(t)
	ctx, capture := evidenceContext(t, t.Context())
	called := 0
	_, err := c.SendTransaction(ctx, observedBinary(func() ([]byte, error) {
		called++
		u := c.runtime.MemoryUsage()
		if u.ObservedRoots != 1 || u.ActiveBytes == 0 || u.EvidenceOwners != 1 || u.Entries != 0 {
			t.Errorf("encoding not owned: %+v", u)
		}
		if _, _, nestedErr := c.ChainID(t.Context()); nestedErr != nil {
			t.Errorf("reentry failed: %v", nestedErr)
		}
		c.Close()
		u = c.runtime.MemoryUsage()
		if !u.Closed || u.ObservedRoots != 1 || u.ActiveBytes == 0 || u.EvidenceActiveBytes == 0 {
			t.Errorf("Close refunded live encoder: %+v", u)
		}
		return raw, nil
	}))
	if called != 1 || !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("encoding/Close = %d / %v", called, err)
	}
	if _, published, captureErr := capture.Result(); !published || captureErr != nil {
		t.Fatalf("capture = %v / %v", published, captureErr)
	}
	assertObservationIdle(t, c)
	if c.runtime.MemoryUsage().PeakObservedRoots != 2 {
		t.Fatal("reentrant root was not counted independently")
	}
}
func TestObservationSampleDoesNotCreateEvidenceOrBindCapture(t *testing.T) {
	n := rpctest.NewNode(1)
	defer n.Close()
	c := observationClient(t, n)
	n.Handle("debug_observe", func(rpctest.Call) (any, error) {
		u := c.runtime.MemoryUsage()
		if u.ObservedRoots != 1 || u.EvidenceOwners != 0 || u.ActiveBytes == 0 {
			t.Errorf("Sample ownership: %+v", u)
		}
		return "ok", nil
	})
	ctx, capture := evidenceContext(t, t.Context())
	observations, err := c.Sample(ctx, "debug_observe")
	if err != nil || len(observations) != 1 {
		t.Fatalf("Sample = %d / %v", len(observations), err)
	}
	if _, published, err := capture.Result(); published || err != nil {
		t.Fatalf("Sample consumed capture: %v / %v", published, err)
	}
	assertObservationIdle(t, c)
}
func TestObservationAdapterExactCaptureAndFallback(t *testing.T) {
	n := rpctest.NewNode(1)
	defer n.Close()
	c := observationClient(t, n)
	d := adapterbridge.Declaration{Kind: adapterbridge.NativeRead, Method: methods.MethodChainID, Output: adapterbridge.Identity}
	ctx, capture := evidenceContext(t, t.Context())
	cfg, _ := sourcecapture.ConfigFromContext(ctx)
	wantE, err := sourcecapture.ControlledWorksetBytesForGenerations(cfg, 4)
	if err != nil {
		t.Fatal(err)
	}
	var stale *Client
	c.ObserveAdapterOperation(d, func(view *Client) {
		stale = view
		_, _, err := executeOperation(view, ctx, runtime.CallEntryNativeRead, d.Method, func(e *execution) (*big.Int, CallResult, error) {
			u := c.runtime.MemoryUsage()
			if u.ObservedRoots != 1 || u.EvidenceActiveBytes != wantE || e.reservation != nil {
				t.Errorf("exact view duplicated or authorized: %+v", u)
			}
			return big.NewInt(1), CallResult{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, published, err := capture.Result(); !published || err != nil {
			t.Fatalf("ordinary native publication moved: %v / %v", published, err)
		}
		if c.runtime.MemoryUsage().EvidenceActiveBytes != wantE {
			t.Fatal("audit lost E4")
		}
		copied := *view
		_, _, err = executeOperation(&copied, t.Context(), runtime.CallEntryNativeRead, d.Method, func(e *execution) (*big.Int, CallResult, error) {
			if u := c.runtime.MemoryUsage(); u.ObservedRoots != 2 || e.reservation != nil {
				t.Errorf("copy did not independently observe: %+v", u)
			}
			return big.NewInt(2), CallResult{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	_, _, err = stale.ChainID(t.Context())
	if err != nil {
		t.Fatalf("stale view changed business: %v", err)
	}
	assertObservationIdle(t, c)
}
func TestObservationEscapedNativeOutlivesAdapterWrapper(t *testing.T) {
	n := rpctest.NewNode(1)
	defer n.Close()
	c := observationClient(t, n)
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	allow := sync.OnceFunc(func() { close(release) })
	defer allow()
	d := adapterbridge.Declaration{Kind: adapterbridge.NativeRead, Method: methods.MethodChainID, Output: adapterbridge.Identity}
	c.ObserveAdapterOperation(d, func(view *Client) {
		go func() {
			defer close(done)
			_, _, _ = executeOperation(view, t.Context(), runtime.CallEntryNativeRead, d.Method, func(e *execution) (*big.Int, CallResult, error) {
				close(entered)
				<-release
				return big.NewInt(1), CallResult{}, nil
			})
		}()
		<-entered
	})
	if u := c.runtime.MemoryUsage(); u.ObservedRoots != 1 || u.ActiveBytes == 0 {
		t.Fatalf("wrapper refunded escaped native: %+v", u)
	}
	allow()
	<-done
	assertObservationIdle(t, c)
}
func TestObservationSyncBetweenRoundsOwnsOnlyResidentAndEvidence(t *testing.T) {
	raw, hash := clientWriteTransaction(t)
	nodes := clientRawNodes(t, 1)
	clientSyncScript(t, nodes, hash, 1)
	c := observationClient(t, nodes[0])
	ctx, _ := evidenceContext(t, t.Context())
	done := make(chan syncMemoryResult, 1)
	go func() {
		receipt, result, err := c.SendRawTransactionSync(ctx, raw, nil)
		done <- syncMemoryResult{receipt, result, err}
	}()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		u := c.runtime.MemoryUsage()
		if fullDiagnosticsBusinessCount(nodes[0], methods.MethodGetTransactionReceipt) == 1 && u.ActiveBytes == 0 && u.ObservedRoots == 1 {
			if u.ResidentBytes == 0 || u.EvidenceActiveBytes == 0 || u.Entries != 0 {
				t.Fatalf("poll interval ownership: %+v", u)
			}
			break
		}
		select {
		case <-tick.C:
		case got := <-done:
			t.Fatalf("Sync completed before interval observation: %v", got.err)
		case <-deadline.C:
			t.Fatal("no completed receipt interval")
		}
	}
	got := memoryReceive(t, done)
	if got.err != nil || got.receipt == nil || !got.result.IsWriteAccepted() {
		t.Fatalf("Sync result: %+v / %v", got.result, got.err)
	}
	assertObservationIdle(t, c)
}
func TestObservationTypedSyncKeepsEncodingBeforeNegativeTimeout(t *testing.T) {
	n := rpctest.NewNode(1)
	defer n.Close()
	c := observationClient(t, n)
	sentinel := errors.New("encoder failed")
	called := 0
	negative := -time.Second
	_, _, err := c.SendTransactionSync(context.Background(), observedBinary(func() ([]byte, error) {
		called++
		u := c.runtime.MemoryUsage()
		if u.ObservedRoots != 1 || u.ActiveBytes == 0 || u.ResidentBytes == 0 {
			t.Errorf("Sync encoder unowned: %+v", u)
		}
		return nil, sentinel
	}), &negative)
	if called != 1 || err == nil || !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "encoder failed") {
		t.Fatalf("typed error order: %d / %v", called, err)
	}
	if len(n.Calls()) != 0 {
		t.Fatal("failed encoder contacted network")
	}
	assertObservationIdle(t, c)
}

func TestObservationAdapterWrongViewsContinueAsIndependentRoots(t *testing.T) {
	for _, kind := range []string{"copy", "foreign", "method", "output", "second"} {
		t.Run(kind, func(t *testing.T) {
			n := rpctest.NewNode(1)
			defer n.Close()
			c := observationClient(t, n)
			other := observationClient(t, n)
			d := adapterbridge.Declaration{Kind: adapterbridge.NativeRead, Method: methods.MethodChainID, Output: adapterbridge.Identity}
			c.ObserveAdapterOperation(d, func(view *Client) {
				candidate := view
				method := d.Method
				switch kind {
				case "copy":
					copy := *view
					candidate = &copy
				case "foreign":
					candidate = &Client{owner: other.owner, observation: view.observation}
				case "method":
					method = methods.MethodNetVersion
				case "output":
					view.observation.declaration.Output = adapterbridge.Header
				case "second":
					_, _, err := view.ChainID(t.Context())
					if err != nil {
						t.Fatal(err)
					}
				}
				called := false
				_, _, err := executeOperation(candidate, t.Context(), runtime.CallEntryNativeRead, method, func(e *execution) (*big.Int, CallResult, error) {
					called = true
					ledger := c
					if kind == "foreign" {
						ledger = other
					}
					want := uint64(2)
					if kind == "foreign" {
						want = 1
					}
					if u := ledger.runtime.MemoryUsage(); u.ObservedRoots != want || e.reservation != nil {
						t.Errorf("fallback ownership: %+v", u)
					}
					return big.NewInt(9), CallResult{}, nil
				})
				if err != nil || !called {
					t.Fatalf("wrong view changed original behavior: %v / %v", called, err)
				}
			})
			assertObservationIdle(t, c)
			assertObservationIdle(t, other)
		})
	}
}

func TestObservationNativeSubscriptionsRealTransportAndSetupDedup(t *testing.T) {
	for _, kind := range []string{"head", "logs", "receipts"} {
		t.Run(kind, func(t *testing.T) {
			header, lookup := contentMemoryBlock(t)
			endpoint, peer := clientHeadMemoryPeer(t, "wss", header, lookup)
			c, err := Open(Config{Endpoints: []string{endpoint}, ChainID: 1})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var stream memoryContentStream
			var next func(context.Context) error
			var want uint64
			declaration := adapterbridge.SubscriptionDeclaration{Kind: adapterbridge.SubscriptionHeads}
			if kind == "logs" {
				declaration.Kind = adapterbridge.SubscriptionLogs
			}
			if kind == "receipts" {
				declaration.Kind = adapterbridge.SubscriptionReceipts
			}
			c.ObserveAdapterSubscription(declaration, func(view *Client, _ adapterbridge.SubscriptionObservation) {
				if kind == "head" {
					p := sub.DefaultHeadSubscriptionPolicy()
					s, setupErr := view.SubscribeNewHead(ctx, p)
					stream, err, want = s, setupErr, p.MemoryBytes
					next = func(ctx context.Context) error {
						e, eErr := s.Next(ctx)
						if eErr == nil && len(e.Path.Appended) != 1 {
							return errors.New("missing observed head birth")
						}
						return eErr
					}
				} else {
					logs, receipts := sub.DefaultLogsSubscriptionPolicy(), sub.DefaultReceiptsSubscriptionPolicy()
					stream, next, err = openMemoryContentStream(t, view, ctx, kind, logs, receipts)
					want = logs.Head.MemoryBytes + logs.MemoryBytes
					if kind == "receipts" {
						want = receipts.Head.MemoryBytes + receipts.MemoryBytes
					}
				}
				if err != nil {
					t.Fatal(err)
				}
				if u := c.runtime.MemoryUsage(); u.ObservedRoots != 1 || u.PeakObservedRoots != 1 {
					t.Errorf("native setup did not borrow adapter root: %+v", u)
				}
			})
			if err := next(ctx); err != nil {
				t.Fatal(err)
			}
			u := c.runtime.MemoryUsage()
			if u.ResidentBytes < want || u.ResidentOwners != 2 || u.Entries != 0 || u.ObservedRoots != 0 {
				t.Fatalf("stream/connection ownership: %+v", u)
			}
			if kind != "head" && (peer.blocks.Load() == 0 || peer.receipts.Load() == 0) {
				t.Fatal("content proof path was bypassed")
			}
			if err := stream.Close(); err != nil {
				t.Fatal(err)
			}
			c.Close()
			assertObservationIdle(t, c)
		})
	}
}
