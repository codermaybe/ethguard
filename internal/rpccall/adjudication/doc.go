// Package adjudication owns read plans, invocation snapshots, response resolution,
// and opaque extension storage. Its resolvers consume rpc data contracts and return
// outcomes; they own no connections or Ethereum field rules. The aggregator
// coordinates collection and methods supply method semantics.
//
// Request shape scanning and freezing live in request.go; request_encoder.go
// owns bounded JSON encoding. Read plans and reference preparation live in
// read_plan.go and reference.go, with frozen membership in invocation.go.
// Corroboration, canonical results and outcomes supply the shared resolver rules;
// strict, median, call-revert and single-source resolution remain distinct.
// extensions.go measures, owns and groups complete unknown values without voting;
// read supplies the final Core supporters. extension_workset.go declares their
// complete storage cost in the existing call workset.
package adjudication
