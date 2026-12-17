package streamrpc

import (
	"context"
	"testing"

	"github.com/codermaybe/ethguard/internal/sources/transport"
)

func TestFailedSubscriptionCapabilitiesReturnNilInterface(t *testing.T) {
	tr := newPendingTestTransport(t)
	sub, err := tr.SubscribeBounded(context.Background(), transport.NotificationPolicy{}, "")
	if err == nil || sub != nil {
		t.Fatalf("sub=%#v err=%v", sub, err)
	}
}
