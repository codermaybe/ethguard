package ethguard_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
	"github.com/codermaybe/ethguard/rpc"
	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/trie"
)

func adapterSubscriptionJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func adapterSubscriptionFields(t *testing.T, value any) map[string]json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(adapterSubscriptionJSON(t, value), &fields); err != nil {
		t.Fatal(err)
	}
	return fields
}

func adapterSubscriptionHeaderFields(t *testing.T, h *types.Header) map[string]json.RawMessage {
	t.Helper()
	fields := adapterSubscriptionFields(t, h)
	for key, value := range fields {
		if string(value) == "null" {
			delete(fields, key)
		}
	}
	return fields
}

func adapterSubscriptionTransactionFields(t *testing.T, tx *types.Transaction) map[string]json.RawMessage {
	t.Helper()
	fields := adapterSubscriptionFields(t, tx)
	// A mined RPC transaction supplies gasPrice even when the signed payload
	// carries fee caps. Transaction.MarshalJSON alone has no mined context.
	fields["gasPrice"] = adapterSubscriptionJSON(t, hexutil.EncodeBig(tx.GasPrice()))
	fields["from"] = adapterSubscriptionJSON(t, common.HexToAddress("0x1a642f0E3c3aF545E7AcBD38b07251B3990914F1"))
	fields["blockHash"] = adapterSubscriptionJSON(t, common.HexToHash("0xab"))
	fields["blockNumber"] = adapterSubscriptionJSON(t, "0x11")
	fields["transactionIndex"] = adapterSubscriptionJSON(t, "0x0")
	fields["blockTimestamp"] = adapterSubscriptionJSON(t, "0x7b")
	return fields
}

type adapterSubscriptionBlock struct {
	header      *types.Header
	headerRaw   json.RawMessage
	blockRaw    json.RawMessage
	receiptsRaw json.RawMessage
	receipts    []*types.Receipt
	logs        []types.Log
}

// adapterSubscriptionFixture builds independently signed payloads and both trie commitments.
// The small cases and the representative large case use the same proof path.
func adapterSubscriptionFixture(t *testing.T, parent common.Hash, height uint64, marker byte, txCount, logCount int) *adapterSubscriptionBlock {
	t.Helper()
	key, err := crypto.HexToECDSA(strings.Repeat("01", 32))
	if err != nil {
		t.Fatal(err)
	}
	address := common.HexToAddress("0x1234")
	topic := crypto.Keccak256Hash([]byte("Changed(uint256)"))
	txs := make([]*types.Transaction, txCount)
	receipts := make([]*types.Receipt, txCount)
	logs := make([]types.Log, 0, logCount)
	for i := range txs {
		input := []byte{marker}
		if txCount >= 200 {
			input = bytes.Repeat([]byte{marker}, 128)
		}
		txs[i], err = types.SignTx(types.NewTx(&types.LegacyTx{Nonce: height*1000 + uint64(i), To: &address, Gas: 100000, GasPrice: big.NewInt(1), Value: new(big.Int), Data: input}), types.LatestSignerForChainID(big.NewInt(1)), key)
		if err != nil {
			t.Fatal(err)
		}
		receipts[i] = &types.Receipt{Status: 1, CumulativeGasUsed: uint64(i+1) * 21000, GasUsed: 21000, TxHash: txs[i].Hash(), BlockNumber: new(big.Int).SetUint64(height), TransactionIndex: uint(i), EffectiveGasPrice: big.NewInt(1), Logs: []*types.Log{}}
		for index := i; index < logCount; index += txCount {
			data := common.BigToHash(big.NewInt(int64(index + 1))).Bytes()
			logAddress, topics := address, []common.Hash{topic}
			if txCount >= 200 {
				data = bytes.Repeat(data, 4)
				topics = append(topics, common.BigToHash(big.NewInt(int64(i+1))), common.BigToHash(big.NewInt(int64(index+1))))
			}
			if marker == 0xf0 && i%2 == 1 {
				logAddress = common.HexToAddress("0x5678")
				topics = []common.Hash{crypto.Keccak256Hash([]byte("Other(uint256)"))}
			}
			receipts[i].Logs = append(receipts[i].Logs, &types.Log{Address: logAddress, Topics: topics, Data: data})
		}
		receipts[i].Bloom = types.CreateBloom(receipts[i])
	}
	head := &types.Header{ParentHash: parent, UncleHash: types.EmptyUncleHash, Root: common.HexToHash("0x11"), TxHash: types.DeriveSha(types.Transactions(txs), trie.NewStackTrie(nil)), ReceiptHash: types.DeriveSha(types.Receipts(receipts), trie.NewStackTrie(nil)), Difficulty: new(big.Int), Number: new(big.Int).SetUint64(height), GasLimit: 30_000_000, GasUsed: uint64(txCount) * 21000, Time: 1000 + height, Extra: []byte{marker}}
	for _, receipt := range receipts {
		for i, v := range receipt.Bloom {
			head.Bloom[i] |= v
		}
	}
	txRows := make([]map[string]json.RawMessage, txCount)
	receiptRows := make([]map[string]json.RawMessage, txCount)
	for i, tx := range txs {
		receipts[i].BlockHash = head.Hash()
		for _, log := range receipts[i].Logs {
			log.BlockHash, log.BlockNumber, log.BlockTimestamp = head.Hash(), height, head.Time
			log.TxHash, log.TxIndex, log.Index = tx.Hash(), uint(i), uint(len(logs))
			logs = append(logs, *log)
		}
		txRows[i] = adapterSubscriptionTransactionFields(t, tx)
		txRows[i]["blockHash"] = adapterSubscriptionJSON(t, head.Hash())
		txRows[i]["blockNumber"] = adapterSubscriptionJSON(t, hexutil.EncodeUint64(height))
		txRows[i]["blockTimestamp"] = adapterSubscriptionJSON(t, hexutil.EncodeUint64(head.Time))
		txRows[i]["transactionIndex"] = adapterSubscriptionJSON(t, hexutil.EncodeUint64(uint64(i)))
		receiptRows[i] = adapterSubscriptionFields(t, receipts[i])
		receiptRows[i]["from"] = txRows[i]["from"]
		receiptRows[i]["to"] = adapterSubscriptionJSON(t, address)
		delete(receiptRows[i], "root")
	}
	fields := adapterSubscriptionHeaderFields(t, head)
	fields["transactions"], fields["uncles"], fields["size"] = adapterSubscriptionJSON(t, txRows), json.RawMessage("[]"), adapterSubscriptionJSON(t, "0x100")
	return &adapterSubscriptionBlock{header: head, headerRaw: adapterSubscriptionJSON(t, adapterSubscriptionHeaderFields(t, head)), blockRaw: adapterSubscriptionJSON(t, fields), receiptsRaw: adapterSubscriptionJSON(t, receiptRows), receipts: receipts, logs: logs}
}

