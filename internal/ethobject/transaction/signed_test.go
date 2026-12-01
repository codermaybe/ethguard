package transaction

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/ethprotocol"
	"github.com/codermaybe/ethguard/internal/ethprotocol/rlp"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
)

func TestSignedHashFixedOfficialTransactions(t *testing.T) {
	paths, err := filepath.Glob("../../protocolspec/vectors/ethereum-tests/TransactionTests/*/*.json")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var fixtures map[string]struct {
			TxBytes string
			Result  map[string]struct{ Hash string }
		}
		if err := json.Unmarshal(data, &fixtures); err != nil {
			t.Fatal(err)
		}
		for name, fixture := range fixtures {
			want := ""
			for _, result := range fixture.Result {
				if result.Hash != "" {
					if want != "" && result.Hash != want {
						t.Fatalf("%s has inconsistent fixed transaction hashes", name)
					}
					want = result.Hash
				}
			}
			if want == "" {
				continue // This fixture records execution exceptions, not a hash.
			}
			checked++
			t.Run(name, func(t *testing.T) {
				raw, err := hex.DecodeString(strings.TrimPrefix(fixture.TxBytes, "0x"))
				if err != nil {
					t.Fatal(err)
				}
				before := bytes.Clone(raw)
				got, err := SignedHash(raw)
				if err != nil || got != want {
					t.Fatalf("broadcast hash %s, error %v; fixed official hash %s", got, err, want)
				}
				if !bytes.Equal(raw, before) {
					t.Fatal("broadcast validation modified the caller's signed bytes")
				}
				if hash, err := SignedHash(append(raw, 0)); hash != "" || !errors.Is(err, rpc.ErrInvalidRequest) {
					t.Fatalf("trailing bytes accepted: hash %s, error %v", hash, err)
				}
			})
		}
	}
	if checked != 2 {
		t.Fatalf("fixed signed legacy/access-list coverage changed: %d", checked)
	}
}

func TestSignedBlobBroadcastWrappersAgainstGeth(t *testing.T) {
	// Supplemental differential oracle. The pinned EELS vectors separately
	// establish blob field order, canonical bytes, hash and signing preimage.
	key, err := crypto.HexToECDSA(strings.Repeat("01", 32))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := types.SignNewTx(key, types.LatestSignerForChainID(big.NewInt(1)), &types.BlobTx{
		ChainID: uint256.NewInt(1), Nonce: 7, GasTipCap: uint256.NewInt(1), GasFeeCap: uint256.NewInt(2), Gas: 21000,
		To: common.HexToAddress("0x1234"), Value: uint256.NewInt(3), BlobFeeCap: uint256.NewInt(1),
		BlobHashes: []common.Hash{common.HexToHash("0x01" + strings.Repeat("00", 31))},
	})
	if err != nil {
		t.Fatal(err)
	}
	consensus, err := tx.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	body := consensus[1:]
	empty := rlp.EncodeList()
	for name, payload := range map[string][]byte{
		"consensus":                 consensus,
		"legacy network wrapper":    append([]byte{types.BlobTxType}, rlp.EncodeList(body, empty, empty, empty)...),
		"version 1 network wrapper": append([]byte{types.BlobTxType}, rlp.EncodeList(body, rlp.EncodeUint64(1), empty, empty, empty)...),
		"opaque sidecar": append([]byte{types.BlobTxType}, rlp.EncodeList(body,
			rlp.EncodeList(rlp.EncodeBytes(make([]byte, 131072))),
			rlp.EncodeList(rlp.EncodeBytes(make([]byte, 48))), empty)...),
	} {
		t.Run(name, func(t *testing.T) {
			before := bytes.Clone(payload)
			got, err := SignedHash(payload)
			if err != nil || got != tx.Hash().Hex() {
				t.Fatalf("blob broadcast hash %s, error %v; want %s", got, err, tx.Hash())
			}
			var decoded ethprotocol.Transaction
			if err := decoded.UnmarshalBinary(payload); err != nil {
				t.Fatal(err)
			}
			encoded, err := decoded.MarshalBinary()
			if err != nil || !bytes.Equal(encoded, before) || !bytes.Equal(payload, before) {
				t.Fatalf("broadcast network bytes changed: %v", err)
			}
			encoded, err = decoded.ConsensusBytes()
			if err != nil || !bytes.Equal(encoded, consensus) {
				t.Fatalf("sidecar changed the consensus transaction: %v", err)
			}
		})
	}
	for name, payload := range map[string][]byte{
		"unknown version":   append([]byte{types.BlobTxType}, rlp.EncodeList(body, rlp.EncodeUint64(2), empty, empty, empty)...),
		"truncated wrapper": append([]byte{types.BlobTxType}, rlp.EncodeList(body, empty, empty)...),
		"short commitment":  append([]byte{types.BlobTxType}, rlp.EncodeList(body, empty, rlp.EncodeList(rlp.EncodeBytes(make([]byte, 47))), empty)...),
	} {
		t.Run(name, func(t *testing.T) {
			if hash, err := SignedHash(payload); hash != "" || !errors.Is(err, rpc.ErrInvalidRequest) {
				t.Fatalf("malformed blob wrapper accepted: hash %s, error %v", hash, err)
			}
		})
	}
}
