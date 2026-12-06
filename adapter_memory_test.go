package ethguard_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	stdruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

const adapterEvidenceBudget = 1024

// The public limit is a nominal test capacity, not an allocation or a product target.
const adapterTestCapacity uint64 = 64 << 30

func adapterOpen(t *testing.T, endpoint string, capacity uint64, recorder observe.Recorder, logger *slog.Logger) (*ethguard.Client, *ethadapter.Client) {
	t.Helper()
	c, err := ethguard.Open(ethguard.Config{ChainID: 1, Endpoints: []string{endpoint}, MaxMemoryBytes: capacity, Recorder: recorder, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, ethadapter.New(c)
}

// Probe the actual public defaults: B/E/connection R come from Status; native
// ChainID's complete active peak is the default Small/fast reserve. The adapter
// callback sees its complete A/R before From, without starting native business.
// The same endpoint is used for the later exact-capacity client, so URL-owned B
// is identical. Callers compare network counts after this probe has retired.
func adapterPublicAmounts(t *testing.T, endpoint string, declaration adapterbridge.Declaration) (fixed, fast, active, resident uint64) {
	t.Helper()
	c, _ := adapterOpen(t, endpoint, adapterTestCapacity, nil, nil)
	initial := c.Status().Memory
	if _, _, err := c.ChainID(t.Context()); err != nil {
		t.Fatal(err)
	}
	fast = c.Status().Memory.PeakActiveBytes
	sentinel := errors.New("public amount probe")
	out := c.TryAdapterOperation(t.Context(), declaration, func(context.Context, *ethguard.Client, adapterbridge.Scope) error {
		held := c.Status().Memory
		active, resident = held.ActiveBytes, held.ResidentBytes-initial.ResidentBytes
		return sentinel
	}, nil)
	if !out.Handled || out.NativeStarted || !errors.Is(out.AdapterErr, sentinel) || active == 0 || fast == 0 {
		t.Fatalf("amount probe: %+v / %d / %d", out, active, fast)
	}
	fixed = initial.BaselineBytes + initial.EvidenceDeclaredBytes + initial.ResidentBytes
	c.Close()
	adapterAwaitConnectionRetirement(t, c)
	return
}

func adapterIdle(t *testing.T, c *ethguard.Client) {
	t.Helper()
	u := c.Status().Memory
	if u.Entries != 0 || u.Waiters != 0 || u.ActiveBytes != 0 || u.EvidenceActiveBytes != 0 {
		t.Fatalf("live call after return: %+v", u)
	}
}
func adapterCapture(t *testing.T, c *ethguard.ResultCapture) ethguard.CallResult {
	t.Helper()
	r, done, err := c.Result()
	if err != nil || !done {
		t.Fatalf("capture: done=%v err=%v", done, err)
	}
	return r
}
func adapterHeader(t *testing.T) (json.RawMessage, common.Hash) {
	t.Helper()
	h := &types.Header{Number: big.NewInt(16), Difficulty: new(big.Int), UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash, GasLimit: 30000000, Time: 192, BaseFee: new(big.Int)}
	raw, err := h.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	// Omit inactive optional header fields in the synthetic provider fixture.
	for key, value := range fields {
		if string(value) == "null" {
			delete(fields, key)
		}
	}
	fields["transactions"] = json.RawMessage(`[]`)
	fields["uncles"] = json.RawMessage(`[]`)
	fields["size"] = json.RawMessage(`"0x200"`)
	raw, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return raw, h.Hash()
}
func adapterTransaction(t *testing.T) *types.Transaction {
	t.Helper()
	key, err := crypto.HexToECDSA(strings.Repeat("01", 32))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := types.SignTx(types.NewTransaction(7, common.Address{1}, big.NewInt(1), 21000, big.NewInt(1), nil), types.HomesteadSigner{}, key)
	if err != nil {
		t.Fatal(err)
	}
	return tx
}
func adapterReceipt(t *testing.T, hash, block common.Hash) json.RawMessage {
	t.Helper()
	r := &types.Receipt{Type: types.LegacyTxType, Status: types.ReceiptStatusSuccessful, CumulativeGasUsed: 21000, Logs: []*types.Log{}, TxHash: hash, GasUsed: 21000, BlockHash: block, BlockNumber: big.NewInt(16), EffectiveGasPrice: big.NewInt(1)}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "root")
	fields["from"] = json.RawMessage(`"0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`)
	raw, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func adapterNode(t *testing.T) *rpctest.Node {
	t.Helper()
	n := rpctest.NewNode(1)
	t.Cleanup(n.Close)
	head, _ := adapterHeader(t)
	n.ReturnRaw("eth_getBlockByNumber", head)
	n.ReturnRaw("eth_getBlockByHash", head)
	return n
}
func adapterCalls(n *rpctest.Node, method string) int {
	count := 0
	for _, c := range n.Calls() {
		if c.Method == method {
			count++
		}
	}
	return count
}

func TestAdapterMemoryHTTPCompleteAmountAndPreConversionRejection(t *testing.T) {
	decl := adapterbridge.Declaration{Kind: adapterbridge.NativeRead, Method: "eth_call", Output: adapterbridge.Identity}
	for _, short := range []uint64{0, 1} {
		t.Run(fmt.Sprint(short), func(t *testing.T) {
			n := adapterNode(t)
			n.Return("eth_call", "0x1234")
			fixed, fast, amount, resident := adapterPublicAmounts(t, n.URL(), decl)
			if resident != 0 {
				t.Fatalf("unary resident=%d", resident)
			}
			before := len(n.Calls())
			c, _ := adapterOpen(t, n.URL(), fixed+fast+amount-short, nil, nil)
			var event ethadapter.AuditEvent
			a := ethadapter.New(c, ethadapter.WithAudit(func(_ context.Context, e ethadapter.AuditEvent) { event = e }))
			ctx, capture := ethguard.WithResult(t.Context())
			out, err := a.CallContract(ctx, ethereum.CallMsg{Value: big.NewInt(-1)}, nil)
			_, published, captureErr := capture.Result()
			if out != nil || err == nil || published || captureErr != nil || len(n.Calls()) != before || event.CoreErr != nil || event.AdapterErr == nil {
				t.Fatalf("precondition leaked: out=%x err=%v event=%+v", out, err, event)
			}
			if short == 1 && !errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatalf("before From=%v", err)
			}
			if short == 0 {
				var conversion *ethadapter.ConversionError
				if !errors.As(err, &conversion) {
					t.Fatalf("exact amount did not reach From: %v", err)
				}
				out, err = a.CallContract(t.Context(), ethereum.CallMsg{}, nil)
				if err != nil || !bytes.Equal(out, []byte{0x12, 0x34}) {
					t.Fatalf("exact call=%x %v", out, err)
				}
			}
			adapterIdle(t, c)
		})
	}
}

func TestAdapterMemoryHTTPShapeAndErrorOwnership(t *testing.T) {
	for _, stage := range []string{"shape", "from", "native", "to", "success"} {
		t.Run(stage, func(t *testing.T) {
			n := adapterNode(t)
			n.Return("eth_getBalance", "0x2a")
			n.ReturnRaw("eth_syncing", json.RawMessage(`{"startingBlock":"0x0","currentBlock":"0x10000000000000000","highestBlock":"0x10000000000000001"}`))
			if stage == "native" {
				n.Fail("eth_getBalance", -32001, "refused")
			}
			c, _ := adapterOpen(t, n.URL(), adapterTestCapacity, nil, nil)
			var event ethadapter.AuditEvent
			a := ethadapter.New(c, ethadapter.WithAudit(func(_ context.Context, e ethadapter.AuditEvent) { event = e }))
			ctx, capture := ethguard.WithResult(t.Context())
			var err error
			switch stage {
			case "shape":
				_, err = a.CallContract(ctx, ethereum.CallMsg{Value: new(big.Int).Lsh(big.NewInt(1), 16<<20)}, nil)
			case "from":
				_, err = a.CallContract(ctx, ethereum.CallMsg{Value: big.NewInt(-1)}, nil)
			case "to":
				_, err = a.SyncProgress(ctx)
			default:
				_, err = a.BalanceAt(ctx, common.Address{}, nil)
			}
			r, published, captureErr := capture.Result()
			if captureErr != nil {
				t.Fatal(captureErr)
			}
			switch stage {
			case "shape", "from":
				if err == nil || published || event.CoreErr != nil || event.AdapterErr == nil || len(n.Calls()) != 0 {
					t.Fatalf("pre: %v %+v published=%v", err, event, published)
				}
			case "native":
				if err == nil || !published || event.CoreErr == nil || event.AdapterErr != nil {
					t.Fatalf("native: %v %+v", err, event)
				}
			case "to":
				if err == nil || !published || r.Err != nil || event.CoreErr != nil || event.AdapterErr == nil {
					t.Fatalf("to: %v %+v", err, event)
				}
			case "success":
				if err != nil || !published || event.AdapterErr != nil || event.CoreErr != nil {
					t.Fatalf("success: %v %+v", err, event)
				}
			}
			adapterIdle(t, c)
		})
	}
}

func TestAdapterMemoryHTTPEvidenceFourthGenerationAndAuditCopies(t *testing.T) {
	for _, mode := range []string{"off", "funded", "unfunded"} {
		t.Run(mode, func(t *testing.T) {
			n := adapterNode(t)
			c, _ := adapterOpen(t, n.URL(), adapterTestCapacity, nil, nil)
			budget := adapterEvidenceBudget
			if mode == "unfunded" {
				budget = 64 << 20
			}
			wantE, amountErr := sourcecapture.ControlledWorksetBytesForGenerations(sourcecapture.Config{BudgetBytes: budget}, 4)
			if amountErr != nil {
				t.Fatal(amountErr)
			}
			if mode == "unfunded" && wantE <= c.Status().Memory.EvidenceDeclaredBytes {
				t.Fatal("fixture did not exceed public E")
			}

			var event ethadapter.AuditEvent
			var during ethguard.MemoryStatus
			a := ethadapter.New(c, ethadapter.WithAudit(func(_ context.Context, e ethadapter.AuditEvent) {
				event = e
				during = c.Status().Memory
			}))
			ctx := t.Context()
			var err error
			if mode != "off" {
				ctx, err = ethguard.WithSourceEvidence(ctx, budget)
				if err != nil {
					t.Fatal(err)
				}
			}
			ctx, capture := ethguard.WithResult(ctx)
			h, err := a.HeaderByNumber(ctx, nil)
			if err != nil || h == nil {
				t.Fatalf("header=%v %v", h, err)
			}
			r := adapterCapture(t, capture)
			if !reflect.DeepEqual(r, event.CallResult) {
				t.Fatal("audit differs before caller mutation")
			}
			if during.Entries != 1 || during.ActiveBytes == 0 {
				t.Fatalf("observer did not retain admission: %+v", during)
			}
			if mode == "funded" {
				if during.EvidenceActiveBytes != wantE || r.SourceEvidence == nil || len(r.SourceEvidence.Raw) == 0 {
					t.Fatalf("E4 not retained: %+v %+v", during, r.SourceEvidence)
				}
			} else {
				if during.EvidenceActiveBytes != 0 {
					t.Fatalf("unexpected E: %+v", during)
				}
				if mode != "off" && (r.SourceEvidence == nil || !r.SourceEvidence.Truncated) {
					t.Fatalf("missing zero-retention evidence: %+v", r.SourceEvidence)
				}
			}
			event.CallResult.Decision.Value[0] = '!'
			h.Number.SetInt64(99)
			again := adapterCapture(t, capture)
			if again.Decision.Value[0] == '!' || !bytes.Contains(again.Decision.Value, []byte(`"number":"0x10"`)) {
				t.Fatal("geth/audit/capture share backing")
			}
			if e := event.CallResult.SourceEvidence; e != nil && len(e.Raw) > 0 && len(e.Raw[0].Value) > 0 {
				e.Raw[0].Value[0] = '!'
				if adapterCapture(t, capture).SourceEvidence.Raw[0].Value[0] == '!' {
					t.Fatal("audit raw evidence aliases capture")
				}
			}
			adapterIdle(t, c)
		})
	}
}

type adapterRecordFunc func(observe.DecisionEvent)

func (f adapterRecordFunc) RecordDecision(e observe.DecisionEvent) { f(e) }

func TestAdapterMemoryHTTPFinalCancellationAndAuditClose(t *testing.T) {
	for _, when := range []string{"native-end", "observer"} {
		t.Run(when, func(t *testing.T) {
			n := adapterNode(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var c *ethguard.Client
			var cancellationHook atomic.Bool
			recorder := adapterRecordFunc(func(e observe.DecisionEvent) {
				// A moving-number header resolves its reference first, then
				// performs the immutable business read by hash.
				if when == "native-end" && e.Method == "eth_getBlockByHash" {
					cancellationHook.Store(true)
					cancel()
				}
			})
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			c, _ = adapterOpen(t, n.URL(), adapterTestCapacity, recorder, logger)
			var event ethadapter.AuditEvent
			a := ethadapter.New(c, ethadapter.WithAudit(func(_ context.Context, e ethadapter.AuditEvent) {
				event = e
				if when == "observer" {
					c.Close()
					if u := c.Status().Memory; u.Entries != 1 || u.ActiveBytes == 0 {
						t.Errorf("Close refunded live observer: %+v", u)
					}
				}
			}))
			ctx, capture := ethguard.WithResult(ctx)
			h, err := a.HeaderByNumber(ctx, nil)
			r := adapterCapture(t, capture)
			if when == "native-end" {
				if !cancellationHook.Load() || h != nil || !errors.Is(err, context.Canceled) || !errors.Is(event.CoreErr, context.Canceled) || !errors.Is(r.Err, context.Canceled) {
					t.Fatalf("cancel=%v %v %+v", h, err, event)
				}
			} else {
				if err != nil || h == nil || r.Err != nil || event.CoreErr != nil {
					t.Fatalf("observer Close rewrote commit: %v %+v", err, event)
				}
			}
			if r.Decision != nil && !bytes.Contains(logs.Bytes(), []byte(`"status":"`+r.Decision.Status.String()+`"`)) {
				t.Fatalf("logger status differs from commit: %s", logs.Bytes())
			}
			adapterIdle(t, c)
		})
	}
}

func TestAdapterMemoryHTTPSyncTypedAndRawOneBroadcast(t *testing.T) {
	for _, typed := range []bool{false, true} {
		t.Run(fmt.Sprint(typed), func(t *testing.T) {
			n := adapterNode(t)
			tx := adapterTransaction(t)
			_, block := adapterHeader(t)
			receipt := adapterReceipt(t, tx.Hash(), block)
			n.Return("eth_sendRawTransaction", tx.Hash().Hex())
			var attempts atomic.Int32
			n.Handle("eth_getTransactionReceipt", func(rpctest.Call) (any, error) {
				if attempts.Add(1) <= 2 {
					return nil, nil
				}
				return receipt, nil
			})
			c, _ := adapterOpen(t, n.URL(), adapterTestCapacity, nil, nil)
			var event ethadapter.AuditEvent
			a := ethadapter.New(c, ethadapter.WithAudit(func(_ context.Context, e ethadapter.AuditEvent) {
				event = e
				u := c.Status().Memory
				if u.Entries != 1 || u.ResidentBytes == 0 {
					t.Errorf("Sync observer lost R: %+v", u)
				}
				c.Close()
			}))
			ctx, err := ethguard.WithSourceEvidence(t.Context(), adapterEvidenceBudget)
			if err != nil {
				t.Fatal(err)
			}
			ctx, capture := ethguard.WithResult(ctx)
			var got *types.Receipt
			if typed {
				got, err = a.SendTransactionSync(ctx, tx, nil)
			} else {
				raw, e := tx.MarshalBinary()
				if e != nil {
					t.Fatal(e)
				}
				got, err = a.SendRawTransactionSync(ctx, raw, nil)
			}
			if err != nil || got == nil || got.TxHash != tx.Hash() {
				t.Fatalf("Sync=%v %v", got, err)
			}
			r := adapterCapture(t, capture)
			if !r.IsWriteAccepted() || r.ReceiptWait == nil || r.ReceiptWait.LastAttempt.Sequence != 3 || r.ReceiptWait.LastObservation.Sequence != 3 || adapterCalls(n, "eth_sendRawTransaction") != 1 || adapterCalls(n, "eth_getTransactionReceipt") != 3 {
				t.Fatalf("Sync rounds: %+v calls=%+v", r, n.Calls())
			}
			if !reflect.DeepEqual(r, event.CallResult) {
				t.Fatal("Sync audit/capture mismatch")
			}
			event.CallResult.ReceiptWait.LastAttempt.Decision.Value[0] = '!'
			got.BlockNumber.SetInt64(99)
			again := adapterCapture(t, capture)
			if again.ReceiptWait.LastAttempt.Decision.Value[0] == '!' || again.ReceiptWait.LastObservation.Decision.Value[0] == '!' {
				t.Fatal("Sync retained positions/audit alias")
			}
			adapterIdle(t, c)
			if u := c.Status().Memory; u.ResidentOwners != 0 || u.ResidentBytes != 0 {
				t.Fatalf("Sync R leaked: %+v", u)
			}
		})
	}
}

func TestAdapterMemoryHTTPSyncPreflightAndFinalCancellation(t *testing.T) {
	for _, fail := range []string{"capacity", "cancel"} {
		t.Run(fail, func(t *testing.T) {
			n := adapterNode(t)
			tx := adapterTransaction(t)
			_, block := adapterHeader(t)
			n.Return("eth_sendRawTransaction", tx.Hash().Hex())
			n.ReturnRaw("eth_getTransactionReceipt", adapterReceipt(t, tx.Hash(), block))
			capacity := adapterTestCapacity
			decl := adapterbridge.Declaration{Kind: adapterbridge.TransactionSync, Method: "eth_sendRawTransaction", Output: adapterbridge.Receipt, LibraryBinary: true}
			fixed, fast, active, resident := adapterPublicAmounts(t, n.URL(), decl)
			if fail == "capacity" {
				capacity = fixed + fast + active + resident - 1
			}
			before := len(n.Calls())

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			record := adapterRecordFunc(func(e observe.DecisionEvent) {
				if fail == "cancel" && e.Method == "eth_getTransactionReceipt" {
					cancel()
				}
			})
			c, a := adapterOpen(t, n.URL(), capacity, record, nil)
			ctx, capture := ethguard.WithResult(ctx)
			out, err := a.SendTransactionSync(ctx, tx, nil)
			if out != nil || err == nil {
				t.Fatalf("Sync failure=%v %v", out, err)
			}
			if fail == "capacity" {
				_, done, e := capture.Result()
				if !errors.Is(err, rpc.ErrMemoryBudget) || done || e != nil || len(n.Calls()) != before {
					t.Fatalf("preflight=%v published=%v calls=%v", err, done, n.Calls())
				}
			} else {
				r := adapterCapture(t, capture)
				if !errors.Is(err, context.Canceled) || !r.IsWriteAccepted() || r.ReceiptWait == nil {
					t.Fatalf("cancel lost write facts: %v %+v", err, r)
				}
			}
			adapterIdle(t, c)
		})
	}
}

func adapterDuplex(t *testing.T, kind string, oversized bool) (string, *atomic.Int32) {
	t.Helper()
	head, _ := adapterHeader(t)
	if oversized {
		head = append(head, bytes.Repeat([]byte{' '}, (64<<10)+1-len(head))...)
	} // Exceeds the public reference response cap.
	connections := new(atomic.Int32)
	serve := func(read func() ([]byte, error), write func([]byte) error) {
		for {
			raw, err := read()
			if err != nil {
				return
			}
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if err := json.Unmarshal(raw, &req); err != nil {
				t.Error(err)
				return
			}
			result := json.RawMessage(`"0x1"`)
			if req.Method == "eth_getBlockByNumber" || req.Method == "eth_getBlockByHash" {
				result = head
			} else if req.Method != "eth_chainId" {
				t.Errorf("unexpected duplex method %s", req.Method)
				return
			}
			response := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result))
			if err := write(response); err != nil {
				return
			}
		}
	}
	if kind == "wss" {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := wstest.Upgrade(t, w, r)
			if err != nil {
				t.Error(err)
				return
			}
			connections.Add(1)
			defer func() { _ = conn.Close() }()
			serve(conn.ReadMessage, conn.WriteText)
		}))
		t.Cleanup(server.Close)
		return "ws" + strings.TrimPrefix(server.URL, "http"), connections
	}
	if stdruntime.GOOS == "windows" {
		t.Skip("Unix socket fixture")
	}
	dir, err := os.MkdirTemp("/tmp", "eg-adapter-memory-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "node.ipc")
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var active sync.Map
	var workers sync.WaitGroup
	workers.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			active.Store(conn, true)
			connections.Add(1)
			workers.Go(func() {
				defer func() { _ = conn.Close() }()
				defer active.Delete(conn)
				reader := bufio.NewReader(conn)
				serve(func() ([]byte, error) { return reader.ReadBytes('\n') }, func(raw []byte) error { _, err := conn.Write(append(raw, '\n')); return err })
			})
		}
	})
	t.Cleanup(func() {
		_ = listener.Close()
		active.Range(func(k, _ any) bool { _ = k.(net.Conn).Close(); return true })
		workers.Wait()
	})
	return path, connections
}

