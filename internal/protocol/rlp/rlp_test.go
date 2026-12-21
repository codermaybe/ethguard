package rlp

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"os"
	"strings"
	"testing"

	gethrlp "github.com/ethereum/go-ethereum/rlp"
)

func TestOfficialRLPGoldenVectors(t *testing.T) {
	data, err := os.ReadFile("../spec/vectors/ethereum-tests/RLPTests/rlptest.json")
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
	raw, err := os.ReadFile("../spec/vectors/ethereum-tests/RLPTests/invalidRLPTest.json")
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

func TestCanonicalLengthTransitions(t *testing.T) {
	// Prefixes are fixed format expectations, independent of either encoder.
	for _, tc := range []struct {
		length       int
		stringPrefix string
		listPrefix   string
	}{
		{0, "80", "c0"}, {1, "81", "c1"}, {55, "b7", "f7"},
		{56, "b838", "f838"}, {255, "b8ff", "f8ff"},
		{256, "b90100", "f90100"}, {65535, "b9ffff", "f9ffff"},
		{65536, "ba010000", "fa010000"},
	} {
		t.Run(fmt.Sprint(tc.length), func(t *testing.T) {
			payload := bytes.Repeat([]byte{0x80}, tc.length)
			for _, list := range []bool{false, true} {
				prefix := tc.stringPrefix
				if list {
					prefix = tc.listPrefix
				}
				header, err := hex.DecodeString(prefix)
				if err != nil {
					t.Fatal(err)
				}
				want := append(header, payload...)
				got := EncodeBytes(payload)
				if list {
					got = EncodeList(payload)
				}
				if !bytes.Equal(got, want) {
					t.Fatalf("list=%v: wrong prefix", list)
				}
				value, err := Parse(want)
				if err != nil {
					t.Fatal(err)
				}
				if list {
					items, err := value.List()
					if err != nil || len(items) != tc.length {
						t.Fatalf("list length: %d, %v", len(items), err)
					}
				} else if decoded, err := value.Bytes(); err != nil || !bytes.Equal(decoded, payload) {
					t.Fatalf("string: %x, %v", decoded, err)
				}
			}
		})
	}
}

func TestMalformedLengthsAndDescendants(t *testing.T) {
	for _, base := range []byte{0xb7, 0xf7} {
		for width := 1; width <= 8; width++ {
			prefix := base + byte(width)
			for _, input := range [][]byte{
				// Missing length bytes, zero-prefixed length, and a declared
				// length that cannot fit in the actual input (or even an int).
				append([]byte{prefix}, bytes.Repeat([]byte{0xff}, width-1)...),
				append([]byte{prefix}, make([]byte, width)...),
				append([]byte{prefix}, bytes.Repeat([]byte{0xff}, width)...),
			} {
				if _, err := Parse(input); !errors.Is(err, ErrInvalid) {
					t.Fatalf("%x: want ErrInvalid, got %v", input, err)
				}
			}
		}
	}
	for _, input := range [][]byte{
		{0xb8, 0x37}, {0xf8, 0x37}, // Long form for a short payload.
		{0xc3, 0x80, 0x81, 0x00},       // An invalid later child.
		{0xc4, 0x80, 0xc2, 0x81, 0x00}, // An invalid grandchild.
		{0xc2, 0x81, 0x80, 0x80},       // Trailing data outside the root.
	} {
		if _, err := Parse(input); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%x: want ErrInvalid, got %v", input, err)
		}
	}
	// A valid deeply nested sibling cannot hide an invalid later descendant.
	input := []byte{0xc2, 0x81, 0x00}
	for depth := 1; depth < MaxDepth; depth++ {
		input = EncodeList([]byte{0x80}, input)
	}
	if _, err := Parse(input); !errors.Is(err, ErrInvalid) {
		t.Fatalf("deep malformed descendant: %v", err)
	}
}

func TestEncodingAndValueOwnership(t *testing.T) {
	for _, input := range [][]byte{{0x01}, {0x80}, bytes.Repeat([]byte{0x81}, 56)} {
		original := bytes.Clone(input)
		encoded := EncodeBytes(input)
		input[0] ^= 1
		value, err := Parse(encoded)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := value.Bytes()
		if err != nil || !bytes.Equal(decoded, original) {
			t.Fatal("encoder aliases its input", err)
		}
		encoded[len(encoded)-1] ^= 1
		again, _ := value.Bytes()
		if !bytes.Equal(again, original) {
			t.Fatal("Parse aliases its input")
		}
	}
	// EncodeList deliberately accepts already encoded bytes without checking
	// them. It still returns fresh storage, even for invalid child encodings.
	item := []byte{0x81, 0x00}
	encoded := EncodeList(item)
	item[1] = 0x80
	if !bytes.Equal(encoded, []byte{0xc2, 0x81, 0x00}) {
		t.Fatal("EncodeList validated or aliased its items")
	}

	value, err := Parse([]byte{0xc3, 0x82, 0x01, 0x00})
	if err != nil {
		t.Fatal(err)
	}
	children, _ := value.List()
	number, _ := children[0].BigInt(0)
	number.SetUint64(0)
	again, _ := children[0].BigInt(0)
	if again.Uint64() != 256 {
		t.Fatal("BigInt aliases Value storage")
	}
	children[0] = Value{}
	children, _ = value.List()
	if got, err := children[0].Uint64(); err != nil || got != 256 {
		t.Fatal("List aliases its returned children", got, err)
	}
	large := new(big.Int).Lsh(big.NewInt(1), 128)
	encoded = EncodeBig(large)
	large.SetUint64(0)
	value, _ = Parse(encoded)
	again, _ = value.BigInt(0)
	if again.BitLen() != 129 {
		t.Fatal("EncodeBig aliases its integer")
	}

	var zero Value
	_, bytesErr := zero.Bytes()
	_, listErr := zero.List()
	_, uintErr := zero.Uint64()
	_, bigErr := zero.BigInt(0)
	for _, err := range []error{bytesErr, listErr, uintErr, bigErr} {
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("zero Value: want ErrInvalid, got %v", err)
		}
	}
}

