package fromrpc

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/rpcschema/conformance"
	"github.com/codermaybe/ethguard/internal/rpcschema/spec"
)

func TestTransactionOwnershipFromOfficialFixtures(t *testing.T) {
	for _, tc := range []struct {
		file string
		kind uint8
	}{
		{"get-legacy-tx.io", protocol.LegacyTxType},
		{"get-legacy-create.io", protocol.LegacyTxType},
		{"get-legacy-input.io", protocol.LegacyTxType},
		{"get-access-list.io", protocol.AccessListTxType},
		{"get-dynamic-fee.io", protocol.DynamicFeeTxType},
		{"get-blob-tx.io", protocol.BlobTxType},
		{"get-setcode-tx.io", protocol.SetCodeTxType},
	} {
		t.Run(tc.file, func(t *testing.T) {
			vectors, err := conformance.ParseVector(spec.VectorsFS(), "vectors/eth_getTransactionByHash/"+tc.file)
			if err != nil {
				t.Fatal(err)
			}
			for _, vector := range vectors {
				input, err := ethapi.NewTransaction(vector.Result)
				if err != nil {
					t.Fatal(err)
				}
				var declared struct{ Hash ethapi.Hash }
				if err := json.Unmarshal(vector.Result, &declared); err != nil {
					t.Fatal(err)
				}
				tx, err := Transaction(input)
				if err != nil {
					t.Fatal(err)
				}
				want, err := tx.ConsensusBytes()
				if err != nil {
					t.Fatal(err)
				}
				if tx.Type() != tc.kind || (tc.kind != protocol.LegacyTxType && want[0] != tc.kind) {
					t.Fatalf("wrong transaction type: %d, encoding %x", tx.Type(), want)
				}
				hash, signing := tx.Hash(), tx.SigningHash()
				if hash != protocol.HexToHash(string(declared.Hash)) {
					t.Fatalf("official transaction hash changed: %s, want %s", hash, declared.Hash)
				}
				mutateTransactionInput(input)
				assertTransactionUnchanged(t, tx, want, hash, signing)

				consensus, err := tx.ConsensusBytes()
				if err != nil {
					t.Fatal(err)
				}
				binary, err := tx.MarshalBinary()
				if err != nil {
					t.Fatal(err)
				}
				consensus[0] ^= 0xff
				if !bytes.Equal(binary, want) {
					t.Fatal("ConsensusBytes and MarshalBinary share mutable backing")
				}
				binary[0] ^= 0xff
				assertTransactionUnchanged(t, tx, want, hash, signing)
			}
		})
	}
}

func assertTransactionUnchanged(t *testing.T, tx *protocol.Transaction, want []byte, hash, signing protocol.Hash) {
	t.Helper()
	consensus, err := tx.ConsensusBytes()
	if err != nil || !bytes.Equal(consensus, want) {
		t.Fatalf("mutation changed consensus encoding: %x %v", consensus, err)
	}
	binary, err := tx.MarshalBinary()
	if err != nil || !bytes.Equal(binary, want) {
		t.Fatalf("mutation changed binary encoding: %x %v", binary, err)
	}
	if tx.Hash() != hash || tx.SigningHash() != signing {
		t.Fatal("mutation changed transaction identity")
	}
}

func mutateTransactionInput(v ethapi.Transaction) {
	mutateAccess := func(values []ethapi.AccessListItem) {
		for i := range values {
			values[i].Address = "0x1111111111111111111111111111111111111111"
			for j := range values[i].StorageKeys {
				values[i].StorageKeys[j] = "0xffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
			}
			values[i].StorageKeys = nil
		}
	}
	mutateTo := func(value **ethapi.Address) {
		if value != nil && *value != nil {
			**value = "0x1111111111111111111111111111111111111111"
			*value = nil
		}
	}
	mutateParity := func(value *ethapi.HexByte) {
		if value != nil {
			*value = "0xff"
		}
	}
	switch {
	case v.SignedLegacyTransaction != nil:
		p := v.SignedLegacyTransaction
		mutateTo(p.To)
		if p.ChainId != nil {
			*p.ChainId = "0xff"
		}
		p.Input, p.Value, p.V, p.R, p.S = "0xff", "0xff", "0xff", "0xff", "0xff"
	case v.Signed2930Transaction != nil:
		p := v.Signed2930Transaction
		mutateTo(p.To)
		mutateAccess(p.AccessList)
		mutateParity(p.V)
		p.Input, p.Value, p.ChainId, p.R, p.S = "0xff", "0xff", "0xff", "0xff", "0xff"
	case v.Signed1559Transaction != nil:
		p := v.Signed1559Transaction
		mutateTo(p.To)
		mutateAccess(p.AccessList)
		mutateParity(p.V)
		p.Input, p.Value, p.ChainId, p.R, p.S = "0xff", "0xff", "0xff", "0xff", "0xff"
	case v.Signed4844Transaction != nil:
		p := v.Signed4844Transaction
		mutateAccess(p.AccessList)
		mutateParity(p.V)
		for i := range p.BlobVersionedHashes {
			p.BlobVersionedHashes[i] = "0xffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
		}
		p.Input, p.Value, p.ChainId, p.R, p.S = "0xff", "0xff", "0xff", "0xff", "0xff"
		p.To = "0x1111111111111111111111111111111111111111"
	case v.Signed7702Transaction != nil:
		p := v.Signed7702Transaction
		mutateAccess(p.AccessList)
		mutateParity(p.V)
		for i := range p.AuthorizationList {
			p.AuthorizationList[i] = ethapi.AuthorizationTuple{}
		}
		p.Input, p.Value, p.ChainId, p.R, p.S = "0xff", "0xff", "0xff", "0xff", "0xff"
		p.To = "0x1111111111111111111111111111111111111111"
	}
}
