package ethprotocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"testing"
)

type referenceVectors struct {
	Provenance   map[string]string `json:"provenance"`
	OrderedRoots []struct {
		Name   string
		Values []string
		Root   string
	} `json:"ordered_roots"`
	Blooms []struct {
		Name string
		Logs []struct {
			Address string
			Topics  []string
		}
		Bloom string
	}
	Hashes   []struct{ Name, Input, Hash string }
	Recovery struct {
		Hash, R, S  string
		Recoverable []bool
	}
	EIP155Recovery struct {
		Hash, R, S, Sender string
		V                  byte
	} `json:"eip155_recovery"`
}

func readReferenceVectors(t testing.TB) referenceVectors {
	t.Helper()
	raw, err := os.ReadFile("testdata/reference-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v referenceVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	for key, path := range map[string]string{
		"source_manifest_sha256":  "../protocolspec/SOURCE.json",
		"builder_sha256":          "testdata/generate_reference_vectors.py",
		"requirements_sha256":     "testdata/reference-requirements.txt",
		"recovery_source_sha256":  "testdata/libsecp256k1/SOURCE.json",
		"recovery_backend_sha256": "testdata/spec256k1-source.json",
	} {
		input, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(input)
		if v.Provenance[key] != hex.EncodeToString(digest[:]) {
			t.Fatalf("stale primitive reference vectors: %s changed; rerun the explicit reference builder", path)
		}
	}
	return v
}
func decodeHex(t testing.TB, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func hexInteger(t *testing.T, s string) *big.Int {
	t.Helper()
	return new(big.Int).SetBytes(decodeHex(t, s))
}

func TestKeccakIndependentVectors(t *testing.T) {
	for _, v := range readReferenceVectors(t).Hashes {
		t.Run(v.Name, func(t *testing.T) {
			input := decodeHex(t, v.Input)
			want := HexToHash(v.Hash)
			if got := Keccak(input); got != want {
				t.Fatalf("got %s want %s", got, want)
			}
			cut := len(input) / 2
			if Keccak(input[:cut], nil, input[cut:]) != want {
				t.Fatal("multipart mismatch")
			}
		})
	}
	// Published Keccak-256 empty-string digest, distinct from FIPS SHA3-256.
	if Keccak() != HexToHash("c5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470") {
		t.Fatal("incorrect empty digest")
	}
}
func TestSignatureNumericDomain(t *testing.T) {
	order := hexInteger(t, "fffffffffffffffffffffffffffffffebaaedce6af48a03bbfd25e8cd0364141")
	half := new(big.Int).Rsh(new(big.Int).Set(order), 1)
	high := new(big.Int).Add(new(big.Int).Set(half), big.NewInt(1))
	for _, tc := range []struct {
		name      string
		v         byte
		r, s      *big.Int
		low, want bool
	}{
		{"lowest", 0, big.NewInt(1), big.NewInt(1), true, true},
		{"parity1", 1, big.NewInt(1), half, true, true},
		{"nil_r", 0, nil, big.NewInt(1), false, false}, {"nil_s", 0, big.NewInt(1), nil, false, false},
		{"zero_r", 0, big.NewInt(0), big.NewInt(1), false, false}, {"zero_s", 0, big.NewInt(1), big.NewInt(0), false, false},
		{"negative_r", 0, big.NewInt(-1), big.NewInt(1), false, false}, {"negative_s", 0, big.NewInt(1), big.NewInt(-1), false, false},
		{"order_r", 0, order, big.NewInt(1), false, false}, {"order_s", 0, big.NewInt(1), order, false, false},
		{"high_s_historical", 0, big.NewInt(1), high, false, true}, {"high_s_modern", 0, big.NewInt(1), high, true, false},
		{"maximum_historical_s", 0, big.NewInt(1), new(big.Int).Sub(order, big.NewInt(1)), false, true},
		{"overflow_parity", 2, big.NewInt(1), big.NewInt(1), false, false}, {"encoded_v", 27, big.NewInt(1), big.NewInt(1), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidateSignatureValues(tc.v, tc.r, tc.s, tc.low); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}
func TestRecoverSenderEIP155AndHistoricalHighS(t *testing.T) {
	v := readReferenceVectors(t).EIP155Recovery
	hash := HexToHash(v.Hash)
	r, s := hexInteger(t, v.R), hexInteger(t, v.S)
	want := HexToAddress(v.Sender)
	for _, low := range []bool{false, true} {
		got, err := RecoverSender(hash, v.V, r, s, low)
		if err != nil || got != want {
			t.Fatalf("low=%v sender=%s err=%v want=%s", low, got, err, want)
		}
	}
	beforeR, beforeS := r.String(), s.String()
	order := hexInteger(t, "fffffffffffffffffffffffffffffffebaaedce6af48a03bbfd25e8cd0364141")
	highS := new(big.Int).Sub(order, s)
	got, err := RecoverSender(hash, v.V^1, r, highS, false)
	if err != nil || got != want {
		t.Fatalf("historical high-S: %s %v", got, err)
	}
	if _, err := RecoverSender(hash, v.V^1, r, highS, true); !errors.Is(err, ErrInvalidSignature) {
		t.Fatal("modern high-S accepted", err)
	}
	if r.String() != beforeR || s.String() != beforeS {
		t.Fatal("caller signature mutated")
	}
	for _, parity := range []byte{2, 3, 27, 28, 255} {
		if _, err := RecoverSender(hash, parity, r, s, false); !errors.Is(err, ErrInvalidSignature) {
			t.Fatal("non-Ethereum recovery ID accepted", parity, err)
		}
	}
}
func TestRecoverSenderLibsecp256k1Edges(t *testing.T) {
	v := readReferenceVectors(t).Recovery
	hash := HexToHash(v.Hash)
	r, s := hexInteger(t, v.R), hexInteger(t, v.S)
	for parity, wantOK := range v.Recoverable {
		_, err := RecoverSender(hash, byte(parity), r, s, false)
		if (err == nil) != wantOK {
			t.Fatalf("parity=%d err=%v wantOK=%v", parity, err, wantOK)
		}
	}
	// The C primitive can recover (4,4) for all four IDs. Ethereum admits only 0/1.
	for parity := byte(0); parity < 4; parity++ {
		_, err := RecoverSender(hash, parity, big.NewInt(4), big.NewInt(4), false)
		if (err == nil) != (parity < 2) {
			t.Fatal(parity, err)
		}
	}
}
