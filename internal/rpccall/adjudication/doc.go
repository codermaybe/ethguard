// Package adjudication owns read plans, invocation snapshots, response resolution,
// and field aggregation. Its resolvers consume rpc data contracts and return
// outcomes; they own no connections or Ethereum field rules. The aggregator
// coordinates collection and methods supply method semantics.
//
// Request shape scanning and freezing live in request.go; request_encoder.go
// owns bounded JSON encoding. Read plans and reference preparation live in
// read_plan.go and reference.go, with frozen membership in invocation.go.
// Corroboration, canonical results and outcomes supply the shared resolver rules;
// strict, median, call-revert and single-source resolution remain distinct.
// Field aggregation and extension extraction have separate implementations in
// field_aggregation.go and extensions.go.
package adjudication
