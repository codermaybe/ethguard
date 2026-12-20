# RPC data contracts

This module owns public Request, Response, Observation, Decision, source summaries, write results and evidence. It also owns protocol error views, immutable-value copies, request-shape validation and pure JSON/quantity helpers. It does not assemble plans, resolve observations, run adjudication or depend on internal execution packages.

Execution mechanisms belong to internal/rpccall/adjudication; method semantics and plans belong to internal/rpccall/methods. Callers and object modules share the public data contracts directly without importing either execution owner.

See [execution flow](../docs/design/README.md), [method contracts](../docs/design/method-contracts.md) and [response aggregation and delivery](../docs/design/response-aggregation.md).
