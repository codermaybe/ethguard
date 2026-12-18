# RPC execution engine

This module owns ReadEngine, ReadPlan, Basis, Outcome and generic adjudication. Strict, Median, Local and CallRevert implement the same Process, Evaluate and Judge contract; Resolve validates their outcomes. Registered engines also retain Forwarded semantics in single-source mode. A SlotObservation holds payload-free source facts and an opaque engine value. The module also handles winner extension collection. Dedicated broadcast adjudication lives in broadcast. Its algorithms consume public rpc data contracts.

internal/rpccall/methods assembles registered method plans. The read coordinator can explicitly select a Forwarded plan, while public Client.Call checks method authorization. internal/rpccall/read coordinates collection and execution; internal/chainpath can consume the shared engine while retaining its own HeadReader and HeadCodec ports.

Unknown members are extracted as complete original JSON value tokens after each source passes official shape validation and method binding. Final extension collection accepts only supporters of a successfully resolved Core and groups equal paths and exact bytes with their actual sources. Generated response shapes own official membership.

Strict plans can compare canonical bytes or a key supplied by the checked processor. Median and Local remain Selected. Evaluate and Resolve consume the saved observations, and the winning value is copied for delivery. Normalize remains available to the public Client helper and diagnostic tools.

ResolveObservations is the standalone raw replay entry: it freezes the caller request once under the independent JSON safety limits before processing any sources. Input freezing errors return directly, without fabricated source failures. It does not look up a method plan, supply defaults or establish references. Callers already holding a prepared FrozenRequest pass its semantic Request directly to Process and resolve the saved slots, without refreezing it. Response documents retain their independent complete safety gate before method processing.

See [execution topology](../../../docs/design/codebase-topology.md), [method contracts](../../../docs/design/method-contracts.md) and [result delivery](../../../docs/design/return-value-design.md) for the complete current contracts.
