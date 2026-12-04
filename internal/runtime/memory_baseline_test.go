package runtime

import (
	"errors"
	"math"
	"strconv"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func TestMemoryBaselineTracksBoundedMetadataAndRejectsOverflow(t *testing.T) {
	base := callMemoryTestPolicy(1)
	base.MaxResidents = 1
	minimum, err := minimumCallMemoryBaseline(base, 1)
	if err != nil || minimum == 0 {
		t.Fatalf("minimum baseline = %d / %v", minimum, err)
	}
	for name, change := range map[string]func(*CallMemoryPolicy){
		"entry":      func(p *CallMemoryPolicy) { p.MaxCalls++ },
		"queue":      func(p *CallMemoryPolicy) { p.MaxWaiters++ },
		"processing": func(p *CallMemoryPolicy) { p.ProcessingSlots++ },
		"resident":   func(p *CallMemoryPolicy) { p.MaxResidents++ },
	} {
		t.Run(name, func(t *testing.T) {
			policy := base
			change(&policy)
			larger, err := minimumCallMemoryBaseline(policy, 1)
			if err != nil || larger <= minimum {
				t.Fatalf("extra metadata not covered: old=%d new=%d err=%v", minimum, larger, err)
			}
		})
	}
	if larger, err := minimumCallMemoryBaseline(base, 2); err != nil || larger <= minimum {
		t.Fatalf("topology metadata not covered: old=%d new=%d err=%v", minimum, larger, err)
	}
	// A single root can occupy D with several source processors at once.
	oneRoot := base
	oneRoot.MaxCalls, oneRoot.ProcessingSlots = 1, 1
	oneSlot, err := minimumCallMemoryBaseline(oneRoot, 2)
	if err != nil {
		t.Fatal(err)
	}
	oneRoot.ProcessingSlots = 2
	if twoSlots, err := minimumCallMemoryBaseline(oneRoot, 2); err != nil || twoSlots <= oneSlot {
		t.Fatalf("processing metadata incorrectly capped by roots: one=%d two=%d err=%v", oneSlot, twoSlots, err)
	}
	if strconv.IntSize == 64 {
		policy := base
		policy.MaxCalls = math.MaxInt
		if _, err := minimumCallMemoryBaseline(policy, 1); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("entry metadata multiplication overflow accepted: %v", err)
		}
		if _, err := minimumCallMemoryBaseline(base, math.MaxInt); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("topology metadata multiplication overflow accepted: %v", err)
		}
	}
}
