package runtime

import (
	"math"
	"unsafe"

	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/transport"
)

// configuredMemoryTopology includes owned source text and explicit allowance
// for canonical spelling, normalization maps and construction scratch. Exact
// heap retention depends on the host and is always reported as incomplete.
func configuredMemoryTopology(upstreams []config.Upstream, ownerBytes uint64) (MemoryTopology, bool) {
	topology := MemoryTopology{Members: len(upstreams)}
	a := memoryArithmetic{}
	amount := ownerBytes
	for _, upstream := range upstreams {
		switch upstream.Transport {
		case config.TransportNativeHTTP:
			topology.HTTPMembers++
		case config.TransportWSS, config.TransportIPC:
			topology.DuplexMembers++
		}
		amount = a.add(amount, a.mul(4, a.add(uint64(len(upstream.ID)), uint64(len(upstream.Endpoint)), uint64(len(upstream.Transport)), 64)), uint64(unsafe.Sizeof(config.Upstream{})), 256)
	}
	topology.ConfigurationBytes = amount
	return topology, a.overflow
}

func (r *Runtime) installObservation(plan MemoryPlan, overflow bool) {
	// Headers are measured at the actual lazy HTTP transport. Removing that
	// topology term prevents ordinary native/adapter roots from charging it twice.
	policy := plan.Policy
	policy.Small.FixedBytes -= min(policy.Small.FixedBytes, plan.SmallNative.HTTPHeaderBytes)
	policy.Dynamic.FixedBytes -= min(policy.Dynamic.FixedBytes, plan.DynamicNative.HTTPHeaderBytes)
	heavyWithHeader := max(plan.HeavyNative.TotalBytes, plan.RawMinimumBytes, plan.WriteMinimumBytes)
	heavyWithoutHeader := max(plan.HeavyNative.TotalBytes-plan.HeavyNative.HTTPHeaderBytes, plan.RawMinimumBytes, plan.WriteMinimumBytes)
	policy.Heavy.FixedBytes -= min(policy.Heavy.FixedBytes, heavyWithHeader-heavyWithoutHeader)
	r.observationPolicy = &policy
	baseline := policy.BaselineBytes
	if overflow {
		baseline = math.MaxUint64
	}
	r.callMemory = newObservationBudget(baseline, policy.EvidenceBytes, true)
	if overflow {
		r.callMemory.metrics.permanentOverflow = true
		r.callMemory.markMemoryOverflowLocked()
	}
}

func (r *Runtime) observeHTTPHeader(header int64) transport.MemoryObservation {
	if r == nil || r.observationPolicy == nil {
		return nil
	}
	amount, err := read.NativeWorksetBytes(r.observationPolicy.Small.Limits, 1, 1, uint64(header))
	bytes := amount.HTTPHeaderBytes
	if err != nil {
		bytes = math.MaxUint64
	}
	return r.BeginObservation(ObservationSpec{Class: ObservationActive, Bytes: bytes, Incomplete: true, Overflow: err != nil})
}

func (r *Runtime) observeDuplexConnection() transport.MemoryObservation {
	if r == nil || r.observationPolicy == nil {
		return nil
	}
	// Ordinary transport defaults are deliberately independent of the bounded
	// factory's 8MiB/64-message/2MiB declarations.
	policy := DuplexMemoryPolicy{ReadLimit: 32 << 20, PendingMessages: 256, PendingBytes: 8 << 20}
	structure, err := minimumDuplexResident(policy)
	a := memoryArithmetic{}
	amount := a.add(a.mul(2, structure), a.mul(8, uint64(policy.ReadLimit)), 256<<10)
	overflow := err != nil || a.overflow
	if overflow {
		amount = math.MaxUint64
	}
	return r.BeginObservation(ObservationSpec{Class: ObservationResident, Bytes: amount, Incomplete: true, Overflow: overflow})
}
