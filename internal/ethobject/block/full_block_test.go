package block

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/ethereum/go-ethereum/core/types"
)

func TestFullBlockOwnsCanonicalBytesAndDeliversTheirTransactionView(t *testing.T) {
	raw, req := completeBlock(t)
	canonical, err := Encode(raw)
	if err != nil {
		t.Fatal(err)
	}
	var want struct {
		Transactions types.Transactions `json:"transactions"`
	}
	if err := json.Unmarshal(canonical, &want); err != nil {
		t.Fatal(err)
	}
	full, err := AdmitBlock(t.Context(), req, raw, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range raw {
		raw[i] = 'x'
	}
	if !bytes.Equal(full.Canonical(), canonical) {
		t.Fatal("admission did not retain the canonical encoding")
	}
	copy := full.Canonical()
	copy[0] = 'x'
	if !bytes.Equal(full.Canonical(), canonical) {
		t.Fatal("canonical getter aliases the admitted value")
	}
	for attempt := 0; attempt < 2; attempt++ {
		got, err := full.Transactions()
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want.Transactions) {
			t.Fatal("delivery changed transaction count")
		}
		for i, tx := range got {
			gotBytes, err := tx.MarshalBinary()
			if err != nil {
				t.Fatal(err)
			}
			wantBytes, err := want.Transactions[i].MarshalBinary()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(gotBytes, wantBytes) {
				t.Fatal("delivery changed the canonical transaction payload")
			}
		}
		got[0] = nil
	}
}
