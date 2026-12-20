package methods

import (
	"fmt"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// PendingMode declares a method's pending handling at one position.
type PendingMode = adjudication.PendingMode

const (
	PendingNone    = adjudication.PendingNone
	PendingObserve = adjudication.PendingObserve
	PendingRefuse  = adjudication.PendingRefuse
)

// PendingSpec is one method's pending declaration.
type PendingSpec = adjudication.PendingSpec

// ReferenceShape names the request shape that can carry a moving tag.
type ReferenceShape = adjudication.ReferenceShape

const (
	ReferenceShapeNone           = adjudication.ReferenceShapeNone
	ReferenceShapeHashAt         = adjudication.ReferenceShapeHashAt
	ReferenceShapeHeightAt       = adjudication.ReferenceShapeHeightAt
	ReferenceShapeHeightFieldsAt = adjudication.ReferenceShapeHeightFieldsAt
)

// ReferenceSpec declares where a request can ride a moving tag. Declaring is
// all a method does: the aggregator establishes the reference through the
// reference stage on the invocation's frozen basis, and the plan rewrites
// from the established evidence. A zero spec needs no reference.
// See docs/reference/moving-tag-matrix.md for the supported selectors.
type ReferenceSpec = adjudication.ReferenceSpec

// PlanFor returns a fresh registered plan by name for tools and offline replay.
// Catalog and readMethods share the inventory's stable order; only the matched
// factory runs. No execution plan is cached or shared with another consumer.
func PlanFor(method string) (adjudication.ReadPlan, error) {
	for i, descriptor := range methodCatalog[:len(readMethods)] {
		if descriptor.Name == method {
			plan := readMethods[i].spec()
			if err := plan.ValidateExecution(); err != nil {
				return adjudication.ReadPlan{}, err
			}
			return plan, nil
		}
	}
	return adjudication.ReadPlan{}, fmt.Errorf("methods: %s is not a registered read method", method)
}
