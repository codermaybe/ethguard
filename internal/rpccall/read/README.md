# Read orchestration

This module owns one invocation between the source pool and its compiled `adjudication.ReadPlan`. It freezes membership, snapshots caller inputs once, validates complete JSON, prepares the owned semantic request, establishes the required reference, freezes final wire parameters, gathers and admits source results, then finalizes and projects one decision.

One `[]memberSlot` in frozen member order owns the source state. A single processing slot validates the complete JSON once, then shares its immutable checked view with method processing, same-source binding and complete unknown-member extraction. Only after those consumers finish may canonical, scalar, local and eth_call routes release the original body in favor of saved processing results. Communication facts and method judgments survive this replacement; per-source provenance stays independent. Protocol errors retain the error capabilities and data required by their contract and are a separate retention cost.

All request-side semantic decisions, including pending and reference establishment, consume owned JSON rather than caller Go types. `Decision.Prepared` and the wire parameters borrow the same final immutable snapshot. Admission reads its semantic JSON with `json.Number`, so caller marshalers and numeric conversion cannot make validation observe a different request. Explicit source capture has a separate retention contract. Ordinary reads retain complete unknown-member samples within the declared receive and structure limits. Only final Core supporters contribute extensions after a successful main resolution.

Incremental evaluation consumes saved results without running method hooks or constructing delivery bodies again. Early completion freezes votes, representative selection and the eligible extension source set. Remaining I/O is joined for cleanup, truthful attempt metadata and independent health settlement before final delivery.

The aggregator does not interpret Ethereum schemas, own connections, choose another quorum algorithm or retry raw hooks after canonical failure. Internal processor errors remain distinct from provider faults.

See [module topology](../../../docs/design/codebase-topology.md), [method contracts](../../../docs/design/method-contracts.md) and [verification](../../../docs/design/method-verification-pipeline.md) for the complete contracts.
