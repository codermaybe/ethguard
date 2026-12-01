package ethprotocol

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestScalarConversionsAndStrictJSON(t *testing.T) {
	for _, text := range []string{"1", "01", "0x1", "0X01"} {
		h := HexToHash(text)
		if h[31] != 1 || h.Hex() != "0x"+strings.Repeat("0", 63)+"1" {
			t.Fatalf("hash %q %s", text, h)
		}
		a := HexToAddress(text)
		if a[19] != 1 {
			t.Fatal(a)
		}
	}
	if HexToHash(strings.Repeat("ff", 33)) != HexToHash(strings.Repeat("ff", 32)) {
		t.Fatal("hash must keep low 32 bytes")
	}
	if HexToAddress(strings.Repeat("ff", 21)) != HexToAddress(strings.Repeat("ff", 20)) {
		t.Fatal("address must keep low 20 bytes")
	}
	for _, s := range []string{"0x", "", "0x1", "0x" + strings.Repeat("gg", 32)} {
		if IsHexHash(s) {
			t.Fatalf("invalid hash %q", s)
		}
	}
	for _, s := range []string{strings.Repeat("ab", 32), "0x" + strings.Repeat("AB", 32), "0X" + strings.Repeat("aB", 32)} {
		if !IsHexHash(s) {
			t.Fatalf("valid hash %q rejected", s)
		}
	}
	for _, input := range []string{`null`, `123`, `""`, `"0x1"`, `"` + strings.Repeat("00", 32) + `"`, `"0x` + strings.Repeat("gg", 32) + `"`, `"0x` + strings.Repeat("00", 33) + `"`} {
		h := HexToHash("1234")
		before := h
		if err := json.Unmarshal([]byte(input), &h); err == nil {
			t.Fatalf("accepted %s", input)
		}
		if h != before {
			t.Fatal("failed decode mutated hash")
		}
	}
	var h Hash
	if err := json.Unmarshal([]byte(`"0X`+strings.Repeat("AB", 32)+`"`), &h); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(h)
	if err != nil || string(encoded) != `"0x`+strings.Repeat("ab", 32)+`"` {
		t.Fatal(string(encoded), err)
	}
	a := HexToAddress("1234")
	before := a
	if err := json.Unmarshal([]byte(`"0x00"`), &a); err == nil || a != before {
		t.Fatal("address width/atomicity")
	}
	if err := json.Unmarshal([]byte(`"0x`+strings.Repeat("ab", 20)+`"`), &a); err != nil {
		t.Fatal(err)
	}
	encoded, err = json.Marshal(a)
	if err != nil || string(encoded) != `"0x`+strings.Repeat("ab", 20)+`"` {
		t.Fatal(string(encoded), err)
	}
	hb, ab := h.Bytes(), a.Bytes()
	hb[0] ^= 0xff
	ab[0] ^= 0xff
	if hb[0] == h[0] || ab[0] == a[0] {
		t.Fatal("mutable scalar bytes escaped")
	}
	bloom := BytesToBloom([]byte{1, 2})
	if bloom[254] != 1 || bloom[255] != 2 || !bytes.Equal(bloom[:254], make([]byte, 254)) {
		t.Fatal("bloom alignment")
	}
}
func TestAddressEIP55Checksums(t *testing.T) {
	// Published EIP-55 test cases; checked against the pinned source in testdata.
	for _, want := range []string{
		"0x52908400098527886E0F7030069857D2E4169EE7",
		"0x8617E340B3D01FA5F11F306F4090FD50E238070D",
		"0xde709f2102306220921060314715629080e2fb77",
		"0x27b1fdb04752bbc536007a920d24acb045561c26",
		"0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed",
		"0xfB6916095ca1df60bB79Ce92cE3Ea74c37c5d359",
		"0xdbF03B407c01E7cD3CBea99509d93f8DDDC8C6FB",
		"0xD1220A0cf47c7B9Be7A2E6BA89F429762e7b9aDb",
	} {
		a := HexToAddress(strings.ToLower(want))
		if a.Hex() != want || a.String() != want {
			t.Fatalf("got %s want %s", a.Hex(), want)
		}
	}
}

func TestBytesToBloomRejectsOversize(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("oversized bloom silently truncated")
		}
	}()
	BytesToBloom(make([]byte, 257))
}
