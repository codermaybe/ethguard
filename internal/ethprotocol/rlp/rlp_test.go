package rlp

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strings"
	"testing"
)

func TestOfficialRLPGoldenVectors(t *testing.T) {
	data, err := os.ReadFile("../../protocolspec/vectors/ethereum-tests/RLPTests/rlptest.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]struct {
		In  any    `json:"in"`
		Out string `json:"out"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := d.Decode(&cases); err != nil {
		t.Fatal(err)
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			want, err := hex.DecodeString(strings.TrimPrefix(tc.Out, "0x"))
			if err != nil {
				t.Fatal(err)
			}
			if got := encodeFixture(t, tc.In); !bytes.Equal(got, want) {
				t.Fatalf("encoding\ngot  %x\nwant %x", got, want)
			}
			decoded, err := Parse(want)
			if err != nil {
				t.Fatal(err)
			}
			checkFixture(t, decoded, tc.In)
		})
	}
}
func fixtureInteger(t *testing.T, v any) (*big.Int, bool) {
	t.Helper()
	text := ""
	switch n := v.(type) {
	case json.Number:
		text = string(n)
	case string:
		if strings.HasPrefix(n, "#") {
			text = n[1:]
		}
	}
	if text == "" {
		return nil, false
	}
	n, ok := new(big.Int).SetString(text, 10)
	if !ok {
		t.Fatal(text)
	}
	return n, true
}
func encodeFixture(t *testing.T, v any) []byte {
	t.Helper()
	if n, ok := fixtureInteger(t, v); ok {
		return EncodeBig(n)
	}
	switch v := v.(type) {
	case string:
		return EncodeBytes([]byte(v))
	case []any:
		parts := make([][]byte, len(v))
		for i, x := range v {
			parts[i] = encodeFixture(t, x)
		}
		return EncodeList(parts...)
	}
	t.Fatalf("unknown fixture %T", v)
	return nil
}
func checkFixture(t *testing.T, v Value, want any) {
	t.Helper()
	if n, ok := fixtureInteger(t, want); ok {
		got, err := v.BigInt(0)
		if err != nil || got.Cmp(n) != 0 {
			t.Fatalf("integer: got %v err %v want %v", got, err, n)
		}
		return
	}
	switch want := want.(type) {
	case string:
		got, err := v.Bytes()
		if err != nil || !bytes.Equal(got, []byte(want)) {
			t.Fatalf("bytes: got %x err %v want %x", got, err, want)
		}
	case []any:
		got, err := v.List()
		if err != nil || len(got) != len(want) {
			t.Fatalf("list length %d want %d err %v", len(got), len(want), err)
		}
		for i, x := range want {
			checkFixture(t, got[i], x)
		}
	}
}
func TestOfficialInvalidRLPVectors(t *testing.T) {
	raw, err := os.ReadFile("../../protocolspec/vectors/ethereum-tests/RLPTests/invalidRLPTest.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]struct {
		Out string `json:"out"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			input, err := hex.DecodeString(strings.TrimPrefix(tc.Out, "0x"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Parse(input); err == nil {
				t.Fatalf("accepted %x", input)
			}
		})
	}
}
func TestIntegerRulesAndBoundaries(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		bits int
		want string
		bad  bool
	}{
		{"80", 0, "0", false}, {"00", 0, "", true}, {"820001", 0, "", true}, {"c0", 64, "", true},
		{"7f", 7, "127", false}, {"8180", 7, "", true}, {"8180", 8, "128", false},
		{"820100", 8, "", true}, {"820100", 9, "256", false}, {"820200", 9, "", true},
		{"88ffffffffffffffff", 64, "18446744073709551615", false}, {"89010000000000000000", 64, "", true},
		{"89010000000000000000", 0, "18446744073709551616", false}, {"80", -1, "", true},
	} {
		t.Run(fmt.Sprintf("%s/%d", tc.raw, tc.bits), func(t *testing.T) {
			b, _ := hex.DecodeString(tc.raw)
			v, err := Parse(b)
			if err != nil {
				t.Fatal(err)
			}
			n, err := v.BigInt(tc.bits)
			if (err != nil) != tc.bad {
				t.Fatalf("value %v err %v", n, err)
			}
			if err == nil && n.String() != tc.want {
				t.Fatal(n)
			}
			if tc.bits == 64 {
				_, err = v.Uint64()
				if (err != nil) != tc.bad {
					t.Fatal(err)
				}
			}
		})
	}
	for _, n := range []uint64{0, 1, 127, 128, 255, 256, 1 << 32, ^uint64(0)} {
		v, err := Parse(EncodeUint64(n))
		if err != nil {
			t.Fatal(err)
		}
		got, err := v.Uint64()
		if err != nil || got != n {
			t.Fatalf("%d got %d %v", n, got, err)
		}
	}
	if !bytes.Equal(EncodeBig(nil), []byte{0x80}) {
		t.Fatal("nil must encode as zero")
	}
	t.Run("negative encoder panics", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("negative integer accepted")
			}
		}()
		EncodeBig(big.NewInt(-1))
	})
}
func TestParserResourceAndOwnershipRules(t *testing.T) {
	for _, s := range []string{"", "8080", "c18080", "bfffffffffffffffff", "ffffffffffffffffff", "c28100", "f838"} {
		b, _ := hex.DecodeString(s)
		if _, err := Parse(b); err == nil {
			t.Fatalf("accepted %q", s)
		}
	}
	nested := EncodeBytes(nil)
	for i := 0; i < MaxDepth; i++ {
		nested = EncodeList(nested)
	}
	if _, err := Parse(nested); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(EncodeList(nested)); !errors.Is(err, ErrLimit) {
		t.Fatalf("depth: %v", err)
	}
	// A wide canonical list must not acquire an arbitrary item-count limit.
	const count = (1 << 20) + 1
	many := EncodeList(bytes.Repeat([]byte{0x80}, count))
	wide, err := Parse(many)
	if err != nil {
		t.Fatal(err)
	}
	children, err := wide.List()
	if err != nil || len(children) != count {
		t.Fatalf("wide list: %d %v", len(children), err)
	}
	raw := []byte{0xc2, 0x81, 0x80}
	value, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	raw[2] = 0
	items, _ := value.List()
	got, _ := items[0].Bytes()
	got[0] = 0
	again, _ := items[0].Bytes()
	if !bytes.Equal(again, []byte{0x80}) {
		t.Fatal("mutable storage escaped")
	}
	if _, err := (Value{}).Bytes(); err == nil {
		t.Fatal("zero Value accepted")
	}
	if _, err := items[0].List(); err == nil {
		t.Fatal("string accepted as list")
	}
	if _, err := value.Bytes(); err == nil {
		t.Fatal("list accepted as bytes")
	}
}
func FuzzParse(f *testing.F) {
	for _, s := range [][]byte{{0x80}, {0xc0}, {0xc2, 0x01, 0x02}, {0xbf, 0xff}, {0x81, 0x00}} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input []byte) {
		v, err := Parse(input)
		if err != nil {
			return
		}
		var encode func(Value) []byte
		encode = func(v Value) []byte {
			if list, e := v.List(); e == nil {
				items := make([][]byte, len(list))
				for i, c := range list {
					items[i] = encode(c)
				}
				return EncodeList(items...)
			}
			b, e := v.Bytes()
			if e != nil {
				t.Fatal(e)
			}
			return EncodeBytes(b)
		}
		if !bytes.Equal(encode(v), input) {
			t.Fatal("noncanonical input accepted")
		}
	})
}
