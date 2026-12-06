package runtime

import (
	"fmt"
	"math"
	nethttp "net/http"
	"time"
	"unsafe"

	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/rpc"
)

// MemoryTopology describes already classified sources without retaining their
// strings. ConfigurationBytes is an explicit owned-storage allowance; this
// pure candidate plan does not parse endpoints or inspect the host.
type MemoryTopology struct {
	Members, HTTPMembers, DuplexMembers int
	ConfigurationBytes                  uint64
}

// MemoryPlan contains nominal defaults selected by positive public limits.
// Known structural terms and experimental allowances are distinguished
// for audit and calibration. Complete extension storage is included.
type MemoryPlan struct {
	Policy                                        CallMemoryPolicy
	SmallNative, DynamicNative, HeavyNative       read.NativeWorkset
	RawMinimumBytes, WriteMinimumBytes            uint64
	BaselineStructureBytes, BaselineControlBytes  uint64
	BaselineConfigurationBytes, BaselineHTTPBytes uint64
	ConnectionFleetBytes, MinimumBytes            uint64
	HeadControlBytes, HeadControlFleetBytes       uint64
	HeadControlFits                               bool
	Nominal, Incomplete                           bool
}

type memoryArithmetic struct{ overflow bool }

func (a *memoryArithmetic) add(values ...uint64) uint64 {
	var total uint64
	for _, value := range values {
		if value > math.MaxUint64-total {
			a.overflow = true
			return 0
		}
		total += value
	}
	return total
}

func (a *memoryArithmetic) mul(left, right uint64) uint64 {
	if right != 0 && left > math.MaxUint64/right {
		a.overflow = true
		return 0
	}
	return left * right
}

func memoryPlanError() error {
	return fmt.Errorf("runtime: memory declaration is invalid or overflows: %w", rpc.ErrInvalidRequest)
}

// DefaultMemoryPlan derives deterministic candidates, not calibrated bounds.
// HTTP header allowance is charged only for declared HTTP members. Public
// positive construction installs the matching finite HTTP factory.
func DefaultMemoryPlan(topology MemoryTopology) (MemoryPlan, error) {
	return defaultMemoryPlan(topology, true)
}

