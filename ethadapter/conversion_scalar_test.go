package ethadapter

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
)

func scalarJSON(t *testing.T, value string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestCanonicalQuantityParsersMatchGeneratedScalars(t *testing.T) {
	values := []string{"", "0x", "0x0", "0x00", "0x01", "0x1", "0x9", "0xa", "0xff", "0xA", "0X1", "0xg", " 0x1", "0x1 ", "0x-1", "0x+1", "0x1_0", `\u0030x1`, "0x\n", "0x\x00", "0x１", "0x" + strings.Repeat("f", 16), "0x1" + strings.Repeat("0", 16), "0x" + strings.Repeat("f", 64), "0x1" + strings.Repeat("0", 64), "0x" + strings.Repeat("a", 4096)}
	for _, value := range values {
		t.Run(fmt.Sprintf("%q", value), func(t *testing.T) {
			raw := scalarJSON(t, value)
			quantity, wantErr := ethapi.NewQuantity(raw)
			got, err := parseCanonicalQuantity(value)
			if (err == nil) != (wantErr == nil) {
				t.Fatalf("quantity acceptance differs: direct=%v generated=%v", err, wantErr)
			}
			if err == nil {
				want, ok := new(big.Int).SetString(string(quantity)[2:], 16)
				if !ok || got.Cmp(want) != 0 {
					t.Fatalf("quantity value differs: %v, want %v", got, want)
				}
			}
			q64, wantErr := ethapi.NewQuantity64(raw)
			u64, err := parseCanonicalUint64(value)
			if (err == nil) != (wantErr == nil) {
				t.Fatalf("uint64 acceptance differs: direct=%v generated=%v", err, wantErr)
			}
			if err == nil {
				want, err := strconv.ParseUint(string(q64)[2:], 16, 64)
				if err != nil || u64 != want {
					t.Fatalf("uint64 value differs: %d, want %d (%v)", u64, want, err)
				}
			}
			q256, wantErr := ethapi.NewQuantity256(raw)
			u256, err := parseCanonicalUint256(value)
			if (err == nil) != (wantErr == nil) {
				t.Fatalf("uint256 acceptance differs: direct=%v generated=%v", err, wantErr)
			}
			if err == nil {
				want, ok := new(big.Int).SetString(string(q256)[2:], 16)
				if !ok || u256.ToBig().Cmp(want) != 0 {
					t.Fatalf("uint256 value differs: %v, want %v", u256, want)
				}
			}
		})
	}
}

func TestCanonicalHexParsersMatchGeneratedScalars(t *testing.T) {
	values := []string{"", "0x", "0x0", "0x00", "0x01", "0x0012", "0xff", "0xabc", "0xA", "0xAA", "0X00", "0xgg", " 0x00", "0x00 ", "0x0_", `\u0030x00`, "0x\n", "0x\x00", "0x" + strings.Repeat("ab", 32), "0x" + strings.Repeat("ab", 4096)}
	for i := range 256 {
		values = append(values, fmt.Sprintf("0x%x", i), fmt.Sprintf("0x%02x", i))
	}
	for _, value := range values {
		raw := scalarJSON(t, value)
		data, wantErr := ethapi.NewData(raw)
		for _, size := range []int{-1, 0, 1, 32} {
			got, err := parseCanonicalHexBytes(value, size)
			valid := wantErr == nil && (size < 0 || (len(data)-2)/2 == size)
			if (err == nil) != valid {
				t.Fatalf("DATA %q size=%d acceptance differs: direct=%v generated=%v", value, size, err, wantErr)
			}
			if err == nil {
				want, err := hex.DecodeString(string(data)[2:])
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("DATA %q size=%d value differs: %x, want %x (%v)", value, size, got, want, err)
				}
			}
		}
		byteValue, wantErr := ethapi.NewHexByte(raw)
		got, err := parseCanonicalHexByte(value)
		if (err == nil) != (wantErr == nil) {
			t.Fatalf("HexByte %q acceptance differs: direct=%v generated=%v", value, err, wantErr)
		}
		if err == nil {
			want, err := strconv.ParseUint(string(byteValue)[2:], 16, 8)
			if err != nil || got != byte(want) {
				t.Fatalf("HexByte %q value differs: %x, want %x (%v)", value, got, want, err)
			}
		}
	}
}

func TestCanonicalFixedHexParsersMatchGeneratedScalars(t *testing.T) {
	addresses := []string{"", "0x", "0X" + strings.Repeat("a", 40), "0x" + strings.Repeat("a", 39), "0x" + strings.Repeat("a", 41), "0x" + strings.Repeat("ABcd", 10)}
	hashes := []string{"", "0x", "0X" + strings.Repeat("a", 64), "0x" + strings.Repeat("a", 63), "0x" + strings.Repeat("a", 65)}
	for i := range 256 {
		addresses = append(addresses, "0x"+string(byte(i))+strings.Repeat("0", 39))
		hashes = append(hashes, "0x"+string(byte(i))+strings.Repeat("0", 63))
	}
	for _, value := range addresses {
		want, wantErr := ethapi.NewAddress(scalarJSON(t, value))
		c := converter{kind: "test"}
		got := c.address("address", value)
		if (c.err == nil) != (wantErr == nil) {
			t.Fatalf("address %q acceptance differs: direct=%v generated=%v", value, c.err, wantErr)
		}
		if c.err == nil && "0x"+hex.EncodeToString(got[:]) != string(want) {
			t.Fatalf("address %q bytes changed: %x, want %s", value, got, want)
		}
	}
	for _, value := range hashes {
		want, wantErr := ethapi.NewHash(scalarJSON(t, value))
		c := converter{kind: "test"}
		got := c.hash("hash", value)
		if (c.err == nil) != (wantErr == nil) {
			t.Fatalf("hash %q acceptance differs: direct=%v generated=%v", value, c.err, wantErr)
		}
		if c.err == nil && "0x"+hex.EncodeToString(got[:]) != string(want) {
			t.Fatalf("hash %q bytes changed: %x, want %s", value, got, want)
		}
	}
}

func TestCanonicalScalarsAcceptDecodedJSONEscapes(t *testing.T) {
	quantity, err := ethapi.NewQuantity(json.RawMessage(`"\u0030x1"`))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := parseCanonicalQuantity(string(quantity)); err != nil || got.Cmp(big.NewInt(1)) != 0 {
		t.Fatalf("escaped quantity changed after decoding: %v, %v", got, err)
	}
	data, err := ethapi.NewData(json.RawMessage(`"\u0030x00ab"`))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := parseCanonicalHexBytes(string(data), 2); err != nil || !bytes.Equal(got, []byte{0, 0xab}) {
		t.Fatalf("escaped DATA changed after decoding: %x, %v", got, err)
	}
	value, err := ethapi.NewHexByte(json.RawMessage(`"\u0030x0f"`))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := parseCanonicalHexByte(string(value)); err != nil || got != 15 {
		t.Fatalf("escaped HexByte changed after decoding: %x, %v", got, err)
	}
}
