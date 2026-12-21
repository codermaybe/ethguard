package read

import (
	"context"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

// The prepared-request record and the business fan-out must carry the same
// parameter bytes: the snapshot on the decision equals what the node
// actually received on the wire, rewrite included.
func TestPreparedRequestMatchesTheSentWireFact(t *testing.T) {
	nodes, p := probeNodes(t, "0x64", 2)
	stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: "0xabc", Height: 16, Status: rpc.Corroborated}}
	agg, plan := probeAggregator(t, p, stage)
	decision, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: probeMethod, Params: []any{"0x1", "latest"}}, plan, false, receiveLimitsForTests())
	if err != nil {
		t.Fatalf("planned read failed: %v", err)
	}
	if decision.Prepared == nil || decision.Prepared.Params == nil {
		t.Fatalf("prepared request was not recorded: %+v", decision.Prepared)
	}
	var wire []string
	for _, call := range nodes[0].Calls() {
		if call.Method != probeMethod {
			continue
		}
		for _, raw := range call.Params {
			wire = append(wire, string(raw))
		}
		break
	}
	if len(wire) == 0 {
		t.Fatal("the probe read never reached a node")
	}
	sent := "[" + strings.Join(wire, ",") + "]"
	if sent != string(decision.Prepared.Params) {
		t.Fatalf("wire params = %s, prepared record = %s: the two facts diverged", sent, decision.Prepared.Params)
	}
	// The rewrite is in both: the moving tag became the established hash.
	if !strings.Contains(sent, "0xabc") || strings.Contains(sent, "latest") {
		t.Fatalf("wire params %s did not carry the rewrite", sent)
	}
}

// A parameter whose marshaler would produce different bytes per call must
// appear identically in the record and on the wire.
func TestPreparedRequestFreezesCustomMarshalers(t *testing.T) {
	nodes, p := probeNodes(t, "0x64", 2)
	stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: "0xabc", Height: 16, Status: rpc.Corroborated}}
	wobbly := &wobblyMarshaler{}
	agg, plan := probeAggregator(t, p, stage)
	decision, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: probeMethod, Params: []any{"0x1", wobbly}}, plan, false, receiveLimitsForTests())
	if err != nil {
		t.Fatalf("planned read failed: %v", err)
	}
	if wobbly.calls != 1 {
		t.Fatalf("marshaler ran %d times, want exactly one", wobbly.calls)
	}
	assertOwnedWire(t, decision, nodes)
	recorded := preparedParams(t, decision.Prepared)
	if len(stage.rounds) != 0 || len(recorded) != 2 || recorded[1] != "0x"+strings.Repeat("a", 64) {
		t.Fatalf("explicit hash changed: params=%#v rounds=%+v", recorded, stage.rounds)
	}
}

// The first and second serializations name different valid block hashes.
type wobblyMarshaler struct{ calls int }

func (w *wobblyMarshaler) MarshalJSON() ([]byte, error) {
	w.calls++
	return []byte(`"0x` + strings.Repeat(string(rune('a'+w.calls-1)), 64) + `"`), nil
}
