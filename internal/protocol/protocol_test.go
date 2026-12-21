package protocol

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/protocol/rlp"
)

func vectorHash(b []byte) Hash       { var out Hash; copy(out[:], b); return out }
func vectorAddress(b []byte) Address { var out Address; copy(out[:], b); return out }
func vectorBytes(t *testing.T, s string) []byte {
	t.Helper()
	b, e := hex.DecodeString(strings.TrimPrefix(s, "0x"))
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func TestOfficialPythonProtocolVectors(t *testing.T) {
	var vectors struct {
		Transactions, Headers, Receipts, Withdrawals []struct {
			Name, Bytes, Hash string
			SigningHash       string `json:"signing_hash"`
		}
	}
	raw, e := os.ReadFile("spec/vectors/official-python.json")
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(raw, &vectors); e != nil {
		t.Fatal(e)
	}
	if len(vectors.Transactions) != 6 || len(vectors.Headers) != 9 || len(vectors.Receipts) != 9 || len(vectors.Withdrawals) != 5 {
		t.Fatal("official vector coverage changed")
	}
	for _, v := range vectors.Transactions {
		t.Run("transaction/"+v.Name, func(t *testing.T) {
			raw := vectorBytes(t, v.Bytes)
			var tx Transaction
			if e := tx.UnmarshalBinary(raw); e != nil {
				t.Fatal(e)
			}
			out, e := tx.ConsensusBytes()
			if e != nil || !bytes.Equal(out, raw) {
				t.Fatalf("consensus roundtrip: %x %v", out, e)
			}
			if tx.Hash() != vectorHash(vectorBytes(t, v.Hash)) {
				t.Fatalf("transaction hash %s", tx.Hash())
			}
			if tx.SigningHash() != vectorHash(vectorBytes(t, v.SigningHash)) {
				t.Fatalf("signing hash %s, want %s", tx.SigningHash(), v.SigningHash)
			}
		})
	}
	for _, v := range vectors.Headers {
		t.Run("header/"+v.Name, func(t *testing.T) {
			raw := vectorBytes(t, v.Bytes)
			var h Header
			if e := h.UnmarshalRLP(raw); e != nil {
				t.Fatal(e)
			}
			if !bytes.Equal(h.MarshalRLP(), raw) {
				t.Fatal("header roundtrip")
			}
			if h.Hash() != vectorHash(vectorBytes(t, v.Hash)) {
				t.Fatal("header hash")
			}
		})
	}
	for _, v := range vectors.Receipts {
		t.Run("receipt/"+v.Name, func(t *testing.T) {
			raw := vectorBytes(t, v.Bytes)
			var r Receipt
			if e := r.UnmarshalBinary(raw); e != nil {
				t.Fatal(e)
			}
			if !bytes.Equal(r.ConsensusBytes(), raw) {
				t.Fatal("receipt roundtrip")
			}
			if Keccak(r.ConsensusBytes()) != vectorHash(vectorBytes(t, v.Hash)) {
				t.Fatal("receipt hash")
			}
		})
	}
	for _, v := range vectors.Withdrawals {
		t.Run("withdrawal/"+v.Name, func(t *testing.T) {
			raw := vectorBytes(t, v.Bytes)
			var w Withdrawal
			if e := w.UnmarshalRLP(raw); e != nil {
				t.Fatal(e)
			}
			if !bytes.Equal(w.MarshalRLP(), raw) {
				t.Fatal("withdrawal roundtrip")
			}
		})
	}
}

func TestPublishedEIP155Example(t *testing.T) {
	raw, e := os.ReadFile("spec/eips/EIPS/eip-155.md")
	if e != nil {
		t.Fatal(e)
	}
	matches := regexp.MustCompile("0x([0-9a-f]+)").FindAllSubmatch(raw, -1)
	var signed, expected []byte
	for _, m := range matches {
		b := vectorBytes(t, string(m[1]))
		if len(b) > 90 && b[0] >= 0xc0 {
			signed = b
		}
		if len(b) == 32 && strings.HasPrefix(string(m[1]), "daf5") {
			expected = b
		}
	}
	if len(signed) == 0 || len(expected) != 32 {
		t.Fatal("published EIP vector not found")
	}
	var tx Transaction
	if e := tx.UnmarshalBinary(signed); e != nil {
		t.Fatal(e)
	}
	if tx.SigningHash() != vectorHash(expected) {
		t.Fatalf("signing hash %s", tx.SigningHash())
	}
}

func TestOfficialTransactionFixtures(t *testing.T) {
	paths, e := filepath.Glob("spec/vectors/ethereum-tests/TransactionTests/*/*.json")
	if e != nil || len(paths) == 0 {
		t.Fatal("missing vectors", e)
	}
	verified := 0
	for _, p := range paths {
		raw, e := os.ReadFile(p)
		if e != nil {
			t.Fatal(e)
		}
		var fixtures map[string]struct {
			TxBytes string `json:"txbytes"`
			Result  map[string]struct{ Hash, Sender string }
		}
		if e = json.Unmarshal(raw, &fixtures); e != nil {
			t.Fatal(e)
		}
		for name, f := range fixtures {
			t.Run(name, func(t *testing.T) {
				var tx Transaction
				b := vectorBytes(t, f.TxBytes)
				if e := tx.UnmarshalBinary(b); e != nil {
					t.Fatal(e)
				}
				out, e := tx.ConsensusBytes()
				if e != nil || !bytes.Equal(out, b) {
					t.Fatal("fixture bytes")
				}
				for _, r := range f.Result {
					if r.Hash != "" {
						verified++
						if tx.Hash() != vectorHash(vectorBytes(t, r.Hash)) {
							t.Fatal("official fixture hash")
						}
						v, rr, s := tx.RawSignatureValues()
						if tx.Type() == LegacyTxType {
							if tx.Protected() {
								v.Sub(v, new(big.Int).Mul(tx.ChainId(), big.NewInt(2)))
								v.Sub(v, big.NewInt(35))
							} else {
								v.Sub(v, big.NewInt(27))
							}
						}
						sender, e := RecoverSender(tx.SigningHash(), byte(v.Uint64()), rr, s, false)
						if e != nil || sender != vectorAddress(vectorBytes(t, r.Sender)) {
							t.Fatalf("official sender %v %v", sender, e)
						}
						break
					}
				}
			})
		}
	}
	if verified < 2 {
		t.Fatal("hash-bearing fixtures missing")
	}
}

func TestHeaderOptionalGapsAndAtomicDecode(t *testing.T) {
	slot := uint64(33)
	h := Header{Number: big.NewInt(4), SlotNumber: &slot}
	raw := h.MarshalRLP()
	var decoded Header
	if e := decoded.UnmarshalRLP(raw); e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(raw, decoded.MarshalRLP()) {
		t.Fatal("empty optional hash placeholders changed")
	}
	if decoded.WithdrawalsHash != nil || decoded.RequestsHash != nil || decoded.BlockAccessListHash != nil {
		t.Fatal("empty optional hash placeholders must remain nil")
	}
	before := decoded.Hash()
	if e := decoded.UnmarshalRLP(append(raw, 0)); e == nil {
		t.Fatal("trailing bytes accepted")
	}
	if before != decoded.Hash() {
		t.Fatal("failed decode mutated receiver")
	}
	value, _ := rlp.Parse(raw)
	items, _ := value.List()
	parts := make([][]byte, len(items))
	for i, v := range items {
		parts[i] = encodeTestValue(t, v)
	}
	if e := decoded.UnmarshalRLP(rlp.EncodeList(parts[:14]...)); e == nil {
		t.Fatal("short header accepted")
	}
	if e := decoded.UnmarshalRLP(rlp.EncodeList(append(append([][]byte(nil), parts...), rlp.EncodeBytes(nil))...)); e == nil {
		t.Fatal("unknown header tail accepted")
	}
	parts[16] = rlp.EncodeBytes([]byte{1})
	if e := decoded.UnmarshalRLP(rlp.EncodeList(parts...)); e == nil {
		t.Fatal("short optional hash accepted")
	}
}
func encodeTestValue(t *testing.T, v rlp.Value) []byte {
	t.Helper()
	if b, e := v.Bytes(); e == nil {
		return rlp.EncodeBytes(b)
	}
	items, e := v.List()
	if e != nil {
		t.Fatal(e)
	}
	out := make([][]byte, len(items))
	for i := range items {
		out[i] = encodeTestValue(t, items[i])
	}
	return rlp.EncodeList(out...)
}

func TestBinaryWidthsAndFieldRejection(t *testing.T) {
	huge := new(big.Int).Lsh(big.NewInt(1), 300)
	for _, data := range []TxData{&LegacyTx{GasPrice: huge}, &AccessListTx{ChainID: huge}, &DynamicFeeTx{ChainID: huge}, &BlobTx{ChainID: huge}, &SetCodeTx{ChainID: huge}} {
		tx := NewTx(data)
		raw, _ := tx.ConsensusBytes()
		var got Transaction
		err := got.UnmarshalBinary(raw)
		if tx.Type() <= DynamicFeeTxType && err != nil {
			t.Fatalf("historical unbounded binary integer narrowed: type %d: %v", tx.Type(), err)
		}
		if tx.Type() >= BlobTxType && err == nil {
			t.Fatal("256-bit binary field widened")
		}
	}
	tx := NewTx(&DynamicFeeTx{ChainID: new(big.Int).Lsh(big.NewInt(1), 200)})
	raw, _ := tx.ConsensusBytes()
	var got Transaction
	if e := got.UnmarshalBinary(raw); e != nil {
		t.Fatal("chain ID accidentally narrowed to EELS U64", e)
	}
	value, _ := rlp.Parse(raw[1:])
	items, _ := value.List()
	parts := make([][]byte, len(items))
	for i, v := range items {
		parts[i] = encodeTestValue(t, v)
	}
	cases := map[string][]byte{"missing": rlp.EncodeList(parts[:len(parts)-1]...), "extra": rlp.EncodeList(append(append([][]byte(nil), parts...), rlp.EncodeBytes(nil))...)}
	for name, b := range cases {
		if e := got.UnmarshalBinary(append([]byte{DynamicFeeTxType}, b...)); e == nil {
			t.Fatal(name, "accepted")
		}
	}
	for _, index := range []int{0, 1} {
		changed := append([][]byte(nil), parts...)
		changed[index] = rlp.EncodeBytes([]byte{0})
		if e := got.UnmarshalBinary(append([]byte{DynamicFeeTxType}, rlp.EncodeList(changed...)...)); e == nil {
			t.Fatal("noncanonical integer accepted")
		}
	}
	changed := append([][]byte(nil), parts...)
	changed[1] = rlp.EncodeBig(new(big.Int).Lsh(big.NewInt(1), 64))
	if e := got.UnmarshalBinary(append([]byte{DynamicFeeTxType}, rlp.EncodeList(changed...)...)); e == nil {
		t.Fatal("nonce uint64 overflow accepted")
	}
}

func TestLegacyRecipientWidthAndOwnership(t *testing.T) {
	var tx Transaction
	zero := rlp.EncodeUint64(0)
	for _, width := range []int{0, 20, 19, 21} {
		to := rlp.EncodeBytes(bytes.Repeat([]byte{0xab}, width))
		raw := rlp.EncodeList(zero, zero, zero, to, zero, zero, zero, zero, zero)
		before, _ := tx.MarshalBinary()
		err := tx.UnmarshalBinary(raw)
		if width == 0 || width == 20 {
			if err != nil {
				t.Fatalf("recipient width %d: %v", width, err)
			}
			before = bytes.Clone(raw)
			clear(raw)
		} else if err == nil {
			t.Fatalf("accepted recipient width %d", width)
		}
		if got, err := tx.MarshalBinary(); err != nil || !bytes.Equal(got, before) {
			t.Fatalf("recipient width %d: got %x, %v; want %x", width, got, err, before)
		}
	}
}

func TestBlobWrappersIdentityAndVersions(t *testing.T) {
	tx := NewTx(&BlobTx{ChainID: big.NewInt(1), BlobHashes: []Hash{{1}}})
	consensus, _ := tx.ConsensusBytes()
	body := consensus[1:]
	empty := rlp.EncodeList()
	blob := rlp.EncodeList(rlp.EncodeBytes(make([]byte, 131072)))
	commitment := rlp.EncodeList(rlp.EncodeBytes(make([]byte, 48)))
	originals := [][]byte{rlp.EncodeList(body, empty, empty, empty), rlp.EncodeList(body, rlp.EncodeUint64(1), empty, empty, empty), rlp.EncodeList(body, blob, commitment, empty)}
	for i, wrapper := range originals {
		raw := append([]byte{BlobTxType}, wrapper...)
		var decoded Transaction
		if e := decoded.UnmarshalBinary(raw); e != nil {
			t.Fatalf("wrapper %d: %v", i, e)
		}
		b, e := decoded.MarshalBinary()
		if e != nil || !bytes.Equal(raw, b) {
			t.Fatal("network wrapper not retained")
		}
		b[0] ^= 0xff
		again, e := decoded.MarshalBinary()
		if e != nil || !bytes.Equal(raw, again) {
			t.Fatal("network encoding mutation changed retained wrapper")
		}
		b, e = decoded.ConsensusBytes()
		if e != nil || !bytes.Equal(consensus, b) || decoded.Hash() != tx.Hash() || decoded.SigningHash() != tx.SigningHash() {
			t.Fatal("sidecar affected identity")
		}
		b[0] ^= 0xff
		again, e = decoded.ConsensusBytes()
		if e != nil || !bytes.Equal(consensus, again) || decoded.Hash() != tx.Hash() || decoded.SigningHash() != tx.SigningHash() {
			t.Fatal("consensus encoding mutation changed blob identity")
		}
	}
	for _, version := range []uint64{0, 2, 255, 256} {
		raw := append([]byte{BlobTxType}, rlp.EncodeList(body, rlp.EncodeUint64(version), empty, empty, empty)...)
		var decoded Transaction
		if e := decoded.UnmarshalBinary(raw); e == nil {
			t.Fatalf("wrapper version %d accepted", version)
		}
	}
	bad := [][]byte{rlp.EncodeList(body, empty, empty), rlp.EncodeList(body, rlp.EncodeUint64(1), empty, empty), rlp.EncodeList(body, rlp.EncodeBytes([]byte{0, 1}), empty, empty, empty), rlp.EncodeList(body, rlp.EncodeList(rlp.EncodeBytes([]byte{1})), empty, empty), rlp.EncodeList(body, empty, rlp.EncodeList(rlp.EncodeBytes(make([]byte, 47))), empty)}
	for i, b := range bad {
		var decoded Transaction
		if e := decoded.UnmarshalBinary(append([]byte{BlobTxType}, b...)); e == nil {
			t.Fatalf("malformed wrapper %d accepted", i)
		}
	}
}

func TestTransactionOwnershipAndAtomicDecode(t *testing.T) {
	value := big.NewInt(3)
	data := []byte{1}
	tx := NewTx(&DynamicFeeTx{ChainID: big.NewInt(1), Value: value, Data: data})
	before := tx.Hash()
	value.SetInt64(99)
	data[0] = 2
	if tx.Hash() != before {
		t.Fatal("NewTx retained mutable inputs")
	}
	if e := tx.UnmarshalBinary([]byte{2, 0xc0}); e == nil {
		t.Fatal("invalid transaction accepted")
	}
	if tx.Hash() != before {
		t.Fatal("failed decode mutated transaction")
	}
}

func TestNewTxOwnsMutablePayloads(t *testing.T) {
	word := big.NewInt(3)
	to := Address{1}
	data := []byte{1, 2}
	access := AccessList{{Address: to, StorageKeys: []Hash{{2}}}}
	hashes := []Hash{{1}}
	auths := []SetCodeAuthorization{{ChainID: word, Address: to, Nonce: 1, R: word, S: word}}
	payloads := []TxData{
		&LegacyTx{GasPrice: word, To: &to, Value: word, Data: data, V: word, R: word, S: word},
		&AccessListTx{ChainID: word, GasPrice: word, To: &to, Value: word, Data: data, AccessList: access, V: word, R: word, S: word},
		&DynamicFeeTx{ChainID: word, GasTipCap: word, GasFeeCap: word, To: &to, Value: word, Data: data, AccessList: access, V: word, R: word, S: word},
		&BlobTx{ChainID: word, GasTipCap: word, GasFeeCap: word, To: to, Value: word, Data: data, AccessList: access, BlobFeeCap: word, BlobHashes: hashes, V: word, R: word, S: word},
		&SetCodeTx{ChainID: word, GasTipCap: word, GasFeeCap: word, To: to, Value: word, Data: data, AccessList: access, AuthList: auths, V: word, R: word, S: word},
	}
	type snapshot struct {
		tx            *Transaction
		encoded       []byte
		hash, signing Hash
	}
	snapshots := make([]snapshot, len(payloads))
	for i, payload := range payloads {
		tx := NewTx(payload)
		encoded, err := tx.ConsensusBytes()
		if err != nil {
			t.Fatal(err)
		}
		snapshots[i] = snapshot{tx, encoded, tx.Hash(), tx.SigningHash()}
	}
	word.SetInt64(99)
	to[0]++
	data[0]++
	access[0].Address[0]++
	access[0].StorageKeys[0][0]++
	access[0].StorageKeys = nil
	hashes[0][0]++
	auths[0].Address[0]++
	auths[0].Nonce++
	auths[0].V++
	for _, snapshot := range snapshots {
		t.Run(fmt.Sprintf("type-%d", snapshot.tx.Type()), func(t *testing.T) {
			encoded, err := snapshot.tx.ConsensusBytes()
			if err != nil || !bytes.Equal(encoded, snapshot.encoded) {
				t.Fatalf("NewTx retained mutable payload backing: %x %v", encoded, err)
			}
			if snapshot.tx.Hash() != snapshot.hash || snapshot.tx.SigningHash() != snapshot.signing {
				t.Fatal("input mutation changed transaction identity")
			}
		})
	}
}