type adapterSubscriptionRequest struct {
	ID     json.RawMessage
	Method string
	Params []json.RawMessage
}
type adapterSubscriptionWireConn interface {
	ReadMessage() ([]byte, error)
	WriteText([]byte) error
	Close() error
}

type adapterSubscriptionPeer struct {
	url          string
	mu           sync.Mutex
	writeMu      sync.Mutex
	connections  map[adapterSubscriptionWireConn]bool
	subs         map[string]adapterSubscriptionWireConn
	blocks       map[common.Hash]*adapterSubscriptionBlock
	requests     []adapterSubscriptionRequest
	changed      chan struct{}
	stopped      chan struct{}
	stopOnce     sync.Once
	gate         <-chan struct{}
	seq          uint64
	server       *httptest.Server
	stopListener func()
	wg           sync.WaitGroup
}

func newAdapterSubscriptionPeer(t *testing.T, blocks ...*adapterSubscriptionBlock) *adapterSubscriptionPeer {
	t.Helper()
	p := &adapterSubscriptionPeer{connections: make(map[adapterSubscriptionWireConn]bool), subs: make(map[string]adapterSubscriptionWireConn), blocks: make(map[common.Hash]*adapterSubscriptionBlock), changed: make(chan struct{}, 1), stopped: make(chan struct{})}
	for _, block := range blocks {
		p.blocks[block.header.Hash()] = block
	}
	p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wstest.Upgrade(t, w, r)
		if err != nil {
			return
		}
		p.serve(t, r.Context(), conn)
	}))
	p.url = "ws" + strings.TrimPrefix(p.server.URL, "http")
	t.Cleanup(p.stop)
	return p
}

