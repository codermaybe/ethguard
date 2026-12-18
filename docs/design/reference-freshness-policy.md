# Reference and freshness contract

Status: November 29, 2026. Current design and implementation contract following beta.4; release verification must be run against the final changed commit.

## Request semantics

Moving `latest`, `safe`, and `finalized` references retain their requested level. Explicit heights retain the height while establishing block identity; explicit hashes retain their identity and canonical requirements. Reference failure does not send a business request against an unrelated block. An invocation fixes its accepted reference while subsequent method work runs. Independent calls do not implicitly share a snapshot.

Reference support uses the construction-time source set and fixed threshold. Unreachable or lagging sources stay in the denominator. A Forwarded business pin requires a frozen singleton with Floor=0, Accepted evidence with Basis=1 and Required=1, exactly that full source identity in Participants and Support, no rejected source, and a valid block hash. Height zero is valid genesis evidence. Multi-source reads never downgrade. Standalone AnchorBlockHash, AnchorBlockHashForTag, and AnchorBlockHeight accept only Corroborated evidence and return the same invocation's reference evidence through CallResult.

## Highest supported common block

Within current valid observations for the requested tag, choose the highest block whose verified ancestry has enough distinct source support. With three sources and a two-vote threshold, 103/102/101 on the same verified path selects 102; 120/100/100 selects 100. A source reporting a very high tip cannot veto a valid majority. Equal heights with different hashes are different blocks. Ancestor object supply does not create another source support vote.

The shared `internal/chainpath` algorithms consume frozen member identities, the required support count, and verified paths; they return the highest supported node or report that none is available. They depend only on the standard library and know no business methods, transports, or Pool implementation. Methods declare semantic reference requirements, bind their parameters/results, and adjudicate their content. Runtime owns observations, missing-ancestor requests, witnesses, I/O, cancellation, budgets, and retries. RPC and continuous subscriptions reuse path identity and one-vote-per-source rules while preserving distinct lifecycles.

Header admission supplies the verified hash and height directly. Provider metadata, whitespace and wire spelling do not split an identity group. Representative source bytes and that same source's proof remain separate from identity and ancestry witnesses; another supporter cannot donate proof. Without a supported path, admitted tips still determine candidate support, shortage or conflict under the shared Strict/resource rules. Local unknown observations can prevent a conclusion, but cannot repair an already decisive split. Ordinary missing-parent supply contributes no vote; internal dependency failures invalidate establishment. No-answer, rejected-header and protocol-only rounds retain their distinct source and collection evidence.

Reference agreement does not automatically establish business content agreement, chain consensus, canonicality, finality, independent providers, or freshness relative to the entire network. Safe/finalized support must come from the corresponding tag; latest observations cannot stand in for it.

## Budgets, reuse, and boundaries

The caller context provides the total deadline. Alignment, fetches, business reads, and retries share that deadline instead of renewing it each round. With no caller deadline the implementation provides a finite internal fallback. There is no public CollectTimeout, implicit latest-to-finalized preset, max-lag selector, or TipTracking toggle.

Standalone queries authorize receive ceilings and freeze a new Basis. The shared runtime stage resolves that Basis and establishes each endpoint with call-local ceilings; StrictHeadEstablishment applies the requested purpose before recording the round's outcome. The stage does not repeat that concrete purpose check or rewrite the evidence's tag. An injectable read stage remains a separate trust boundary: its consumer rejects success without evidence, and request rewriting independently checks the declared tag and frozen Basis. Path and object binding still apply to dependent business data. A second reference attachment is rejected before another request. eth_blockNumber projects the established height without a second business fetch.

Reference collection freezes admitted heads and verified paths before joining outstanding requests. Heads first received during cleanup retain their exchange, raw answer and health accounting without entering support or dissent. Late parent lookups cannot extend a witness or revise the round's outcome. Caller cancellation before completion stops reference establishment, retaining the context category and cause alongside already admitted headers, source facts and captured bytes. Partial support cannot turn that cancellation into success or insufficient support. A source timeout alone is a source fact. Cancellation arriving only during cleanup cannot revise an already completed reference. Failed establishment never dispatches its dependent business read.

Validated immutable block contents may be cached. Treating a block as a currently supported reference requires current compatible source observations; stale votes cannot manufacture a majority. Once a candidate is chosen, do not chase each later tip and starve delivery. Range requests must preserve path membership throughout the range. Transaction identity and current inclusion are separate facts. Pending state and estimates retain their source-local semantics.

Methods supporting hash addressing bind to the accepted hash. A method requiring numeric addressing must preserve its declared binding/confirmation contract; checks before and after a request must not be described as an atomic remote snapshot. A reference module replacement must not require rewriting each business method.

## Observation

The pool does not sample block heights or gate members by tip lag. Its health snapshots retain `TipHeight` and `TipObservedAt` as zero values for compatibility. Multi-source references use the requested tag and the verified paths observed during this call. Status/logging never start tip polling or active probes. Real execution may fetch headers, ancestors, content, or reconnect to complete an actual request. Source health is observation, not a replacement for reference evidence. The public method returns only when its declared safety conditions hold or returns an explicit failure after permitted recovery is exhausted.
