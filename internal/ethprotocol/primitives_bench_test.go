package ethprotocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"testing"

	"github.com/codermaybe/ethguard/internal/ethprotocol/rlp"
)

// Each case shares inputs and independent expectations with a correctness test.
// Checks run before b.Loop, which excludes setup from timing and allocations.
type primitiveCase struct {
	name  string
	check func(testing.TB)
	run   func()
}

func protocolPrimitiveCases(t testing.TB) []primitiveCase {
	t.Helper()
	var cases []primitiveCase
	for _, size := range []int{32, 256} {
		data := make([]byte, size)
		// Hand-derived from the pinned RLP rules: [integer 128, zero bytes].
		prefix := []byte{0xe3, 0x81, 0x80, 0xa0}
		if size == 256 {
			prefix = []byte{0xf9, 0x01, 0x05, 0x81, 0x80, 0xb9, 0x01, 0x00}
		}
		want := append(prefix, data...)
		encode := func() []byte { return rlp.EncodeList(rlp.EncodeUint64(128), rlp.EncodeBytes(data)) }
		check := func(t testing.TB) {
			t.Helper()
			if got := encode(); !bytes.Equal(got, want) {
				t.Fatalf("RLP bytes: got %x want %x", got, want)
			}
			v, err := rlp.Parse(want)
			if err != nil {
				t.Fatal(err)
			}
			items, err := v.List()
			if err != nil || len(items) != 2 {
				t.Fatalf("RLP list: %v, %d children", err, len(items))
			}
			n, err := items[0].Uint64()
			if err != nil || n != 128 {
				t.Fatalf("RLP integer: %d, %v", n, err)
			}
			got, err := items[1].Bytes()
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("RLP string: %x, %v", got, err)
			}
		}
		cases = append(cases,
			primitiveCase{fmt.Sprintf("RLP/%d", size), check, func() { _ = encode() }},
			primitiveCase{fmt.Sprintf("RLPDecode/%d", size), check, func() {
				v, err := rlp.Parse(want)
				if err != nil {
					panic(err)
				}
				items, err := v.List()
				if err != nil {
					panic(err)
				}
				if _, err := items[0].Uint64(); err != nil {
					panic(err)
				}
				if _, err := items[1].Bytes(); err != nil {
					panic(err)
				}
			}},
		)
	}
	refs := readReferenceVectors(t)
	for _, v := range refs.Hashes {
		input, want := decodeHex(t, v.Input), HexToHash(v.Hash)
		check := func(t testing.TB) {
			t.Helper()
			if got := Keccak(input); got != want {
				t.Fatalf("hash: %s want %s", got, want)
			}
		}
		cases = append(cases,
			primitiveCase{"Hash/" + v.Name, check, func() { _ = Keccak(input) }},
			primitiveCase{"HashRepeated/" + v.Name, check, func() { _ = Keccak(input); _ = Keccak(input) }},
		)
	}
	for _, count := range []int{1, 16, 128, 1024} {
		name := fmt.Sprintf("index_boundary_%d", count)
		if count == 1 {
			name = "one_byte"
		}
		found := false
		for _, v := range refs.OrderedRoots {
			if v.Name != name {
				continue
			}
			found = true
			values := make([][]byte, len(v.Values))
			for i, s := range v.Values {
				values[i] = decodeHex(t, s)
			}
			want := HexToHash(v.Root)
			cases = append(cases, primitiveCase{fmt.Sprintf("Root/%d", count), func(t testing.TB) {
				t.Helper()
				if got := OrderedRoot(values); got != want {
					t.Fatalf("root: %s want %s", got, want)
				}
			}, func() { _ = OrderedRoot(values) }})
		}
		if !found {
			t.Fatalf("missing fixed root fixture %s", name)
		}
	}
	var official struct {
		Headers []struct{ Name, Bytes, Hash string }
	}
	raw, err := os.ReadFile("../protocolspec/vectors/official-python.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &official); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"frontier", "prague", "amsterdam"} {
		found := false
		for _, v := range official.Headers {
			if v.Name != name {
				continue
			}
			found = true
			header := primitiveHeader(name)
			wantBytes, wantHash := decodeHex(t, v.Bytes), HexToHash(v.Hash)
			check := func(t testing.TB) {
				t.Helper()
				if !bytes.Equal(header.MarshalRLP(), wantBytes) {
					t.Fatal("named header input encoding differs from EELS")
				}
				if header.Hash() != wantHash {
					t.Fatalf("header hash: %s want %s", header.Hash(), wantHash)
				}
			}
			cases = append(cases,
				primitiveCase{"HeaderEncode/" + name, check, func() { _ = header.MarshalRLP() }},
				primitiveCase{"HeaderHash/" + name, check, func() { _ = header.Hash() }},
			)
		}
		if !found {
			t.Fatalf("missing fixed header fixture %s", name)
		}
	}
	return cases
}

// Named fields reproduce oracle_vectors.py sample(Header), independently of the
// production decoder. Expected bytes/hash come from the fixed Python execution.
func primitiveHeader(fork string) Header {
	hash := func(b byte) Hash {
		var h Hash
		for i := range h {
			h[i] = b
		}
		return h
	}
	header := Header{
		ParentHash: hash(2), UncleHash: hash(3), Root: hash(5), TxHash: hash(6), ReceiptHash: hash(7),
		Difficulty: big.NewInt(9), Number: big.NewInt(10), GasLimit: 11, GasUsed: 12, Time: 13,
		Extra: bytes.Repeat([]byte{14}, 57), MixDigest: hash(15),
	}
	for i := range header.Coinbase {
		header.Coinbase[i] = 4
	}
	for i := range header.Bloom {
		header.Bloom[i] = 8
	}
	for i := range header.Nonce {
		header.Nonce[i] = 16
	}
	if fork != "frontier" {
		withdrawals, beacon, requests := hash(18), hash(21), hash(22)
		used, excess := uint64(19), uint64(20)
		header.BaseFee, header.WithdrawalsHash = big.NewInt(17), &withdrawals
		header.BlobGasUsed, header.ExcessBlobGas = &used, &excess
		header.ParentBeaconRoot, header.RequestsHash = &beacon, &requests
	}
	if fork == "amsterdam" {
		access, slot := hash(23), uint64(24)
		header.BlockAccessListHash, header.SlotNumber = &access, &slot
	}
	return header
}

func TestProtocolPrimitiveBenchmarkFixtures(t *testing.T) {
	for _, tc := range protocolPrimitiveCases(t) {
		t.Run(tc.name, func(t *testing.T) { tc.check(t) })
	}
}

func BenchmarkProtocolPrimitives(b *testing.B) {
	for _, tc := range protocolPrimitiveCases(b) {
		b.Run(tc.name, func(b *testing.B) {
			tc.check(b)
			b.ReportAllocs()
			for b.Loop() {
				tc.run()
			}
		})
	}
}
