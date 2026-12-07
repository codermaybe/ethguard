package transaction

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/trie"
)

func TestQueryFromBlockPreservesEveryDeclaredField(t *testing.T) {
	kinds := []string{"0x0", "0x1", "0x2", "0x3", "0x4"}
	if branches := reflect.TypeFor[ethapi.BlockTransaction]().NumField(); branches != len(kinds) {
		t.Fatalf("block transaction has %d branches; extend the %d conversion fixtures", branches, len(kinds))
	}
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			fields := officialTransactionFields(t, kind)
			if kind == "0x0" {
				// The unprotected legacy vector omits optional chainId. Its
				// chain ID is zero; include it to exercise that copy too.
				fields["chainId"] = json.RawMessage(`"0x0"`)
			}
			raw := marshalRepresentation(t, fields)
			block, err := ethapi.NewBlockTransaction(raw)
			if err != nil {
				t.Fatalf("block fixture: %v", err)
			}
			want, err := block.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			var encoded map[string]json.RawMessage
			if err := json.Unmarshal(want, &encoded); err != nil {
				t.Fatal(err)
			}
			// A new optional generated field must require an explicit fixture
			// update. Otherwise two empty values could hide a missing copy.
			branches := reflect.ValueOf(block)
			for i := range branches.NumField() {
				branch := branches.Field(i)
				if branch.IsNil() {
					continue
				}
				shape := branch.Elem().Type()
				for j := range shape.NumField() {
					name := strings.SplitN(shape.Field(j).Tag.Get("json"), ",", 2)[0]
					if _, present := encoded[name]; !present {
						t.Fatalf("fixture does not exercise declared field %s.%s", shape.Name(), name)
					}
				}
			}
			query, err := queryFromBlock(block)
			if err != nil {
				t.Fatal(err)
			}
			got, err := query.MarshalJSON()
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("conversion changed official fields:\nblock %s\nquery %s\nerror %v", want, got, err)
			}
			if _, err := ethapi.NewTransaction(got); err != nil {
				t.Fatalf("converted fixture fails the independent query constructor: %v", err)
			}
		})
	}
}

func TestAdmitBlockConsensusBytesMatchOfficialPayloads(t *testing.T) {
	kinds := []string{"0x0", "0x1", "0x2", "0x3", "0x4"}
	fields := make([]map[string]json.RawMessage, len(kinds))
	oracle := make(types.Transactions, len(kinds))
	for i, kind := range kinds {
		fields[i] = officialTransactionFields(t, kind)
		oracle[i] = new(types.Transaction)
		if err := oracle[i].UnmarshalJSON(marshalRepresentation(t, fields[i])); err != nil {
			t.Fatal(err)
		}
	}
	wantRoot := types.DeriveSha(oracle, trie.NewStackTrie(nil))
	head := &protocol.Header{Number: big.NewInt(8), Time: 12, TxHash: protocol.HexToHash(wantRoot.Hex())}
	encodings := make([][]byte, len(kinds))
	for i, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			fields[i]["blockHash"] = marshalRepresentation(t, head.Hash().Hex())
			fields[i]["blockNumber"] = json.RawMessage(`"0x8"`)
			fields[i]["blockTimestamp"] = json.RawMessage(`"0xc"`)
			fields[i]["transactionIndex"] = marshalRepresentation(t, fmt.Sprintf("0x%x", i))
			row, err := ethapi.NewBlockTransaction(marshalRepresentation(t, fields[i]))
			if err != nil {
				t.Fatal(err)
			}
			before, err := row.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			query, err := queryFromBlock(row)
			if err != nil {
				t.Fatal(err)
			}
			checked, err := validateValue(&query)
			if err != nil {
				t.Fatal(err)
			}
			want, err := oracle[i].MarshalBinary()
			if err != nil {
				t.Fatal(err)
			}
			got, err := AdmitBlockConsensusBytes(row, head, i)
			if err != nil || !bytes.Equal(got, want) || !bytes.Equal(checked.consensus, want) {
				t.Fatalf("signed encoding changed: got %x, checked %x, want %x, error %v", got, checked.consensus, want, err)
			}
			declared := protocol.HexToHash(string(contextOf(&query).hash))
			if protocol.Keccak(got) != declared || declared.Hex() != oracle[i].Hash().Hex() {
				t.Fatal("consensus bytes do not produce the fixture's declared signed hash")
			}
			if checked.payload.SigningHash() == declared {
				t.Fatal("signing hash was substituted for signed transaction identity")
			}
			encodings[i] = bytes.Clone(got)
			got[0] ^= 0xff
			checked.consensus[0] ^= 0xff
			payloadBytes, err := checked.payload.ConsensusBytes()
			if err != nil || !bytes.Equal(payloadBytes, want) {
				t.Fatalf("returned encoding aliases the checked protocol payload: %v", err)
			}
			again, err := AdmitBlockConsensusBytes(row, head, i)
			if err != nil || !bytes.Equal(again, want) {
				t.Fatalf("returned encoding affected a later admission: %v", err)
			}
			after, err := row.MarshalJSON()
			if err != nil || !bytes.Equal(after, before) {
				t.Fatalf("returned encoding affected the official input: %v", err)
			}
			payload, err := PayloadFromValue(query)
			if err != nil || payload.Hash() != declared {
				t.Fatalf("public payload projection changed: %v", err)
			}
		})
	}
	if got := protocol.OrderedRoot(encodings); got != head.TxHash {
		t.Fatalf("mixed-type consensus root %s, want fixture root %s", got, head.TxHash)
	}
}

