package receipt

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/codermaybe/ethguard/ethapi"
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
		if got, want := canonicalBloom(rows), referenceCanonicalBloom(rows); got != want {
			t.Fatalf("%d logs: bloom = %s, want %s", count, got, want)
		}
	}
	address := ethapi.Address("0x" + strings.Repeat("ff", 20))
	topics := []ethapi.Hash{ethapi.Hash("0x" + strings.Repeat("ff", 32))}
	rows := []ethapi.Log{{Address: &address, Topics: &topics}}
	if got, want := canonicalBloom(rows), referenceCanonicalBloom(rows); got != want {
		t.Fatalf("high-byte bloom = %s, want %s", got, want)
	}
}

var bloomCostSink string

func BenchmarkCanonicalBloom(b *testing.B) {
	for _, count := range []int{0, 1, 100, 1000} {
		b.Run(fmt.Sprintf("logs-%d", count), func(b *testing.B) {
			rows := bloomCostLogs(count)
			for _, implementation := range []struct {
				name string
				run  func([]ethapi.Log) string
			}{{"production", canonicalBloom}, {"reference-tree", referenceCanonicalBloom}} {
				b.Run(implementation.name, func(b *testing.B) {
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						bloomCostSink = implementation.run(rows)
					}
				})
			}
		})
	}
}