func adapterAwaitConnectionRetirement(t *testing.T, c *ethguard.Client) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		u := c.Status().Memory
		if u.ResidentOwners == 0 && u.ResidentBytes == 0 {
			if !u.Closed || u.TotalBytes != u.BaselineBytes+u.EvidenceDeclaredBytes {
				t.Fatalf("retired connection left a live charge: %+v", u)
			}
			return
		}
		select {
		case <-deadline.C:
			t.Fatalf("actual reader retirement retained connection charge: %+v", u)
		case <-tick.C:
		}
	}
}

func TestAdapterMemoryDuplexSharedOwnerCapsAndAuditClose(t *testing.T) {
	for _, kind := range []string{"wss", "ipc"} {
		for _, oversized := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%v", kind, oversized), func(t *testing.T) {
				endpoint, connections := adapterDuplex(t, kind, oversized)
				c, _ := adapterOpen(t, endpoint, adapterTestCapacity, nil, nil)
				var event ethadapter.AuditEvent
				a := ethadapter.New(c, ethadapter.WithAudit(func(_ context.Context, e ethadapter.AuditEvent) { event = e }))
				for i := 0; i < 2; i++ {
					id, err := a.ChainID(t.Context())
					if err != nil || id.Int64() != 1 {
						t.Fatalf("chain=%v %v", id, err)
					}
				}
				h, err := a.HeaderByNumber(t.Context(), nil)
				if oversized {
					if err == nil || h != nil || event.CoreErr == nil || event.AdapterErr != nil {
						t.Fatalf("bounded header=%v %v %+v", h, err, event)
					}
				} else {
					if err != nil || h == nil {
						t.Fatalf("header=%v %v", h, err)
					}
				}
				if connections.Load() != 1 {
					t.Fatalf("view opened %d connections", connections.Load())
				}
				if u := c.Status().Memory; u.ResidentOwners != 1 || u.ResidentBytes == 0 {
					t.Fatalf("missing connection R: %+v", u)
				}
				a = ethadapter.New(c, ethadapter.WithAudit(func(context.Context, ethadapter.AuditEvent) { c.Close() }))
				if _, err := a.ChainID(t.Context()); err != nil {
					t.Fatalf("audit Close=%v", err)
				}
				adapterIdle(t, c)
				adapterAwaitConnectionRetirement(t, c)
			})
		}
	}
}

