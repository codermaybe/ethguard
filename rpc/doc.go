// Package rpc defines the public request, response, decision, and evidence
// contracts shared by EthGuard callers and internal execution owners.
// It includes immutable-value helpers, protocol error views, request-shape
// validation, and canonical JSON; it owns no execution plan or resolver.
//
// Clone methods provide explicit copies of the known decision graph.
//
// Published results, capture-internal snapshots, and every Result copy must
// own their mutable material: nested values, source lists, conflict arrays,
// extension payloads, and write rejections never alias between two holders.
// These methods enumerate the known types by hand — no reflect deep-copy and
// no top-level slice copy masquerading as isolation. Errors are deliberately
// not cloned: the error interface keeps errors.Is/As, and the immutability
// contract lives on the producer (see the error rules in decision 0066).
// json.RawMessage bytes are mutable slices, so every owned payload copies
// its bytes.
package rpc
