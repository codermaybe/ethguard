package memorybench_test

// A complete 5 MiB block is validated through the public client with one or
// three HTTP sources. Fixture construction and warmup are excluded from B/op.
import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"runtime"
	"testing"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/trie"
)

const mcLargeBytes = 5 << 20

type mcLargeFixture struct {
	Raw, Header            json.RawMessage
	Hash                   ethapi.Hash
	RawBytes, Transactions int
}

func mcLargeJSON(tb testing.TB, value any) json.RawMessage {
	tb.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		tb.Fatal(err)
	}
	return raw
}

// Most fixture bytes are signed transaction input. The extension pads the
// remaining space to exactly 5 MiB. No internal admission implementation is
// called: the public BlockByHash operation validates the complete fixture.
func mcMakeLargeFixture(tb testing.TB) mcLargeFixture {
	tb.Helper()
	return mcMakeSizedBlock(tb, mcLargeBytes)
}

func mcMakeSizedBlock(tb testing.TB, size int) mcLargeFixture {
	tb.Helper()
	const count = 64
	data := bytes.Repeat([]byte{0xab}, (size-size/16)/(2*count)-1024)
	key, err := crypto.HexToECDSA("deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	if err != nil {
		tb.Fatal(err)
	}
	to := common.HexToAddress("0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	txs := make(types.Transactions, count)
	gas := uint64(21000 + 16*len(data))
	for i := range txs {
		txs[i], err = types.SignTx(types.NewTransaction(uint64(i), to, big.NewInt(1), gas, big.NewInt(1), data), types.NewEIP155Signer(big.NewInt(1)), key)
		if err != nil {
			tb.Fatal(err)
		}
	}
	head := &types.Header{
		UncleHash:  types.EmptyUncleHash,
		TxHash:     types.DeriveSha(txs, trie.NewStackTrie(nil)),
		Difficulty: big.NewInt(1), Number: big.NewInt(8), Time: 12,
		GasLimit: 100000000, GasUsed: uint64(count) * gas,
	}
	header := mcLargeJSON(tb, head)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(header, &fields); err != nil {
		tb.Fatal(err)
	}
	for key, raw := range fields {
		if string(raw) == "null" {
			delete(fields, key)
		}
	}
	header = mcLargeJSON(tb, fields)
	rows := make([]json.RawMessage, count)
	for i, tx := range txs {
		var row map[string]json.RawMessage
		if err := json.Unmarshal(mcLargeJSON(tb, tx), &row); err != nil {
			tb.Fatal(err)
		}
		row["from"] = mcLargeJSON(tb, crypto.PubkeyToAddress(key.PublicKey).Hex())
		row["blockHash"] = mcLargeJSON(tb, head.Hash().Hex())
		row["blockNumber"] = json.RawMessage(`"0x8"`)
		row["blockTimestamp"] = json.RawMessage(`"0xc"`)
		row["transactionIndex"] = mcLargeJSON(tb, fmt.Sprintf("0x%x", i))
		rows[i] = mcLargeJSON(tb, row)
	}
	fields["transactions"] = mcLargeJSON(tb, rows)
	fields["uncles"] = json.RawMessage(`[]`)
	fields["size"] = mcLargeJSON(tb, fmt.Sprintf("0x%x", types.NewBlockWithHeader(head).WithBody(types.Body{Transactions: txs}).Size()))
	fields["benchmarkExtension"] = json.RawMessage(`""`)
	padding := size - len(mcLargeJSON(tb, fields))
	if padding < 1 {
		tb.Fatalf("block fixture exceeds %d bytes", size)
	}
	fields["benchmarkExtension"] = mcLargeJSON(tb, string(bytes.Repeat([]byte{'a'}, padding)))
	raw := mcLargeJSON(tb, fields)
	if len(raw) != size {
		tb.Fatalf("block fixture length %d, want %d", len(raw), size)
	}
	return mcLargeFixture{
		Raw: raw, Header: header, Hash: ethapi.Hash(head.Hash().Hex()),
		RawBytes: len(raw), Transactions: count,
	}
}

func mcLargeOpen(tb testing.TB, n int) (*ethguard.Client, *mcServer, mcLargeFixture) {
	tb.Helper()
	fixture := mcMakeLargeFixture(tb)
	server := mcStartServer(tb, mcServerConfig{
		Routes:          map[string]json.RawMessage{"eth_chainId": json.RawMessage(`"0x1"`)},
		HeadersByHash:   map[string]json.RawMessage{string(fixture.Hash): fixture.Header},
		HeadersByNumber: map[string]json.RawMessage{"0x8": fixture.Header, "latest": fixture.Header},
		BlocksByHash:    map[string]json.RawMessage{string(fixture.Hash): fixture.Raw},
		BlocksByNumber:  map[string]json.RawMessage{"0x8": fixture.Raw, "latest": fixture.Raw},
	}, n)
	cfg := ethguard.Config{ChainID: 1, Endpoints: server.Endpoints}
	client, err := ethguard.Open(cfg)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(client.Close)
	// The child owns response data. Release parent fixture buffers before the
	// measured request so their construction is excluded from client allocations.
	fixture.Raw, fixture.Header = nil, nil
	return client, server, fixture
}

type mcLargeHeld struct {
	Block  *ethapi.Block
	Result ethguard.CallResult
}

func mcLargeCheck(tb testing.TB, held *mcLargeHeld, fixture mcLargeFixture, n int, err error) {
	tb.Helper()
	if err != nil {
		tb.Fatalf("public BlockByHash: %v", err)
	}
	if held == nil || held.Block == nil || held.Result.Decision == nil || held.Result.Err != nil {
		tb.Fatalf("public BlockByHash returned incomplete successful result: %#v", held)
	}
	if held.Block.Hash != fixture.Hash || held.Block.Transactions.FullTransactions == nil || len(*held.Block.Transactions.FullTransactions) != fixture.Transactions {
		tb.Fatalf("public BlockByHash returned wrong hash or transaction count")
	}
	want := rpc.Corroborated
	if n == 1 {
		want = rpc.Forwarded
	}
	if held.Result.Decision.Status != want {
		tb.Fatalf("public BlockByHash status=%v, want %v", held.Result.Decision.Status, want)
	}
}

//go:noinline
func mcLargeWarm(tb testing.TB, client *ethguard.Client, fixture mcLargeFixture, n int) {
	tb.Helper()
	block, result, err := client.BlockByHash(tb.Context(), fixture.Hash)
	mcLargeCheck(tb, &mcLargeHeld{Block: block, Result: result}, fixture, n, err)
}

func BenchmarkMemoryLargeBlock(b *testing.B) {
	for _, members := range []int{1, 3} {
		if !mcSelected(b, fmt.Sprintf("LargeBlock/5MiB/N%d", members)) {
			continue
		}
		b.Run(fmt.Sprintf("NativeBlockByHash/5MiB/N%d", members), func(b *testing.B) {
			client, server, fixture := mcLargeOpen(b, members)
			mcLargeWarm(b, client, fixture, members)
			countsBefore := server.Counts()
			held := new(mcLargeHeld)
			b.ReportAllocs()
			b.SetBytes(int64(fixture.RawBytes))
			b.ResetTimer()
			for range b.N {
				var err error
				held.Block, held.Result, err = client.BlockByHash(b.Context(), fixture.Hash)
				if err != nil {
					b.Fatal(err)
				}
				if held.Result.Decision == nil {
					b.Fatal("successful block request has no decision")
				}
			}
			b.StopTimer()
			countsAfter := server.Counts()
			mcLargeCheck(b, held, fixture, members, nil)
			if countsAfter["eth_getBlockByHash"] < countsBefore["eth_getBlockByHash"]+uint64(b.N) {
				b.Fatalf("block request count below measured operations: before=%v after=%v", countsBefore, countsAfter)
			}
			runtime.KeepAlive(held)
		})
	}
}
