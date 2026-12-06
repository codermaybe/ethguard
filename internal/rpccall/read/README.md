# Read orchestration

This module owns one invocation between the source pool and its compiled `adjudication.ReadPlan`. It freezes membership, prepares and snapshots requests, establishes the required reference, gathers and admits source results, then finalizes and projects one decision. The preparation stage preserves Prepare → Reference → PrepareWithReference → FreezeParams order.

One `[]memberSlot` in frozen member order owns the source state. A single processing slot covers JSON validation, method processing, same-source binding and complete unknown-member extraction. Default canonical execution then replaces the original successful result body with the shared immutable canonical value. Communication facts and method judgments survive this replacement; per-source provenance stays independent. Protocol errors retain the error capabilities and data required by their contract and are a separate retention cost.

`Decision.Prepared` and the wire parameters borrow the same immutable frozen snapshot. Admission reads its semantic JSON with `json.Number`, so caller marshalers and numeric conversion cannot make validation observe a different request. Explicit source capture has a separate retention contract. Ordinary reads retain complete unknown-member samples within the declared receive and structure limits. Only final Core supporters contribute extensions after a successful main resolution.

Incremental evaluation consumes saved results without running method hooks or constructing delivery bodies again. Early completion freezes votes, representative selection and the eligible extension source set. Remaining I/O is joined for cleanup, truthful attempt metadata and independent health settlement before final delivery.

The aggregator does not interpret Ethereum schemas, own connections, choose another quorum algorithm or retry raw hooks after canonical failure. Internal processor errors remain distinct from provider faults.

See [module topology](../../../docs/design/codebase-topology.md), [method contracts](../../../docs/design/method-contracts.md) and [verification](../../../docs/design/method-verification-pipeline.md) for the complete contracts.
