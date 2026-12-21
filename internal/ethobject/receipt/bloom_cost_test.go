package receipt

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
)

// The former implementation stays here as an independent geth oracle and
// allocation comparison; it reconstructs the same address/topic tree.
func referenceCanonicalBloom(logs []ethapi.Log) string {
	decoded := make([]*types.Log, len(logs))
	for i, item := range logs {
		entry := &types.Log{Address: common.HexToAddress(string(*item.Address))}
		entry.Topics = make([]common.Hash, len(*item.Topics))
		for j, topic := range *item.Topics {
			entry.Topics[j] = common.HexToHash(string(topic))
		}
		decoded[i] = entry
	}
	return hexutil.Encode(types.CreateBloom(&types.Receipt{Logs: decoded}).Bytes())
}

func bloomCostLogs(count int) []ethapi.Log {
	rows := make([]ethapi.Log, count)
	for i := range rows {
		address := ethapi.Address(fmt.Sprintf("0x%040x", i%7))
		topics := make([]ethapi.Hash, i%5)
		for j := range topics {
			topics[j] = ethapi.Hash(fmt.Sprintf("0x%064x", (i+j)%13))
		}
		rows[i] = ethapi.Log{Address: &address, Topics: &topics}
	}
	return rows
}

func TestCanonicalBloomMatchesGethTree(t *testing.T) {
	for _, count := range []int{0, 1, 4, 100, 1000} {
		rows := bloomCostLogs(count)
		if got, want := borrowedBloom(t, bloomView(t, rows)), referenceCanonicalBloom(rows); got != want {
			t.Fatalf("%d logs: bloom = %s, want %s", count, got, want)
		}
	}
	address := ethapi.Address("0x" + strings.Repeat("ff", 20))
	topics := []ethapi.Hash{ethapi.Hash("0x" + strings.Repeat("ff", 32))}
	rows := []ethapi.Log{{Address: &address, Topics: &topics}}
	if got, want := borrowedBloom(t, bloomView(t, rows)), referenceCanonicalBloom(rows); got != want {
		t.Fatalf("high-byte bloom = %s, want %s", got, want)
	}
}

var bloomCostSink string

func BenchmarkCanonicalBloom(b *testing.B) {
	for _, count := range []int{0, 1, 100, 1000} {
		b.Run(fmt.Sprintf("logs-%d", count), func(b *testing.B) {
			rows := bloomCostLogs(count)
			view := bloomView(b, rows)
			for _, implementation := range []struct {
				name string
				run  func() string
			}{{"production", func() string { return borrowedBloom(b, view) }}, {"reference-tree", func() string { return referenceCanonicalBloom(rows) }}} {
				b.Run(implementation.name, func(b *testing.B) {
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						bloomCostSink = implementation.run()
					}
				})
			}
		})
	}
}

func bloomView(t testing.TB, rows []ethapi.Log) jsonsafe.Value {
	t.Helper()
	// Reader tests need the required transactionHash slot; full schema admission
	// is exercised by the receipt tests separately.
	for i := range rows {
		hash := ethapi.Hash(zeroHash)
		rows[i].TransactionHash = hash
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return view
}
func borrowedBloom(t testing.TB, view jsonsafe.Value) string {
	t.Helper()
	var bloom protocol.Bloom
	if err := view.Elements(func(_ int, row jsonsafe.Value) error {
		item, err := response.ReadLog(row, true)
		if err != nil {
			return err
		}
		return addLogBloom(&bloom, item)
	}); err != nil {
		t.Fatal(err)
	}
	return hexutil.Encode(bloom[:])
}