func defaultMemoryPlan(topology MemoryTopology, classified bool) (MemoryPlan, error) {
	if topology.Members <= 0 || topology.HTTPMembers < 0 || topology.DuplexMembers < 0 ||
		topology.HTTPMembers > topology.Members || topology.DuplexMembers > topology.Members-topology.HTTPMembers ||
		classified && topology.DuplexMembers != topology.Members-topology.HTTPMembers ||
		topology.DuplexMembers > math.MaxInt-16 {
		return MemoryPlan{}, memoryPlanError()
	}
	limits := func(p int64, j uint64, depth int, dependencies uint64, response, reference, dependency, retained int64) read.ReceiveLimits {
		return read.ReceiveLimits{
			ResponseLimit: response, IdentityResponseLimit: 512,
			ReferenceResponseLimit: reference, DependencyResponseLimit: dependency,
			MaxRetainedResponseBytes: retained,
			Request:                  adjudication.RequestLimits{MaxBytes: p, MaxItems: j, MaxDepth: depth, MaxDependencies: dependencies},
		}
	}
	declarations := [3]read.ReceiveLimits{
		limits(8<<10, 64, 8, 4, 512, 4<<10, 4<<10, 4<<10),
		limits(256<<10, 4096, 32, 64, 1<<20, 64<<10, 1<<20, 2<<20),
		limits(1<<20, 16384, 32, 1024, 8<<20, 64<<10, 8<<20, 32<<20),
	}
	plan := MemoryPlan{Nominal: true, Incomplete: true}
	derived := [3]*read.NativeWorkset{&plan.SmallNative, &plan.DynamicNative, &plan.HeavyNative}
	var worksets [3]Workset
	for i, declaration := range declarations {
		amount, err := read.NativeWorksetBytes(declaration, topology.Members, topology.HTTPMembers, 64<<10)
		if err != nil {
			return MemoryPlan{}, err
		}
		*derived[i] = amount
		// HTTP's topology-specific term is fixed for this client. The same
		// complete workset is then used by classification and every entry.
		a := memoryArithmetic{}
		worksets[i] = Workset{Limits: declaration, FixedBytes: a.add(amount.FixedBytes, amount.HTTPHeaderBytes), PerMemberBytes: amount.PerMemberBytes}
		if a.overflow {
			return MemoryPlan{}, memoryPlanError()
		}
	}
	var err error
	plan.RawMinimumBytes, err = rawSampleMinimumBytes(declarations[2], topology.Members)
	if err != nil {
		return MemoryPlan{}, err
	}
	plan.WriteMinimumBytes, err = writeMinimumBytes(declarations[2], topology.Members)
	if err != nil {
		return MemoryPlan{}, err
	}
	minimumHeavy := max(plan.RawMinimumBytes, plan.WriteMinimumBytes, plan.HeavyNative.TotalBytes)
	a := memoryArithmetic{}
	worksets[2].FixedBytes = a.add(worksets[2].FixedBytes, minimumHeavy-plan.HeavyNative.TotalBytes)
	policy := CallMemoryPolicy{
		MaxCalls: 8, MaxWaiters: 8, ProcessingSlots: 2, WaitTimeout: time.Second,
		FastEntries: 2, FastWaiters: 2, FastMaxBytes: plan.SmallNative.TotalBytes, FastBytes: plan.SmallNative.TotalBytes,
		MaxResidents: topology.DuplexMembers + 16,
		Small:        worksets[0], Dynamic: worksets[1], Heavy: worksets[2],
		Duplex: DuplexMemoryPolicy{ReadLimit: 8 << 20, MessageTimeout: 10 * time.Second, PendingMessages: 64, PendingBytes: 2 << 20},
	}
	duplexStructure, err := minimumDuplexResident(policy.Duplex)
	if err != nil {
		return MemoryPlan{}, err
	}
	policy.Duplex.ResidentBytes = a.add(a.mul(2, duplexStructure), a.mul(8, uint64(policy.Duplex.ReadLimit)), 256<<10)
	plan.ConnectionFleetBytes = a.mul(uint64(topology.DuplexMembers), policy.Duplex.ResidentBytes)
	evidence, err := sourcecapture.ControlledWorksetBytesForGenerations(sourcecapture.Config{BudgetBytes: 1 << 20}, 4)
	if err != nil {
		return MemoryPlan{}, err
	}
	policy.EvidenceBytes = a.mul(2, evidence)
	plan.BaselineStructureBytes, err = minimumCallMemoryBaseline(policy, topology.Members)
	if err != nil {
		return MemoryPlan{}, err
	}
	plan.BaselineConfigurationBytes = a.mul(2, topology.ConfigurationBytes)
	plan.BaselineControlBytes = a.add(64<<10, a.mul(uint64(policy.MaxCalls), 16<<10), a.mul(uint64(policy.MaxWaiters), 4<<10),
		a.mul(uint64(policy.ProcessingSlots), 4<<10), a.mul(uint64(policy.MaxResidents), 4<<10), a.mul(uint64(topology.Members), 16<<10))
	// Two idle connections retain both 4KiB I/O buffers. Private net/http,
	// HTTP/2, TLS, proxy and dialer graphs remain an explicit nominal allowance.
	httpKnown := uint64(unsafe.Sizeof(nethttp.Client{})) + uint64(unsafe.Sizeof(nethttp.Transport{})) + uint64(unsafe.Sizeof(nativehttp.Transport{})) + 2*2*(4<<10)
	plan.BaselineHTTPBytes = a.mul(uint64(topology.HTTPMembers), a.add(httpKnown, 128<<10))
	policy.BaselineBytes = a.add(a.mul(2, plan.BaselineStructureBytes), plan.BaselineConfigurationBytes, plan.BaselineControlBytes, plan.BaselineHTTPBytes)
	plan.MinimumBytes = a.add(policy.BaselineBytes, policy.EvidenceBytes, plan.ConnectionFleetBytes, a.mul(2, policy.FastMaxBytes), 1)
	policy.CapacityBytes = plan.MinimumBytes
	plan.HeadControlBytes = a.add(plan.SmallNative.TotalBytes, a.mul(256, uint64(declarations[0].ResponseLimit)), 16384, uint64(declarations[0].ResponseLimit))
	plan.HeadControlFleetBytes = a.mul(uint64(topology.Members), plan.HeadControlBytes)
	if a.overflow {
		return MemoryPlan{}, memoryPlanError()
	}
	plan.HeadControlFits = plan.HeadControlFleetBytes <= sub.DefaultHeadSubscriptionPolicy().MemoryBytes
	plan.Policy = policy
	return plan, nil
}

