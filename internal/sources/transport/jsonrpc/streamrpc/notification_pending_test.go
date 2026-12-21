package streamrpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/rpcwire"
)

func newPendingTestTransport(t *testing.T) *Transport {
	t.Helper()
	conn := newScriptedPeer(t, func(peer *scriptedPeer) {
		for range peer.requests {
		}
	})
	tr := &Transport{conn: conn, ids: rpcwire.NewIDGen(), pending: make(map[string]pendingCall), streams: make(map[*NotificationStream]struct{}), subscriptionIDs: make(map[string]*NotificationStream), pendingNotifications: make(map[string][]Notification)}
	t.Cleanup(tr.Close)
	return tr
}

func pushNotification(t *testing.T, tr *Transport, id string) {
	t.Helper()
	tr.dispatchNotification([]byte(fmt.Sprintf(
		`{"jsonrpc":"2.0","method":"eth_subscription","params":{"subscription":%q,"result":"0x1"}}`, id)))
}

func TestPendingNotificationsBoundedAndCleanedUp(t *testing.T) {
	tr := newPendingTestTransport(t)
	for i := 0; i < 1000; i++ {
		pushNotification(t, tr, fmt.Sprint(i))
	}
	if len(tr.pendingNotifications) != 0 {
		t.Fatal("unknown IDs retained without an establishing subscription")
	}
	stream, err := tr.openNotificationStreamWithID(context.Background(), "a", 1, 8, pendingSubscriptionID)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Unsubscribe()
	for i := 0; i < defaultPendingMessages; i++ {
		pushNotification(t, tr, fmt.Sprint(i))
	}
	if tr.pendingMessages != defaultPendingMessages || tr.pendingBytes == 0 {
		t.Fatal("pending accounting missing")
	}
	pushNotification(t, tr, "overflow")
	if stream.bindSubscriptionID("0") {
		t.Fatal("setup silently survived dropped notification")
	}
	tr.mu.Lock()
	pendingMessages, pendingBytes := tr.pendingMessages, tr.pendingBytes
	tr.mu.Unlock()
	if pendingMessages != 0 || pendingBytes != 0 {
		t.Fatal("failed setup retained bytes")
	}
	if err := <-stream.Err(); !errors.Is(err, ErrNotificationBackpressure) {
		t.Fatalf("setup error %v", err)
	}
}

func TestCloseClearsPendingNotifications(t *testing.T) {
	tr := newPendingTestTransport(t)
	stream, err := tr.openNotificationStreamWithID(t.Context(), "a", 1, 8, pendingSubscriptionID)
	if err != nil {
		t.Fatal(err)
	}
	pushNotification(t, tr, "never-bound")
	if tr.pendingMessages != 1 || tr.pendingBytes == 0 {
		t.Fatal("setup did not retain the early notification")
	}
	tr.Close()
	if tr.pendingNotifications != nil || tr.pendingMessages != 0 || tr.pendingBytes != 0 {
		t.Fatal("Close left pending notifications behind")
	}
	if _, ok := <-stream.Events(); ok {
		t.Fatal("Close delivered an unbound notification")
	}
}

