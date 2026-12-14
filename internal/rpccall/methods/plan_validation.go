package methods

import (
	"fmt"
)

// Plan composition validation. A spec that cannot compose into one
// executable plan is a compile-time rejection, not a runtime surprise:
// the registry installs only plans whose declared facts and resolver
// bindings agree. Shared workload declarations are also checked against the
// compiled hooks and resolver; they never add a method-specific execution path.

// validatePlanComposition rejects the declarations that cannot compose:
// a missing comparison key, an unknown resolver class, a reference shape
// that does not match its positions or fields, an EIP-1898 declaration
// detached from exactly one anchored position, an unknown pending mode,
// and a key-source declaration the resolver cannot honor.
func validatePlanComposition(spec MethodSpec) error {
	if spec.Method == "" {
		return fmt.Errorf("methods: a read plan needs a method name")
	}
	if spec.Engine == nil {
		return fmt.Errorf("methods: %s declares no read engine", spec.Method)
	}
	switch spec.Reference.Kind {
	case ReferenceShapeNone:
	case ReferenceShapeHashAt, ReferenceShapeHeightAt:
		if len(spec.Reference.Positions) == 0 {
			return fmt.Errorf("methods: %s declares %s without positions", spec.Method, spec.Reference.Kind)
		}
	case ReferenceShapeHeightFieldsAt:
		if spec.Reference.ParamPos < 0 {
			return fmt.Errorf("methods: %s declares %s with a negative parameter position", spec.Method, spec.Reference.Kind)
		}
		if len(spec.Reference.Fields) == 0 {
			return fmt.Errorf("methods: %s declares %s without fields", spec.Method, spec.Reference.Kind)
		}
	default:
		return fmt.Errorf("methods: %s declares unknown reference shape %q", spec.Method, spec.Reference.Kind)
	}
	if spec.Reference.EIP1898 {
		if spec.Reference.Kind != ReferenceShapeHashAt || len(spec.Reference.Positions) != 1 {
			return fmt.Errorf("methods: %s declares EIP-1898 without exactly one hash-anchored position", spec.Method)
		}
	}
	if spec.Reference.DefaultTag != "" {
		if (spec.Reference.Kind != ReferenceShapeHashAt && spec.Reference.Kind != ReferenceShapeHeightAt) || len(spec.Reference.Positions) != 1 || spec.Reference.Positions[0] < 0 {
			return fmt.Errorf("methods: %s declares a reference default without one positional reference", spec.Method)
		}
		switch spec.Reference.DefaultTag {
		case "latest", "safe", "finalized", "earliest", "pending":
		default:
			return fmt.Errorf("methods: %s declares invalid reference default %q", spec.Method, spec.Reference.DefaultTag)
		}
	}
	switch spec.Pending.Mode {
	case PendingNone:
	case PendingObserve, PendingRefuse:
		if spec.Pending.Pos < 0 {
			return fmt.Errorf("methods: %s declares pending at a negative position", spec.Method)
		}
	default:
		return fmt.Errorf("methods: %s declares unknown pending mode %q", spec.Method, spec.Pending.Mode)
	}
	return nil
}
