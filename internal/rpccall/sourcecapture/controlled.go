package sourcecapture

import (
	"fmt"
	"math"
	"unsafe"

	"github.com/codermaybe/ethguard/rpc"
)

// ControlledWorksetBytes declares the optional evidence work of one root.
// U bounds retained body/metadata bytes under the existing retention rules.
// Three U cover collector, Snapshot and capture delivery simultaneously;
// immutable strings are conservatively counted in all three generations.
// B covers both fixed collector arrays and two exact-length delivery arrays.
// The factor two allows clone capacity and allocation-size rounding; 64*J
// plus 64KiB allows one locked bounded scanner/key decoder/JSON validator.
// These are explicit experimental allowances, pending R9/V2 calibration,
// not a bound on Go allocator internals, uncollected garbage or process RSS.
// The fixed collector shell and zero-retention counters belong to root A.
func ControlledWorksetBytes(cfg Config) (uint64, error) {
	return ControlledWorksetBytesForGenerations(cfg, 3)
}

// ControlledWorksetBytesForGenerations uses the same formula for the native
// three generations and the built-in adapter's additional independent audit.
// Each delivery needs its own bounded array as well as the retained material.
func ControlledWorksetBytesForGenerations(cfg Config, generations uint8) (uint64, error) {
	if generations != 3 && generations != 4 {
		return 0, fmt.Errorf("sourcecapture: unsupported evidence generations: %w", rpc.ErrInvalidRequest)
	}
	if cfg.BudgetBytes <= 0 {
		return 0, fmt.Errorf("sourcecapture: positive evidence budget required: %w", rpc.ErrInvalidRequest)
	}
	var overflow bool
	add := func(a, b uint64) uint64 {
		if b > math.MaxUint64-a {
			overflow = true
			return 0
		}
		return a + b
	}
	mul := func(a, b uint64) uint64 {
		if b != 0 && a > math.MaxUint64/b {
			overflow = true
			return 0
		}
		return a * b
	}
	u := min(uint64(cfg.BudgetBytes), mul(maxRecords, add(maxItemBytes, mul(6, maxMetadataBytes))))
	sr, sf := uint64(unsafe.Sizeof(rpc.CapturedResponse{})), uint64(unsafe.Sizeof(rpc.CapturedField{}))
	b := add(mul(maxRecords, add(sr, sf)), mul(uint64(generations-1)*maxRecords, max(sr, sf)))
	j := min(u, uint64(maxItemBytes))
	amount := add(mul(2, add(mul(uint64(generations), u), b)), add(mul(64, j), 65536))
	if overflow {
		return 0, fmt.Errorf("sourcecapture: evidence workset overflows: %w", rpc.ErrMemoryBudget)
	}
	return amount, nil
}

// NewControlledCollector constructs only the fixed root-owned shell. The
// caller must validate cfg and attempt E exactly once before selecting retain.
// This constructor does not itself authorize a collector for any runtime root.
func NewControlledCollector(cfg Config, retain bool) *Capture {
	c := &Capture{evidence: rpc.SourceEvidence{Limit: cfg.BudgetBytes}, controlled: true}
	if retain && cfg.BudgetBytes > 0 {
		c.retainLimit = cfg.BudgetBytes
	}
	return c
}

func (c *Capture) retentionLimit() int {
	if c.controlled {
		return c.retainLimit
	}
	return c.evidence.Limit
}

// Drop records one optional material entry that could not enter processing.
// It never allocates a record, borrows D, or changes a business decision.
func (c *Capture) Drop() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.dropLocked()
	c.mu.Unlock()
}

func (c *Capture) dropLocked() {
	c.evidence.Dropped++
	c.evidence.Truncated = true
}