func (p *adapterSubscriptionPeer) serve(t *testing.T, ctx context.Context, conn adapterSubscriptionWireConn) {
	p.mu.Lock()
	select {
	case <-p.stopped:
		p.mu.Unlock()
		_ = conn.Close()
		return
	default:
	}
	p.connections[conn] = true
	p.wg.Add(1)
	p.mu.Unlock()
	defer p.wg.Done()
	defer func() {
		_ = conn.Close()
		p.mu.Lock()
		delete(p.connections, conn)
		for id, c := range p.subs {
			if c == conn {
				delete(p.subs, id)
			}
		}
		p.mu.Unlock()
		p.signal()
	}()
	for {
		raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var req adapterSubscriptionRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Errorf("adapterSubscription peer request: %v", err)
			return
		}
		p.mu.Lock()
		p.requests = append(p.requests, req)
		gate := p.gate
		p.mu.Unlock()
		p.signal()
		if gate != nil && req.Method == "eth_subscribe" {
			select {
			case <-gate:
			case <-p.stopped:
				return
			case <-ctx.Done():
				return
			}
		}
		result := json.RawMessage("null")
		switch req.Method {
		case "eth_chainId":
			result = json.RawMessage(`"0x1"`)
		case "eth_subscribe":
			if len(req.Params) != 1 || string(req.Params[0]) != `"newHeads"` {
				t.Errorf("adapterSubscription must register native newHeads, got %s", raw)
				return
			}
			p.mu.Lock()
			p.seq++
			id := fmt.Sprintf("adapterSubscription-%d", p.seq)
			p.subs[id] = conn
			p.mu.Unlock()
			result = adapterSubscriptionJSON(t, id)
		case "eth_unsubscribe":
			var id string
			if len(req.Params) == 1 {
				_ = json.Unmarshal(req.Params[0], &id)
			}
			p.mu.Lock()
			delete(p.subs, id)
			p.mu.Unlock()
			result = json.RawMessage("true")
		case "eth_getBlockByHash", "eth_getBlockByNumber", "eth_getBlockReceipts":
			var hash common.Hash
			if req.Method != "eth_getBlockByNumber" && len(req.Params) > 0 {
				if err := json.Unmarshal(req.Params[0], &hash); err != nil {
					var ref struct{ BlockHash common.Hash }
					if json.Unmarshal(req.Params[0], &ref) == nil {
						hash = ref.BlockHash
					}
				}
			}
			p.mu.Lock()
			block := p.blocks[hash]
			if req.Method == "eth_getBlockByNumber" && len(req.Params) > 0 {
				var number string
				if err := json.Unmarshal(req.Params[0], &number); err == nil {
					for _, candidate := range p.blocks {
						if number == "0x"+candidate.header.Number.Text(16) {
							block = candidate
							break
						}
					}
				}
			}
			p.mu.Unlock()
			if block != nil {
				if req.Method == "eth_getBlockReceipts" {
					result = block.receiptsRaw
				} else if len(req.Params) > 1 && string(req.Params[1]) == "true" {
					result = block.blockRaw
				} else {
					result = block.headerRaw
				}
			}
		default:
			t.Errorf("unexpected subscription RPC %s", req.Method)
		}
		response := adapterSubscriptionJSON(t, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		p.writeMu.Lock()
		err = conn.WriteText(response)
		p.writeMu.Unlock()
		if err != nil {
			return
		}
		p.signal()
	}
}

func (p *adapterSubscriptionPeer) signal() {
	select {
	case p.changed <- struct{}{}:
	default:
	}
}
func (p *adapterSubscriptionPeer) stop() {
	p.stopOnce.Do(func() {
		close(p.stopped)
		p.mu.Lock()
		for conn := range p.connections {
			_ = conn.Close()
		}
		p.mu.Unlock()
		if p.server != nil {
			p.server.Close()
		}
		if p.stopListener != nil {
			p.stopListener()
		}
		p.wg.Wait()
	})
}

func (p *adapterSubscriptionPeer) wait(t *testing.T, predicate func([]adapterSubscriptionRequest, int) bool) {
	t.Helper()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for {
		p.mu.Lock()
		ok := predicate(p.requests, len(p.subs))
		p.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-p.changed:
		case <-deadline.C:
			t.Fatal("subscription peer condition did not occur")
		}
	}
}

func (p *adapterSubscriptionPeer) push(t *testing.T, block *adapterSubscriptionBlock) {
	t.Helper()
	p.wait(t, func(_ []adapterSubscriptionRequest, n int) bool { return n > 0 })
	p.mu.Lock()
	targets := make(map[string]adapterSubscriptionWireConn, len(p.subs))
	for id, conn := range p.subs {
		targets[id] = conn
	}
	p.mu.Unlock()
	for id, conn := range targets {
		raw := adapterSubscriptionJSON(t, map[string]any{"jsonrpc": "2.0", "method": "eth_subscription", "params": map[string]any{"subscription": id, "result": block.headerRaw}})
		p.writeMu.Lock()
		err := conn.WriteText(raw)
		p.writeMu.Unlock()
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("notification write: %v", err)
		}
	}
}

func adapterSubscriptionAwait[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value, ok := <-ch:
		if !ok {
			t.Fatal("caller channel unexpectedly closed")
		}
		return value
	case <-time.After(10 * time.Second):
		t.Fatal("subscription delivery timed out")
		var zero T
		return zero
	}
}

type adapterSubscriptionIPCConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *adapterSubscriptionIPCConn) ReadMessage() ([]byte, error) { return c.reader.ReadBytes('\n') }
func (c *adapterSubscriptionIPCConn) WriteText(raw []byte) error {
	n, err := c.Write(append(append([]byte(nil), raw...), '\n'))
	if err == nil && n != len(raw)+1 {
		return io.ErrShortWrite
	}
	return err
}