func TestAppendBytesOwnershipAndGrowth(t *testing.T) {
	for _, tc := range []struct {
		input []byte
		want  string
	}{
		{nil, "80"}, {[]byte{0}, "00"}, {[]byte{0x7f}, "7f"},
		{[]byte{0x80}, "8180"},
		{bytes.Repeat([]byte{0x81}, 56), "b838" + strings.Repeat("81", 56)},
		{bytes.Repeat([]byte{0x82}, 256), "b90100" + strings.Repeat("82", 256)},
	} {
		want, err := hex.DecodeString(tc.want)
		if err != nil {
			t.Fatal(err)
		}
		for _, spare := range []int{0, len(want)} {
			prefix := []byte{0xde, 0xad}
			dst := make([]byte, len(prefix), len(prefix)+spare)
			copy(dst, prefix)
			input := bytes.Clone(tc.input)
			got := AppendBytes(dst, input)
			if !bytes.Equal(got, append(prefix, want...)) || !bytes.Equal(input, tc.input) {
				t.Fatalf("append changed prefix or input: %x", got)
			}
			if spare >= len(want) && &got[0] != &dst[0] {
				t.Fatal("append did not reuse available capacity")
			}
		}
		// The source starts exactly where the new prefix will be written.
		// Exercise both reallocation and reuse with that overlap.
		for _, spare := range []int{0, len(want)} {
			backing := make([]byte, 2+len(tc.input), 2+len(tc.input)+spare)
			copy(backing, []byte{0xde, 0xad})
			copy(backing[2:], tc.input)
			got := AppendBytes(backing[:2], backing[2:])
			expected := append([]byte{0xde, 0xad}, want...)
			if !bytes.Equal(got, expected) {
				t.Fatalf("overlapping source: got %x want %x", got, expected)
			}
		}
	}
}

func TestBigEndianWidths(t *testing.T) {
	// The list prefix can exercise wide lengths without allocating the payload.
	digits := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	n := uint64(digits[0])
	for width := 2; width <= len(digits); width++ {
		n = n<<8 | uint64(digits[width-1])
		want := append([]byte{0x80 + byte(width)}, digits[:width]...)
		if got := EncodeUint64(n); !bytes.Equal(got, want) {
			t.Fatalf("integer %x: got %x want %x", n, got, want)
		}
		if n <= math.MaxInt {
			want[0] = 0xf7 + byte(width)
			if got := AppendListPrefix(nil, int(n)); !bytes.Equal(got, want) {
				t.Fatalf("length %x: got %x want %x", n, got, want)
			}
		}
	}
}

func TestAppendListPrefixBoundaries(t *testing.T) {
	for _, tc := range []struct {
		length int
		want   string
	}{
		{0, "c0"}, {1, "c1"}, {55, "f7"}, {56, "f838"},
		{255, "f8ff"}, {256, "f90100"}, {65535, "f9ffff"}, {65536, "fa010000"},
	} {
		want, err := hex.DecodeString(tc.want)
		if err != nil {
			t.Fatal(err)
		}
		for _, capacity := range []int{1, 16} {
			dst := make([]byte, 1, capacity)
			dst[0] = 0x42
			got := AppendListPrefix(dst, tc.length)
			if !bytes.Equal(got, append([]byte{0x42}, want...)) {
				t.Fatalf("length %d: %x", tc.length, got)
			}
		}
	}
	for _, length := range []int{-1, int(^uint(0) >> 1)} {
		t.Run(fmt.Sprint(length), func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("unrepresentable encoded length accepted")
				}
			}()
			AppendListPrefix(nil, length)
		})
	}
}

// referenceValidate retains the previous geth adapter's acceptance oracle for
// differential fuzzing. Fixed official vectors remain the primary expectations.
func referenceValidate(input []byte, depth int) ([]byte, error) {
	kind, content, rest, err := gethrlp.Split(input)
	if err != nil {
		return nil, ErrInvalid
	}
	if kind == gethrlp.List {
		if depth >= MaxDepth {
			return nil, ErrLimit
		}
		for len(content) != 0 {
			content, err = referenceValidate(content, depth+1)
			if err != nil {
				return nil, err
			}
		}
	}
	return rest, nil
}

func FuzzParse(f *testing.F) {
	for _, s := range [][]byte{{0x80}, {0xc0}, {0xc2, 0x01, 0x02}, {0xbf, 0xff}, {0x81, 0x00},
		{0xbf, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		append([]byte{0xf8, 0x38}, bytes.Repeat([]byte{0x80}, 56)...),
	} {
		f.Add(s)
	}
	nested := []byte{0x80}
	for depth := 0; depth < MaxDepth; depth++ {
		nested = EncodeList(nested)
	}
	f.Add(nested)
	f.Add(EncodeList(nested))
	f.Fuzz(func(t *testing.T, input []byte) {
		v, err := Parse(input)
		rest, referenceErr := referenceValidate(input, 0)
		if referenceErr == nil && len(rest) != 0 {
			referenceErr = ErrInvalid
		}
		if (err == nil) != (referenceErr == nil) ||
			errors.Is(err, ErrInvalid) != errors.Is(referenceErr, ErrInvalid) ||
			errors.Is(err, ErrLimit) != errors.Is(referenceErr, ErrLimit) {
			t.Fatalf("acceptance changed: native=%v reference=%v input=%x", err, referenceErr, input)
		}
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
