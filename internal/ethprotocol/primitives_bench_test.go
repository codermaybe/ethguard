package ethprotocol

import (
	"fmt"
	"testing"

	"github.com/codermaybe/ethguard/internal/ethprotocol/rlp"
)

// These bounded inputs measure the primitive seam without running network or
// full-block benchmarks. HashRepeated records the cost of redundant hashing.
func BenchmarkProtocolPrimitives(b *testing.B) {
	for _, size := range []int{32, 256} {
		data := make([]byte, size)
		b.Run(fmt.Sprintf("RLP/%d", size), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = rlp.EncodeList(rlp.EncodeUint64(128), rlp.EncodeBytes(data))
			}
		})
		b.Run(fmt.Sprintf("Hash/%d", size), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = Keccak(data)
			}
		})
		b.Run(fmt.Sprintf("HashRepeated/%d", size), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = Keccak(data)
				_ = Keccak(data)
			}
		})
	}
	for _, count := range []int{1, 16, 128} {
		values := make([][]byte, count)
		for i := range values {
			values[i] = rlp.EncodeList(rlp.EncodeUint64(uint64(i)), rlp.EncodeBytes(make([]byte, 64)))
		}
		b.Run(fmt.Sprintf("Root/%d", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = OrderedRoot(values)
			}
		})
	}
}
