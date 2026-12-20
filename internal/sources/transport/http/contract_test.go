package http

import (
	"context"
	"testing"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/verification/testkit/httpcontract"
)

// Exercise the native HTTP behavior described in docs/design/transport-contract.md.
func TestNativeTransportL1Contract(t *testing.T) {
	httpcontract.RunL1(t, httpcontract.Adapter{
		Name: "native-http",
		Dial: func(t *testing.T, rawURL string) transport.Transport {
			tr, err := NewDialer().DialContext(context.Background(), rawURL)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			return tr
		},
		DialWithBodyLimit: func(t *testing.T, rawURL string, limit int64) transport.Transport {
			tr, err := Dialer{BodyLimit: limit}.DialContext(context.Background(), rawURL)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			return tr
		},
	})
}
