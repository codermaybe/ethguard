package block_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"strconv"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	objectblock "github.com/codermaybe/ethguard/internal/ethobject/block"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/trie"
)

// This self-contained pilot fixture uses only APIs present in the starting
// snapshot. Copy only pipeline_{fixture,measure,provider}_test.go to compare
// snapshots; pipeline_test.go contains separate new-behavior regressions.
// The provider process and measurement protocol are adapted from the archived
// 2026-12-06 response experiment, not the user's verification/memorybench.
// These are signed synthetic blocks, not execution-valid provider captures.
// Official transaction bytes supply density; unknown values never fill size.

type fixture struct {
	Blocks          []json.RawMessage
	Header          json.RawMessage
	Hash            ethapi.Hash
	Transactions    int
	ResponseBytes   []int
	SHA256          []string
	HeaderSHA256    string
	CanonicalSHA256 []string
	CanonicalBytes  []int
	ExpectedUnknown []map[string]expectedValue
	Shape           string
	TargetBytes     int
}

type expectedValue struct {
	SHA256 string
	Bytes  int
}

func encoded(tb testing.TB, value any) json.RawMessage {
	tb.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		tb.Fatal(err)
	}
	return raw
}

func object(tb testing.TB, raw json.RawMessage) map[string]json.RawMessage {
	tb.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		tb.Fatal(err)
	}
	return fields
}

func digest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func fixtureSize(tb testing.TB) int {
	tb.Helper()
	size := 64 << 10
	if text := os.Getenv("ETHGUARD_RESPONSE_BYTES"); text != "" {
		var err error
		size, err = strconv.Atoi(text)
		if err != nil || size < 16<<10 || size > 6<<20 {
			tb.Fatal("ETHGUARD_RESPONSE_BYTES must be between 16384 and 6291456")
		}
	}
	return size
}

