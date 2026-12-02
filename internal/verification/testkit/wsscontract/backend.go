package wsscontract

import (
	"context"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
)

// BackendSuite supplies physical adapters without importing an experiment library.
type BackendSuite struct {
	Backends      []string
	InteropDial   func(context.Context, DialConfig) (streamrpc.MessageConn, string)
	SoakDial      func(context.Context, DialConfig) (streamrpc.MessageConn, string, SoakDialEvidence)
	ExtraClassify func(error) string
}

func (b *BackendSuite) backendInteropDial(ctx context.Context, cfg DialConfig) (streamrpc.MessageConn, string) {
	return b.InteropDial(ctx, cfg)
}
func (b *BackendSuite) backendSoakDial(ctx context.Context, cfg DialConfig) (streamrpc.MessageConn, string, SoakDialEvidence) {
	return b.SoakDial(ctx, cfg)
}
func (b *BackendSuite) Class(err error) string { return b.backendInteropClass(err) }
func (b *BackendSuite) UnknownPhases(scope string) SoakDialEvidence {
	return b.backendSoakUnknownPhases(scope)
}

func (b *BackendSuite) HTTPClass(status int) string { return b.backendInteropHTTPClass(status) }
