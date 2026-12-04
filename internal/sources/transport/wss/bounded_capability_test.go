package wss

import (
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/sources/transport"
)

func TestBoundedReadCapabilityRequiresCompleteExplicitConnectionPolicy(t *testing.T) {
	base := Dialer{ReadLimit: 1024, MessageTimeout: time.Second, PendingMessages: 2, PendingBytes: 2048}
	if !base.SupportsBoundedReads() || base.ConnectionReadLimit() != 1024 {
		t.Fatal("complete explicit connection policy is unavailable")
	}
	for _, change := range []func(*Dialer){
		func(d *Dialer) { d.ReadLimit = 0 },
		func(d *Dialer) { d.ReadLimit = jsonsafe.MaxBodyBytes + 1 },
		func(d *Dialer) { d.MessageTimeout = 0 },
		func(d *Dialer) { d.PendingMessages = 0 },
		func(d *Dialer) { d.PendingBytes = 0 },
	} {
		candidate := base
		change(&candidate)
		if candidate.SupportsBoundedReads() {
			t.Fatalf("partial policy claimed controlled reads: %+v", candidate)
		}
	}
	if (Dialer{}).SupportsBoundedReads() || (Dialer{}).ConnectionReadLimit() != DefaultReadLimit {
		t.Fatal("ordinary default factory claimed complete controlled policy")
	}
}

var _ transport.BoundedReadDialer = Dialer{}
var _ transport.ConnectionReadLimiter = Dialer{}
var _ transport.ConnectionReadLimiter = (*Transport)(nil)
var _ transport.ConnectionLifecycle = (*Transport)(nil)
var _ transport.BoundedCaller = (*Transport)(nil)
var _ transport.BoundedIdentityProber = (*Transport)(nil)
