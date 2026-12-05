package adjudication

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/rpc"
)

// PendingMode declares a method's pending handling at one position.
type PendingMode string

const (
	PendingNone    PendingMode = ""
	PendingObserve PendingMode = "local-observation"
	PendingRefuse  PendingMode = "local-reject"
)

// PendingSpec is one method's pending declaration.
type PendingSpec struct {
	Mode PendingMode
	Pos  int
}

// WorkloadClass describes a method's owned work shape. It declares neither
// admission nor a byte amount; runtime derives those from its private policy.
type WorkloadClass uint8

const (
	WorkloadUnspecified WorkloadClass = iota
	// WorkloadQuantityNoParams declares a strict canonical quantity with no
	// parameters, reference, dependencies, custom preparation or projection.
	WorkloadQuantityNoParams
	WorkloadSmall
	WorkloadDynamic
	WorkloadHeavy
)

// ReadPlan is the explicit execution plan of one read method: the facts the
// fixed phase pipeline reads, and the resolver value those facts select. The
// plan carries method-owned preparation, processing and binding hooks and the declared
// reference and pending shapes. The generic rewrites and requirements in
// reference.go and rule projections in read_plan.go execute those declarations,
// so the declared facts and the executed behavior cannot drift apart.
//
// While collecting, pure Evaluate may inspect saved per-source processing
// facts repeatedly. Final resolution consumes those facts once after the
// observation cutoff; evaluation never reruns method processing or commits
// delivery material.
type ReadPlan struct {
	Method string
	// Workload is the method-owned shape used for internal resource admission.
	Workload     WorkloadClass
	RequestFacts func(rpc.Request) (WorkloadFacts, error)

	// Normalize is the method's standalone comparison-key function. Diagnostics
	// and public helpers use it independently of the execution route.
	Normalize func(json.RawMessage) (string, error)

	// Resolver declares raw execution and may expose a saved-processing seam.
	// Canonical declares processed-input execution. Exactly one is executable.
	Resolver  Resolver
	Canonical *CanonicalRead

	// Reference declares where the request needs a shared block identity. A zero
	// value means the read never needs a reference.
	Reference ReferenceSpec
	// Pending declares the pending column the method-rule index records.
	Pending PendingSpec
	// PendingReject, when non-nil, is the local rejection the pipeline runs
	// in the Validate / Prepare phase: a pending spelling at the declared
	// position fails the read before any establishment or upstream contact.
	// A method whose own validate hook owns its pending rejection leaves
	// this nil; the Pending column still records the declared semantics.
	PendingReject func(rpc.Request) error

	// Prepare validates and prepares an owned request before establishment.
	// It must preserve Method and must not mutate the caller's request.
	// Later phases consume the returned request, including any frozen inputs.
	Prepare        func(context.Context, rpc.Request) (rpc.Request, error)
	PrepareBounded func(context.Context, rpc.Request, RequestLimits, *ProcessingScope) (rpc.Request, error)
	// Read performs a source-local composite read at an established reference.
	// Bind checks path-dependent result facts after ordinary object admission.
	Read             func(context.Context, rpc.Request, *rpc.ReferenceEvidence, rpc.AdmissionCaller) (json.RawMessage, error)
	Bind             func(context.Context, rpc.Request, *rpc.ReferenceEvidence, json.RawMessage, rpc.AdmissionCaller) error
	ProjectReference func(rpc.ReferenceEvidence) (json.RawMessage, error)

	// ProjectorID names the runtime-bound observation projector. The plan
	// never carries a factory; the runtime binds the projector by method.
	ProjectorID string
}

// CanonicalRead pairs a method processor with a resolver that consumes only
// processed observations. It carries no raw admission or encoding fallback.
type CanonicalRead struct {
	Process  CanonicalProcessor
	Resolver CanonicalOutcomeResolver
}

// ResolvePending selects the first usable processed result in frozen member
// order. Pending answers describe independent source-local states, so even
// matching values remain Selected. No raw normalizer, processor or encoder is
// invoked, and later sources retain their unassessed verdicts.
func (c CanonicalRead) ResolvePending(cobs []CanonicalObservation) (Outcome, error) {
	obs := make([]rpc.SourceSummary, len(cobs))
	for i, item := range cobs {
		obs[i] = item.Summary()
	}
	verdicts := initialSourceVerdicts(obs)
	decision := rpc.Decision{Adjudication: rpc.Adjudication{Basis: len(obs), Required: 1, Reason: rpc.ReasonNoCandidate}}
	// Pairing defects are internal even when they occur after the first
	// usable slot. Checking the handoff does not assess provider payloads.
	for _, item := range cobs {
		if _, err := CanonicalFromSummary(item.Summary(), item.Result()); err != nil {
			return completeSourceOutcome(obs, decision, verdicts, err)
		}
		if _, internal := sourceLocalRefusal(item.Summary()); internal != nil {
			decision.Adjudication.Reason = rpc.ReasonInternalFailure
			return completeSourceOutcome(obs, decision, verdicts, internal)
		}
	}
	for i, item := range cobs {
		if SourceCause(obs[i], false) != nil {
			unavailableSourceVerdict(&verdicts[i], obs[i])
			if reason, cause := localRefusal(obs[i]); cause != nil {
				decision.Adjudication.Reason = reason
				return completeSourceOutcome(obs, decision, verdicts, cause)
			}
			continue
		}
		verdicts[i].Kind = rpc.VerdictSupported
		verdicts[i].Method = rpc.Interpretation{State: rpc.InterpretationValidated}
		decision.Status = rpc.Selected
		decision.Value = item.Result().Value()
		decision.Provenance = item.Result().Evidence()
		decision.Support = []rpc.SourceRef{obs[i].Source}
		decision.Adjudication.Reason = rpc.ReasonAccepted
		decision.Adjudication.Candidates = []rpc.CandidateGroup{{Sources: decision.Support}}
		return completeSourceOutcome(obs, decision, verdicts, nil)
	}
	return completeSourceOutcome(obs, decision, verdicts, noValidResponse("pending canonical", len(obs)))
}

