package ethguard_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/values"
	transactionobject "github.com/codermaybe/ethguard/internal/ethobject/transaction"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func rawDecoderLegacyFields(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	key, err := crypto.HexToECDSA(strings.Repeat("11", 32))
	if err != nil {
		t.Fatal(err)
	}
	to := common.HexToAddress("0x1234")
	tx, err := types.SignTx(types.NewTx(&types.LegacyTx{
		To: &to, Gas: 21000, GasPrice: big.NewInt(2), Value: big.NewInt(1),
	}), types.NewEIP155Signer(big.NewInt(1)), key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(tx)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	fields["chainId"] = json.RawMessage(`"0x1"`)
	fields["from"] = json.RawMessage(`"` + crypto.PubkeyToAddress(key.PublicKey).Hex() + `"`)
	fields["blockHash"] = json.RawMessage(`"0x` + strings.Repeat("11", 32) + `"`)
	fields["blockNumber"] = json.RawMessage(`"0x10"`)
	fields["blockTimestamp"] = json.RawMessage(`"0x5"`)
	fields["transactionIndex"] = json.RawMessage(`"0x3"`)
	return fields
}

func marshalRawDecoderFields(t *testing.T, fields map[string]json.RawMessage) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestPublicRawTransactionChecksLegacyChainDeclaration(t *testing.T) {
	fields := rawDecoderLegacyFields(t)
	if tx, pending, err := ethguard.DecodeTransaction(marshalRawDecoderFields(t, fields)); err != nil || pending || tx == nil {
		t.Fatalf("signed protected legacy rejected: %v, pending=%v", err, pending)
	}
	fields["chainId"] = json.RawMessage(`"0x2"`)
	raw := marshalRawDecoderFields(t, fields)
	if tx, _, err := ethguard.DecodeTransaction(raw); tx != nil || !errors.Is(err, ethguard.ErrMalformedResponse) || errors.Is(err, ethguard.ErrUnsupportedTypedObject) {
		t.Fatalf("forged legacy chain declaration accepted or misclassified: %v", err)
	}
	blockHash := ethapi.Hash("0x" + strings.Repeat("11", 32))
	if tx, err := transactionobject.DecodeInBlockValue(raw, blockHash, 3); tx != nil || !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("in-block bypassed legacy chain consistency: %v", err)
	}
}

func TestPublicRawBlockChecksProtectedLegacyChainDeclaration(t *testing.T) {
	head := entryHeader(1)
	// The raw block entry checks payload consistency, not the complete trie.
	head.TxHash = common.HexToHash("0x" + strings.Repeat("44", 32))
	fields := rawDecoderLegacyFields(t)
	fields["blockHash"] = json.RawMessage(`"` + types.NewBlockWithHeader(head).Hash().Hex() + `"`)
	fields["blockNumber"] = json.RawMessage(`"0x1"`)
	fields["transactionIndex"] = json.RawMessage(`"0x0"`)
	for _, chain := range []string{"0x1", "0x2"} {
		t.Run(chain, func(t *testing.T) {
			fields["chainId"] = json.RawMessage(`"` + chain + `"`)
			payload := marshalRawDecoderFields(t, fields)
			raw := entryBlockFixture(t, head, nil, "["+string(payload)+"]")
			block, err := ethguard.DecodeBlock(raw)
			if chain == "0x1" {
				if err != nil || block == nil || block.Transactions.FullTransactions == nil {
					t.Fatalf("valid protected legacy block transaction rejected: %v", err)
				}
			} else if block != nil || !errors.Is(err, ethguard.ErrMalformedResponse) {
				t.Fatalf("forged embedded legacy chain declaration accepted: %v", err)
			}
		})
	}
}

