package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	nethttp "net/http"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

func TestChainIDBoundedLimitsCompleteEnvelope(t *testing.T) {
	for _, ceiling := range []struct {
		name                  string
		wireExtra, localExtra int64
		source                transport.LimitSource
	}{
		{"local", 512, 0, transport.LocalMethodCap},
		{"equal", 0, 0, transport.LocalMethodCap},
		{"wire", 0, 512, transport.WireLimit},
	} {
		for _, extra := range []int{0, 1, 256} {
			t.Run(fmt.Sprintf("%s/extra=%d", ceiling.name, extra), func(t *testing.T) {
				const envelope = `{"jsonrpc":"2.0","id":1,"result":"0xFF"}`
				limit := int64(len(envelope))
				raw := envelope + strings.Repeat(" ", extra)
				body := &limitSelectionBody{Reader: strings.NewReader(raw)}
				tr := newTransport("http://test.invalid", limit+ceiling.wireExtra)
				defer tr.Close()
				tr.client.Transport = roundTripperFunc(func(req *nethttp.Request) (*nethttp.Response, error) {
					request, err := io.ReadAll(req.Body)
					_ = req.Body.Close()
					if err != nil || string(request) != `{"jsonrpc":"2.0","id":1,"method":"eth_chainId"}` {
						t.Fatalf("identity request=%s err=%v", request, err)
					}
					return &nethttp.Response{StatusCode: 200, Body: body, Header: make(nethttp.Header)}, nil
				})
				value, err := tr.ChainIDBounded(t.Context(), limit+ceiling.localExtra)
				if body.closes != 1 || len(raw)-body.Len() != min(len(raw), int(limit)+1) {
					t.Fatalf("closes=%d read=%d limit=%d", body.closes, len(raw)-body.Len(), limit)
				}
				if extra == 0 {
					if err != nil || value == nil || value.Cmp(big.NewInt(255)) != 0 {
						t.Fatalf("exact-cap quantity=%v err=%v", value, err)
					}
					return
				}
				var exceeded *transport.BodyLimitError
				if value != nil || !errors.As(err, &exceeded) || exceeded.Limit != limit || exceeded.Source != ceiling.source {
					t.Fatalf("oversized identity=%v err=%v", value, err)
				}
				if errors.Is(err, rpc.ErrMemoryBudget) != (ceiling.source == transport.LocalMethodCap) {
					t.Fatalf("wrong limit origin: %v", err)
				}
			})
		}
	}
}

func TestChainIDBoundedPreservesQuantityAndErrorSemantics(t *testing.T) {
	for _, result := range []string{`"0x0"`, `"0xFF"`, `"0x123456789abcdef0123456789abcdef"`, `"0x01"`, `"0X1"`, `null`, `1`} {
		t.Run(result, func(t *testing.T) {
			envelope := `{"jsonrpc":"2.0","id":1,"result":` + result + `}`
			tr := newTransport("http://test.invalid", int64(len(envelope)))
			defer tr.Close()
			tr.client.Transport = roundTripperFunc(func(req *nethttp.Request) (*nethttp.Response, error) {
				_ = req.Body.Close()
				return &nethttp.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(envelope)), Header: make(nethttp.Header)}, nil
			})
			want, decodeErr := decodeHexQuantity(json.RawMessage(result))
			value, err := tr.ChainIDBounded(t.Context(), int64(len(envelope)))
			if decodeErr != nil {
				if err == nil || value != nil || err.Error() != decodeErr.Error() {
					t.Fatalf("quantity=%v err=%v want=%v", value, err, decodeErr)
				}
			} else if err != nil || value == nil || value.Cmp(want) != 0 {
				t.Fatalf("quantity=%v err=%v want=%v", value, err, want)
			}
		})
	}
	for _, status := range []int{200, 503} {
		t.Run(fmt.Sprintf("error/status=%d", status), func(t *testing.T) {
			const envelope = `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"unknown method"}}`
			tr := newTransport("http://test.invalid", int64(len(envelope)))
			defer tr.Close()
			tr.client.Transport = roundTripperFunc(func(req *nethttp.Request) (*nethttp.Response, error) {
				_ = req.Body.Close()
				return &nethttp.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(envelope)), Header: make(nethttp.Header)}, nil
			})
			value, err := tr.ChainIDBounded(t.Context(), int64(len(envelope)))
			var protocol rpc.ProtocolError
			var httpStatus rpc.HTTPStatusError
			if value != nil || (status == 200 && !errors.As(err, &protocol)) || (status == 503 && !errors.As(err, &httpStatus)) {
				t.Fatalf("identity=%v error=%v", value, err)
			}
		})
	}
}

func TestChainIDBoundedInvalidLimitDoesNotSend(t *testing.T) {
	tr := newTransport("http://test.invalid", DefaultBodyLimit)
	defer tr.Close()
	tr.client.Transport = roundTripperFunc(func(*nethttp.Request) (*nethttp.Response, error) {
		t.Fatal("invalid identity cap sent HTTP")
		return nil, nil
	})
	for _, state := range []string{"active", "canceled", "deadline"} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			switch state {
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "deadline":
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, time.Time{})
				defer cancel()
			}
			want := ctx.Err()
			if want == nil {
				want = rpc.ErrMemoryBudget
			}
			for _, limit := range []int64{-1, 0, jsonsafe.MaxBodyBytes + 1, math.MaxInt64} {
				response := tr.CallBounded(ctx, limit, "eth_chainId")
				if !errors.Is(response.Err(), want) || response.Exchange.Progress != rpc.ExchangeNotStarted || response.Answer.Kind != rpc.AnswerUnassessed {
					t.Fatalf("limit=%d response=%+v err=%v want=%v", limit, response, response.Err(), want)
				}
				if value, err := tr.ChainIDBounded(ctx, limit); value != nil || !errors.Is(err, want) {
					t.Fatalf("limit=%d value=%v err=%v want=%v", limit, value, err, want)
				}
			}
		})
	}
}

func TestChainIDBoundedCancellationClosesBody(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const envelope = `{"jsonrpc":"2.0","id":1,"result":"0x1"}`
	body := &limitSelectionBody{Reader: strings.NewReader(envelope + " "), onClose: cancel}
	tr := newTransport("http://test.invalid", DefaultBodyLimit)
	defer tr.Close()
	tr.client.Transport = roundTripperFunc(func(req *nethttp.Request) (*nethttp.Response, error) {
		_ = req.Body.Close()
		return &nethttp.Response{StatusCode: 200, Body: body, Header: make(nethttp.Header)}, nil
	})
	value, err := tr.ChainIDBounded(ctx, int64(len(envelope)))
	if value != nil || !errors.Is(err, context.Canceled) || errors.Is(err, rpc.ErrMemoryBudget) || body.closes != 1 {
		t.Fatalf("value=%v error=%v closes=%d", value, err, body.closes)
	}
}

var _ transport.BoundedReadDialer = Dialer{}
var _ transport.BoundedIdentityProber = (*Transport)(nil)