func TestCloseDoesNotRebuildPendingNotifications(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	requestsReady := make(chan struct{})
	afterClose := make(chan struct{})
	releaseLast := make(chan struct{})
	peerURL := newScriptedPeer(t, func(peer *scriptedPeer) {
		first := <-peer.requests
		last := <-peer.requests
		close(requestsReady)
		select {
		case <-afterClose:
		case <-ctx.Done():
			return
		}
		peer.writeFrame(notificationFrame("never-bound", `"0x1"`))
		peer.respond(first, `"0x2"`)
		select {
		case <-releaseLast:
		case <-ctx.Done():
			return
		}
		peer.respond(last, `"0x2"`)
	})
	tr := dialTestTransport(t, peerURL, 0)
	type callResult struct {
		value string
		err   error
	}
	results := make(chan callResult, 2)
	for range 2 {
		go func() {
			var value string
			err := tr.Call(ctx, "eth_blockNumber").Decode(&value)
			results <- callResult{value, err}
		}()
	}
	select {
	case <-requestsReady:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	pushNotification(t, tr, "before-close")
	tr.Close()
	close(afterClose)
	select {
	case result := <-results:
		if result.err != nil || result.value != "0x2" {
			t.Fatalf("in-flight response = %+v", result)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// The first response is a reader barrier for the notification. Keeping
	// another call pending prevents socket teardown from hiding a rebuilt map.
	tr.mu.Lock()
	retained := tr.pendingNotifications != nil || tr.pendingMessages != 0 || tr.pendingBytes != 0
	tr.mu.Unlock()
	close(releaseLast)
	select {
	case result := <-results:
		if result.err != nil || result.value != "0x2" {
			t.Fatalf("last in-flight response = %+v", result)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if retained {
		t.Fatal("Close rebuilt pending notifications")
	}
}

func TestClosedTransportIgnoresNotification(t *testing.T) {
	tr := newPendingTestTransport(t)
	tr.Close()
	pushNotification(t, tr, "after-close")
	if tr.pendingNotifications != nil || tr.pendingMessages != 0 || tr.pendingBytes != 0 {
		t.Fatal("closed transport rebuilt pending notifications")
	}
}

func TestPendingNotificationsBindInterleavedIDsInPerStreamOrder(t *testing.T) {
	tr := newPendingTestTransport(t)
	open := func(source string) *NotificationStream {
		t.Helper()
		s, err := tr.openNotificationStreamWithID(t.Context(), source, 1, 8, pendingSubscriptionID)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Unsubscribe)
		return s
	}
	a, b := open("first"), open("second")
	tr.dispatchNotification(notificationFrame("a", `1`))
	tr.dispatchNotification(notificationFrame("b", `2`))
	tr.dispatchNotification(notificationFrame("a", `3`))
	tr.dispatchNotification(notificationFrame("b", `4`))
	before := tr.pendingBytes
	if !b.bindSubscriptionID("b") || tr.pendingMessages != 2 || tr.pendingBytes == 0 || tr.pendingBytes >= before {
		t.Fatal("binding b did not retire just its own backlog")
	}
	tr.dispatchNotification(notificationFrame("a", `5`))
	tr.dispatchNotification(notificationFrame("b", `6`))
	pushNotification(t, tr, "foreign")
	if !a.bindSubscriptionID("a") || tr.pendingMessages != 0 || tr.pendingBytes != 0 || len(tr.pendingNotifications) != 0 {
		t.Fatal("last binding did not clear remaining backlog")
	}
	check := func(s *NotificationStream, id, source string, results ...string) {
		t.Helper()
		for _, want := range results {
			select {
			case n, ok := <-s.Events():
				if !ok || n.SubscriptionID != id || n.SourceID != source || string(n.Result) != want {
					t.Fatalf("want %s/%s result %s, got %+v", source, id, want, n)
				}
				n.Release()
			case <-time.After(time.Second):
				t.Fatalf("missing %s result %s", id, want)
			}
		}
	}
	check(b, "b", "second", "2", "4", "6")
	check(a, "a", "first", "1", "3", "5")
}

func TestSubscribePendingBudgetOverflowFailsSetup(t *testing.T) {
	peerURL := newScriptedPeer(t, func(peer *scriptedPeer) {
		request := <-peer.requests
		for i := 0; i <= defaultPendingMessages; i++ {
			peer.writeFrame(notificationFrame(fmt.Sprintf("foreign-%d", i), `"0x1"`))
		}
		peer.respond(request, `"new-subscription"`)
		unsubscribe := <-peer.requests
		var wire struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(unsubscribe, &wire); err != nil {
			peer.t.Errorf("decode unsubscribe: %v", err)
			return
		}
		if wire.Method != "eth_unsubscribe" || len(wire.Params) != 1 || string(wire.Params[0]) != `"new-subscription"` {
			peer.t.Errorf("setup failure did not retire server subscription: %s", unsubscribe)
			return
		}
		peer.respond(unsubscribe, `true`)
	})
	tr := dialTestTransport(t, peerURL, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, err := tr.Subscribe(ctx, "newHeads"); !errors.Is(err, ErrNotificationBackpressure) {
		t.Fatalf("setup overflow %v", err)
	}
}

// TestPendingPlaceholderStreamDoesNotMisrouteOtherSubscriptions pins the
// Subscribe-path registration contract: a stream that is still awaiting its
// eth_subscribe answer carries the pending placeholder from birth, so a
// notification for another subscription on the same shared connection must
// reach only that subscription's stream — never the pending one, and never
// through the generic "" routing the direct-open path documents.
func TestPendingPlaceholderStreamDoesNotMisrouteOtherSubscriptions(t *testing.T) {
	tr := newPendingTestTransport(t)

	bound, err := tr.openNotificationStreamWithID(context.Background(), "a", 1, 8, "")
	if err != nil {
		t.Fatal(err)
	}
	defer bound.Unsubscribe()
	if !bound.bindSubscriptionID("bound") {
		t.Fatal("bind")
	}

	pendingStream, err := tr.openNotificationStreamWithID(context.Background(), "source-b", 1, 8, pendingSubscriptionID)
	if err != nil {
		t.Fatal(err)
	}
	defer pendingStream.Unsubscribe()
	if pendingStream.subscriptionID != pendingSubscriptionID {
		t.Fatal("the subscribe-path stream must register with the pending placeholder")
	}

	// A notification for the OTHER subscription must not land in the
	// pending stream, and an unknown ID must buffer instead of delivering.
	pushNotification(t, tr, bound.subscriptionID)
	pushNotification(t, tr, "0xdddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd")
	select {
	case event := <-pendingStream.Events():
		t.Fatalf("pending stream misrouted a foreign notification: %+v", event)
	default:
	}
	select {
	case event := <-bound.Events():
		if event.SubscriptionID != bound.subscriptionID {
			t.Fatalf("bound stream received the wrong notification: %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("bound stream lost its own notification")
	}
}
