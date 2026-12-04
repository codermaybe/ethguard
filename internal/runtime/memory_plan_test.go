package runtime

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/rpc"
)

func TestDefaultMemoryPlanTopologyAmountsAndHeadCompatibility(t *testing.T) {
	for _, members := range []int{1, 3, 5} {
		for _, httpMembers := range []int{0, members} {
			plan, err := DefaultMemoryPlan(MemoryTopology{Members: members, HTTPMembers: httpMembers, DuplexMembers: members - httpMembers})
			if err != nil {
				t.Fatal(err)
			}
			p := plan.Policy
			small, err := worksetBytes(p.Small, members)
			if err != nil || small != plan.SmallNative.TotalBytes || p.FastBytes != small || p.FastMaxBytes != small {
				t.Fatalf("complete fast/basic amount: %+v %v", plan, err)
			}
			if p.Small.Limits.FieldAggregation != (adjudication.FieldAggregationLimits{}) || p.MaxCalls != 8 || p.MaxWaiters != 8 || p.ProcessingSlots != 2 || p.MaxResidents != members-httpMembers+16 {
				t.Fatal("candidate metadata/full declaration drift")
			}
			if plan.MinimumBytes != p.BaselineBytes+p.EvidenceBytes+plan.ConnectionFleetBytes+2*small+1 || p.CapacityBytes != plan.MinimumBytes {
				t.Fatal("minimum includes a different progress rule")
			}
			if plan.HeadControlBytes != small+256*uint64(p.Small.Limits.ResponseLimit)+16384+uint64(p.Small.Limits.ResponseLimit) {
				t.Fatal("control amount differs from runtime round")
			}
			if httpMembers == 0 && (!plan.HeadControlFits || plan.HeadControlFleetBytes > sub.DefaultHeadSubscriptionPolicy().MemoryBytes) {
				t.Fatalf("N=%d real known shells broke default Head: %d", members, plan.HeadControlFleetBytes)
			}
			if !plan.Nominal || !plan.Incomplete {
				t.Fatal("untested candidates claimed physical completeness")
			}
			t.Logf("N=%d HTTP=%d SmallA=%d controlR=%d fleetControl=%d HeadFits=%v B=%d E=%d Rfleet=%d Cmin=%d fixedShell=%d memberShell=%d", members, httpMembers, small, plan.HeadControlBytes, plan.HeadControlFleetBytes, plan.HeadControlFits, p.BaselineBytes, p.EvidenceBytes, plan.ConnectionFleetBytes, plan.MinimumBytes, plan.SmallNative.FixedKnownShellBytes, plan.SmallNative.MemberKnownShellBytes)
		}
	}
}

func TestDefaultMemoryPlanHeavyUsesUniqueReadRawWriteAmounts(t *testing.T) {
	plan, err := DefaultMemoryPlan(MemoryTopology{Members: 3, HTTPMembers: 3})
	if err != nil {
		t.Fatal(err)
	}
	heavy, err := worksetBytes(plan.Policy.Heavy, 3)
	if err != nil || heavy != max(plan.HeavyNative.TotalBytes, plan.RawMinimumBytes, plan.WriteMinimumBytes) {
		t.Fatalf("Heavy lost unique minimum: %d %v", heavy, err)
	}
	if plan.Policy.Heavy.Limits.ResponseLimit < 5<<20 || plan.Policy.Heavy.Limits.Request.MaxDepth != 32 {
		t.Fatal("required complete block shape lost")
	}
	for _, work := range []Workset{plan.Policy.Small, plan.Policy.Dynamic, plan.Policy.Heavy} {
		if err := validateWorkset(work, false); err != nil {
			t.Fatal(err)
		}
		if _, err := read.NativeWorksetBytes(work.Limits, 3, 3, 64<<10); err != nil {
			t.Fatal(err)
		}
	}
	if err := validateDuplexMemory(plan.Policy.Duplex); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultMemoryPlanMinimumAndExactProgressBoundary(t *testing.T) {
	plan, err := DefaultMemoryPlan(MemoryTopology{Members: 1, DuplexMembers: 1})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Policy
	makeBudget := func(capacity uint64) *memoryBudget {
		t.Helper()
		b, err := newMemoryBudget(memoryBudgetLimits{
			callBytes: capacity, baselineBytes: p.BaselineBytes, evidenceBytes: p.EvidenceBytes,
			callEntries: p.MaxCalls, callWaiters: p.MaxWaiters, callWaitTimeout: p.WaitTimeout,
			maxResidents: p.MaxResidents, fastMaxBytes: p.FastMaxBytes, fastBytes: p.FastBytes,
			fastEntries: p.FastEntries, fastWaiters: p.FastWaiters,
		})
		if err != nil {
			t.Fatal(err)
		}
		b.basicCallBytes = p.FastMaxBytes
		return b
	}
	for _, exact := range []bool{false, true} {
		capacity := plan.MinimumBytes
		if !exact {
			capacity--
		}
		r := &Runtime{callMemory: makeBudget(capacity)}
		resident, err := r.TryAcquireResident(t.Context(), plan.ConnectionFleetBytes, 0)
		if exact {
			if err != nil {
				t.Fatalf("exact minimum cannot install fleet: %v", err)
			}
			resident.Release()
		} else if resident != nil || !errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatalf("minimum minus one passed progress: %v", err)
		}
	}
}