func newAdapterSubscriptionIPCPeer(t *testing.T, blocks ...*adapterSubscriptionBlock) *adapterSubscriptionPeer {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "eg-adapter-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	p := &adapterSubscriptionPeer{connections: make(map[adapterSubscriptionWireConn]bool), subs: make(map[string]adapterSubscriptionWireConn), blocks: make(map[common.Hash]*adapterSubscriptionBlock), changed: make(chan struct{}, 1), stopped: make(chan struct{})}
	for _, block := range blocks {
		p.blocks[block.header.Hash()] = block
	}
	p.url = filepath.Join(dir, "node.ipc")
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", p.url)
	if err != nil {
		t.Fatal(err)
	}
	p.stopListener = func() { _ = listener.Close() }
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			p.wg.Add(1)
			go func() {
				defer p.wg.Done()
				p.serve(t, context.Background(), &adapterSubscriptionIPCConn{Conn: conn, reader: bufio.NewReader(conn)})
			}()
		}
	}()
	t.Cleanup(p.stop)
	return p
}

type adapterSubscriptionSink struct {
	kind     string
	heads    chan *types.Header
	logs     chan types.Log
	receipts chan []*types.Receipt
	query    ethereum.FilterQuery
}

func newAdapterSubscriptionSink(kind string, capacity int) *adapterSubscriptionSink {
	return &adapterSubscriptionSink{kind: kind, heads: make(chan *types.Header, capacity), logs: make(chan types.Log, capacity), receipts: make(chan []*types.Receipt, capacity)}
}
func (s *adapterSubscriptionSink) subscribe(ctx context.Context, c *ethadapter.Client) (ethereum.Subscription, error) {
	switch s.kind {
	case "heads":
		return c.SubscribeNewHead(ctx, s.heads)
	case "logs":
		return c.SubscribeFilterLogs(ctx, s.query, s.logs)
	case "receipts":
		return c.SubscribeTransactionReceipts(ctx, nil, s.receipts)
	default:
		panic("invalid fixture stream")
	}
}
func (s *adapterSubscriptionSink) next(t *testing.T) common.Hash {
	t.Helper()
	switch s.kind {
	case "heads":
		return adapterSubscriptionAwait(t, s.heads).Hash()
	case "logs":
		return adapterSubscriptionAwait(t, s.logs).BlockHash
	case "receipts":
		rows := adapterSubscriptionAwait(t, s.receipts)
		if len(rows) == 0 {
			t.Fatal("expected fixture receipt")
		}
		return rows[0].BlockHash
	default:
		panic("invalid fixture stream")
	}
}
func (s *adapterSubscriptionSink) assertOpenAndEmpty(t *testing.T) {
	t.Helper()
	switch s.kind {
	case "heads":
		select {
		case _, ok := <-s.heads:
			if !ok {
				t.Fatal("adapter closed caller heads channel")
			}
			t.Fatal("unexpected post-terminal head")
		default:
		}
	case "logs":
		select {
		case _, ok := <-s.logs:
			if !ok {
				t.Fatal("adapter closed caller logs channel")
			}
			t.Fatal("unexpected post-terminal log")
		default:
		}
	case "receipts":
		select {
		case _, ok := <-s.receipts:
			if !ok {
				t.Fatal("adapter closed caller receipts channel")
			}
			t.Fatal("unexpected post-terminal receipt")
		default:
		}
	}
}

// The public scope starts only after complete setup A and bridge R admission.
func adapterSubscriptionPublicAmounts(t *testing.T, endpoint string, kind adapterbridge.SubscriptionKind) (fixed, fast, active, bridge uint64) {
	t.Helper()
	core, _ := adapterOpen(t, endpoint, adapterTestCapacity, nil, nil)
	initial := core.Status().Memory
	if _, _, err := core.ChainID(t.Context()); err != nil {
		t.Fatal(err)
	}
	fast = core.Status().Memory.PeakActiveBytes
	sentinel := errors.New("public subscription amount probe")
	out := core.TryAdapterSubscription(t.Context(), adapterbridge.SubscriptionDeclaration{Kind: kind}, func(context.Context, *ethguard.Client, adapterbridge.SubscriptionScope) error {
		held := core.Status().Memory
		active, bridge = held.ActiveBytes, held.ResidentBytes-initial.ResidentBytes
		return sentinel
	})
	if !out.Handled || out.NativeStarted || !errors.Is(out.AdapterErr, sentinel) || active == 0 || bridge != 64<<20 {
		t.Fatalf("setup amount probe=%+v A=%d R=%d", out, active, bridge)
	}
	fixed = initial.BaselineBytes + initial.EvidenceDeclaredBytes + initial.ResidentBytes
	core.Close()
	adapterAwaitConnectionRetirement(t, core)
	return
}

func adapterSubscriptionPeerFor(t *testing.T, transport string, blocks ...*adapterSubscriptionBlock) *adapterSubscriptionPeer {
	t.Helper()
	if transport == "ipc" {
		if stdruntime.GOOS == "windows" {
			t.Skip("Unix IPC fixture")
		}
		return newAdapterSubscriptionIPCPeer(t, blocks...)
	}
	return newAdapterSubscriptionPeer(t, blocks...)
}