// ValidateExecution rejects missing or mixed contracts before network work.
func (p ReadPlan) ValidateExecution() error {
	if err := p.validateWorkload(); err != nil {
		return err
	}
	if p.Canonical != nil {
		if p.Resolver != nil || p.Canonical.Process == nil || p.Canonical.Resolver == nil {
			return fmt.Errorf("rpc: invalid canonical execution for %q: %w", p.Method, rpc.ErrInvalidReadPlan)
		}
		return nil
	}
	if p.Resolver == nil {
		return fmt.Errorf("rpc: read plan for %q has no resolver: %w", p.Method, rpc.ErrInvalidReadPlan)
	}
	if p.Pending.Mode == PendingObserve && p.Normalize == nil {
		return fmt.Errorf("rpc: pending read %q has no normalizer: %w", p.Method, rpc.ErrInvalidReadPlan)
	}
	return nil
}

// validateWorkload checks the original compiled plan, before the invocation
// derives a canonical processing route from its strict resolver. This first
// workload excludes arbitrary hooks that could allocate or issue dependencies.
func (p ReadPlan) validateWorkload() error {
	switch p.Workload {
	case WorkloadUnspecified:
		return nil
	case WorkloadSmall, WorkloadDynamic, WorkloadHeavy:
		if p.RequestFacts == nil || p.Prepare != nil && p.PrepareBounded == nil {
			return fmt.Errorf("rpc: workload lacks bounded request facts/preparation for %q: %w", p.Method, rpc.ErrInvalidReadPlan)
		}
		return nil
	case WorkloadQuantityNoParams:
		ref := p.Reference
		if ref.Kind != ReferenceShapeNone || ref.ImplicitTag != "" || ref.HashMethod != "" ||
			len(ref.Positions) != 0 || ref.ParamPos != 0 || len(ref.Fields) != 0 || ref.EIP1898 || ref.DefaultTag != "" ||
			p.Pending != (PendingSpec{}) || p.PendingReject != nil || p.Prepare != nil || p.PrepareBounded != nil || p.Read != nil ||
			p.Bind != nil || p.ProjectReference != nil || p.ProjectorID != "" || p.Canonical != nil || p.Normalize == nil {
			return fmt.Errorf("rpc: quantity workload has unsupported hooks or reference for %q: %w", p.Method, rpc.ErrInvalidReadPlan)
		}
		rules, ok := p.Resolver.(MethodRuleSource)
		if !ok {
			return fmt.Errorf("rpc: quantity workload has no resolver rule for %q: %w", p.Method, rpc.ErrInvalidReadPlan)
		}
		rule := rules.MethodRule()
		if rule.Resolver != RuleResolverStrict || rule.CompareKind != RuleCompareQuantity ||
			rule.KeySource != RuleKeyCanonicalBytes || rule.Result != RuleResultCanonical {
			return fmt.Errorf("rpc: quantity workload requires strict canonical quantities for %q: %w", p.Method, rpc.ErrInvalidReadPlan)
		}
		return nil
	default:
		return fmt.Errorf("rpc: unknown workload class for %q: %w", p.Method, rpc.ErrInvalidReadPlan)
	}
}

// Corroborating reports the execution contract's fixed-basis capability.
// Canonical execution always corroborates; raw execution uses the resolver's
// corroborated entry point as its only capability declaration.
func (p ReadPlan) Corroborating() bool {
	if p.Canonical != nil {
		return true
	}
	_, ok := p.Resolver.(CorroboratingResolver)
	return ok
}

// PendingRejectAt returns the standard local pending rejection for one
// parameter position, failing the read before reference establishment or
// an upstream call. Methods that observe pending instead never install it.
func PendingRejectAt(pos int, method string) func(rpc.Request) error {
	return func(req rpc.Request) error {
		if pos < 0 || pos >= len(req.Params) {
			return nil
		}
		if rpc.IsPendingReference(req.Params[pos]) {
			return fmt.Errorf("rpc: pending is not supported for %s: %w", method, rpc.ErrInvalidRequest)
		}
		return nil
	}
}

// MethodRule projects the method-rule index row from the plan's declared
// facts and the resolver's own rule. The resolver fills Resolver,
// CompareKind, KeySource, and Result; the plan fills Anchor, BlockRef, and
// Pending from its declarations.
func (p ReadPlan) MethodRule() MethodRule {
	rule := MethodRule{}
	if p.Canonical != nil {
		if source, ok := p.Canonical.Resolver.(MethodRuleSource); ok {
			rule = source.MethodRule()
		}
	} else if source, ok := p.Resolver.(MethodRuleSource); ok {
		rule = source.MethodRule()
	}
	switch p.Reference.Kind {
	case ReferenceShapeHashAt:
		rule.Anchor = anchorRule("hash", p.Reference.Positions)
	case ReferenceShapeHeightAt:
		rule.Anchor = anchorRule("height", p.Reference.Positions)
	case ReferenceShapeHeightFieldsAt:
		rule.Anchor = anchorFieldsRule(p.Reference.ParamPos, p.Reference.Fields)
	}
	if p.Reference.EIP1898 {
		rule.BlockRef = RuleBlockRefEIP1898
	}
	switch p.Pending.Mode {
	case PendingObserve:
		rule.Pending = RulePendingLocalObservation
	case PendingRefuse:
		rule.Pending = RulePendingLocalReject
	}
	return rule
}
