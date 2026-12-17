package wsscontract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
	"github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/core/types"
)

// This dialer exists only in the experiment: production backend selection stays
// unchanged. Reconnection remains with pool.Source and the subscription owner.
type recoveryBackendDialer struct {
	suite   *BackendSuite
	backend string
	dials   atomic.Int32
}

func (*recoveryBackendDialer) SupportsBoundedSubscriptions() bool { return true }
func (d *recoveryBackendDialer) DialContext(ctx context.Context, endpoint string) (transport.Transport, error) {
	d.dials.Add(1)
	conn, class := d.suite.backendInteropDial(ctx, DialConfig{Endpoint: endpoint, Backend: d.backend})
	if conn == nil {
		return nil, fmt.Errorf("recovery dial: %s", class)
	}
	return streamrpc.New(conn, streamrpc.Options{ResponseLimit: 1 << 16}), nil
}

// A real socket cut ends a pending call. The existing owner must subscribe on a
// new pool connection and publish a new-epoch child, without replaying the call.
func (b *BackendSuite) TestBackendPoolAndSubscriptionOwnerRecoverSocketCut(t *testing.T) {
	for _, backend := range b.Backends {
		t.Run(backend, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			first := &types.Header{Number: big.NewInt(100), Difficulty: big.NewInt(1), GasLimit: 30_000_000}
			second := &types.Header{Number: big.NewInt(101), Difficulty: big.NewInt(1), GasLimit: 30_000_000, ParentHash: first.Hash()}
			header := func(h *types.Header) json.RawMessage {
				raw, err := json.Marshal(h)
				if err != nil {
					t.Fatal(err)
				}
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(raw, &fields); err != nil {
					t.Fatal(err)
				}
				// Model an official response, which omits inactive fork fields.
				for _, name := range []string{"baseFeePerGas", "withdrawalsRoot", "blobGasUsed", "excessBlobGas", "parentBeaconBlockRoot", "requestsHash", "blockAccessListHash", "slotNumber"} {
					if string(fields[name]) == "null" {
						delete(fields, name)
					}
				}
				fields["hash"] = json.RawMessage(fmt.Sprintf("%q", h.Hash().Hex()))
				raw, err = json.Marshal(fields)
				if err != nil {
					t.Fatal(err)
				}
				return raw
			}
			headers := []json.RawMessage{header(first), header(second)}
			var connections, firstCalls, secondCalls, identities atomic.Int32
			pending := make(chan struct{})
			cut := make(chan struct{})
			serverErrors := make(chan error, 8)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := wstest.Upgrade(t, w, r)
				if err != nil {
					serverErrors <- err
					return
				}
				defer conn.Close() //nolint:errcheck // Physical test-peer cleanup.
				n := connections.Add(1)
				if n > 2 {
					serverErrors <- fmt.Errorf("unexpected connection %d", n)
					return
				}
				for {
					_, body, err := conn.ReadData(ctx)
					if err != nil {
						return
					}
					var request struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
					}
					if err := json.Unmarshal(body, &request); err != nil {
						serverErrors <- err
						return
					}
					result := "true"
					switch request.Method {
					case "eth_chainId":
						identities.Add(1)
						result = `"0x1"`
					case "eth_subscribe":
						result = fmt.Sprintf(`"head-%d"`, n)
					case "eth_getBalance":
						if n == 1 {
							firstCalls.Add(1)
							close(pending)
							select {
							case <-cut:
							case <-ctx.Done():
							}
							return // TCP close, not a graceful WebSocket close or a manual redial.
						}
						secondCalls.Add(1)
						result = `"0x65"`
					case "eth_unsubscribe":
					default:
						serverErrors <- fmt.Errorf("unexpected method %s", request.Method)
						return
					}
					response := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, request.ID, result))
					if err := conn.WriteTextContext(ctx, response); err != nil {
						return
					}
					if request.Method == "eth_subscribe" {
						message := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","method":"eth_subscription","params":{"subscription":"head-%d","result":%s}}`, n, headers[n-1]))
						if err := conn.WriteTextContext(ctx, message); err != nil {
							return
						}
					}
				}
			}))
			defer srv.Close()
			dialer := &recoveryBackendDialer{suite: b, backend: backend}
			p, err := pool.NewWithMembers(1, []pool.Member{{Name: "local", URL: "ws" + strings.TrimPrefix(srv.URL, "http"), Dialer: dialer}})
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			sources, err := p.SubscriptionSources()
			if err != nil || len(sources) != 1 {
				t.Fatalf("sources=%v err=%v", sources, err)
			}
			source := sources[0]
			policy := subscription.HeadSubscriptionPolicy{MemoryBytes: 8 << 20, RetainedNodes: 16, MaxConcurrentRequests: 2, WireMessages: 8, WireBytes: 1 << 16, MaxMessageBytes: 1 << 14, RetryDelay: time.Millisecond, RequestTimeout: time.Second}
			sub, err := subscription.NewHead(ctx, ctx, func() ([]subscription.Source, error) { return []subscription.Source{source}, nil }, policy, rpc.CorroborationForwarded, subscription.RuntimeHooks{})
			if err != nil {
				t.Fatal(err)
			}
			defer sub.Close() //nolint:errcheck // Joins subscription work.
			basis := sub.Basis()
			awaitHeader := func(want *types.Header) subscription.HeadDelivery {
				t.Helper()
				for {
					event, err := sub.Next(ctx)
					if err != nil {
						t.Fatal(err)
					}
					for _, delivered := range event.Path.Appended {
						if string(delivered.Header.Hash) == want.Hash().Hex() {
							return delivered
						}
					}
				}
			}
			before := awaitHeader(first)
			failed := make(chan rpc.Response, 1)
			go func() { failed <- source.Call(ctx, "eth_getBalance", "0x1", "latest") }()
			select {
			case <-pending:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			close(cut)
			select {
			case response := <-failed:
				if !errors.Is(response.Err(), transport.ErrConnectionClosed) || response.Answer.Kind != rpc.AnswerUnassessed {
					t.Fatalf("cut pending response=%+v err=%v", response, response.Err())
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			after := awaitHeader(second)
			if before.ObjectSupplier.Epoch.SourceID != source.ID() || before.ObjectSupplier.Epoch.Generation != 1 || after.ObjectSupplier.Epoch.SourceID != source.ID() || after.ObjectSupplier.Epoch.Generation <= before.ObjectSupplier.Epoch.Generation {
				t.Fatalf("supplier epochs before=%+v after=%+v", before.ObjectSupplier, after.ObjectSupplier)
			}
			if !reflect.DeepEqual(sub.Basis(), basis) || after.Tier != subscription.Forwarded {
				t.Fatalf("recovery changed fixed basis/tier: %+v %v", sub.Basis(), after.Tier)
			}
			result, err := source.CallContext(ctx, "eth_getBalance", "0x1", "latest")
			if err != nil || string(result) != `"0x65"` {
				t.Fatalf("new explicit call=%s err=%v", result, err)
			}
			if connections.Load() != 2 || dialer.dials.Load() != 2 || firstCalls.Load() != 1 || secondCalls.Load() != 1 {
				t.Fatalf("connections=%d dials=%d identities=%d calls=%d/%d", connections.Load(), dialer.dials.Load(), identities.Load(), firstCalls.Load(), secondCalls.Load())
			}
			select {
			case err := <-serverErrors:
				t.Fatal(err)
			default:
			}
			t.Logf("backend=%s socket-cut: pending call failed; new connection and epoch; no replay; chain_identity_probes=%d (existing Source lifetime cache)", backend, identities.Load())
		})
	}
}
