package http

import (
	"context"
	"errors"
	"fmt"
	nethttp "net/http"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

type limitSelectionBody struct {
	*strings.Reader
	closes  int
	onClose func()
}

func (b *limitSelectionBody) Close() error {
	b.closes++
	if b.onClose != nil {
		b.onClose()
	}
	return nil
}

func TestCallBoundedSelectsStricterCeiling(t *testing.T) {
	for _, ceiling := range []struct {
		name                  string
		wireExtra, localExtra int64
		source                transport.LimitSource
	}{
		{"wire-smaller", 0, 512, transport.WireLimit},
		{"local-smaller", 512, 0, transport.LocalMethodCap},
		{"equal-is-local", 0, 0, transport.LocalMethodCap},
	} {
		for _, answer := range []struct {
			name, body string
			kind       rpc.AnswerKind
		}{
			{"result", `{"jsonrpc":"2.0","id":1,"result":"0x1"}`, rpc.AnswerResult},
			{"error", `{"jsonrpc":"2.0","id":1,"error":{"code":3,"message":"execution reverted"}}`, rpc.AnswerProtocolError},
		} {
			for _, extra := range []int{0, 1, 256} {
				t.Run(fmt.Sprintf("%s/%s/extra=%d", ceiling.name, answer.name, extra), func(t *testing.T) {
					limit := int64(len(answer.body))
					// The entire prefix is a valid answer. Extra whitespace must
					// still count toward the limit and must not be interpreted.
					raw := answer.body + strings.Repeat(" ", extra)
					body := &limitSelectionBody{Reader: strings.NewReader(raw)}
					tr := newTransport("http://test.invalid", limit+ceiling.wireExtra)
					defer tr.Close()
					tr.client.Transport = roundTripperFunc(func(req *nethttp.Request) (*nethttp.Response, error) {
						_ = req.Body.Close()
						return &nethttp.Response{StatusCode: 200, Body: body, Header: make(nethttp.Header)}, nil
					})
					response := tr.CallBounded(t.Context(), limit+ceiling.localExtra, "m")
					if body.closes != 1 || len(raw)-body.Len() != min(len(raw), int(limit)+1) {
						t.Fatalf("body closes=%d bytes read=%d, limit=%d", body.closes, len(raw)-body.Len(), limit)
					}
					if err := response.Validate(); err != nil {
						t.Fatal(err)
					}
					if extra == 0 {
						if response.Exchange.Progress != rpc.ExchangeCompleted || response.Answer.Kind != answer.kind {
							t.Fatalf("exact-limit response=%+v", response)
						}
						if answer.kind == rpc.AnswerResult && (response.Err() != nil || string(response.Answer.Result) != `"0x1"`) {
							t.Fatalf("exact-limit result=%+v", response)
						}
						var protocol rpc.ProtocolError
						if answer.kind == rpc.AnswerProtocolError && !errors.As(response.Err(), &protocol) {
							t.Fatalf("exact-limit protocol error=%v", response.Err())
						}
						return
					}
					var exceeded *transport.BodyLimitError
					if !errors.As(response.Err(), &exceeded) || exceeded.Source != ceiling.source || exceeded.Limit != limit || !errors.Is(response.Err(), transport.ErrBodyTooLarge) {
						t.Fatalf("limit classification=%v, want %s/%d", response.Err(), ceiling.source, limit)
					}
					if errors.Is(response.Err(), rpc.ErrMemoryBudget) != (ceiling.source == transport.LocalMethodCap) {
						t.Fatalf("budget classification=%v, source=%s", response.Err(), ceiling.source)
					}
					var protocol rpc.ProtocolError
					if response.Exchange.Progress != rpc.ExchangeResponded || response.Exchange.HTTPStatus != 200 || response.Answer.Kind != rpc.AnswerUnassessed || response.Answer.Result != nil || response.Answer.RPCError != nil || errors.As(response.Err(), &protocol) {
						t.Fatalf("oversized prefix was interpreted: %+v", response)
					}
				})
			}
		}
	}
}

func TestCallBoundedContextWinsSelectedCeiling(t *testing.T) {
	for _, limits := range []struct {
		name        string
		wire, local int64
	}{
		{"wire-smaller", 16, 32},
		{"local-smaller", 32, 16},
		{"equal", 16, 16},
	} {
		for _, status := range []int{200, 503} {
			t.Run(fmt.Sprintf("%s/status=%d", limits.name, status), func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				raw := strings.Repeat("x", maxStatusBody+2)
				body := &limitSelectionBody{Reader: strings.NewReader(raw), onClose: cancel}
				tr := newTransport("http://test.invalid", limits.wire)
				defer tr.Close()
				tr.client.Transport = roundTripperFunc(func(req *nethttp.Request) (*nethttp.Response, error) {
					_ = req.Body.Close()
					return &nethttp.Response{StatusCode: status, Body: body, Header: make(nethttp.Header)}, nil
				})
				response := tr.CallBounded(ctx, limits.local, "m")
				if !errors.Is(response.Err(), context.Canceled) || errors.Is(response.Err(), rpc.ErrMemoryBudget) || errors.Is(response.Err(), transport.ErrBodyTooLarge) {
					t.Fatalf("context did not win: %v", response.Err())
				}
				if body.closes != 1 || response.Exchange.Progress != rpc.ExchangeResponded || response.Exchange.HTTPStatus != status || response.Answer.Kind != rpc.AnswerUnassessed {
					t.Fatalf("closes=%d response=%+v", body.closes, response)
				}
			})
		}
	}
}
