package receipt

import (
	"errors"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/core/types"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/verification/testkit/protocoloracle"
	"github.com/codermaybe/ethguard/rpc"
)

func TestReceiptJSONGateAndDirectPreparationKeepErrorOrder(t *testing.T) {
	base := receiptFixture(t)
	duplicate := append([]byte(`{"status":"0x1",`), base[1:]...)
	foreign := replaceField(t, base, "blockHash", "0x"+strings.Repeat("22", 32))
	raw := append(append(append([]byte{'['}, foreign...), ','), duplicate...)
	raw = append(raw, ']')
	if _, err := EncodeBlock(raw); !errors.Is(err, jsonsafe.ErrDuplicateKey) {
		t.Fatalf("whole-array encode gate = %v", err)
	}
	// Direct preparation now shares the whole-response structural gate with
	// coordinated reads. Unsafe later rows cannot hide behind an earlier
	// business binding failure; valid JSON keeps the per-row binding order.
	if _, err := PrepareBlock(rpc.Request{Params: []any{receiptBlkHash}}, raw); !errors.Is(err, jsonsafe.ErrDuplicateKey) || !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("direct preparation error order = %v", err)
	}
	if _, err := PrepareTransaction(rpc.Request{}, duplicate); !errors.Is(err, jsonsafe.ErrDuplicateKey) || !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("transaction safety must precede request semantics: %v", err)
	}
	header, txs, _ := commitmentFixture(t, false, types.LegacyTxType)
	if _, err := VerifyBlockRows(protocoloracle.Header(t, header), protocoloracle.Transactions(t, txs), raw); !errors.Is(err, jsonsafe.ErrDuplicateKey) {
		t.Fatalf("commitment safety must precede receipt count: %v", err)
	}
	if _, err := VerifyBlockRows(nil, protocoloracle.Transactions(t, txs), raw); err == nil || err.Error() != "receipt commitment: missing or invalid header" {
		t.Fatalf("commitment header must precede safety: %v", err)
	}
}