func TestPublicRawTransactionChecksCompleteInclusionContext(t *testing.T) {
	keys := []string{"blockHash", "blockNumber", "blockTimestamp", "transactionIndex"}
	for mask := range 1 << len(keys) {
		t.Run(fmt.Sprintf("nonnull-%04b", mask), func(t *testing.T) {
			fields := rawDecoderLegacyFields(t)
			for i, key := range keys {
				if mask&(1<<i) == 0 {
					fields[key] = json.RawMessage("null")
				}
			}
			raw := marshalRawDecoderFields(t, fields)
			tx, pending, err := ethguard.DecodeTransaction(raw)
			if mask == 0 || mask == 15 {
				if err != nil || tx == nil || pending != (mask == 0) {
					t.Fatalf("complete context rejected: pending=%v, err=%v", pending, err)
				}
			} else if tx != nil || !errors.Is(err, ethguard.ErrMalformedResponse) {
				t.Fatalf("mixed pending/mined context accepted: pending=%v, err=%v", pending, err)
			}
			blockHash := ethapi.Hash("0x" + strings.Repeat("11", 32))
			inBlock, err := transactionobject.DecodeInBlockValue(raw, blockHash, 3)
			if mask == 15 {
				if err != nil || !reflect.DeepEqual(inBlock, tx) {
					t.Fatalf("matching mined binding failed: %+v, %v", inBlock, err)
				}
			} else if inBlock != nil || !errors.Is(err, rpc.ErrMalformedResponse) {
				t.Fatalf("in-block admitted pending or mixed context: %+v, %v", inBlock, err)
			}
		})
	}
	for _, pending := range []bool{false, true} {
		t.Run(fmt.Sprintf("missing-timestamp-pending-%v", pending), func(t *testing.T) {
			fields := rawDecoderLegacyFields(t)
			if pending {
				for _, key := range keys {
					fields[key] = json.RawMessage("null")
				}
			}
			delete(fields, "blockTimestamp")
			if tx, _, err := ethguard.DecodeTransaction(marshalRawDecoderFields(t, fields)); tx != nil || !errors.Is(err, ethguard.ErrMalformedResponse) {
				t.Fatalf("missing required timestamp accepted: %v", err)
			}
		})
	}
}

func TestRawTransactionInBlockBindsWithoutRecoveringSender(t *testing.T) {
	for _, raw := range []json.RawMessage{[]byte("null"), []byte(" \tnull\n")} {
		if tx, err := transactionobject.DecodeInBlockValue(raw, "", 0); tx != nil || !errors.Is(err, rpc.ErrNotFound) {
			t.Fatalf("null must remain absence before request binding: %+v, %v", tx, err)
		}
	}
	fields := rawDecoderLegacyFields(t)
	fields["from"] = json.RawMessage(`"0x` + strings.Repeat("22", 20) + `"`)
	raw := marshalRawDecoderFields(t, fields)
	blockHash := ethapi.Hash("0x" + strings.Repeat("11", 32))
	decoded, err := transactionobject.DecodeInBlockValue(raw, blockHash, 3)
	if err != nil || decoded == nil {
		t.Fatalf("matching mined binding failed: %+v, %v", decoded, err)
	}
	pending, from := transactionobject.QueryContext(decoded)
	if pending || from != ethapi.Address("0x"+strings.Repeat("22", 20)) {
		t.Fatalf("declared sender unexpectedly recovered: %s, pending=%v", from, pending)
	}
	for _, binding := range []struct {
		hash  ethapi.Hash
		index uint64
	}{
		{ethapi.Hash("0x" + strings.Repeat("33", 32)), 3},
		{blockHash, 2},
	} {
		if got, err := transactionobject.DecodeInBlockValue(raw, binding.hash, binding.index); got != nil || !errors.Is(err, rpc.ErrMalformedResponse) {
			t.Fatalf("foreign block/index accepted: %+v, %v", got, err)
		}
	}
}

