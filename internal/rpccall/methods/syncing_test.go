package methods

import (
	"encoding/json"
	"testing"

	syncingobject "github.com/codermaybe/ethguard/internal/ethobject/syncing"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func TestSyncingRejectsMalformedOfficialFieldsBeforeSourceSelection(t *testing.T) {
	for _, raw := range []string{`{"currentBlock":null}`, `{"highestBlock":3}`, `{"startingBlock":"negative"}`} {
		if _, err := normalizeSyncing(json.RawMessage(raw)); err == nil {
			t.Fatalf("invalid progress entered local selection: %s", raw)
		}
	}
	const raw = `{"currentBlock":"0x1","txIndexRemainingBlocks":"0x10"}`
	spec := registeredPlan(t, MethodSyncing)
	if key, err := spec.Normalize(json.RawMessage(raw)); err != nil || key != raw {
		t.Fatalf("source comparison key = %q, %v", key, err)
	}
	result, err := processEngineRawForTest(t.Context(), spec.Engine, rpc.Request{Method: MethodSyncing}, json.RawMessage(raw), nil)
	got := result.Value()
	if err != nil || string(got) != `{"currentBlock":"0x1"}` {
		t.Fatalf("official progress = %s, %v", got, err)
	}
}

func TestSyncingOpaqueCountersDoNotEnterOfficialEncoding(t *testing.T) {
	const raw = `{"currentBlock":"0x1","opaque":{"count":1e1000}}`
	view, err := jsonsafe.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	got, err := syncingobject.CanonicalChecked(view)
	if err != nil || string(got) != `{"currentBlock":"0x1"}` {
		t.Fatalf("opaque numeric evidence changed official progress: %s, %v", got, err)
	}
	if _, err := normalizeSyncing(json.RawMessage(raw)); err == nil {
		t.Fatal("diagnostic key silently discarded an unrepresentable source counter")
	}
}