// The native absent conclusion remains authoritative through the adapter map.
func TestAdapterMemoryHTTPNotFoundKeepsNativeCapture(t *testing.T) {
	n := adapterNode(t)
	n.Return("eth_getTransactionReceipt", nil)
	c, _ := adapterOpen(t, n.URL(), adapterTestCapacity, nil, nil)
	var event ethadapter.AuditEvent
	a := ethadapter.New(c, ethadapter.WithAudit(func(_ context.Context, e ethadapter.AuditEvent) { event = e }))
	ctx, capture := ethguard.WithResult(t.Context())
	got, err := a.TransactionReceipt(ctx, common.Hash{1})
	r := adapterCapture(t, capture)
	if got != nil || !errors.Is(err, ethereum.NotFound) || !errors.Is(r.Err, rpc.ErrNotFound) || !errors.Is(event.CoreErr, rpc.ErrNotFound) || event.AdapterErr != nil {
		t.Fatalf("NotFound ownership: %v %+v %+v", err, r, event)
	}
	adapterIdle(t, c)
}

func TestAdapterMemoryHTTPRootRejectsNilWorkBeforeCapture(t *testing.T) {
	n := adapterNode(t)
	c, _ := adapterOpen(t, n.URL(), adapterTestCapacity, nil, nil)
	ctx, capture := ethguard.WithResult(t.Context())
	observed := 0
	outcome := c.TryAdapterOperation(ctx, adapterbridge.Declaration{Kind: adapterbridge.NativeRead, Method: "eth_chainId", Output: adapterbridge.Identity}, nil, func(_ context.Context, result ethguard.CallResult, out adapterbridge.Outcome) {
		observed++
		if result.Err != nil || out.NativeStarted || out.CoreErr != nil || !errors.Is(out.AdapterErr, ethguard.ErrInvalidRequest) {
			t.Errorf("nil-work observation: %+v %+v", result, out)
		}
	})
	_, published, captureErr := capture.Result()
	if !outcome.Handled || outcome.NativeStarted || outcome.CoreErr != nil || !errors.Is(outcome.AdapterErr, ethguard.ErrInvalidRequest) || observed != 1 || published || captureErr != nil || len(n.Calls()) != 0 {
		t.Fatalf("nil work consumed execution: %+v observed=%d published=%v captureErr=%v", outcome, observed, published, captureErr)
	}
	adapterIdle(t, c)
}
