# RPC execution engine

This module owns ReadEngine, ReadPlan, Basis, Outcome and generic adjudication. Strict, Median, Local and CallRevert implement the same Process, Evaluate and Judge contract; Resolve validates their outcomes. Registered engines also retain Forwarded semantics in single-source mode. A SlotObservation holds payload-free source facts and an opaque engine value. Unknown-value storage and merging belong to internal/rpcschema/response, not adjudication. Dedicated broadcast adjudication lives in broadcast. Its algorithms consume public rpc data contracts.

internal/rpccall/methods assembles registered method plans. The read coordinator can explicitly select a Forwarded plan, while public Client.Call checks method authorization. internal/rpccall/read coordinates collection and execution; internal/chainpath can consume the shared engine while retaining its own HeadReader and HeadCodec ports.

internal/rpcschema/response owns generated official membership, complete unknown-token extraction, measurement, independent copies and exact path/byte merging. The read coordinator controls extraction after official validation and binding, then supplies only final eligible supporters of a successfully resolved Core. Adjudication supplies the validated Outcome, not extension qualification or storage. Its existing response.CanonicalDocument dependency remains the canonical-byte ownership boundary.

Strict plans can compare canonical bytes or a key supplied by the checked processor. Median and Local remain Selected. Evaluate and Resolve consume the saved observations, and the winning value is copied for delivery. Normalize remains available to the public Client helper and diagnostic tools.

ResolveCandidates accepts payload-free source facts and already admitted, deterministically ranked CandidateGroups from reference identity comparison. It reuses the same Strict/resource conclusion and Outcome validation as Resolve, without a processor, canonical JSON identity, or delivery material. The identity owner retains source bytes and same-source proof separately.

ResolveObservations is the standalone raw replay entry: it freezes the caller request once under the independent JSON safety limits before processing any sources. Input freezing errors return directly, without fabricated source failures. It does not look up a method plan, supply defaults or establish references. Callers already holding a prepared FrozenRequest pass its semantic Request directly to Process and resolve the saved slots, without refreezing it. Response documents retain their independent complete safety gate before method processing.

See [execution flow](../../../docs/design/README.md), [method contracts](../../../docs/design/method-contracts.md) and [response aggregation](../../../docs/design/response-aggregation.md) for the current contracts. The [registered plans](../../../docs/reference/method-rules.md) list each method's resolver and comparison key.