func adapterSubscriptionEventually(t *testing.T, predicate func() bool) {
	t.Helper()
	ticker, deadline := time.NewTicker(time.Millisecond), time.NewTimer(10*time.Second)
	defer ticker.Stop()
	defer deadline.Stop()
	for !predicate() {
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatal("controlled subscription condition timed out")
		}
	}
}

func adapterSubscriptionResidentBytes(kind string, connection uint64) uint64 {
	n := uint64(64<<20) + ethguard.DefaultHeadSubscriptionPolicy().MemoryBytes + connection
	switch kind {
	case "logs":
		n += ethguard.DefaultLogsSubscriptionPolicy().MemoryBytes
	case "receipts":
		n += ethguard.DefaultReceiptsSubscriptionPolicy().MemoryBytes
	}
	return n
}

func adapterSubscriptionWaitDone(t *testing.T, sub ethereum.Subscription, want error) {
	t.Helper()
	select {
	case <-sub.(interface{ Done() <-chan struct{} }).Done():
	case <-time.After(10 * time.Second):
		t.Fatal("controlled subscription did not complete")
	}
	if err := <-sub.Err(); !errors.Is(err, want) {
		t.Fatalf("terminal=%v want=%v", err, want)
	}
	if _, open := <-sub.Err(); open {
		t.Fatal("terminal result channel remains open")
	}
}

func TestAdapterSubscriptionMemoryThreePathsTwoRoundsAndSetupCut(t *testing.T) {
	for _, transport := range []string{"wss", "ipc"} {
		for _, kind := range []string{"heads", "logs", "receipts"} {
			t.Run(transport+"/"+kind, func(t *testing.T) {
				first := adapterSubscriptionFixture(t, common.Hash{}, 17, 1, 1, 1)
				second := adapterSubscriptionFixture(t, first.header.Hash(), 18, 2, 1, 1)
				peer := adapterSubscriptionPeerFor(t, transport, first, second)
				core, _ := adapterOpen(t, peer.url, adapterTestCapacity, nil, nil)
				connection := core.Status().Memory.ResidentBytes
				events := make(chan ethadapter.AuditEvent, 8)
				client := ethadapter.New(core, ethadapter.WithAudit(func(_ context.Context, e ethadapter.AuditEvent) { events <- e }))
				sink := newAdapterSubscriptionSink(kind, 0)
				setup, cancel := context.WithCancel(t.Context())
				sub, err := sink.subscribe(setup, client)
				cancel()
				if err != nil {
					t.Fatal(err)
				}
				defer sub.Unsubscribe()
				setupAudit := adapterSubscriptionAwait(t, events)
				if setupAudit.Subscription.Phase != "setup" || len(setupAudit.Subscription.Basis.Members) != 1 || setupAudit.CoreErr != nil || setupAudit.AdapterErr != nil {
					t.Fatalf("setup audit=%+v", setupAudit)
				}
				for _, block := range []*adapterSubscriptionBlock{first, second} {
					peer.push(t, block)
					if hash := sink.next(t); hash != block.header.Hash() {
						t.Fatalf("delivered %s want %s", hash, block.header.Hash())
					}
					e := adapterSubscriptionAwait(t, events)
					if e.Subscription.Phase != "event" || e.CoreErr != nil || e.AdapterErr != nil {
						t.Fatalf("event audit=%+v", e)
					}
				}
				adapterSubscriptionEventually(t, func() bool {
					u := core.Status().Memory
					return u.Entries == 0 && u.ActiveBytes == 0
				})
				u := core.Status().Memory
				if u.ResidentOwners != 3 || u.ResidentBytes != adapterSubscriptionResidentBytes(kind, connection) || u.TotalBytes != u.BaselineBytes+u.EvidenceDeclaredBytes+u.ResidentBytes {
					t.Fatalf("stream and bridge do not share the owner ledger: %+v", u)
				}
				sub.Unsubscribe()
				adapterSubscriptionWaitDone(t, sub, nil)
				u = core.Status().Memory
				if u.ResidentOwners != 1 || u.ResidentBytes != connection {
					t.Fatalf("Done preceded bridge/native refund: %+v", u)
				}
				sink.assertOpenAndEmpty(t)
				core.Close()
				adapterAwaitConnectionRetirement(t, core)
			})
		}
	}
}

