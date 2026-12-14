package adjudication

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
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
	Workload WorkloadClass
	// RequestFacts adds method-owned derived shape checks to the generic input
	// scan. Nil declares no additional items or dependent calls.
	RequestFacts func(rpc.Request) (WorkloadFacts, error)

	// Normalize is the method's standalone comparison-key function. Diagnostics
	// and public helpers use it independently of the execution route.
	Normalize func(json.RawMessage) (string, error)

	// Engine is the unified parsing, evaluation, and adjudication contract.
	Engine ReadEngine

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

	// ValidateRequest checks owned JSON semantics before establishment.
	ValidateRequest func(context.Context, RequestView) error
	// PrepareParam optionally validates and normalizes one declared request slot.
	PrepareParam *RequestParamPreparation
	// Read performs a source-local composite read at an established reference.
	// Bind checks path-dependent result facts after ordinary object admission.
	Read             func(context.Context, rpc.Request, *rpc.ReferenceEvidence, rpc.AdmissionCaller) (json.RawMessage, error)
	Bind             func(context.Context, rpc.Request, *rpc.ReferenceEvidence, jsonsafe.Value, rpc.AdmissionCaller) error
	ProjectReference func(rpc.ReferenceEvidence) (json.RawMessage, error)
}

// ValidateExecution rejects missing or invalid contracts before network work.
func (p ReadPlan) ValidateExecution() error {
	if err := p.validateWorkload(); err != nil {
		return err
	}
	if p.Engine == nil {
		return fmt.Errorf("rpc: read plan for %q has no engine: %w", p.Method, rpc.ErrInvalidReadPlan)
	}
	if p.PrepareParam != nil && (p.PrepareParam.Position < 0 || p.PrepareParam.Prepare == nil) {
		return fmt.Errorf("rpc: invalid parameter preparation for %q: %w", p.Method, rpc.ErrInvalidReadPlan)
	}
	return nil
}

// validateWorkload checks the declared class before any execution.
func (p ReadPlan) validateWorkload() error {
	switch p.Workload {
	case WorkloadUnspecified, WorkloadSmall, WorkloadDynamic, WorkloadHeavy:
		return nil
	default:
		return fmt.Errorf("rpc: unknown workload class for %q: %w", p.Method, rpc.ErrInvalidReadPlan)
	}
}

// Corroborating reports the execution contract's fixed-basis capability.
func (p ReadPlan) Corroborating() bool {
	return p.Engine != nil && p.Engine.Corroborating()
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
	if p.Engine != nil {
		rule = p.Engine.MethodRule()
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
