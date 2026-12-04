// Package ipc connects the shared duplex RPC owner to local sockets and pipes.
package ipc

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/sources/endpoint"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
)

const DefaultReadLimit = jsonsafe.MaxBodyBytes

var ErrUnsupportedPlatform = errors.New("ipc: endpoint is unsupported on this platform")

// Dialer consumes frozen IPC dial targets. Configuration owns URI parsing and
// relative-path resolution; physical dialing never reinterprets the cwd.
type Dialer struct {
	ReadLimit       int64
	MessageTimeout  time.Duration
	PendingMessages int
	PendingBytes    uint64
	BeginMemory     func() transport.MemoryObservation
}

func NewDialer() Dialer                           { return Dialer{} }
func (Dialer) SupportsBoundedSubscriptions() bool { return true }

func (d Dialer) SupportsBoundedReads() bool {
	return d.ReadLimit > 0 && d.ReadLimit <= jsonsafe.MaxBodyBytes && d.MessageTimeout > 0 && d.PendingMessages > 0 && d.PendingBytes > 0
}

func (d Dialer) ConnectionReadLimit() int64 {
	if d.ReadLimit <= 0 {
		return DefaultReadLimit
	}
	return d.ReadLimit
}

func (d Dialer) DialContext(ctx context.Context, target string) (transport.Transport, error) {
	var observation transport.MemoryObservation
	if d.BeginMemory != nil {
		observation = d.BeginMemory()
	}
	transferred := false
	defer func() {
		if !transferred && observation != nil {
			observation.Release()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(target) && !strings.HasPrefix(target, `\\.\pipe\`) {
		return nil, fmt.Errorf("ipc: expected a frozen absolute path or named pipe target")
	}
	parsed, err := endpoint.Parse(target)
	if err != nil {
		return nil, fmt.Errorf("ipc: invalid dial target: %w", err)
	}
	if parsed.Transport() != endpoint.TransportIPC || parsed.DialTarget() != target {
		return nil, fmt.Errorf("ipc: dial target must already be normalized")
	}
	raw, err := dialLocal(ctx, parsed)
	if err != nil {
		return nil, fmt.Errorf("ipc: dial: %w", err)
	}
	if err := ctx.Err(); err != nil {
		_ = raw.Close()
		return nil, err
	}
	limit := d.ReadLimit
	if limit <= 0 {
		limit = DefaultReadLimit
	}
	transferred = true
	return &Transport{Transport: streamrpc.New(newConnWithTimeout(raw, limit, d.MessageTimeout), streamrpc.Options{PendingMessages: d.PendingMessages, PendingBytes: d.PendingBytes, Memory: observation, ResponseLimit: limit})}, nil
}

// Transport delegates all call, subscription and lifecycle state to streamrpc.
type Transport struct{ *streamrpc.Transport }

var _ transport.BoundedSubscriberDialer = Dialer{}
var _ transport.Transport = (*Transport)(nil)
