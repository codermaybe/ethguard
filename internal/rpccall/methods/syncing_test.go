package methods

import (
	"encoding/json"
	"testing"
)

func TestSyncingRejectsMalformedOfficialFieldsBeforeSourceSelection(t *testing.T) {
	for _, raw := range []string{`{"currentBlock":null}`, `{"highestBlock":3}`, `{"startingBlock":"negative"}`} {
		if _, err := normalizeSyncing(json.RawMessage(raw)); err == nil {
			t.Fatalf("invalid progress entered local selection: %s", raw)
		}
	}
	const raw = `{"currentBlock":"0x1","txIndexRemainingBlocks":"0x10"}`
	if _, err := normalizeSyncing(json.RawMessage(raw)); err != nil {
		t.Fatalf("valid official progress plus source evidence rejected: %v", err)
	}
	got, err := encodeSyncing(json.RawMessage(raw))
	if err != nil || string(got) != `{"currentBlock":"0x1"}` {
		t.Fatalf("official progress = %s, %v", got, err)
	}
}

func TestSyncingOpaqueCountersDoNotEnterOfficialEncoding(t *testing.T) {
	const raw = `{"currentBlock":"0x1","opaque":{"count":1e1000}}`
	got, err := encodeSyncing(json.RawMessage(raw))
	if err != nil || string(got) != `{"currentBlock":"0x1"}` {
		t.Fatalf("opaque numeric evidence changed official progress: %s, %v", got, err)
	}
	if _, err := normalizeSyncing(json.RawMessage(raw)); err == nil {
		t.Fatal("diagnostic key silently discarded an unrepresentable source counter")
	}
}
