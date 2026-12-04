package sourcecapture

import (
	"bytes"
	"errors"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"github.com/codermaybe/ethguard/rpc"
)

func TestControlledWorksetFourthGenerationIncludesDeliveryArray(t *testing.T) {
	cfg := Config{BudgetBytes: 4096}
	native, err := ControlledWorksetBytes(cfg)
	if err != nil {
		t.Fatal(err)
	}
	three, err := ControlledWorksetBytesForGenerations(cfg, 3)
	if err != nil || three != native {
		t.Fatal("native formula changed")
	}
	four, err := ControlledWorksetBytesForGenerations(cfg, 4)
	wantExtra := 2 * (uint64(cfg.BudgetBytes) + maxRecords*uint64(max(unsafe.Sizeof(rpc.CapturedResponse{}), unsafe.Sizeof(rpc.CapturedField{}))))
	if err != nil || four-three != wantExtra {
		t.Fatalf("fourth array/raw omitted: %d want %d (%v)", four-three, wantExtra, err)
	}
	for _, generations := range []uint8{0, 1, 2, 5, 255} {
		if _, err := ControlledWorksetBytesForGenerations(cfg, generations); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("unbounded generation declaration")
		}
	}
	c := NewControlledCollector(cfg, true)
	c.Record("response", "m", rpc.SourceRef{ID: "node"}, []byte(`{"value":"before"}`), "")
	direct := c.Snapshot()
	capture, audit := direct.Clone(), direct.Clone()
	audit.Raw[0].Value[0] = '!'
	audit.Fields[0].Value[0] = '?'
	if direct.Raw[0].Value[0] != '{' || capture.Raw[0].Value[0] != '{' || c.Snapshot().Raw[0].Value[0] != '{' || capture.Fields[0].Value[0] != '"' {
		t.Fatal("audit aliases another evidence generation")
	}
}

func TestControlledWorksetBoundsMaximumConfiguration(t *testing.T) {
	maximum := maxRecords * (maxItemBytes + 6*maxMetadataBytes)
	capped, err := ControlledWorksetBytes(Config{BudgetBytes: maximum})
	if err != nil {
		t.Fatal(err)
	}
	large, err := ControlledWorksetBytes(Config{BudgetBytes: math.MaxInt})
	if err != nil || large != capped || capped <= 3*uint64(maximum) {
		t.Fatalf("unbounded or incomplete maximum workset: cap=%d max=%d err=%v", capped, large, err)
	}
	tiny, err := ControlledWorksetBytes(Config{BudgetBytes: 1})
	if err != nil || tiny == 0 || tiny >= capped {
		t.Fatalf("tiny workset: %d %v", tiny, err)
	}
	for _, budget := range []int{0, -1, math.MinInt} {
		if _, err := ControlledWorksetBytes(Config{BudgetBytes: budget}); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("invalid budget %d: %v", budget, err)
		}
	}
}

func TestControlledCollectorPreservesMaterialAndFixedCapacity(t *testing.T) {
	for _, budget := range []int{1, 1024, maxItemBytes + 100, math.MaxInt} {
		t.Run(strconv.Itoa(budget), func(t *testing.T) {
			cfg := Config{BudgetBytes: budget}
			ordinary, controlled := NewCollector(cfg), NewControlledCollector(cfg, true)
			if controlled.evidence.Raw != nil || controlled.evidence.Fields != nil {
				t.Fatal("constructor allocated record backing before D")
			}
			long := strings.Repeat("界", maxMetadataBytes)
			for _, collector := range []*Capture{ordinary, controlled} {
				collector.Record("response", "m", rpc.SourceRef{ID: "a"}, []byte(`{"escaped\u006bey":{"nested":[1,2]},"other":true}`), "")
				collector.Record("response", "m", rpc.SourceRef{Name: long}, nil, long)
				collector.Record("response", "m", rpc.SourceRef{ID: "a"}, bytes.Repeat([]byte{'x'}, 2*maxItemBytes), "")
				for range maxRecords + 1 {
					collector.Record("response", "m", rpc.SourceRef{ID: "a"}, []byte(`1`), "")
				}
			}
			if got, want := controlled.Snapshot(), ordinary.Snapshot(); !reflect.DeepEqual(got, want) {
				t.Fatal("controlled retention changed material")
			}
			if controlled.evidence.Bytes > budget || len(controlled.evidence.Raw)+len(controlled.evidence.Fields) > maxRecords {
				t.Fatal("retention exceeded configured limits")
			}
			if len(controlled.evidence.Raw) > 0 && (cap(controlled.evidence.Raw) != maxRecords || cap(controlled.evidence.Fields) != maxRecords) {
				t.Fatalf("record backing grew: %d/%d", cap(controlled.evidence.Raw), cap(controlled.evidence.Fields))
			}
		})
	}
}

func TestControlledCollectorZeroRetentionOnlyCountsDrops(t *testing.T) {
	c := NewControlledCollector(Config{BudgetBytes: math.MaxInt}, false)
	large := bytes.Repeat([]byte{'x'}, 2*maxItemBytes)
	allocs := testing.AllocsPerRun(20, func() {
		c.Record("", "", rpc.SourceRef{}, nil, "")
		c.Record("response", "m", rpc.SourceRef{ID: "a"}, large, "")
		c.Drop()
	})
	if allocs != 0 || c.evidence.Bytes != 0 || c.evidence.Limit != math.MaxInt || c.evidence.Dropped == 0 || !c.evidence.Truncated || c.evidence.Raw != nil || c.evidence.Fields != nil {
		t.Fatalf("zero retention allocated or retained: allocs=%g evidence=%+v", allocs, c.evidence)
	}
	before := c.evidence.Dropped
	c.Record("", "", rpc.SourceRef{}, nil, "")
	if c.evidence.Dropped != before+1 {
		t.Fatal("one empty entry did not produce exactly one drop")
	}
	var absent *Capture
	absent.Drop()
}

func TestControlledCollectorThreeGenerationsRemainIndependent(t *testing.T) {
	raw := []byte(`{"value":"before"}`)
	c := NewControlledCollector(Config{BudgetBytes: 1024}, true)
	c.Record("response", "m", rpc.SourceRef{ID: "a"}, raw, "")
	direct := c.Snapshot()
	captured := direct.Clone()
	raw[0] = '!'
	direct.Raw[0].Value[0] = '?'
	direct.Fields[0].Value[0] = '!'
	direct.Raw[0].Stage = "changed"
	if string(captured.Raw[0].Value) != `{"value":"before"}` || string(captured.Fields[0].Value) != `"before"` || captured.Raw[0].Stage != "response" {
		t.Fatal("capture aliases the direct delivery")
	}
	captured.Raw[0].Value[0] = '!'
	captured.Fields[0].Value[0] = '?'
	snapshot := c.Snapshot()
	if string(snapshot.Raw[0].Value) != `{"value":"before"}` || string(snapshot.Fields[0].Value) != `"before"` {
		t.Fatal("delivery aliases collector storage")
	}
}