func TestAdmitBlockConsensusBytesPreservesValidationOrder(t *testing.T) {
	// Reuse the legacy fixture with a protected v. Sender recovery is outside
	// admission; its nonzero r/s remain unchanged, while v commits to chain 1.
	fields := officialTransactionFields(t, "0x0")
	fields["v"] = json.RawMessage(`"0x25"`)
	fields["chainId"] = json.RawMessage(`"0x1"`)
	var oracle types.Transaction
	if err := oracle.UnmarshalJSON(marshalRepresentation(t, fields)); err != nil {
		t.Fatal(err)
	}
	fields["hash"] = marshalRepresentation(t, oracle.Hash().Hex())
	head := &protocol.Header{Number: big.NewInt(8), Time: 12}
	fields["blockHash"] = marshalRepresentation(t, head.Hash().Hex())
	fields["blockNumber"] = json.RawMessage(`"0x8"`)
	fields["blockTimestamp"] = json.RawMessage(`"0xc"`)
	fields["transactionIndex"] = json.RawMessage(`"0x0"`)
	baseline := marshalRepresentation(t, fields)
	row, err := ethapi.NewBlockTransaction(baseline)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AdmitBlockConsensusBytes(row, head, 0); err != nil {
		t.Fatalf("protected legacy fixture: %v", err)
	}
	unsigned := make(map[string]json.RawMessage)
	if err := json.Unmarshal(baseline, &unsigned); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"v", "r", "s"} {
		unsigned[field] = json.RawMessage(`"0x0"`)
	}
	unsignedRow, err := ethapi.NewBlockTransaction(marshalRepresentation(t, unsigned))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := AdmitBlockConsensusBytes(unsignedRow, head, 0); got != nil || !errors.Is(err, rpc.ErrMalformedResponse) || !strings.Contains(err.Error(), "transaction without signature") {
		t.Fatalf("unsigned transaction produced encoding %x or changed its signature failure: %v", got, err)
	}
	faults := []struct {
		field, value, diagnostic string
		malformed                bool
	}{
		{"r", `"0x0"`, "invalid signature values", true},
		{"hash", `"0x` + strings.Repeat("11", 32) + `"`, "wire hash", true},
		{"chainId", `"0x2"`, "chainId does not match signed payload", false},
		{"blockHash", `"0x` + strings.Repeat("22", 32) + `"`, "blockHash does not match containing block", false},
		{"blockNumber", `"0x9"`, "blockNumber does not match containing block", false},
		{"blockTimestamp", `"0xd"`, "blockTimestamp does not match containing block", false},
		{"transactionIndex", `"0x1"`, "transactionIndex does not match containing block", false},
	}
	for i, fault := range faults {
		for _, combined := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/combined=%t", fault.field, combined), func(t *testing.T) {
				var changed map[string]json.RawMessage
				if err := json.Unmarshal(baseline, &changed); err != nil {
					t.Fatal(err)
				}
				changed[fault.field] = json.RawMessage(fault.value)
				if combined {
					for _, later := range faults[i+1:] {
						changed[later.field] = json.RawMessage(later.value)
					}
				}
				row, err := ethapi.NewBlockTransaction(marshalRepresentation(t, changed))
				if err != nil {
					t.Fatal(err)
				}
				got, err := AdmitBlockConsensusBytes(row, head, 0)
				if got != nil || err == nil || !strings.Contains(err.Error(), fault.diagnostic) {
					t.Fatalf("encoding %x, error %v; want first failure %q", got, err, fault.diagnostic)
				}
				if errors.Is(err, rpc.ErrMalformedResponse) != fault.malformed || errors.Is(err, rpc.ErrInvalidRequest) {
					t.Fatalf("error classification changed: %v", err)
				}
			})
		}
	}
}
