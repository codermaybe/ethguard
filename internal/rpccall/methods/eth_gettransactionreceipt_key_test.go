package methods

import (
	"encoding/json"
	"testing"
)

func TestReceiptKeyRequiresCompleteOfficialShape(t *testing.T) {
	raw := sampleReceipt(t)
	key, err := normalizeReceiptObject(raw)
	if err != nil {
		t.Fatal(err)
	}
	enriched := injectField(t, raw, "vendor", `{"nested":[1,2,3]}`)
	got, err := normalizeReceiptObject(enriched)
	if err != nil || got != key {
		t.Fatalf("unknown affected key: %v", err)
	}
	again, err := normalizeReceiptObject(json.RawMessage(key))
	if err != nil || again != key {
		t.Fatalf("canonical key not stable: %v", err)
	}
	for _, raw := range []string{`{}`, `{"status":"0x1"}`, `{"vendorA":1,"vendorB":2}`, `{"status":null,"logs":null}`} {
		if _, err := normalizeReceiptObject(json.RawMessage(raw)); err == nil {
			t.Fatalf("incomplete shape accepted: %s", raw)
		}
	}
}
