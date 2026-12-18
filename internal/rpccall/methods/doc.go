// Package methods declares each registered Ethereum JSON-RPC read method:
// request binding, wire validation, requiredness, comparison whitelists, and
// the method's resolution strategy.
//
// adjudication owns ReadEngine, ReadPlan, and shared resolution
// strategies. rpc owns the public protocol and evidence data.
// This package owns the Ethereum side: one self-contained file per method —
// the RPC spelling, the ReadPlan, the read descriptor, the method's
// preparation and admission — collected by spec_inventory.go and
// catalog.go. Object packages own the shared representation, request binding
// and cryptographic commitments consumed by these method definitions.
//
// Unknown methods never get a plan here and public read entry points reject
// them locally. Registered reads in single-source mode remain Forwarded,
// never Corroborated, and still run their method-owned engine.
// The catalog also names eth_sendRawTransaction. The broadcast package
// interprets and adjudicates its responses.
//
// Scalar normalization lives in internal/rpcschema/codec; shared object semantics
// live in internal/ethobject. internal/rpcschema/response owns generated shapes
// and official projection, plus complete unknown-token extraction and exact
// merging. read controls extraction timing and final source qualification.
// A method file composes those owners; it does not reimplement them.
package methods
