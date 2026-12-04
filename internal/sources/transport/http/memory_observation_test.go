package http

import (
	"context"
	"fmt"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/codermaybe/ethguard/internal/sources/transport"
)

type headerMemoryLease struct{ released atomic.Bool }

func (l *headerMemoryLease) Retain() func() { return func() {} }
func (l *headerMemoryLease) Release()       { l.released.Store(true) }

type headerCloseBody struct {
	io.Reader
	entered, release chan struct{}
}

func (b *headerCloseBody) Close() error { close(b.entered); <-b.release; return nil }

func TestMemoryHTTPFactoryAndActualHeaderObservation(t *testing.T) {
	old := nethttp.DefaultTransport
	defer func() { nethttp.DefaultTransport = old }()
	base := &nethttp.Transport{MaxResponseHeaderBytes: 123456, ReadBufferSize: 8192, MaxIdleConns: 17}
	nethttp.DefaultTransport = base
	var recorded int64
	lease := new(headerMemoryLease)
	tr := newTransportWithMemory("http://localhost", DefaultBodyLimit, false, func(header int64) transport.MemoryObservation { recorded = header; return lease })
	defer tr.Close()
	if tr.conns == base || tr.conns.ReadBufferSize != 8192 || tr.conns.MaxIdleConns != 17 {
		t.Fatal("ordinary clone changed")
	}
	body := &headerCloseBody{Reader: strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":"0x1"}`), entered: make(chan struct{}), release: make(chan struct{})}
	tr.client = &nethttp.Client{Transport: roundTripFunc(func(*nethttp.Request) (*nethttp.Response, error) {
		return &nethttp.Response{StatusCode: 200, Body: body, Header: make(nethttp.Header)}, nil
	})}
	done := make(chan struct{})
	go func() { tr.Call(context.Background(), "eth_chainId"); close(done) }()
	<-body.entered
	tr.Close()
	if recorded != 123456 || lease.released.Load() {
		t.Fatal("header was guessed or refunded before Body.Close")
	}
	close(body.release)
	<-done
	if !lease.released.Load() {
		t.Fatal("header remained after call exit")
	}
	finite := newTransportWithMemory("http://localhost", DefaultBodyLimit, true, nil)
	defer finite.Close()
	if finite.conns.MaxResponseHeaderBytes != 64<<10 || finite.conns.ReadBufferSize != 4<<10 || finite.conns.WriteBufferSize != 4<<10 || finite.conns.MaxIdleConns != 2 || finite.conns.MaxIdleConnsPerHost != 2 {
		t.Fatal("finite factory inherited host settings")
	}
}

func TestMemoryHTTPHeaderCeilingKeepsTransportClassification(t *testing.T) {
	server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		w.Header().Set("X-Large", strings.Repeat("x", 80<<10))
		_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":"0x1"}`)
	}))
	defer server.Close()
	ordinary := newTransportWithMemory(server.URL, DefaultBodyLimit, false, nil)
	defer ordinary.Close()
	if got := ordinary.Call(t.Context(), "eth_chainId"); got.Err() != nil {
		t.Fatalf("ordinary header rejected: %v", got.Err())
	}
	finite := newTransportWithMemory(server.URL, DefaultBodyLimit, true, nil)
	defer finite.Close()
	response := finite.Call(t.Context(), "eth_chainId")
	if response.Exchange.Cause == nil || response.Answer.Result != nil {
		t.Fatalf("large header not transport failure: %+v", response)
	}
}