func TestAdapterSubscriptionMemoryResidentShortageBeforeNetwork(t *testing.T) {
	// Public defaults have N+16 resident slots: one connection and eight pairs
	// of native/bridge owners. Internal tests retain the configurable 0/1/2 cases.
	for _, kind := range []string{"heads", "logs", "receipts"} {
		t.Run(kind, func(t *testing.T) {
			peer := newAdapterSubscriptionPeer(t)
			core, client := adapterOpen(t, peer.url, adapterTestCapacity, nil, nil)
			connection := core.Status().Memory.ResidentBytes
			streams := make([]ethereum.Subscription, 0, 8)
			defer func() {
				for _, stream := range streams {
					stream.Unsubscribe()
				}
			}()
			for established := 1; established <= 8; established++ {
				stream, err := newAdapterSubscriptionSink(kind, 0).subscribe(t.Context(), client)
				if err != nil {
					t.Fatal(err)
				}
				streams = append(streams, stream)
				// Public setup returns before source registration. Complete each
				// real registration and release its control entry before starting
				// the next setup: this case fills resident slots, while concurrent
				// control rounds would compete for the six ordinary entry slots.
				peer.wait(t, func(requests []adapterSubscriptionRequest, subscriptions int) bool {
					count := 0
					for _, req := range requests {
						if req.Method == "eth_subscribe" {
							count++
						}
					}
					return subscriptions == established && count == established
				})
				adapterSubscriptionEventually(t, func() bool {
					u := core.Status().Memory
					return u.Entries == 0 && u.ActiveBytes == 0
				})
				if u := core.Status().Memory; u.ResidentOwners != uint64(1+2*established) || u.RejectedCapacity != 0 || u.RejectedEntries != 0 || u.RejectedQueue != 0 || u.RejectedWaitTimeout != 0 || u.RejectedResident != 0 || u.RejectedShape != 0 {
					t.Fatalf("resident setup %d was not admitted cleanly: %+v", established, u)
				}
			}
			peer.mu.Lock()
			before := len(peer.requests)
			peer.mu.Unlock()
			stream, err := newAdapterSubscriptionSink(kind, 0).subscribe(t.Context(), client)
			if stream != nil || !errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatalf("resident ceiling: %v %v", stream, err)
			}
			peer.mu.Lock()
			after := len(peer.requests)
			peer.mu.Unlock()
			if after != before {
				t.Fatalf("resident rejection added requests: %d -> %d", before, after)
			}
			if u := core.Status().Memory; u.ResidentOwners != 17 || u.RejectedResident == 0 {
				t.Fatalf("public resident limit: %+v", u)
			}
			for _, stream := range streams {
				stream.Unsubscribe()
				adapterSubscriptionWaitDone(t, stream, nil)
			}
			adapterSubscriptionEventually(t, func() bool { return core.Status().Memory.ResidentOwners == 1 })
			if u := core.Status().Memory; u.ResidentBytes != connection {
				t.Fatalf("resident rejection lost connection R: %+v", u)
			}
			adapterIdle(t, core)
			core.Close()
			adapterAwaitConnectionRetirement(t, core)
		})
	}
}

func TestAdapterSubscriptionMemoryPreflightAndFailureObserverClose(t *testing.T) {
	for _, stage := range []string{"head_nil_channel", "logs_shape", "logs_from", "receipts_shape", "cancel"} {
		t.Run(stage, func(t *testing.T) {
			peer := newAdapterSubscriptionPeer(t)
			core, _ := adapterOpen(t, peer.url, adapterTestCapacity, nil, nil)
			observed := 0
			client := ethadapter.New(core, ethadapter.WithAudit(func(_ context.Context, e ethadapter.AuditEvent) {
				observed++
				if e.Subscription.Phase != "setup" || len(e.Subscription.Basis.Members) != 0 || len(e.ConversionReport.Omissions) != 0 || e.AdapterErr == nil || e.CoreErr != nil {
					t.Errorf("preflight classification=%+v", e)
				}
				core.Close() // failed setup must already have detached
			}))
			var sub ethereum.Subscription
			var err error
			switch stage {
			case "head_nil_channel":
				sub, err = client.SubscribeNewHead(t.Context(), nil)
			case "logs_shape":
				sub, err = client.SubscribeFilterLogs(t.Context(), ethereum.FilterQuery{Addresses: make([]common.Address, 40000)}, make(chan types.Log))
			case "logs_from":
				sub, err = client.SubscribeFilterLogs(t.Context(), ethereum.FilterQuery{BlockHash: new(common.Hash), FromBlock: big.NewInt(1)}, make(chan types.Log))
			case "receipts_shape":
				sub, err = client.SubscribeTransactionReceipts(t.Context(), &ethereum.TransactionReceiptsQuery{TransactionHashes: make([]common.Hash, 40000)}, make(chan []*types.Receipt))
			case "cancel":
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				sub, err = client.SubscribeNewHead(ctx, make(chan *types.Header))
			}
			if sub != nil || err == nil || observed != 1 {
				t.Fatalf("preflight=%v %v observations=%d", sub, err, observed)
			}
			peer.mu.Lock()
			requests := len(peer.requests)
			peer.mu.Unlock()
			if requests != 0 {
				t.Fatal("preflight failure reached the wire")
			}
			adapterIdle(t, core)
			adapterAwaitConnectionRetirement(t, core)
		})
	}
}