func TestPublicRawTransactionRequiresExactUniqueOfficialKeys(t *testing.T) {
	for _, key := range []string{"hash", "from", "blockHash", "blockNumber", "blockTimestamp", "transactionIndex"} {
		t.Run(key, func(t *testing.T) {
			fields := rawDecoderLegacyFields(t)
			fields[strings.ToUpper(key)] = fields[key]
			delete(fields, key)
			if tx, _, err := ethguard.DecodeTransaction(marshalRawDecoderFields(t, fields)); tx != nil || !errors.Is(err, ethguard.ErrMalformedResponse) {
				t.Fatalf("case alias supplied missing %s: %v", key, err)
			}
		})
	}
	fields := rawDecoderLegacyFields(t)
	raw := marshalRawDecoderFields(t, fields)
	raw = append(raw[:len(raw)-1], []byte(`,"ha\u0073h":`)...)
	raw = append(raw, fields["hash"]...)
	raw = append(raw, '}')
	if tx, _, err := ethguard.DecodeTransaction(raw); tx != nil || !errors.Is(err, ethguard.ErrMalformedResponse) || !errors.Is(err, jsonsafe.ErrDuplicateKey) {
		t.Fatalf("decoded duplicate official key accepted: %v", err)
	}
}

func TestAdmittedTransactionMatchesOwnerAdmittedCanonicalValue(t *testing.T) {
	for _, pending := range []bool{false, true} {
		t.Run(fmt.Sprintf("pending-%v", pending), func(t *testing.T) {
			fields := rawDecoderLegacyFields(t)
			if pending {
				for _, key := range []string{"blockHash", "blockNumber", "blockTimestamp", "transactionIndex"} {
					fields[key] = json.RawMessage("null")
				}
			}
			raw := marshalRawDecoderFields(t, fields)
			candidate, err := transactionobject.Prepare(raw)
			if err != nil {
				t.Fatal(err)
			}
			var hash string
			if err := json.Unmarshal(fields["hash"], &hash); err != nil {
				t.Fatal(err)
			}
			if err := candidate.AdmitByHash(rpc.Request{Params: []any{hash}}); err != nil {
				t.Fatal(err)
			}
			canonical := candidate.Canonical()
			want, wantPending, err := ethguard.DecodeTransaction(canonical)
			if err != nil {
				t.Fatal(err)
			}
			got, err := values.DecodeTransactionAdmitted(canonical)
			if err != nil {
				t.Fatal(err)
			}
			gotPending, _ := transactionobject.QueryContext(got)
			if !reflect.DeepEqual(got, want) || gotPending != wantPending || gotPending != pending {
				t.Fatalf("admitted projection changed transaction: %+v, %v, %v", got, gotPending, err)
			}
			if !pending {
				blockHash := ethapi.Hash("0x" + strings.Repeat("11", 32))
				if _, err := candidate.AdmitInBlock(rpc.Request{Params: []any{string(blockHash), uint64(3)}}); err != nil {
					t.Fatal(err)
				}
				want, err := transactionobject.DecodeInBlockValue(canonical, blockHash, 3)
				if err != nil {
					t.Fatal(err)
				}
				got, err := values.DecodeTransactionAdmitted(candidate.Canonical())
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("admitted in-block projection changed context: %+v, %v", got, err)
				}
			}
		})
	}
}

func TestPublicRawDecodersRejectOversizedPaddedNull(t *testing.T) {
	raw := bytes.Repeat([]byte{' '}, int(jsonsafe.MaxBodyBytes)+1)
	copy(raw[len(raw)-4:], "null")
	decoders := []func(json.RawMessage) error{
		func(raw json.RawMessage) error { _, err := ethguard.DecodeBlock(raw); return err },
		func(raw json.RawMessage) error { _, err := ethguard.DecodeBlockHeaderOnly(raw); return err },
		func(raw json.RawMessage) error { _, err := ethguard.DecodeReceipt(raw); return err },
		func(raw json.RawMessage) error { _, err := ethguard.DecodeReceipts(raw); return err },
		func(raw json.RawMessage) error { _, _, err := ethguard.DecodeTransaction(raw); return err },
		func(raw json.RawMessage) error {
			_, err := transactionobject.DecodeInBlockValue(raw, "", 0)
			return err
		},
	}
	for i, decode := range decoders {
		if err := decode(raw); !errors.Is(err, ethguard.ErrMalformedResponse) || !errors.Is(err, jsonsafe.ErrTooLarge) || errors.Is(err, ethguard.ErrNotFound) {
			t.Fatalf("decoder %d bypassed raw safety for null: %v", i, err)
		}
	}
}
