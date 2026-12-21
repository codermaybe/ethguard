package methods

import (
	"encoding/json"
	"errors"
	"testing"

	syncingobject "github.com/codermaybe/ethguard/internal/ethobject/syncing"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func TestSyncingRejectsMalformedOfficialFieldsBeforeSourceSelection(t *testing.T) {
	spec := registeredPlan(t, MethodSyncing)
	for _, raw := range []string{`{"currentBlock":null}`, `{"highestBlock":3}`, `{"startingBlock":"negative"}`, `{"currentBlock":1e1000}`} {
		if _, err := spec.Normalize(json.RawMessage(raw)); !errors.Is(err, rpc.ErrMalformedResponse) {
			t.Fatalf("normalize invalid progress %s: %v", raw, err)
		}
		if _, err := processEngineRawForTest(t.Context(), spec.Engine, rpc.Request{Method: MethodSyncing}, json.RawMessage(raw), nil); !errors.Is(err, rpc.ErrMalformedResponse) {
			t.Fatalf("admit invalid progress %s: %v", raw, err)
		}
	}
	const raw = `{"currentBlock":"0x1","txIndexRemainingBlocks":"0x10"}`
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