func TestAdapterSubscriptionMemoryObserverOutsideDAndCloseKeepsR(t *testing.T) {
	for _, phase := range []string{"event", "terminal"} {
		t.Run(phase, func(t *testing.T) {
			block := adapterSubscriptionFixture(t, common.Hash{}, 17, 1, 1, 1)
			peer := newAdapterSubscriptionPeer(t, block)
			core, _ := adapterOpen(t, peer.url, adapterTestCapacity, nil, nil)
			entered, gate := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			t.Cleanup(release)
			var blocked atomic.Bool
			client := ethadapter.New(core, ethadapter.WithAudit(func(_ context.Context, e ethadapter.AuditEvent) {
				if e.Subscription.Phase == phase && blocked.CompareAndSwap(false, true) {
					close(entered)
					<-gate
				}
			}))
			sink := newAdapterSubscriptionSink("heads", 1)
			sub, err := sink.subscribe(t.Context(), client)
			if err != nil {
				t.Fatal(err)
			}
			peer.push(t, block)
			var stopped chan struct{}
			if phase == "terminal" {
				sink.next(t)
				stopped = make(chan struct{})
				go func() { sub.Unsubscribe(); close(stopped) }()
			}
			adapterSubscriptionSignal(t, entered)
			// Public defaults use D=2; this verifies progress during blocked audit.
			// The D=1 exclusion proof remains in internal adapter lifecycle tests.
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			id, callErr := client.ChainID(ctx)
			cancel()
			if callErr != nil || id.Int64() != 1 {
				t.Fatalf("observer held D: %v", callErr)
			}
			closed := make(chan struct{})
			go func() { core.Close(); close(closed) }()
			select {
			case <-closed:
				t.Fatal("Close passed a blocked subscription observer")
			default:
			}
			if u := core.Status().Memory; u.ResidentBytes < 64<<20 || u.ResidentOwners == 0 {
				t.Fatalf("blocked observer lost bridge R: %+v", u)
			}
			release()
			adapterSubscriptionSignal(t, closed)
			if stopped != nil {
				adapterSubscriptionSignal(t, stopped)
			}
			adapterSubscriptionWaitDone(t, sub, nil)
			adapterAwaitConnectionRetirement(t, core)
		})
	}
}

func TestAdapterSubscriptionMemoryQuerySnapshotAndRetraction(t *testing.T) {
	for _, kind := range []string{"logs", "receipts"} {
		t.Run(kind, func(t *testing.T) {
			base := adapterSubscriptionFixture(t, common.Hash{}, 16, 1, 1, 1)
			first := adapterSubscriptionFixture(t, base.header.Hash(), 17, 2, 1, 1)
			fork := adapterSubscriptionFixture(t, base.header.Hash(), 17, 3, 1, 1)
			peer := newAdapterSubscriptionPeer(t, base, first, fork)
			core, client := adapterOpen(t, peer.url, adapterTestCapacity, nil, nil)
			sink := newAdapterSubscriptionSink(kind, 0)
			var sub ethereum.Subscription
			var err error
			if kind == "logs" {
				query := ethereum.FilterQuery{Addresses: []common.Address{first.logs[0].Address}, Topics: [][]common.Hash{{first.logs[0].Topics[0]}}}
				sub, err = client.SubscribeFilterLogs(t.Context(), query, sink.logs)
				query.Addresses[0], query.Topics[0][0] = common.Address{9}, common.Hash{9}
			} else {
				query := &ethereum.TransactionReceiptsQuery{TransactionHashes: []common.Hash{base.receipts[0].TxHash, first.receipts[0].TxHash}}
				sub, err = client.SubscribeTransactionReceipts(t.Context(), query, sink.receipts)
				query.TransactionHashes[0], query.TransactionHashes[1] = common.Hash{9}, common.Hash{10}
			}
			if err != nil {
				t.Fatal(err)
			}
			defer sub.Unsubscribe()
			// Deliver the common parent before the child so the alternate child
			// proves a retraction within the already published path.
			for _, block := range []*adapterSubscriptionBlock{base, first} {
				peer.push(t, block)
				if hash := sink.next(t); hash != block.header.Hash() {
					t.Fatal("query was not frozen before return")
				}
			}
			peer.push(t, fork)
			adapterSubscriptionWaitDone(t, sub, ethguard.ErrReorgDetected)
			sink.assertOpenAndEmpty(t)
			if u := core.Status().Memory; u.ResidentOwners != 1 {
				t.Fatalf("retraction retained stream: %+v", u)
			}
			core.Close()
			adapterAwaitConnectionRetirement(t, core)
		})
	}
}

func adapterSubscriptionSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(10 * time.Second):
		t.Fatal("controlled subscription signal timed out")
	}
}