func makeFixture(tb testing.TB, shape, scenario string, size, members int) fixture {
	tb.Helper()
	count, inputBytes := 4, (size-4096)/(2*4)
	switch shape {
	case "calldata":
	case "dense":
		count, inputBytes = max(1, (size-2048)/593), 0
	default:
		tb.Fatal("ETHGUARD_RESPONSE_SHAPE must be calldata or dense")
	}
	if scenario == "unknown" {
		count, inputBytes = 4, 128
	}
	key, err := crypto.HexToECDSA("deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	if err != nil {
		tb.Fatal(err)
	}
	address := common.HexToAddress("0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	from := crypto.PubkeyToAddress(key.PublicKey).Hex()
	input := bytes.Repeat([]byte{0xab}, inputBytes)
	gas := uint64(21000 + 16*len(input))
	txs := make(types.Transactions, count)
	for i := range txs {
		txs[i], err = types.SignTx(types.NewTransaction(uint64(i), address, big.NewInt(1), gas, big.NewInt(1), input), types.NewEIP155Signer(big.NewInt(1)), key)
		if err != nil {
			tb.Fatal(err)
		}
	}
	head := &types.Header{UncleHash: types.EmptyUncleHash, TxHash: types.DeriveSha(txs, trie.NewStackTrie(nil)), Difficulty: big.NewInt(1), Number: big.NewInt(8), Time: 12, GasLimit: uint64(count) * gas, GasUsed: uint64(count) * gas}
	fields := object(tb, encoded(tb, head))
	for name, value := range fields {
		if string(value) == "null" {
			delete(fields, name)
		}
	}
	header := encoded(tb, fields)
	if _, err := ethapi.NewHeader(header); err != nil {
		tb.Fatalf("strict header fixture: %v", err)
	}
	rows := make([]json.RawMessage, count)
	for i, tx := range txs {
		row := object(tb, encoded(tb, tx))
		for _, name := range []string{"maxFeePerGas", "maxPriorityFeePerGas"} {
			if value, present := row[name]; present {
				if string(value) != "null" {
					tb.Fatalf("legacy fixture has active %s", name)
				}
				delete(row, name)
			}
		}
		for name := range row {
			switch name {
			case "chainId", "gas", "gasPrice", "hash", "input", "nonce", "r", "s", "to", "type", "v", "value":
			default:
				tb.Fatalf("unexpected legacy fixture member %q", name)
			}
		}
		row["from"] = encoded(tb, from)
		row["blockHash"] = encoded(tb, head.Hash().Hex())
		row["blockNumber"] = json.RawMessage(`"0x8"`)
		row["blockTimestamp"] = json.RawMessage(`"0xc"`)
		row["transactionIndex"] = encoded(tb, fmt.Sprintf("0x%x", i))
		rows[i] = encoded(tb, row)
	}
	fields["transactions"] = encoded(tb, rows)
	fields["uncles"] = json.RawMessage(`[]`)
	fields["size"] = encoded(tb, fmt.Sprintf("0x%x", types.NewBlockWithHeader(head).WithBody(types.Body{Transactions: txs}).Size()))
	if _, err := ethapi.NewBlock(encoded(tb, fields)); err != nil {
		tb.Fatalf("strict block fixture: %v", err)
	}
	result := fixture{Header: header, Hash: ethapi.Hash(head.Hash().Hex()), Transactions: count, Shape: shape, TargetBytes: size, HeaderSHA256: digest(header)}
	for member := range members {
		fields["vendor"] = json.RawMessage(`{ "n":1e0,"text":"opaque" }`)
		if scenario == "variants" {
			fields["vendor"] = json.RawMessage(fmt.Sprintf(`{ "source":%d,"n":1e0,"text":"opaque" }`, member))
		}
		if scenario == "unknown" {
			// Deliberate large-unknown/small-Core experiment, separate from the
			// two density shapes. This is reported in addition to official data.
			fields["vendor"] = encoded(tb, string(bytes.Repeat([]byte{'u'}, size)))
		}
		if scenario == "candidates" || scenario == "overlap-candidates" {
			fields["size"] = encoded(tb, fmt.Sprintf("0x%x", 1000+member))
		}
		raw := encoded(tb, fields)
		canonical, err := objectblock.Encode(raw)
		if err != nil {
			tb.Fatal(err)
		}
		result.Blocks = append(result.Blocks, raw)
		result.ResponseBytes = append(result.ResponseBytes, len(raw))
		result.SHA256 = append(result.SHA256, digest(raw))
		result.CanonicalSHA256 = append(result.CanonicalSHA256, digest(canonical))
		result.CanonicalBytes = append(result.CanonicalBytes, len(canonical))
		wireValue := object(tb, raw)["vendor"]
		result.ExpectedUnknown = append(result.ExpectedUnknown, map[string]expectedValue{"/vendor": {SHA256: digest(wireValue), Bytes: len(wireValue)}})
	}
	return result
}

func TestPipelineMeasurementFixturesQuick(t *testing.T) {
	for _, shape := range []string{"calldata", "dense"} {
		t.Run(shape, func(t *testing.T) {
			f := makeFixture(t, shape, "same", 64<<10, 1)
			if shape == "dense" {
				difference := len(f.Blocks[0]) - f.TargetBytes
				if difference < 0 {
					difference = -difference
				}
				if difference > f.TargetBytes/20 {
					t.Fatalf("dense raw fixture bytes=%d, target=%d: difference=%d exceeds 5%%", len(f.Blocks[0]), f.TargetBytes, difference)
				}
			}
			full, err := objectblock.AdmitBlock(t.Context(), rpc.Request{Method: "eth_getBlockByHash", Params: []any{string(f.Hash), true}}, f.Blocks[0], true, nil)
			if err != nil {
				t.Fatal(err)
			}
			if digest(full.Canonical()) != f.CanonicalSHA256[0] {
				t.Fatal("measurement fixture canonical identity differs from retained oracle")
			}
		})
	}
}
