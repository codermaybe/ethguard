# RPC method ownership

Each registered read method owns its RPC name, ReadPlan, strict response preparation and request binding in its own method file. One enumerable spec inventory produces Specs, Catalog and RegisteredNames. Per-method adapter, alignment and notes describe independent facts; registration, read authorization and algorithm labels are not maintained as a second handwritten policy table. Public signatures remain on root Client and ethadapter.Client.

Methods reuse object integrity and canonical representation from internal/ethobject, generated models from ethapi, and scalar/JSON primitives from internal/rpcschema/codec; concrete official projection comes from internal/rpcschema/response. A method does not call another method's private preparation. Unknown members never repair missing or invalid official fields.

Transactions require the fields declared by their concrete response shape; missing timestamps are not derived. The in-block method also enforces its mined-only binding rule. Each plan declares one ReadEngine for processing, evaluation and adjudication; canonical plans carry no raw admission or encoding fallback. Normalize remains an independent comparison-key function for public helpers and diagnostics. A normalizer key is not an admission verdict, and canonical processing does not authorize silent changes to fault phases or source health.

Current knowledge ownership and route assembly: [topology](../../../docs/design/codebase-topology.md). Whole-key rules, algorithm protection and open acceptance-domain issues: [method contracts](../../../docs/design/method-contracts.md). Registered behavior and exact generated index are checked through [verification](../../../docs/design/method-verification-pipeline.md).

FeeHistory, AccessList and Log object owners retain generated ethapi values rather than parallel official-field models. Private comparison-key views retain their own algorithm semantics; sharing a model does not remove method-specific required/null, exact-key, ratio or request-binding checks.

Runtime validates unique method names, declaration composition, engines and supported workloads once when installing its private plan table. PlanFor queries the same inventory by name and instantiates only the matched factory; its mutable declaration slices and parameter-preparation descriptor are never shared across callers. Direct ExecutePlan inputs remain independently validated before preparation or I/O, alongside method matching, dynamic limits and transport capabilities.