func TestAdapterSubscriptionMemoryCompleteSetupExactAndOneByteShort(t *testing.T) {
	for _, kind := range []adapterbridge.SubscriptionKind{adapterbridge.SubscriptionHeads, adapterbridge.SubscriptionLogs, adapterbridge.SubscriptionReceipts} {
		t.Run(fmt.Sprint(kind), func(t *testing.T) {
			peer := newAdapterSubscriptionPeer(t)
			fixed, fast, active, bridge := adapterSubscriptionPublicAmounts(t, peer.url, kind)
			peer.mu.Lock()
			before := len(peer.requests)
			peer.mu.Unlock()
			for _, short := range []uint64{0, 1} {
				core, client := adapterOpen(t, peer.url, fixed+fast+active+bridge-short, nil, nil)
				var stream ethereum.Subscription
				var err error
				switch kind {
				case adapterbridge.SubscriptionHeads:
					stream, err = client.SubscribeNewHead(t.Context(), nil)
				case adapterbridge.SubscriptionLogs:
					stream, err = client.SubscribeFilterLogs(t.Context(), ethereum.FilterQuery{BlockHash: new(common.Hash), FromBlock: big.NewInt(1)}, make(chan types.Log))
				case adapterbridge.SubscriptionReceipts:
					stream, err = client.SubscribeTransactionReceipts(t.Context(), nil, nil)
				}
				if stream != nil || err == nil {
					t.Fatalf("precondition=%v %v", stream, err)
				}
				if short == 1 && !errors.Is(err, rpc.ErrMemoryBudget) {
					t.Fatalf("setup exact-1 did not reject before From/channel: %v", err)
				}
				if short == 0 {
					if kind == adapterbridge.SubscriptionLogs {
						var conversion *ethadapter.ConversionError
						if !errors.As(err, &conversion) {
							t.Fatalf("exact setup did not reach From: %v", err)
						}
					} else if !errors.Is(err, ethguard.ErrInvalidRequest) {
						t.Fatalf("exact setup did not reach channel check: %v", err)
					}
				}
				adapterIdle(t, core)
				core.Close()
				adapterAwaitConnectionRetirement(t, core)
			}
			peer.mu.Lock()
			defer peer.mu.Unlock()
			if len(peer.requests) != before {
				t.Fatal("setup boundary failures reached network")
			}
		})
	}

}

func TestAdapterSubscriptionMemoryLargeDeclaredInputKeepsOnlyActualShape(t *testing.T) {
	for _, kind := range []string{"logs", "receipts"} {
		t.Run(kind, func(t *testing.T) {
			block := adapterSubscriptionFixture(t, common.Hash{}, 17, 1, 1, 1)
			peer := newAdapterSubscriptionPeer(t, block)
			// Default Heavy input declaration (1MiB plus item storage, scaled by
			// 256) exceeds bridge R; a small actual query must still fit.
			core, client := adapterOpen(t, peer.url, adapterTestCapacity, nil, nil)
			sink := newAdapterSubscriptionSink(kind, 0)
			sub, err := sink.subscribe(t.Context(), client)
			if err != nil {
				t.Fatal(err)
			}
			defer sub.Unsubscribe()
			peer.push(t, block)
			if sink.next(t) != block.header.Hash() {
				t.Fatal("small actual query lost its event")
			}
			sub.Unsubscribe()
			adapterSubscriptionWaitDone(t, sub, nil)
			core.Close()
			adapterAwaitConnectionRetirement(t, core)
		})
	}
}

func TestAdapterSubscriptionMemoryCloseDuringSourceSubscriptionSetupJoins(t *testing.T) {
	for _, kind := range []string{"heads", "logs", "receipts"} {
		t.Run(kind, func(t *testing.T) {
			peer := newAdapterSubscriptionPeer(t)
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			peer.mu.Lock()
			peer.gate = gate
			peer.mu.Unlock()
			core, client := adapterOpen(t, peer.url, adapterTestCapacity, nil, nil)
			t.Cleanup(release)
			// Public setup commits before the native producer's asynchronous
			// eth_subscribe completes. Keep that stream alive until Close races
			// the blocked source registration; this is not synchronous rollback.
			sink := newAdapterSubscriptionSink(kind, 0)
			sub, err := sink.subscribe(t.Context(), client)
			if err != nil {
				t.Fatal(err)
			}
			defer sub.Unsubscribe()
			peer.wait(t, func(requests []adapterSubscriptionRequest, _ int) bool {
				for _, req := range requests {
					if req.Method == "eth_subscribe" {
						return true
					}
				}
				return false
			})
			if u := core.Status().Memory; u.ResidentOwners != 3 {
				t.Fatalf("blocked source setup lost owners: %+v", u)
			}
			closed := make(chan struct{})
			go func() { core.Close(); close(closed) }()
			adapterSubscriptionSignal(t, closed)
			adapterSubscriptionWaitDone(t, sub, nil)
			sink.assertOpenAndEmpty(t)
			adapterIdle(t, core)
			adapterAwaitConnectionRetirement(t, core)
		})
	}
}
