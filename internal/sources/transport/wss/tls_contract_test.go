package wss

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
	"github.com/codermaybe/ethguard/rpc"
)

// The production dialer intentionally has no test TLS override. Isolate the
// process-wide system-root cache so this test exercises its ordinary verified
// TLS path without changing trust for any other test in this package.
func TestTLSConcurrentCallsAndSubscriptionShareOneUpgrade(t *testing.T) {
	const child = "ETHGUARD_WSS_TLS_CONTRACT_CHILD"
	if runtime.GOOS != "linux" {
		t.Skip("production trust integration fixture uses Linux SSL_CERT_FILE; native TLS contracts remain platform-independent")
	}
	if os.Getenv(child) != "1" {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTLSConcurrentCallsAndSubscriptionShareOneUpgrade$", "-test.v")
		cmd.Env = append(os.Environ(), child+"=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("isolated TLS contract: %v\n%s", err, output)
		}
		return
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	aSeen, releaseA, peerDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseA) })
	defer release()
	var upgrades atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wstest.Upgrade(t, w, r)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		if n := upgrades.Add(1); n != 1 {
			t.Errorf("unexpected upgrade %d", n)
			_ = conn.Close()
			return
		}
		defer close(peerDone)
		defer conn.Close() //nolint:errcheck // Test-peer ownership ends with the script.
		read := func(method string) []byte {
			_, request, err := conn.ReadData(ctx)
			if err != nil {
				t.Errorf("read %s: %v", method, err)
				return nil
			}
			if got := requestMethod(request); got != method {
				t.Errorf("request method=%q, want %s", got, method)
				return nil
			}
			return request
		}
		respond := func(request []byte, result string) bool {
			if request == nil {
				return false
			}
			body := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, requestID(request), result))
			if err := conn.WriteTextContext(ctx, body); err != nil {
				t.Errorf("response: %v", err)
				return false
			}
			return true
		}
		if !respond(read("eth_subscribe"), `"sub-1"`) {
			return
		}
		a := read("eth_slow")
		if a == nil {
			return
		}
		close(aSeen)
		if !respond(read("eth_fast"), `"fast"`) {
			return
		}
		if err := conn.WriteTextContext(ctx, notificationFrame("sub-1", `{"number":"0x1"}`)); err != nil {
			t.Errorf("notification: %v", err)
			return
		}
		select {
		case <-releaseA:
		case <-ctx.Done():
			return
		}
		if !respond(a, `"slow"`) {
			return
		}
		respond(read("eth_unsubscribe"), `true`)
	}))
	t.Cleanup(srv.Close)
	certFile := filepath.Join(t.TempDir(), "loopback.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", certFile)
	t.Setenv("SSL_CERT_DIR", t.TempDir())

	tr := dialTestTransport(t, "wss"+strings.TrimPrefix(srv.URL, "https"), 0)
	sub, err := tr.Subscribe(ctx, "newHeads")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Unsubscribe()
	aDone := make(chan rpc.Response, 1)
	go func() { aDone <- tr.Call(ctx, "eth_slow") }()
	awaitLifecycleSignal(t, aSeen)
	b := tr.Call(ctx, "eth_fast")
	if b.Err() != nil || b.Exchange.Progress != rpc.ExchangeCompleted || b.Answer.Kind != rpc.AnswerResult || string(b.Answer.Result) != `"fast"` {
		t.Fatalf("B behind withheld A: %+v err=%v", b, b.Err())
	}
	select {
	case event := <-sub.Events():
		if event.SubscriptionID != "sub-1" || event.Method != "eth_subscription" || string(event.Result) != `{"number":"0x1"}` {
			t.Fatalf("subscription event=%+v", event)
		}
	case <-ctx.Done():
		t.Fatal("subscription notification blocked behind A")
	}
	select {
	case a := <-aDone:
		t.Fatalf("withheld A completed early: %+v", a)
	default:
	}
	if upgrades.Load() != 1 {
		t.Fatalf("calls/subscription used %d upgrades, want one", upgrades.Load())
	}
	release()
	select {
	case a := <-aDone:
		if a.Err() != nil || a.Exchange.Progress != rpc.ExchangeCompleted || a.Answer.Kind != rpc.AnswerResult || string(a.Answer.Result) != `"slow"` {
			t.Fatalf("released A=%+v err=%v", a, a.Err())
		}
	case <-ctx.Done():
		t.Fatal("released A did not finish")
	}
	sub.Unsubscribe()
	awaitLifecycleSignal(t, peerDone)
}
