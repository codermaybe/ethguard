// Package ethguard provides native Ethereum RPC reads, writes, and atomic
// subscriptions using audited ethapi models and explicit CallResult evidence.
// It validates provider data and compares answers at a common block reference
// across a fixed set of sources. Corroboration is provider-backed evidence;
// it does not establish Ethereum consensus or independent finality.
//
// Dial creates a lazy client from endpoints. Open accepts Config for named
// sources, chain identity, and shared Logger/Recorder observers. LoadConfig
// reads strict static YAML before runtime observers are assigned. Calls use
// their context for their total waiting boundary. Close joins owned work.
//
// Status returns a memory-only source and subscription snapshot. WithResult
// and WithSourceEvidence attach bounded, per-call evidence collection to a
// context. Native subscriptions deliver atomic Retracted and Appended paths.
//
// Applications using go-ethereum types and bind/v2 can use the ethadapter
// package. It shares the same execution owner and adds type conversion and
// channel delivery; a retraction terminates a channel stream with
// ErrReorgDetected. Core acceptance is defined by ethapi and method validation,
// with cryptographic calculations isolated behind internal boundaries.
package ethguard