// BorrowedMemoryBounds is a lower bound available before copying Endpoints or
// normalizing Upstreams. It deliberately does not claim to cover canonical URL
// expansion, cwd resolution, parser scratch, or final owned source text.
type BorrowedMemoryBounds struct {
	Members        int
	TextBytes      uint64
	StructureBytes uint64
	MinimumBytes   uint64
	Incomplete     bool
}

// CheckBorrowedMemory only reads lengths from borrowed inputs. Zero capacity
// never introduces a business rejection, even for invalid or overflowing
// observation metadata. Existing configuration validation remains independent.
func CheckBorrowedMemory(capacity uint64, endpoints []string, upstreams []config.Upstream) (BorrowedMemoryBounds, error) {
	invalid := len(endpoints) != 0 && len(upstreams) != 0
	n := len(upstreams)
	if len(endpoints) != 0 {
		n = len(endpoints)
	}
	if invalid || n == 0 {
		if capacity == 0 {
			return BorrowedMemoryBounds{Incomplete: true}, nil
		}
		return BorrowedMemoryBounds{}, memoryPlanError()
	}
	a := memoryArithmetic{}
	var text uint64
	if len(endpoints) != 0 {
		for _, value := range endpoints {
			text = a.add(text, uint64(len(value)))
		}
	} else {
		for _, value := range upstreams {
			text = a.add(text, uint64(len(value.ID)), uint64(len(value.Endpoint)), uint64(len(value.Transport)))
		}
	}
	// Config copy and two normalization map key/value payloads are known
	// structural minima. Bucket tables and canonical output are not hidden.
	unit := uint64(unsafe.Sizeof(config.Upstream{})) + 2*uint64(unsafe.Sizeof("")) + uint64(unsafe.Sizeof(int(0)))
	structure := a.mul(uint64(n), unit)
	// Before parsing, transport counts are unknown. The source-independent
	// plan is a conservative LOWER bound: no HTTP header/idle or duplex R.
	plan, err := defaultMemoryPlan(MemoryTopology{Members: n, ConfigurationBytes: a.add(text, structure)}, false)
	var minimum uint64
	if err == nil && !a.overflow {
		minimum = plan.MinimumBytes
	}
	if err != nil || a.overflow {
		if capacity == 0 {
			return BorrowedMemoryBounds{Members: n, TextBytes: math.MaxUint64, StructureBytes: math.MaxUint64, MinimumBytes: math.MaxUint64, Incomplete: true}, nil
		}
		return BorrowedMemoryBounds{}, memoryPlanError()
	}
	bounds := BorrowedMemoryBounds{Members: n, TextBytes: text, StructureBytes: structure, MinimumBytes: minimum, Incomplete: true}
	if capacity != 0 && capacity < minimum {
		return bounds, fmt.Errorf("runtime: memory capacity %d is below borrowed configuration minimum %d: %w", capacity, minimum, rpc.ErrMemoryBudget)
	}
	return bounds, nil
}