func TestDefaultMemoryPlanInvalidAndOverflowRemainPure(t *testing.T) {
	for _, topology := range []MemoryTopology{
		{}, {Members: 1}, {Members: 1, HTTPMembers: 2}, {Members: 1, DuplexMembers: -1},
		{Members: math.MaxInt, DuplexMembers: math.MaxInt},
		{Members: 1, DuplexMembers: 1, ConfigurationBytes: math.MaxUint64},
	} {
		if _, err := DefaultMemoryPlan(topology); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("invalid/overflow plan accepted: %+v %v", topology, err)
		}
	}
}

func TestBorrowedMemoryPrecheckReadsLengthsWithoutParsingOrCopying(t *testing.T) {
	endpoints := []string{"not a URL", "relative path?"}
	before := append([]string(nil), endpoints...)
	observed, err := CheckBorrowedMemory(0, endpoints, nil)
	if err != nil || observed.Members != 2 || observed.TextBytes != uint64(len(endpoints[0])+len(endpoints[1])) || !observed.Incomplete {
		t.Fatalf("borrowed observation: %+v %v", observed, err)
	}
	if endpoints[0] != before[0] || endpoints[1] != before[1] {
		t.Fatal("borrowed inputs mutated")
	}
	if _, err := CheckBorrowedMemory(observed.MinimumBytes, endpoints, nil); err != nil {
		t.Fatalf("precheck parsed invalid endpoint instead of lengths: %v", err)
	}
	if _, err := CheckBorrowedMemory(observed.MinimumBytes-1, endpoints, nil); !errors.Is(err, rpc.ErrMemoryBudget) || strings.Contains(err.Error(), endpoints[0]) || len(err.Error()) > 180 {
		t.Fatalf("minimum error leaks input or misses boundary: %v", err)
	}
	upstreams := []config.Upstream{{ID: "opaque", Endpoint: "bad URI", Transport: "custom"}}
	bounds, err := CheckBorrowedMemory(0, nil, upstreams)
	if err != nil || bounds.TextBytes != uint64(len("opaque")+len("bad URI")+len("custom")) {
		t.Fatalf("upstream lengths: %+v %v", bounds, err)
	}
	if _, err := CheckBorrowedMemory(0, endpoints, upstreams); err != nil {
		t.Fatal("zero precheck introduced mutually-exclusive error")
	}
	if _, err := CheckBorrowedMemory(0, nil, nil); err != nil {
		t.Fatal("zero precheck introduced empty-input error")
	}
	if _, err := CheckBorrowedMemory(1, endpoints, upstreams); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("positive precheck lost shape validation: %v", err)
	}
	// The pre-parse lower bound cannot exceed any classified topology's
	// corresponding full candidate plan using the same text/shell allowance.
	for httpMembers := 0; httpMembers <= observed.Members; httpMembers++ {
		plan, err := DefaultMemoryPlan(MemoryTopology{Members: observed.Members, HTTPMembers: httpMembers, DuplexMembers: observed.Members - httpMembers, ConfigurationBytes: observed.TextBytes + observed.StructureBytes})
		if err != nil || observed.MinimumBytes > plan.MinimumBytes {
			t.Fatalf("borrowed lower bound overstates topology %d: %v", httpMembers, err)
		}
	}
}
