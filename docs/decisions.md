# Decisions

> 2026-11-29 当前接口以 [DX 开发者体验合同](design/developer-experience.md) 为准。下列编号记录保留历史决策；0066/0067 的 EthClient、旧构造 With*、隐式 finalized preset 与观察者覆盖优先级已由本轮收束取代，不是现行用法。

This is the historical decision/ADR archive. IDs, dates, original judgments and supersession records remain intact. An Accepted or Implemented status describes that decision at the recorded time; it is not a live inventory or an instruction to restore an older implementation.

Current contracts are indexed in [the documentation guide](design/README.md). Read the current contract for behavior, ownership, open choices and implementation gaps; use this archive for rationale. The 2026-11-17 documentation checkpoint consolidates the following former documents without changing executable behavior:

| Historical document | Current owner |
| --- | --- |
| resolver-seam-contract.md | [Execution and module topology](design/codebase-topology.md) |
| acceptance-thresholds.md, business rules | [Method contracts](design/method-contracts.md#2-固定成员与裁定门槛) |
| acceptance-thresholds.md, reference rules | [Reference/freshness](design/reference-freshness-policy.md#2-finalized-候选与确认) |
| transaction-semantic-matching.md | [Method contracts](design/method-contracts.md#5-独立交易的有限兼容与对象合同) |
| capture-golden-contract.md, external-rpc-test-framework.md, tooling.md | [Verification and evidence](design/method-verification-pipeline.md) |

Historical paths below identify the documents used at the time; their original contents remain in Git. Public generated business types and the third processor (single receipt) are current facts recorded by the live contracts, not reasons to rewrite old observations or replay previous migration stages. Pending F1/S1 choices now live in their formal owners rather than unversioned temporary notes.

## 0001. Method-aware aggregation

Status: Accepted

EthGuard will classify RPC methods and apply method-specific normalization and
resolution policies. It will not use raw JSON equality or one universal quorum
algorithm.

Reason: Ethereum RPC methods differ in determinism, block dependence, and
provider-local behaviour.

## 0002. Transparent fallback is not corroboration

Status: Accepted

Unknown or unsupported methods may use a default low-level RPC forwarding path,
but their results are marked `Forwarded` rather than `Corroborated`.

Reason: broad method coverage is useful, but silent claims of cross-source
corroboration would be misleading.

## 0003. Transaction management is out of scope

Status: Accepted

EthGuard may aggregate and classify RPC observations used when preparing a
transaction, including gas estimates, fee data, and transaction counts. It
does not optimize fees, allocate nonces, sign transactions, manage transaction
queues, retry broadcasts, or create replacement transactions.

Reason: those behaviours require account-local mutable state and application
policy. Mixing them with RPC response corroboration would make the security
interface larger and its guarantees harder to explain.

## 0004. One configuration model

Status: Accepted

Programmatic construction and YAML loading produce the same `config.Config` and
use the same defaults and validation before client construction.

Reason: separate configuration paths can silently produce different security
behaviour.

## 0005. Thin facade, per-method policy files

Status: Accepted

The root package stays a fixed three-file facade: `client.go` for construction
and lifecycle, `call.go` for the generic call pipeline, and `eth.go` for typed
convenience wrappers. Method semantics live in `rpc/methods`, with one file per
corroborated method named after the method (`eth_chainid.go`,
`eth_getblockbyhash.go`). Typed wrappers decode results through the owning
policy's normalization instead of private parsers.

Reason: per-method files at the root would grow without bound and duplicate
semantic decoding already owned by policies. Naming files after methods keeps
navigation direct as the policy set grows.

Amendment: the root facade gains `anchor.go` (the replaceable anchoring
strategies behind moving-tag reads, see decision 0007) beside the four files
above; construction, calling, typed wrappers, and error re-exports remain
where they were.

## 0006. Quorum semantics and participation-shrinking defense

Status: Superseded as default direction by 0028/0029/0050 (historical record below)

> 现状：本条描述的“默认全体有效回答一致”不再是默认方向。默认固定多数
> `Q = max(H, floor(N/2)+1)` 见 0028，默认 `H=2` 见 0029；调用方面向的
> mode/floor/运行时切换面按 0050 进入 T07 退役，固定成员与分母安全约束保留为
> 内部不变量。实现以 `rpc/adjudicate.go` 与 `rpc/strict.go` 为准。

Strict corroboration comes in two modes. The default requires every valid
response to agree, with at least two respondents: a single uncorroborated
response is marked `Selected`, never `Corroborated`. `WithQuorum(n)` relaxes the
first clause only: the winning cluster must hold at least `n` sources AND a
majority of the whole fan-out — measured against every attempted source, not
just survivors.

Reason: measuring the majority against survivors lets an attacker knock
honest sources offline until only colluding voices remain; measuring against
the full fan-out makes knocking honest sources out self-defeating, so forging
agreement requires corrupting more than half of the fleet. The floor `n` must
be sized above the number of sources that could be compromised together.
Ties and unmet quorums always return conflict evidence, never a guessed
winner; the winner inside evidence is chosen deterministically (cluster size,
then canonical key). Normalization failures ride on `Decision.Faults` instead
of vanishing.

Deliberately open: weighted voting, provider-independence scoring (same-
operator endpoints count as separate votes today), adaptive quorum.

## 0007. Anchored reads establish a corroborated block reference first

Status: Accepted (spike implementation shipped; refinements open)
> 生效范围说明：本条 0007 的锚定机制与新鲜度门思路保留；其中“可注入自定义
> AnchorResolver”“跨调用 anchor 缓存（CachedAnchor/TTL）”两段已分别被
> 0026/0036/0037 取代：引用建立为库拥有，`WithAnchorResolver` 与正 TTL 缓存
> 仅作迁移错误保留，不再是可用扩展面。`WithTipTracking`/`WithFinalizedAnchoring`
> 仍为可用选项，实现以 `client.go`/`anchor.go`/`pool/tip.go` 为准。

Methods whose answers depend on chain state at a moving tag (`latest`,
`safe`, `finalized`) must not be compared across sources at their natural
heads. Their policies rewrite the moving tag to a corroborated block hash before
fan-out (`rpc.Anchored`), so all sources answer for identical state and
disagreement becomes meaningful evidence.

The anchor itself is established through the ordinary corroboration pipeline:
a latest-block query is fanned out and accepted only under the same strict
corroboration as any other read. The anchor policy is deliberately unanchored, so
establishment cannot recurse. Explicit numbers and hashes pass through
untouched; `pending` passes through because anchoring an unfinalized tag
would silently change its meaning.

Reason: without a shared reference, multi-source agreement is noise and
multi-source disagreement is false alarm — proxyd's production tag-rewrite
list confirms which methods need this treatment.

Deliberately deferred: conservative selection over divergent heads (common
ancestor, lowest safe/finalized) — today divergent heads fail the call with
conflict evidence instead of picking a winner; anchor caching across calls;
per-call anchor freshness bounds.

Amendment (anchor strategy seam): how a block reference is chosen is a
replaceable strategy, `ethguard.AnchorResolver`, injected with
`WithAnchorResolver`. The default implementation (`StrictHeadAnchor`) keeps
strict latest-head corroboration and rides the ordinary aggregation flow —
collect, resolve, record one event under the fixed `anchor` label — through a
dedicated aggregator whose registry holds only the unanchored head policy.
The deliberately deferred refinements above are future implementations of
this same interface, not edits scattered through client orchestration.

Amendment (conservative selection, opt-in): `WithFinalizedAnchoring()`
selects `FinalizedHeadAnchor`, pinning the reference at the lowest finalized
height that stays within the freshness bound (default 32 slots behind the
fleet's lower-median reported finalized height — a median-class reference,
because the heights are provider-reported and a minority lying about height
must not vote honest views out of the selection). The reference is what
providers report, not an Ethereum-consensus fact: safety rests on source
trustworthiness and cross-source consistency, never on a proof of on-chain
finality. The lower-median reference prevents an inflated outlier from excluding
honest views. A low-reporting source can still drag the pin backward within
the freshness bound; a pin supported by only that source remains `Selected`.
These rules do not make a colluding majority harmless. A fork
at the pinned height (two hashes for one height) fails closed with conflict
evidence; one uncorroborated pin is `Selected` class — bounded by the
freshness bound, and safe only under the source-trust assumption above. The
strict latest-head resolver remains the default until a consumer validates
the conservative path; both are interchangeable without touching call
orchestration. Still deferred: anchor caching / freshness TTL (same seam),
pool-side tip tracking as a freshness eligibility gate for all reads.

Amendment (freshness eligibility gate): `WithTipTracking` enables low-rate
block-tip sampling inside the pool (default 10s, riding the ordinary
collection path so probes share connections, chain-ID checks, and health
accounting) and a freshness gate that skips fan-out sources trailing the
fleet's reference height by more than the bound (default 32 blocks). The
reference is the lower median of sampled tips, not the maximum: a minority
of providers lying about their height cannot move it, extending the
participation-shrinking defense of decision 0006 to eligibility — a height
lie cannot vote honest sources out of the fan-out. Probes bypass the gate so
a fully stale fleet can always refresh its own picture; per-source cooldowns
still apply, and recovery is readmission by the next probe after catching up.
Tips ride `Health().TipHeight` for observability; sampling is opt-in and the
zero value keeps prior behavior.

Amendment (anchor reference caching): `WithAnchorCaching(ttl)` wraps any
resolver in `CachedAnchor`, sharing one establishment across every
moving-tag read inside the window — an anchored call costs one fan-out
instead of two. Failures are never cached; concurrent misses serialize on a
single establishment. Safety note: over conservative finalized selection the
pinned block is irreversible, so caching cannot regress safety; over strict
latest-head selection the TTL bounds how far behind the chain reads may
land, making freshness sizing a caller decision rather than a library
secret.

## 0008. One event per decision over a dependency-free seam

Status: Accepted

Observability enters through `ethguard/observe`: a `Recorder` receiving
exactly one `DecisionEvent` per aggregate decision — method, status class
(`corroborated` / `selected` / `forwarded` / `failed`), conflict flag, fault
count, per-source attempts with RTTs, total duration. Per-source attempts are
folded into the decision rather than streamed separately, so log and metric
volume scales with decisions, not fleet size. The core package imports
nothing outside the module; the Prometheus client lives behind
`ethguard/observe/prometheus`, whose collector applications register into
their own registry (or serve via its built-in handler). Hosts wire a sink at
construction: `WithRecorder` for custom or Prometheus sinks, `WithLogger`
for a one-record-per-decision slog adapter (Debug for clean successes, Info
when faults rode along, Warn on conflicts and failures).

Reason: a library must not dictate logging or metrics infrastructure, but an
aggregation layer without per-decision evidence is unauditable. A single
neutral event type keeps every sink equivalent; anchoring establishment is
emitted under the fixed literal `anchor`, keeping label cardinality bounded
by configuration. Source labels use configured display names, never
response data.

This seam supersedes the previously reserved `metrics/` placeholder and
inherits its two standing constraints: the recorder is passive — receiving
copies, never pool-owned health state or authority over eligibility and
aggregation decisions — and disabling it must not change any security
decision (the default sink discards everything).

## 0009. Classified sentinel errors at the public boundary

Status: Accepted

Every failure of an aggregate call wraps exactly one exported sentinel,
matchable with `errors.Is`, re-exported from the root package in
`errors.go`: `ErrNoEligibleSource` (fan-out impossible: nothing registered,
or all sources quarantined/cooling down), `ErrAllSourcesDown` (fleet
contacted, no transport-usable response), `ErrChainIDMismatch` (poisoned
identity), `ErrPoolClosed` (lifecycle), `ErrConflict` (disagreement or
unmet quorum), `ErrNoValidResponse` (responses arrived but none survived
normalization, including fleets of JSON-RPC error objects),
`ErrMalformedResponse` (a resolved value cannot be shaped at a typed
boundary such as `CallInto` or the anchor head). New classes may appear;
existing ones will not be removed or merged. Per-source causes stay
available on emissions and `Decision.Faults` alongside the class.

Reason: callers must branch on failure modes (retry a dead fleet? alarm on
conflict?) without parsing strings, and retrofitting classes after more
methods ship would break every consumer's error surface. The classification
is deliberately coarse — seven stable classes over the full pipeline — so
producers can adopt it without reworking their local error taxonomies.

Amendment to 0005: the root facade gains a fixed fourth file, `errors.go`,
holding only these re-exports; construction, calling, and typed wrappers
remain where they were.

## 0010. Health observations: windowed percentiles, throttle accounting, probe-driven recovery

Status: Accepted

The per-source monitor keeps, besides availability counters and the latency
EWMA: a bounded count-based window of recent successful RTTs (128 samples)
with nearest-rank P95/P99 estimates exposed on `HealthSnapshot`, and a
distinct counter for HTTP 429 responses, which still count as failures for
circuit purposes but are operationally different from being broken or
unreachable. Health probes and tip probes are the same mechanism: the
low-rate sampling loop observes established connections only (it never
dials — first contact stays caller-driven), bypasses cooldown circuits so a
recovering source is readmitted by the next probe instead of waiting out the
full cooldown against user traffic, and its successes reset the failure
circuit through the ordinary health path.

Reason: tail latency and throttling are the two signals operators ask for
first, and both are nearly free once responses are already flowing. Merging
probes with tip sampling keeps exactly one background loop whose rate is
bounded and whose side effects (health feedback) flow through the same
audited path as user traffic. Count-based windows keep memory bounded and
preserve the last known distribution for quiet sources.

Deliberately deferred: time-weighted decay of the window, agreement feedback
into scoring (designed in rpc-aggregation.md, not yet wired), per-source
request budgets derived from 429 rates.

## 0011. An ethclient-shaped adapter over the corroborated core

Status: Accepted

`ethguard/ethadapter` offers go-ethereum's client surface for the subset
backed by corroborated policies: `ChainID`, `BalanceAt`, `BlockByHash`,
`BlockByNumber`, `BlockNumber`, plus lifecycle passthroughs. Compatibility
is method-shaped, never interface-claimed — callers keep defining small
interfaces, and everything beyond the subset stays reachable via `Unwrap`
and the generic `Call`.

Semantics pinned by this decision:

- Moving references resolve through the configured anchoring strategy and
  its cache before fan-out; no adapter method ever fetches a moving tag.
- `BlockNumber` reports the height of the corroborated reference — a source-agreement
  override in the proxyd tradition, not one provider's tip.
- Typed decoding goes through exactly one owner, root `DecodeBlock`: it
  reconstructs header plus body like go-ethereum's own client (types.Block
  deliberately lacks a JSON unmarshaller), rejects hash-only transaction
  lists instead of silently dropping them, rejects uncle lists that contradict
  an uncle-free header, and — free with every response — rejects payloads
  whose wire hash disagrees with the computed header hash, so a consistently
  fabricated fleet cannot smuggle a self-inconsistent block past quorum.
  Responses upstream returns as JSON null map to `ethereum.NotFound`.
- Malformed-but-unanimous payloads die at this typed boundary as
  `ErrMalformedResponse`; malformed payloads that fail normalization earlier
  stay conflict/no-valid-response classes. Both are observable distinctions,
  not accidents of ordering.

Reason: switching cost is the adoption bottleneck for a corroboration layer;
the adapter removes it for the common read path while keeping every claim
honest. It also surfaced and fixed a latent bug: the previous
`Client.BlockByHash` decoded into `types.Block` directly, which silently
yields an empty block (no unmarshaller, unexported fields).

## 0012. Variable results resolve by robust selection, never Corroborated

Status: Accepted

Methods whose answers have no single true value at call time (gas prices,
fee estimates) resolve through `rpc.Median`: the fleet's lower median of
normalized integer values. The decision ceiling is `Selected` regardless of
how many sources agree — unanimity on a moving value is coincidence, not
corroboration of a deterministic truth, so it must never upgrade the class.
Outliers ride on `Reject` as spread evidence rather than vanishing or
triggering conflict; unparseable payloads ride as faults; a fleet with no
valid response fails as `ErrNoValidResponse`.

Reason: the lower median shares its manipulation bound with the tip gate's
lower-median reference — moving the answer requires buying more than half of
the fleet, and a lying minority only drags the result within its own rank.
Preferring the lower side keeps the bias conservative: when in doubt, the
cheaper estimate wins for fee observation, never an inflated one.

Deliberately deferred: weighted medians by source trust, spread thresholds
that fail closed when dispersion looks adversarial, trimmed-means variants.
The honest Selected ceiling matters more than any refinement until a fee-
sensitive consumer exists.

Deletion record (2026-11-04): the demo `rpc.SelectedPolicy` — the only
policy that resolved a single observation as `Selected` without any group
semantics — had no production caller and no registered method, so it is
deleted together with its specimen tests. The `Selected` ceiling itself is
unchanged: `rpc.Median` still resolves Variable groups to Selected at most,
and anchored reads may still report Selected evidence for a custom resolver.


## 0013. Local observations stand for their source alone

Status: Accepted

Methods whose answers describe one provider's own state (`net_peerCount`,
`eth_syncing`) resolve through `rpc.Local`: the first healthy source's
answer stands, deterministically in pool order, ceiling `Selected`, never
Corroborated. Support names only the consulted source — local answers are not
comparable, so no cluster semantics apply; differing answers across sources
are not dissent and must not read as conflict. Unparseable payloads ride as
faults while selection continues to the next healthy source.

Reason: inventing a fleet truth for provider-local state would manufacture
confidence that does not exist; selecting without comparing keeps the claim
honest. The known cost is inherited trust: health gates keep failing sources
out, but a live liar's local view cannot be cross-checked by definition.
Consumers needing conservatism over local state should consult several
sources themselves. Deliberately deferred: derivation strategies over local
answers (for example any-syncing conservatism), rotation across sources to
spread first-answer trust.

## 0014. Receipts corroborate as immutable content by full agreement

Status: Accepted

`eth_getTransactionReceipt` joins the deterministic-read group: strict
corroboration over the whole receipt object through the shared canonical-object
normalizer. The transaction hash addresses immutable content — no moving
tags, no anchoring, no freshness machinery; honest sources either hold the
identical receipt or the dissent is evidence. A null answer is an ordinary
answer: unanimous absence (the transaction has no receipt yet) corroborates like
any other value and maps to `ethereum.NotFound` at the typed boundary, the
convention `DecodeBlock` already applies to blocks and go-ethereum's own
client applies to receipts. A fleet split between null and a receipt is
conflict — mixed absence is the divergent-tip problem in receipt clothing;
excluding stale reporters stays a deferred liveness knob.

Typed decoding rides go-ethereum's generated `Receipt.UnmarshalJSON`, whose
required-field set (`cumulativeGasUsed`, `logsBloom`, `logs`,
`transactionHash`, `gasUsed`) therefore binds after corroboration: a
unanimous payload missing one dies at the typed boundary as
`ErrMalformedResponse` (decision 0011's malformed-but-unanimous class),
while a source omitting a field others include conflicts before any decode.
Root `DecodeReceipt` also gains the receipt-side analogue of DecodeBlock's
wire-hash check: logsBloom is derived from a receipt's logs by consensus
rule, so a payload whose bloom contradicts its own logs cannot be honest,
however unanimous the fleet.

Considered and rejected in the normalizer: folding JSON-null `logs` to an
empty array (the schema types logs as required-and-array; erasing the
difference would let a schema-violating source corroborate an honest one),
and dropping null-valued fields wholesale (a source nulling a required
field would then corroborate a populated one, and the raw winner's quirk
would decide whether the caller hits a decode error — comparison and decode
must not disagree that way).

The landing also pinned the normalizer placement line: `rpc` keeps the one
normalizer true of any JSON (`CanonicalJSON`); every Ethereum wire shape is
canonicalized in `rpc/internal/wire/normalize.go`, and the 0x/hex conventions
never leave that directory.

Reason: receipt watching is the deposit-monitoring scenario's core read,
and it needs no new strategy — exactly why it lands first in the
method-batch queue. Deliberately deferred: `eth_getBlockReceipts` batching,
receipt-presence liveness exclusion, and reading the bloom check as more
than payload integrity (it catches self-inconsistent fabrication, not a
fleet that fabricates coherently — that remains quorum's problem).

## 0015. Method batch: the remaining template-shaped reads

Status: Accepted

Eight methods land in one complete batch (decision 0005's three touchpoints
each), chosen because none needs a new resolution semantic:

- Immutable content, strict corroboration over the whole payload:
  `eth_getTransactionByHash` (null → `ethereum.NotFound`, matching the
  receipt convention; a fleet split between null and an object is
  conflict; a corroborated pending transaction is an ordinary corroborated object),
  and `eth_getBlockReceipts` over the whole receipts array (a block hash
  determines its receipts fully; unknown block → NotFound; per-receipt
  required fields and bloom checks bind in `DecodeReceipts`).
- Anchored state reads — numbers and hashes pass through untouched, moving
  tags rewritten: `eth_getTransactionCount` (quantity),
  `eth_getStorageAt` (hex data; the storage key passes through, the tag at
  position 2 is rewritten), `eth_getCode` (hex data; "0x" is valid data —
  an EOA's code — which is why data reads do not share the quantity
  normalizer: `normalizeHexData` is a new class).
- Variable: `eth_maxPriorityFeePerGas` rides the Median strategy exactly
  like `eth_gasPrice`.
- Local: `net_listening` rides `rpc.Local` exactly like `eth_syncing`.
- Strict, decimal: `net_version` spells the chain identity in its legacy
  decimal encoder, numerically compared and cross-spelling tolerant —
  deliberately NOT reconciled with `eth_chainId`'s hex form. They are
  separate wire encoders; a divergence between the two methods is a
  provider's bug worth exposing, and cross-checking them would be
  derivation over corroborated answers, which stays unwired.

`DecodeTransaction` adds the transaction-side analogue of DecodeBlock's
wire-hash check (the recomputed signature hash must equal the wire hash)
and rejects unsigned payloads; the adapter reports `isPending` from the
wire block number's presence, keeping go-ethereum's `(tx, pending, err)`
shape. Deliberate deviation from ethclient: the sender is not cached from
the server's `from` field — callers derive it with `types.Sender` when
needed; the server-provided `from` is unverified context, and caching it
would lend it the authority of a derived fact.

The adapter decomposes `rpc.BlockNumberOrHash` into a plain string
reference before fan-out: the object wire form would carry a moving tag
past the anchored rewrite unrewritten, turning the read into inevitable
dissent.

Reason: these eight complete the cheap half of proxyd's rewritten-method
table. Every remaining candidate needs a design pass first —
`eth_call` (revert-as-answer semantics), `eth_getLogs` (set comparison over
anchored ranges), `eth_estimateGas` (execution errors meet anchoring),
`eth_feeHistory` (variable arrays over moving ranges), `eth_blockNumber`
(moving-tag head semantics). Deliberately deferred: the `*AtHash` adapter
variants (trivial once wanted), `eth_blobBaseFee` (same Median shape, no
demand yet).

## 0016. Presence splits fail closed until staleness is provable

Status: Accepted

The live soak fleet (2026-09-05, chainlist mainnet) produced a stable
specimen of a divergence class the error taxonomy had only theorized: a
major public endpoint answers null for a minutes-old finalized block that
the rest of the fleet holds. Every immutable-content read — blocks,
transactions, receipts, block receipts, and the blockNumber derivation —
therefore shows the same shape in the wild: N-1 sources return the object,
one returns null, and strict corroboration fails closed as conflict.

The ruling has two halves:

- The comparison layer is unchanged: null stays an ordinary answer, and
  mixed presence remains conflict. A null meaning "not yet" is
  indistinguishable from a null meaning "never" at comparison time, and no
  fleet-internal evidence separates them without adding a trust assumption.
- The accepted liveness mechanism, when wired, is a provable-stale
  classification: a source answering null for content at height H while
  its sampled tip height exceeds H cannot honestly lack that content — it
  is stale, with evidence, in the same sense FinalizedHeadAnchor already
  excludes lagging reporters. The predicate trusts the majority cluster's
  claimed height only where quorum already trusts the majority, so the
  threat model does not move. Until that mechanism lands, fail-closed
  stands.

Reason: five call sites repeating one fail-closed behavior is one design,
not five — the soak turned the deferred liveness knob from a philosophical
choice into a computable predicate. Deliberately deferred: the wiring
itself (one shared policy option across the immutable-content methods),
and any timeout- or age-based staleness heuristics, which would trade
verifiability for a clock.

## 0017. Method batch: execution, logs, and fee history

Status: Accepted

Four methods land in one complete batch (decision 0005's three touchpoints
each), implementing the 2026-09-04 rulings on top of the anchor decorators:

- `eth_call` corroborates as behavior, not content: a unanimous execution
  failure is a corroborated observation — the decision value carries the
  revert envelope — a split between results and reverts is conflict, and
  the content inside errors stays out of scope, realized by collapsing
  every revert-class payload to one comparison key so benign
  client-to-client wording differences cannot fake dissent. The revert
  classifier accepts code 3 (legacy parity) and -32000 with a revert
  message; geth's own client-side codes (-32002 timeout, -32003 response
  too large, -32603 panic) and every other protocol error ride as faults,
  never as execution observations. The block tag at position 1 is
  rewritten to the corroborated reference. The adapter boundary surfaces a
  corroborated revert as `RevertError` carrying message and data as
  unverified provider context — the standing decision 0015 gives the
  server-provided `from` — while the corroboration claim stays on the
  decision evidence.
- `eth_estimateGas` is anchored + Median and never claims Corroborated
  (ruling 2026-09-04). Sources whose estimation fails ride as faults; a
  fleet that unanimously fails fails as no-valid-response, so a revert is
  never laundered into a number. The adapter always sends the block tag
  explicitly so the pin applies, a deliberate deviation from geth's own
  client, which omits it.
- `eth_getLogs` corroborates by full agreement over the whole log array once
  the range is pinned (analysis 2026-09-04): logs are chain-ordered, so
  the canonical-object normalizer erases benign encoding differences and
  whatever still differs is dissent. The filter object carries the range
  in fromBlock/toBlock fields, not parameter positions, so the rewrite is
  height-field-shaped (`rpc.WithAnchorHeightFields`): moving tags become the
  corroborated height and absent bounds are defaulted to it — a provider's
  implicit latest is a moving tag in field clothing. blockHash pins pass
  through; blockHash mixed with a range field is rejected in Prepare.
  Deliberately deferred: payload cost (singleflight territory), and
  pruned-node gaps, which fail closed as dissent pending an eligibility
  ruling — the same shape as decision 0016.
- `eth_feeHistory` corroborates by full agreement over the pinned range. The
  wire form forced a new anchor shape: newestBlock is a BlockNumber, not
  a BlockNumberOrHash, so a 32-byte hash cannot ride the wire — the tag
  is rewritten to the corroborated reference's height
  (`rpc.WithAnchorHeight` over `AnchorHeightProvider`), with the height
  derived from the same establishment response as the hash at no extra
  fan-out. Cross-client rounding of the reward percentiles is the batch's
  only liveness gate; until the soak measures it, rounding differences
  fail closed as conflict.

Reason: this batch completes the corroborated surface relative to proxyd's
rewritten-method table and the local/variable/identity groups — every
remaining unregistered method is deliberate (`eth_blockNumber` derivation,
P13). The open gates are soak-shaped, not design-shaped: provider error
shapes for eth_call's classifier, getLogs payload cost and pruned-node
eligibility, feeHistory percentile rounding, and first soak rows for the
new wire forms in `wire-forms.md`.


## 0018. Common references behind an unchanged ethclient-shaped interface

Status: Accepted (2026-09-06)

`ethadapter` is the primary client for supported methods. No public method
signature or caller-managed anchor/confirm/read sequence is introduced.
Deterministic adapter reads must be corroborated before returning values;
advanced root Call retains Selected decisions for diagnostics and explicit use.

Finalized reference establishment separates candidate selection from
confirmation. Observe the initial eligible fleet once, filter excessive lag
against the lower median, and select one common height. Default mode requires
all initially fresh valid views (at least two); configured quorum additionally
uses the original participation count, including failures, as the majority
denominator. In quorum mode choose the highest candidate covered by enough
fresh views. Same-height observations can be reused. Query higher-reporting
sources at the candidate height only when needed; reject wrong-height answers.
No retry loop chooses successively older candidates or shrinks support after
confirmation failures. Per-collection timeouts cover both rounds.

Reference evidence records origin, number, hash, original participants,
supporters, rejects and faults. A finalized supporter must both report finalized
coverage of the candidate height and agree on its hash. This is provider-backed
evidence, never a proof of on-chain finality. Custom legacy resolvers remain
usable through automatic fleet confirmation; their origin is custom-reference.
Cache full evidence, copy mutable slices, and honor each waiter's context.

The internal reference module owns this workflow. Data decisions retain their
own evidence alongside Decision.Reference. No user must consume evidence to
avoid an implicit downgrade in an ethclient-shaped deterministic read.


## 0019. Complete block content is bound to the corroborated block identity

Status: Implemented (2026-09-20; `rpc/internal/objects/block.AdmitBlock` checks header hash, transaction trie root, withdrawals root, and uncle commitments; `DecodeBlockWithEvidence` re-checks at the typed boundary).

An interface returning a complete block must protect its required business
content, not only corroborate number and hash while returning an unchecked
body. Sources corroborate block identity; the returned content must match the
commitments in that block's header.

Decode RPC representations into protocol objects before computing commitments.
Do not hash raw JSON. Compute the header hash using Ethereum's header encoding;
check the ordered transaction trie root, withdrawals root where applicable,
and the uncle hash using complete uncle headers for historical blocks.
Required content that cannot be obtained or validated must not be silently
omitted from a successful complete-block response. Supplier-added metadata is
not automatically covered by these commitments; its treatment remains a
separate method-contract question.

Validate compatibility against real RPC responses for the same block via both
number and hash, covering transaction types, empty blocks, withdrawals and
historical uncles. Record missing/null fields and encoding differences.
Separately test replacements, omissions and reordering against unchanged
headers, and accept representation-only differences after protocol decoding.
Measure cost rather than assuming the checks have negligible overhead.

The current DecodeBlock path does not yet implement this contract: transaction
roots are not checked and withdrawals and complete uncle bodies are not
preserved. Existing method tables describe current behavior until updated by
implementation evidence. Pre-adjudication validation and invalid-answer handling are specified by
decision 0020; their implementation remains pending.

This decision does not introduce a light client, full block re-execution or a
new quorum threshold. Content-to-header consistency does not prove canonical
chain membership or finality, and does not remove the risk of sources jointly
fabricating block identity. Previously accepted cross-source comparison rules
remain in place until their replacement is explicitly specified.


## 0020. Method admission rules precede adjudication

Status: Implemented (2026-09-20; `aggregator.Aggregate` runs `AdmissionPolicy.Admit` before normalization and clustering; inadmissible answers keep their source in the voting denominator).

Each method defines request validation and response admission independently of
voting. Reject invalid request types, ranges, mutually exclusive arguments and
unsupported tags locally. Before an answer contributes support, validate its
required fields, types, lengths, ranges, request binding and applicable content
commitments. Distinguish missing, null and empty values explicitly.

Normalize only documented equivalent representations. Do not infer missing
fields, coerce types or loosen admission merely because multiple providers
return the same unsupported form. Live RPC compatibility evidence informs
explicit method-specific rules; it does not override them automatically.

An invalid answer contributes no support but its selected source remains in
that collection's quorum denominator. Adjudicate among admissible answers;
reject when the required support is unavailable. Record concrete failures;
future source-health or membership consequences are a separate decision.

Fields outside the protected method contract must not silently enter the
protected business result. Their preservation as evidence is covered by 0021.
Protocol conformance, content consistency and required cross-source
corroboration are separate conditions for methods claiming that guarantee.

## 0021. Uncertain preserves untrusted data from an individual invocation

Status: Implemented (2026-09-20; `ethguard.WithUncertain` context capture plus `internal/uncertain` collector; see 0034 for the API shape).

Uncertain is a byproduct of one invocation, attached to its outcome whether it
succeeds or fails. It is not another upstream RPC query and not mutable
client-wide "last response" state. It provides upstream data for compatibility
without interpreting its business meaning or guaranteeing its reliability.
Reading it does not change the main result's admission rules, status or error.

Group retained fields by field path. Each path holds an array of independently
wrapped source/value entries. Preserve separate entries even when values agree;
array order is stable and expresses no trust ranking. Do not normalize values,
coerce numbers or merge equal values. Explicit null has an entry with a null
value; a missing field has no entry for that source. No presence or reason
property is required. Request/reference context belongs to the invocation;
source outcomes and validation reasons remain in error/diagnostic evidence.

Also retain whole unaccepted responses that cannot be parsed or grouped by
field, in a separate source-associated raw-response collection. Preserve the
available raw data without repairing or interpreting it; malformed data must
not prevent access to Uncertain. The concrete representation of arbitrary raw
bytes remains an API choice. Existing transport/decode paths will need to be
checked for whether they expose the original data.

Uncertain does not promise complete collection: absence of an entry does not
prove that a field is absent at every provider. Preserve provider-specific
extensions and unaccepted/uncorroborated data that is available for retention.
A required field failing admission invalidates that source's answer; moving
it into Uncertain cannot turn the remaining object into a successful complete
result. Independent acceptance of a subset requires an explicit method
contract. Dissent is not proof of falsity and agreement within Uncertain is
not proof of reliability.

Exact Go types, field-path syntax, retention bounds and access through the
unchanged ethclient-shaped adapter remain to be designed. The suggested
Uncertain(paths ...string) spelling is not an accepted API signature.


## 0022. Preserve standard null semantics and adjudicate mixed answers normally

Status: Accepted design boundary (2026-09-07); implementation alignment pending.

For object-query methods whose response contract permits null, retain null as
a valid response. Block queries expose it as JSON null at the RPC boundary and
map an accepted null result to ethereum.NotFound at the ethclient-shaped
boundary, following Geth. Do not introduce a new absence classification, infer
why the provider returned null, repair it into an empty object or treat the
provider as unhealthy solely for this response. This is not a proof of absence.

The meaning of null is separate from selecting among multiple responses.
Default Strict rejects a mix of valid objects and null. Explicit quorum may
accept either cluster when the existing threshold is satisfied. A single
valid null remains Selected at best, and cannot bypass a typed read's required
corroboration. A null response neither ends collection early nor disappears
from comparison simply because another source supplied an object.

Retained unaccepted answers remain available through the Uncertain semantics
of 0021. Missing fields, malformed payloads and null where the method contract
disallows it remain admission failures, not equivalent not-found responses.

Current byNumber normalization rejects null; aligning it with this decision is
pending. ByHash already compares null but documentation must qualify conflict
behavior by Strict versus explicit quorum. No quorum threshold or default mode
changes in this decision. For permitted null/object splits, this decision
clarifies 0016: default Strict remains fail-closed, while configured quorum
uses its existing acceptance rule.

Reference: Geth v1.17.5 internal/ethapi/api.go GetBlockByNumber/GetBlockByHash
and ethclient/ethclient.go getBlock; execution-apis src/eth/block.yaml.


## 0023. Revert data protection precedes provider-error normalization

Status: Accepted design boundary (2026-09-07); equivalence rules, live validation and implementation pending.

Preserve upstream JSON-RPC code, message and data without arbitrary rewriting.
Separate transport/protocol failures from method execution errors. Only error
classes explicitly admitted by a method contract may participate in
adjudication; other retained raw errors may be provided through Uncertain.

For eth_call, compare execution outcomes at the same fixed block reference and
with the same execution parameters. Protect the revert bytes available for
business decoding. Equal messages must not hide different revert data, and
all revert-class answers must not be considered equivalent solely because they
indicate a revert. Do not preemptively equate missing data, null and empty
revert bytes.

Provider-specific code, message and envelope differences require real samples
before an explicit compatibility rule is accepted. Validate standard
Error(string), Panic(uint256), custom errors and empty reverts, alongside
upstream timeout/rate-limit errors that might otherwise be misclassified.
Establish whether identical bytes can be extracted reliably from different
envelopes and how differing or unavailable bytes affect admission and dissent.
No specific envelope equivalence or missing-data fallback is accepted here.

This revises the target boundary of 0017's behavior-only eth_call comparison.
The current implementation still collapses revert-class answers to one key;
that remains an implementation fact, not evidence that their data agrees.
Concrete normalization rules and the outward error representation remain to
be settled after validation. No code changes or live validation have occurred
as part of this decision.


## 0024. Standard method fields define the protected result

Status: Accepted design boundary (2026-09-07); per-method schemas and implementation pending.

Define protected method fields from applicable Ethereum execution API and
protocol rules, with explicit method, parameter and fork/version scope.
Missing required fields make a source's answer inadmissible. Protocol-optional
fields follow their specified conditions; optional does not mean universally
ignorable. Provider extensions outside the protected contract are retained
through Uncertain and do not create main-result conflicts solely because they
differ across providers.

Do not fill missing fields from other sources to manufacture a complete
admissible answer. This does not prohibit method-defined dependent requests,
such as retrieving uncle headers and validating them against commitments;
such acquisition is explicit and must satisfy the content contract.

Per-method field sets and compatibility rules remain to be enumerated and
validated. Current whole-object comparisons may still conflict on extensions;
this decision records the target behavior, not a completed implementation.

Required closing review: after all boundaries have been settled, compare the
complete design against the applicable Ethereum light-client rules. Pin the
specification version and relevant fork, and document applicable requirements,
conflicts, non-applicable rules and unresolved items with references. Include
trusted roots/checkpoints, header/content commitment binding, finality versus
optimistic state, freshness and missing-data behavior where relevant. Do not
infer light-client compliance merely from RPC compatibility or cross-source
agreement. The review is pending and does not authorize light-client adoption.


## 0025. Freeze the voting basis within one logical invocation

Status: Implemented (2026-09-20; `Client` snapshots corroboration mode, floor, and `pool.VotingMembers` via `internal/refcontext` at invocation start; finalized confirmation preserves the first-round denominator).

For a corroborated read, establish the voting membership and configured
admission thresholds at invocation start, before reference establishment.
Keep this basis through reference establishment, any confirmation, and the
business read. Timeouts, unavailable sources, invalid answers and cooldown or
freshness changes during the invocation do not shrink its voting denominator
or relax its support requirement. Refuse a result if the required support is
not obtained.

Voting membership is distinct from which members actually need to be queried
at a particular stage. Reusing evidence or requesting a subset for confirmation
does not create a smaller voting basis. A member cannot acquire extra votes
through repeated requests, and replacing an unavailable member cannot silently
change the invocation's voting set. Stage-specific evidence remains distinct;
support for a reference is not automatically support for a business value.

This governs the lifetime of the voting basis, not a new universal response
policy: Strict, explicit quorum, estimates and local observations retain their
method semantics. It does not require all configured sources to become voters,
select how membership changes between invocations, or introduce a fixed global
fleet. Those choices and the admissibility of cached reference evidence from
another invocation remain open.

Current Collect preserves its own selected emissions, and finalized
confirmation preserves the initial reference-round denominator. The full
reference-to-business invocation snapshot required here is not yet implemented.
Update and test these paths before describing the guarantee as available.


## 0026. Establish moving references afresh for each invocation

Status: Implemented (2026-09-20; no cross-invocation caching exists; `WithAnchorCaching` and a non-empty `anchor_cache_ttl` return migration errors citing this decision).

For the current design scope, do not reuse block-reference or business-result
caches across logical invocations. When a method needs a moving reference,
establish it through fresh upstream requests for that invocation, then hold
it fixed through that invocation's dependent reads. Explicit historical
references retain their method semantics. Connection reuse remains permitted.

Fixing a reference within an invocation prevents comparing different states;
caching it across invocations is a separate cost optimization and is not
required for that consistency. Fresh requests do not guarantee a globally
current head: upstream freshness and latest/safe/finalized semantics remain
separate contract concerns.

The existing optional WithAnchorCaching/AnchorCacheTTL/CachedAnchor paths have
not been removed or changed. Cross-invocation caching is outside the current
target scope; handling existing options requires an explicit migration choice,
not silent configuration changes. Permanent deletion is not decided. Revisit
an explicit optional cache only if measured request cost or rate limiting
justifies its freshness and evidence-lifecycle complexity.

This supersedes the open cache-reuse question in 0025 for the current scope;
old reference evidence cannot supply this invocation's fresh establishment.
No implementation or live validation was performed in recording this decision.


Deletion record (2026-11-04): the retired compatibility surface is removed.
`CachedAnchor` and the `WithAnchorCaching` option are deleted; the
`anchor_cache_ttl` configuration key keeps failing construction with this
decision's error, so the YAML-path gate stays. Nothing reintroduces
cross-invocation caching.


## 0027. Caller-managed membership is independent of health scheduling

Status: Superseded by 0062 (2026-10-29) for runtime membership operations.
Implemented 2026-09-20 for the then-current model; an invocation still keeps
its captured members in the denominator, and health and tip gates still only
skip requests.

The caller explicitly supplies voting members through configuration or active
runtime membership operations, including add. Health, rate limiting,
unavailability and freshness gates may pause or resume requests to a member;
they do not automatically remove it from the voting basis. A selected member
that cannot contribute an admissible answer still occupies its place in the
invocation's majority denominator.

An explicit membership update becomes visible to subsequent invocations. An
in-flight invocation retains the membership and thresholds captured at its
start under 0025; adding, removing or replacing a source cannot rewrite that
snapshot. Lifecycle/resource handling must preserve that basis even if a
source can no longer be contacted. No provider grouping, reputation weights
or distributed membership protocol is introduced.

Source selection and admission are the caller's responsibility. The library
does not prove that supplied URLs have independent owners or defend against
a caller populating the membership with many malicious identities. Runtime
add does not establish honesty; it explicitly changes the configured trust
assumptions. Keep ordinary identity deduplication and method admission checks,
and do not let upstream response data silently add voting members.

With five voting members and explicit quorum floor three, three matching
admissible answers can succeed even if two members are cooling. Two answers
cannot succeed merely because the other three became unavailable. Persistent
loss of sufficient members requires caller maintenance rather than automatic
denominator shrinkage. This example does not select a default quorum floor.

Default Strict versus explicit quorum and their overall support requirements
remain the next decision; fixing membership alone does not give the current
valid-answer-only Strict policy a majority requirement. Current collection
selects eligible sources and does not yet implement the target voting basis.


## 0028. Default corroboration uses fixed-membership majority with unit votes

Status: Implemented (2026-09-20; `rpc.Corroboration` with `Q = max(H, floor(N/2)+1)`, unanimity as explicit mode; see 0029 for the default floor).

For methods requiring cross-source corroboration, default to a strict majority
of the invocation's fixed voting membership and a configurable support floor:
Q = max(H, floor(N / 2) + 1). A Corroborated outcome additionally requires at least
two supporting sources. Each explicitly admitted member has one vote; health,
latency and provider identity do not multiply its voting power. The default H
and minimum supported membership remain to be settled.

Retain valid-answer unanimity as an explicit mode, with a minimum support
requirement so that unanimity alone cannot admit too few responders. Its exact
threshold configuration remains to be specified. Method admission,
normalization and content protection do not change between modes. Estimates,
provider-local observations and forwarding retain their separate semantics.

Isolate corroboration adjudication in a module with replaceable modes. Method
contracts own response meaning and admission; pool scheduling owns transport
and availability. The adjudicator consumes a fixed voting basis and admissible
support evidence, preserves non-contributing members in the basis and returns
reproducible decisions. The precise package name and interface are not decided.
Current rpc.Policy/Strict provide an existing seam to evaluate, not a completed
implementation of this separation.

Equal votes do not make arbitrary distributed consensus protocols compatible
with ordinary RPC providers. Any additional mode must state its membership,
fault and interaction assumptions; only protocols realizable with the available
upstream behavior can be claimed. No additional algorithm, validator protocol,
reputation weighting or on-chain finality guarantee is accepted here.

This revises the default-mode direction of 0006. Existing defaults and eligible
collection remain unchanged in code; compatibility and migration must be
specified before implementation is described as complete.


## 0029. Default support floor is two for corroborated reads

Status: Implemented (2026-09-20; `config.DefaultSupportFloor` returns 2, pinned by `TestDefaultSupportFloorIsTwo`).

Use H=2 by default for corroborated reads, retaining fixed-membership majority:
Q = max(H, floor(N / 2) + 1). For N=1 corroboration cannot succeed; for
N=2,3,4,5 the default required support is 2,2,3,3 respectively. H=2 prevents
single-source Corroborated outcomes; it is not a budget of two Byzantine members.
Callers can raise H and must relate the effective Q to their fault assumptions.

The explicit valid-answer unanimity mode requires this same support threshold
and additionally rejects disagreement among admissible answers. It does not
admit a smaller surviving set solely because those survivors agree.

The user also requested intentional single-source use. Its forwarding-mode
selection and explicit transition rules are specified by 0030; automatic
degradation of corroborated calls to forwarding remains prohibited.


## 0030. Intentional single-source mode and trusted configuration control

Status: Implemented (2026-09-20; one configured upstream with no explicit mode selects forwarding; explicit quorum with one member is a configuration error; runtime shrinkage never auto-switches modes).

At initialization, exactly one explicitly configured voting source with no
explicit mode selects single-source forwarding. An explicit quorum mode with
insufficient configured membership is a configuration error, not permission to
forward. Runtime health loss or member removal must not automatically switch
modes: a corroborated client reduced to one member retains its mode and refuses
insufficient support. An explicit caller mode change takes effect on subsequent
invocations; in-flight invocations retain their captured mode and voting basis.

Single-source mode retains applicable supported-method format, request-binding
and content checks. Its result is Forwarded, never Corroborated, and may carry
per-invocation Uncertain. The ethclient-shaped adapter may return locally
validated results in this intentional mode; its existing corroboration-only
gates require implementation alignment. Unknown-method forwarding remains
subject to its existing lack of a specialized method contract.

Authorized configuration and runtime member/mode operations are trusted control
inputs; RPC provider responses are untrusted data inputs. The caller owns
configuration and management-interface access control, source admission and
process/runtime protection. If an attacker changes configuration and restarts
the program with one source, the library cannot infer whether that configuration
is malicious or intentional. Protecting that deployment boundary is outside
RPC adjudication, while configuration validation and faithful mode/threshold
execution remain the library's responsibility.

Expose mode and guarantees accurately, and record selected mode, voting-member
count and effective support requirement at startup. Forwarding has no
corroboration requirement and must be represented accordingly. Observability
helps audit configuration but does not authenticate it. See threat-model.md.

This decision does not implement mode switching or change existing defaults.


Deletion record (2026-11-04): the unread `refcontext.AllowForwarded`/
`WithForwarded` context pair is deleted. Forwarded eligibility stays owned by
the construction-time mode derivation above; no runtime context flag can
switch a call into forwarding.


## 0031. Health scheduling includes adaptive per-source congestion control

Status: Accepted direction (2026-09-07); controller, parameters and implementation pending.

Use temporary backoff and controlled recovery for identified rate limiting and
transport/availability failures. Legal null, admitted execution reverts and
valid dissent are not health punishments. Invalid content cannot vote and is
retained in diagnostics/Uncertain as applicable; permanent membership removal
is not an automatic consequence. Cooldown recovery admits controlled trial
traffic rather than releasing all concurrent callers at once. The proposed
first scope avoids repeated business-request retries inside one invocation.

The user additionally requested per-RPC adaptive congestion control: observe
rate-limit timing/frequency and adjust request scheduling to operate with
headroom below observed capacity, aiming to reduce recurring throttling after
adaptation. This is a scheduling objective, not a guarantee of eventual stable
capacity. Fixed waits alone are insufficient for the requested direction.

Accepted clarification: operate with headroom below estimated sustainable
capacity, not a mandatory minimum business-request frequency under congestion.
Start conservatively; increase cautiously when actual demand yields sustained
successful exchanges, and reduce promptly or pause on explicit throttling.
Resume from the reduced rate rather than immediately restoring the previous
peak. Low demand without throttling is not evidence of high capacity.

Evaluate proportional headroom, slow-increase/fast-decrease pacing and a
concurrency bound together; exact algorithms, margins and default numbers
remain to be validated. Illustrative rates are not configuration commitments.
All per-source traffic, including reference establishment, confirmation,
business reads and probes, must consume the source's scheduling budget.

Waiting for permission to send is bounded by the invocation deadline. If no
slot is obtained, record a local unattempted member, without a source-health
penalty or a smaller voting denominator. Membership, vote weights, mode and
acceptance thresholds do not change in response to congestion feedback.
Historical scheduling observations are permitted; they are not business-result
or block-reference caches.

Cross-endpoint/shared-account quota scope, concrete queue bounds and recovery
parameters remain implementation-design questions. Test changing capacity,
mixed method costs and concurrent traffic before claiming controller stability.


## 0032. Preserve block-tag meaning while choosing a stable common reference

Status: Accepted semantic direction (2026-09-07); freshness bounds and implementation alignment pending.

Keep caller-requested reference semantics. Explicit hashes/heights remain
explicit; latest must not silently become finalized to obtain success.
Safe/finalized reads must preserve their requested level and fail if adequate
reference support cannot be established. Pending must not be rewritten into a
mined-state read or claimed as cross-source Corroborated merely through agreement.
Exact per-method pending support and exposure remain to be enumerated.

Within a requested tag's semantics, a small loss of freshness in selecting a
common reference is acceptable to obtain stable corroboration. The user
explicitly prioritizes confirmed, stable observations over chasing the newest
reported finalized height, including for asset monitoring and bridge consumers.
Permitted lag limits and their units remain to be specified; this does not
permit unbounded fallback to older candidates or cross-invocation caching.

Discussion example: finalized reports A=10000, B=9999, C=10001, D=9999.
With four fixed members and default H=2, Q=3. Height 9999 is a common candidate;
10000 has only two reporters claiming finalized coverage. Higher reporters
must corroborate the candidate's block identity, not merely its height. Values
from different heights are not interchangeable support votes. Record finalized
coverage and candidate hash agreement separately; reject conflicting or
insufficient evidence rather than silently relaxing requirements.

Accepted candidate rule (2026-09-07): choose the highest finalized height
covered by the required number of admissible reporters under the selected
mode. In fixed-majority mode, if the required support is Q, sort admissible
reported heights descending and select the Q-th height; reject if fewer than
Q reports are available. Reports below the candidate cannot contribute
finalized coverage. Missing or ineligible reports do not shrink the fixed
membership denominator or reduce Q. Freshness admission limits remain open.

Confirm this one candidate's block identity. Reuse already admissible
same-height evidence; where needed, query higher reporters at the candidate
height once. Require both finalized coverage and matching candidate hash from
each supporter. Apply the selected mode's acceptance rule: quorum may tolerate
minority dissent, whereas unanimity applies its stricter agreement rule. If
confirmation fails that rule or lacks support, reject this invocation rather
than retrying successively older candidates. Do not confuse minority dissent
with automatic quorum failure, or coverage reports with hash confirmations.

This remains provider-backed reference evidence. Reported finalized coverage
and matching block hashes do not constitute independently corroborated Ethereum
finality. Do not label the result as cryptographic finality or a complete bridge
security guarantee. The required closing light-client review remains pending.


## 0033. Separate freshness from agreement without prescribing a fixed lag

Status: Accepted semantic boundary (2026-09-07); freshness policy deferred.

Cross-source agreement and freshness are separate properties. One provider's
highest reported height cannot alone establish that the others are stale, and
majority agreement does not establish that the agreed state is sufficiently
recent. Freshness controls must not silently change requested tag semantics,
voting membership or acceptance thresholds.

The user explicitly deferred allowable lag and its determination. Do not
require a fixed block-count limit, choose a default number, or make a static
lag option a prerequisite for the general adjudication design. Static or
adaptive criteria may be evaluated separately with chain/method semantics and
observations. Once a freshness requirement is defined and applicable, failure
to meet it means rejection rather than a tag change or weaker corroboration.

This principle applies where freshness is meaningful for the method and
reference; explicit historical reads must not be rejected merely for requesting
an old block. The highest sufficiently covered finalized-candidate rule in
0032 is retained, with no new lag value imposed here. Existing tip/finalized
filters remain implementation facts pending alignment, not newly approved
freshness defaults. This decision does not disable or modify them in code.


## 0034. Opt-in Uncertain capture uses the invocation context

Status: Implemented (2026-09-20; `ethguard.WithUncertain(ctx)` returns the call context plus capture handle; README documents the opt-in flow with a compiling example).

Use a package-level context collector entry point with the intended call shape:

```go
callCtx, capture := ethguard.WithUncertain(ctx)
block, err := client.BlockByNumber(callCtx, number)
// After return, inspect this invocation's retained Uncertain via capture.
```

Ordinary callers keep their existing context, method signatures and Geth return
types. Users who need Uncertain explicitly create a collector for that logical
invocation; this is the accepted extra code at the advanced-use boundary.
A wrapped context enables capture without a second global boolean switch.
Initialization callbacks, Result wrappers and client-wide last-response state
are not the selected business-access mechanism. Concrete collector accessors
and data types remain to be designed; the external pseudocode is not an
implementation specification.

The capture belongs to one top-level invocation, including reference,
confirmation and business-read stages. Preserve stage/request/source identity;
multiple raw responses from one source must not overwrite one another simply
because a map is keyed only by source. Each independent invocation uses a fresh
collector. Contexts can be shared across goroutines, so context.WithValue alone
does not provide concurrency isolation. Implementation must prevent collector
reuse from silently mixing invocations and synchronize internal fan-out writes;
the exact reuse-error contract remains to be specified.

Before the public call returns, publish a stable view of retained data on both
success and failure, including cancellation paths where data was collected.
Do not mutate that published view through late completions. No data is invented
for an unanswered request, and existing retention/completeness limits still
apply. A mutable exported map filled without synchronization does not satisfy
this boundary. No collector means no additional full Uncertain payload
retention, while normal admission checks and diagnostics still run.

Accepted result ownership and collection direction (2026-09-07): Uncertain is
read-only result data. The collector handle does not expose public mutation
operations. Keep mutable construction private; collect independently per source
and stage, then aggregate and publish once at invocation completion rather than
contending on a shared map for every field. Publication, cancellation and
retention-budget coordination still require correct synchronization; this is
not a claim of lock-free construction.

After publication, concurrent readers observe the same stable result. Accessors
must not expose mutable aliases to owned maps, nested slices, raw byte buffers
or pointer-based values. Use immutable representations or defensive copies as
appropriate; even if a caller mutates a returned copy, the stored result and
other readers remain unaffected. Reused transport buffers and late tasks must
not modify published data. Concrete read-only accessor types remain open.

Bound Uncertain retention during collection, not only after allocating all raw
responses. Make truncation/retention omission discoverable through read-only
result metadata; this is completeness information, not per-field presence or
reason classification. Exact limits and retention selection policy require
measurement. Exhausting the auxiliary retention budget does not relax main
validation, change adjudication or convert an otherwise valid result to an
Uncertain-induced failure; preserve and report the available bounded evidence.

Validate these properties using concurrent readers, attempted mutation of
returned buffers, late completion/cancellation and large block/log/error
payloads. Measure allocation and contention with capture enabled and disabled;
no efficiency claim is established by the design alone.

Delivery requirement: after development and validation, document Uncertain in
README as an opt-in compatibility feature. Show ordinary ethclient-shaped use,
WithUncertain context capture, field/raw-response access after success or
failure, fresh collectors per invocation and the lack of reliability guarantee.
Use examples that compile against the actual API; do not advertise the feature
as implemented before then. Test concurrency, stage separation, failure paths,
post-return stability and ordinary-call compatibility before that documentation.

## 0035. Pending reads retain method-specific local semantics

Status: Accepted direction (2026-09-07); per-method support and source selection pending.

Support pending reads method by method, preserving the requested pending state
or pending block meaning. Supported reads may return node-local observations
through the compatible typed entry point; agreement never promotes them to
Corroborated. Unsupported method/tag combinations return an explicit error instead
of reading a mined block. Blanket rejection of all typed pending reads is not
the selected target behavior.

This route is selected by the request's semantics before execution. A failed
quorum read must never fall back to pending or a node-local read. This does not
change configured membership or enable automatic single-source mode changes.
Applicable local admission checks still apply; mined-block commitments must
not be imposed on pending shapes without a method-specific basis.

The exact supported-method matrix, source-selection rule, visible result
classification and unsupported-error contract remain to be specified and
tested in the relevant method tasks. Preserve existing Geth method signatures;
this decision does not require adding every Pending* convenience method.

## 0036. Library-owned tag-aware references replace custom resolvers

Status: Implemented (2026-09-20; `WithAnchorResolver` returns a migration error; strict-head and finalized anchors are library-owned behind `anchor.go`).

The project is not deployed. Fully migrate the old AnchorResolver and
WithAnchorResolver extension surface instead of retaining a compatibility shim
or silently ignoring an injected resolver. Update affected repository callers,
tests and examples as part of the implementation. External custom resolvers are
deferred until most of the planned work is complete; reopening that extension
requires a separate review and is not a prerequisite for current delivery.

The library owns reference establishment. Carry the requested latest, safe or
finalized tag explicitly through source observations, candidate selection and
confirmation. Use the invocation's fixed membership, mode and threshold. A
reference retains its height, hash, requested tag and corresponding evidence;
merely confirming that a block exists does not establish its safety level.
Apply the accepted candidate and confirmation rules without switching tags or
reducing the threshold. The replaceable adjudication module remains in scope.

Explicit heights and hashes preserve the requested target, earliest identifies
genesis, and pending follows 0035 rather than becoming a mined reference.
Reference establishment and full business-content validation remain distinct.
No new public method signature or tag convenience API is selected here; keep
the ethclient-compatible surface and use each method's legal wire form.

Product feature: tag-preserving multi-source reference establishment with
invocation-local pinning. Ethereum RPC already defines explicit block tags
(see EIP-1898); EthGuard adds multi-source corroboration and stable reference
selection under those meanings. Do not claim that explicit tags are absent
from Ethereum, that this mechanism is required by the RPC standard, or that
source-reported finality is independent Ethereum consensus finality.

After implementation and validation, document the feature in README with
working examples, freshness tradeoffs, insufficient-support failures and the
pending boundary. Until then, describe it only as an accepted design.


Deletion record (2026-11-04): `WithAnchorResolver` is deleted outright —
the migration diagnostic existed only while the option was present, and the
library-owned establishment below now has no injection seam to reject. The
standalone `rpc.FinalizedHead` policy (superseded by the internal/reference
candidate-selection algorithm behind the runtime's finalized service) is
deleted with its specimen tests; fork-conflict fail-closed evidence lives in
`internal/reference`'s selection tests.


## 0037. Preserve Geth block-tag mapping and reject enabled legacy caching

Status: Implemented (2026-09-20; `ethadapter` maps -1..-5 to pending/latest/finalized/safe/earliest per Geth; positive cache TTLs fail at construction).

Use the fixed Geth baseline's negative block-number mapping: -1 pending,
-2 latest, -3 finalized, -4 safe and -5 earliest. Preserve each tag's meaning;
pending follows 0035 and earliest identifies genesis. Unknown negative values,
including out-of-range negatives, return an explicit invalid-request error
instead of selecting another block. Apply the contract across compatible typed
entry points and shared parameter conversion; keep legal per-method wire forms.

No cross-invocation reference or business caching is enabled in this cycle.
For legacy WithAnchorCaching / anchor_cache_ttl inputs, a positive TTL returns
a configuration error at construction identifying the option/key and decision
0026 (with this migration rule). Omitted or zero values mean disabled; invalid
syntax, overflow and negative durations return configuration errors. Validate
both programmatic and file-based inputs; do not silently ignore an attempt to
enable caching through an overriding option. Connection reuse and invocation-
local reference reuse remain allowed. Future caching proposals require review.

Update repository examples, configuration validation and regression tests for
this behavior. This closes spec-baseline sections 6.2 and 6.4; per-method pending
support and other explicitly deferred work remain separate.


## 0038. Keep corroboration gates explicit instead of a general validity helper

Status: Implemented (2026-09-23; no new helper; `Decision.IsCorroborated` stays a corroborated-only predicate).

Do not add a general evidence-validity helper, and do not migrate the
internal status checks onto one. `rpc.Status` stays `{Unknown, Corroborated,
Selected, Forwarded}`. `failed` remains an `observe.DecisionEvent` string,
not a confidence value.

Inventory of validity judgments:

- `Decision.IsCorroborated(err)` (`rpc/types.go`) is the only helper. It is
  true only for `err == nil && Status == Corroborated`. Production code does
  not call it. Tests do: `aggregator/aggregator_test.go` and
  `rpc/decision_test.go`.
- Corroboration gates, all of the form `err == nil && status != Corroborated`,
  then force `Unknown` and `ErrConflict` only on that branch:
  `anchorHeadPolicy.requireCorroborated`, `anchorHashOf`, `anchorHeightOf`,
  `Client.AnchorBlockHashForTag`, the typed-read gate in
  `Aggregator.Aggregate`, `reference.Finalized`'s support check, and
  `customPolicy.Resolve`. These ask "is this corroborated enough to
  proceed?", not "is any successful class valid?".
- Event-layer string comparison: `observe.Log.RecordDecision` checks
  `Status == "failed"`. `Aggregator.recordDecision` and
  `reference.Finalized` write that string when the call errors and otherwise
  copy `Status.String()`. That is the dual model, not an `rpc.Status` check.
- Different enum: `WriteResult.Accepted` and the hash check in
  `SendRawTransaction` compare `rpc.WriteAccepted`. That is the write
  decision, not `rpc.Status`.
- Producers that assign a status (`unknownDecision`, strict, median,
  adjudicate, forwarded overwrite) are not judgments of a returned result.
- `cmd/soak` reports `Status.String()` as an outcome label. It does not
  decide validity.
- Test assertions that compare `Status` directly are checks on fixtures,
  not call-site policy.

Bare comparison is enough when the caller is assigning a class, or already
knows `err == nil` and is distinguishing success classes, or is a
corroboration gate that must keep the `err == nil` split visible.
`IsCorroborated(err)` is required when the caller holds both the decision
and the error and wants the corroborated claim without a prior error check:
`Unknown` is the zero value, so `Status` alone can be misread. Production
gates do not use it, because `!IsCorroborated(err)` is also true for an
existing non-conflict error and would rewrite that error.

Rejected: add a structured helper (for example `Decision.Valid(err)`:
non-nil error invalid, `Corroborated` / `Selected` / `Forwarded` valid,
`Unknown` with a nil error invalid) and migrate every internal judgment to
it. That helper is a different predicate from the corroboration gates.
Substituting it would accept `Selected` where those gates must fail closed,
or, if the gates were rewritten as `!IsCorroborated`, would swallow an
existing error into `ErrConflict`. A helper with no remaining call site
would only add a second way to ask a question the gates must not ask.

## 0039. Treat partial information absence as abstention rather than conflict

Status: Accepted (2026-09-24). Rule 4e option (i) was frozen on
2026-09-25 as the Decision.Value invariant: a method-declared projection may
delete uncorroborated fields only, and may not add, replace, or splice fields
across sources. The first declaration is `eth_call` revert `data`, implemented
with dimension evidence on 2026-09-25. Other methods remain single-key until
their own declaration. The freeze is recorded in
docs/design/method-verification-pipeline.md section 1.1 and
docs/design/architecture-record.md.

A source that omits a method-declared abstainable sub-dimension of an answer,
or returns JSON `null` for it, abstains on that sub-dimension. It does not
assert that the value is absent, empty or different from what another source
supplied. The first such field is `data` on an `eth_call` revert.

This refines 0023. Missing and null are still not merged into empty bytes;
they are classified as non-assertions instead of values. For the fields it
covers, the rules below replace 0023's "no missing-data fallback is accepted
here". 0017's behavior-level rule is unchanged: a split between results and
reverts is conflict.

Reason:

T04 split `eth_call` revert keys into `reverted|<state>` (`missing`, `null`,
`empty`, `hex:<val>`, `raw:<json>`). The committed capture
(`internal/rpcsample/testdata/revert-data/2026-09-23`) sends one request four times to two
anonymized mainnet endpoints: a state-overridden contract whose code is
`revert(0, 0)`. s1 omitted `data` all four times. s2 returned `"0x"` three
times and omitted `data` once. The shape is not stable even within one
endpoint, so it reflects the serving backend's encoding, not a different
execution outcome. The capture is anonymized and does not attribute either
shape to a named provider or client. As distinct keys, any fleet in which
neither cluster meets quorum on its own, typically two sources, reports
`ErrConflict` for an empty revert.

Classification. It applies to every method. Only class 4 is new.

1. Representational variance is normalized silently: hex letter case, JSON
   key order, whitespace, and leading zeros in QUANTITY values. Leading zeros
   in DATA values are content: `0x00` is not `0x`.
2. Out-of-scope fields do not enter the comparison key: provider extensions,
   and envelope parts outside the key such as revert `code` and `message`.
   They stay on the winning payload as uncorroborated context and remain
   available through Uncertain (0024, 0034).
3. Inadmissible answers are recorded as faults and contribute no support:
   values with no canonical form, missing required fields, and failed request
   or content binding. Their sources stay in the voting denominator (0020,
   0025).
4. Abstention applies only to fields a method contract explicitly declares
   abstainable. An undeclared missing field is class 3 when required and
   class 2 when outside the key. Being protocol-optional does not by itself
   qualify a field (0024).
   a. The answer is admitted and counts toward the dimensions it does assert.
      For `eth_call`, that is the fact that execution reverted.
   b. On the abstained sub-dimension it neither supports nor rejects any
      value, and it stays in the denominator.
   c. Concrete values on that sub-dimension are adjudicated among themselves
      under the invocation's corroboration mode, floor and denominator, like
      any other key. Abstainers never count toward that quorum. An abstaining
      answer is never completed with another source's value (0024).
   d. If every admitted answer abstains, the sub-dimension is absent from the
      result and the asserted dimensions alone decide the status. For
      `eth_call`, that is a corroborated revert with no data
      (`RevertError.Data` nil).
   e. If concrete values exist but the agreeing cluster falls short of quorum,
      the result keeps the corroborated asserted dimensions and withholds the
      uncorroborated sub-dimension from the result value. For `eth_call`, the
      typed boundary therefore returns the corroborated revert behavior with
      `RevertError.Data` unset; the concrete bytes remain available only from
      the invocation's Uncertain or audit evidence. This is a method-declared
      redaction-only projection: it may remove an uncorroborated field, but it
      may not add, replace or splice fields from another source. This revises
      the earlier architecture rule that Decision.Value must be a complete
      admitted source response; methods that do not declare the projection
      still return that source value. The status is
      honest about the dimensions it covers; dimension evidence records which
      sources supported, rejected or abstained on each dimension. A plain
      downgrade to `Selected` is not used because the typed-read gate would
      still turn it into `ErrConflict` (0038).
   f. In unanimity mode, abstention counts as neither agreement nor
      disagreement.
5. Asserted conflict, meaning admitted answers carrying different canonical
   values inside a required comparison dimension, is adjudicated as today. A
   cluster short of quorum, or any split in unanimity mode, is `ErrConflict`
   with Support and Reject preserved. For an abstainable sub-dimension, rule
   4e applies instead: no short concrete cluster is returned as a value.
   Different envelope shapes (hex versus structured data) remain different
   values until a sample-backed envelope-equivalence rule is accepted (0023).
   A conflict says the sources disagree. It does not say which one is right.

Examples, majority mode, floor 2:

- N=3: `0x`, `0x`, missing is a corroborated revert with empty data. The
  abstainer is not in Reject.
- N=3: `0xdead`, `0xbeef`, missing is a corroborated revert with data
  withheld; neither concrete byte string reaches the data quorum.
- N=3: missing, missing, missing is a corroborated revert with no data.
- N=3: missing, missing, `0xdead` is a corroborated revert with data withheld;
  `0xdead` is retained as an uncorroborated data assertion.
- N=2: `0x`, missing is a corroborated revert with data withheld.
- N=4: `0x`, `0x`, missing, missing is a corroborated revert with data
  withheld (Q=3).

Consequences:

- A provider that strips revert data can no longer create dissent against
  sources that return bytes. It also never vouches for bytes.
- When an upstream spec adds an optional field, a method contract may declare
  it abstainable, so older clients that omit it do not generate conflicts.
  This is a per-method declaration, not automatic.
- Multi-dimensional keys need a method-specific resolver behind the existing
  Policy seam; the generic Strict adjudicator keeps its single-key semantics.
  Evidence must let a caller tell which sources vouched for each returned
  dimension and which sources abstained.

## 0040. Keep method verification executable; do not add a contract DSL

Status: Accepted (2026-09-24); the standard and roadmap are recorded in
`docs/design/method-verification-pipeline.md` and
`docs/design/project-roadmap.md`.

Policy decorator composition and the tests that exercise it remain the
executable source of method behavior. The moving-tag matrix is a human-facing
cross-check that tests interlock with the registered method set. Do not add a
declarative `MethodContract` structure, code generation, or a universal
`suite.RunAll` runner: the registered methods deliberately differ in
anchoring, pending routing, admission, normalization, resolution and typed
projection, so a shared schema would become a second method language.

Sample replay and `expect.json` are versioned test data, not an executable
language. They may describe requests, source responses, corroboration
configuration, dimension evidence and expected outcomes, but contain no
conditionals, inheritance or generated test logic.

The static interlock is intentionally narrow. CI may parse the matrix's
`Tests` column and check exact `func Test*` names. It does not interpret
free-form prose, `Prefix*` wildcards or `as above` aliases. Repetition in the
matrix is preferred to maintaining a Markdown grammar. References in the
method contracts and roadmap are explanatory links, not a second test index.

Amendment (2026-10-31, method execution migration M0–M8; triggered by the
explicit-plan migration recorded in
`docs/design/method-execution-migration-report.md` after the plan/chain
equivalence acceptance). One sentence above is superseded: "Policy decorator
composition and the tests that exercise it remain the executable source of
method behavior" no longer holds for the methods the default Read registry
drives.

- What stays valid unchanged: the test discipline (per-method behavioral
  tests, the moving-tag matrix as a cross-check), the deliberately different
  registered methods, and the ban on a declarative `MethodContract`
  structure, code generation, or a universal `suite.RunAll` runner. The
  `ReadPlan` execution plan is not a second method language: it is the
  one-plan-per-registered-read executable fact source, compiled from the
  frozen `MethodSpec` inventory and held to the chain by the plan/chain
  equivalence gate.
- What is superseded: decorator composition is no longer the executable
  fact source of the default Read registry. The runtime registers one
  explicit `rpc.ReadPlan` per registered method, and the aggregator's fixed
  phase pipeline (validate/prepare → reference → prepare-with-reference →
  collect → admit → resolve → project) reads its routing facts from the
  plan value. The plan is the current fact source for that registry.
- What is retained: the hand-written Policy constructors remain the public
  compatibility surface and the equivalence seam the plan-level behavior
  tests hold the plans to; the not-yet-planned and unknown methods keep the
  legacy policy path untouched.
- Scope note: "method-level stage behavior is plan-owned" does not mean all
  Policy shapes are gone. The resolver a plan carries is still an
  `rpc.Policy`, and the resolver's own normalization, clustering, revert
  handling and block-specific resolution still run behind that seam. Whether
  that inner resolver surface is flattened further is a separate boundary
  review, not a claim of this migration.
- Decision governance: this amendment is reproducible. Future evidence from
  a real resolver-plan, ZK-verification, or WSS migration can supersede the
  current structure the same way — a dated amendment here, the historical
  record kept, the triggering evidence named, and the migration scope
  stated — never a silent rewrite of an accepted decision.

Amendment (2026-10-31, resolver seam RS1; triggered by the RS0 resolver
behavior inventory and the aggregator's Normalize fallback on the planned
`eth_call` path, recorded in
`docs/design/resolver-seam-contract.md`). The scope note above is made
operational: the resolver inner surface is now a frozen minimal seam.

- The planned read pipeline depends only on the declared resolver seam:
  Normalize, Resolve/ResolveCorroborated, the outcome entry points, the
  optional canonical value, the resolver-side MethodRule columns, and the
  resolver-owned errors and capability flags. Prepare, moving-tag/reference
  requirements, the ReferenceStage, pending routing, the admission caller,
  BlockRef rewrite pins, the projector registry, and any network callback
  stay owned by ReadPlan, the aggregator, and the runtime.
- The call-revert resolver now states per-source execution verdicts through
  the ordinary Outcome seam (resolution semantics unchanged); the
  aggregator consumes the statement instead of re-running the comparison
  key as a usability guess. The data dimension's abstention and assertion
  states remain on the decision's own fields.
- Corroboration capability stays declared by the resolver class, bound to
  the assembled resolver value at plan compile time in both directions;
  no marker interface is added and no decorator-chain traversal returns.
- Legacy seam: the compatibility constructors gain no runtime role —
  internal/runtime may call them only in the two declared establishment
  seam files, and the plan registry is compiled once. The default registry
  remains the single plan-driven registry.


## 0041. Canonical quantity and successful DATA results

Status: Accepted (2026-09-27). Quantities and successful DATA only.
`rpc/result.go` and `rpc/internal/wire/encode.go` hold the code. The method
rule index records `result=canonical` or `result=raw`. That column does not
explain fields and does not generate tests (0040).

Migrated scalars write a canonical Value. For those scalars the comparison
key is the canonical JSON bytes. EncodeCheck, the comparison, and
EncodeCommit see the same bytes. EncodeCommit writes that cluster key. It
does not rebuild Value by deserializing a decimal key. Canonical QUANTITY is
a JSON string: `0x` plus lowercase hex, no leading zeros, zero written `0x0`.
Canonical DATA is a JSON string: `0x` plus lowercase hex whose length matches
the bytes. Leading zeros in DATA are content and stay. `net_version` is a
decimal JSON string with no leading zeros, not `0x`. A successful `eth_call`
execution key is that canonical DATA string. The `ok|` prefix is not part of
the key or the Value. A revert keeps the `reverted|...` key, does not enter
the encoder, and its Value stays the representative source's original payload
aside from a 4e deletion. `NormalizeWireQuantity` still returns a decimal
string. That decimal is not the cluster key and is not the canonical bytes.

The order inside the existing resolver is one pass. EncodeCheck runs on each
source first. A failure is a Fault, the source stays in the denominator, and
it does not vote. Resolve then runs once on the sources that passed. EncodeCommit
writes the canonical bytes when every supporter in the winning cluster encoded
the same bytes. If those bytes differ, the result is Unknown,
`ErrMalformedResponse`, and the reason contains `result encoding disagrees
within cluster`. Do not select another source's original payload and do not
vote again.

Wire quantities that already reject leading zeros still reject them. Do not
loosen that check. `net_version` and `net_peerCount` still fold leading zeros
into one key, then write the canonical form.

Median quantities stay Selected. Median selection itself is unchanged: a
sample that cannot be encoded does not enter the median, then the existing
median is taken once. Local `net_peerCount` encodes only the selected source
and stays Selected. `ResolveLocal` leaves Representative at its zero value.
Unmigrated methods, including a block `number|hash` key, keep the first
captured supporter's original payload. Representative for Strict, CallRevert,
and Median is still that supporter.

Not in this decision: fee history, receipts, transactions, logs, access lists,
block re-encoding, `eth_call` code and message, moving `from` or `size` out of
Value, Provenance, an Extensions diff, shrinking the denominator, lowering the
floor, promoting Median or Local to Corroborated, a second field table, or an
encoder registry.


## 0042. Canonical eth_feeHistory

Status: Accepted (2026-09-27). `eth_feeHistory` only. Decision 0041 is not
amended and does not cover this method. Receipts, transactions, logs, access
lists, block re-encoding, and the `eth_call` envelope stay out.

The comparison key stays the method's existing feeHistory key. It is not the
canonical JSON of the whole result. A migrated scalar still clusters on its
canonical JSON bytes (0041); `eth_feeHistory` does not take that branch.
`gasUsedRatio` inside the key is the canonical decimal. It is no longer a
`[]float64`, which folded distinct decimal originals into one key.

The decimal rule reads the original text with `json.Number` and writes
`strconv.FormatFloat(f, 'f', -1, 64)`. `0.50`, `0.5000`, and `0.5` share one
key, and the Value writes `0.5`. `0.10` and `0.1`, `1.0` and `1`, and `1e-1`
and `0.1` do the same. `0.30000000000000001` has shortest form `0.3`, but the
decimal original changed, so EncodeCheck fails, the source is a Fault, it
stays in the denominator, and it does not vote. It is not another spelling of
`0.3`. A ratio outside `[0,1]`, and NaN or Inf, stay Admit failures. They are
not a new encoding class.

The protected fields are the four already in that key: `oldestBlock`,
`baseFeePerGas`, `gasUsedRatio`, and `reward`. That is the first step of
section 4.2 in `docs/design/return-value-design.md`. A field outside the key
does not enter Value. This decision does not build an Extensions diff and does
not build Provenance, so a field left outside the key has nowhere to go. That
gap stays open. It is not recorded as retained.

Quantities keep the existing QUANTITY rule. A spelling that already rejects a
leading zero still rejects it. The key may keep today's decimal projection of
a quantity. Inside Value, `oldestBlock`, `baseFeePerGas`, and `reward` are
canonical QUANTITY: `0x` plus lowercase hex, no leading zeros, zero written
`0x0`. The object uses the encoder struct's field order, compact JSON, and
`SetEscapeHTML(false)`. A missing `reward` is omitted. It is not filled in as
null or as an empty array. Value comes from the encoder. It is not rebuilt by
deserializing the comparison key.

The order is the one already in the resolver. EncodeCheck runs on each source
first. A failure is a Fault, the source stays in the denominator, and it does
not vote. Resolve then runs once on the feeHistory keys of the sources that
passed. EncodeCommit writes the canonical object when every supporter in the
winning cluster encoded the same bytes. If those bytes differ, the result is
Unknown, `ErrMalformedResponse`, and the reason contains `result encoding
disagrees within cluster`. Do not select another source's original payload and
do not vote again.

The method-rule index records `result=canonical` for `eth_feeHistory` only.
Representative stays the first captured supporter and does not decide the
spelling. Pending `ResolveLocal` may encode the selected source.
Representative stays at its zero value there, and the status stays Selected.
Median and Local are not promoted to Corroborated. The denominator is not
shrunk and the floor is not lowered. There is no encoder registry. The
encoder lives in `rpc/internal/objects/feehistory/encode.go`.


## 0043. Canonical eth_getLogs

Status: Accepted (2026-09-27). `eth_getLogs` only. Decisions 0041 and 0042
are not amended and do not cover this method. Receipts, transactions, block
receipts, access lists, block re-encoding, and the `eth_call` envelope stay
out.

The comparison key stays the method's existing `normalizeLogs` / `PruneMethod`
result. It is not the canonical JSON of the whole result. A migrated scalar
still clusters on its canonical JSON bytes (0041). `eth_feeHistory` still
clusters on its feeHistory key (0042). `eth_getLogs` does not take either
branch.

The protected fields are only the log fields the existing `eth_getLogs` mask
retains: `address`, `topics`, `data`, `blockNumber`, `transactionHash`,
`transactionIndex`, `blockHash`, `logIndex`, `removed`, and `blockTimestamp`
when it is present. That is the first step of section 4.2 in
`docs/design/return-value-design.md`. A field the mask drops does not enter
Value. This decision does not copy `projection.LogsStandardFields` and does
not add a second field table. It does not build an Extensions diff and does
not build Provenance, so a field left outside the key has nowhere to go. That
gap stays open. It is not recorded as retained.

`log.Validate` still requires the fields it requires today. A missing required
field is an EncodeCheck failure. `blockTimestamp` is omitted when absent. It
is not filled in as null. An empty array is still a legal result `[]`. JSON
null is still an illegal answer, not an empty array. Pending stays the
Prepare rejection, `ErrInvalidRequest`. Do not add a local observation and do
not encode pending.

Address and hashes are lowercase. Quantities are canonical QUANTITY: `0x`
plus lowercase hex, no leading zeros, zero written `0x0`. `data` is canonical
DATA and leading zeros stay. `removed` is a JSON boolean. Array order is the
response order and is not sorted. The object uses the encoder struct's field
order, compact JSON, and `SetEscapeHTML(false)`. Value comes from the
encoder. It is not rebuilt by deserializing the comparison key, and it is not
rebuilt from `float64`.

The order is the one already in the resolver. EncodeCheck runs on each source
first. A failure is a Fault, the source stays in the denominator, and it does
not vote. Resolve then runs once on the existing log keys of the sources that
passed. EncodeCommit writes the canonical array when every supporter in the
winning cluster encoded the same bytes. If those bytes differ, the result is
Unknown, `ErrMalformedResponse`, and the reason contains `result encoding
disagrees within cluster`. Do not select another source's original payload and
do not vote again.

The method-rule index records `result=canonical` for `eth_getLogs` only.
Representative stays the first captured supporter and does not decide the
spelling. Scalar and `eth_feeHistory` cluster keys stay unchanged. Logs use
the existing `WithCanonicalObject`. There is no encoder registry. The encoder
lives in `rpc/internal/objects/log/encode.go`.


## 0044. Canonical eth_createAccessList

Status: Accepted (2026-09-28). `eth_createAccessList` only. Decisions 0041,
0042, and 0043 are not amended and do not cover this method. Receipts,
transactions, block receipts, block re-encoding, and the `eth_call` envelope
stay out.

The comparison key stays the method's existing `normalizeAccessList` /
`PruneMethod` result. It is not the canonical JSON of the whole result. A
migrated scalar still clusters on its canonical JSON bytes (0041).
`eth_feeHistory` still clusters on its feeHistory key (0042). `eth_getLogs`
still clusters on its existing log key (0043). `eth_createAccessList` does
not take any of those branches.

The protected fields are only the fields the existing mask retains:
`accessList`, `error`, and `gasUsed`. Each access-list item keeps only
`address` and `storageKeys`. That is the first step of section 4.2 in
`docs/design/return-value-design.md`. A field the mask drops does not enter
Value. This decision does not add a second field table. It does not build an
Extensions diff and does not build Provenance, so a field left outside the
key has nowhere to go. That gap stays open. It is not recorded as retained.

A missing `address` or `storageKeys` is an EncodeCheck failure. The source is
a Fault, it stays in the denominator, and it does not vote. `error` and
`gasUsed` are omitted when absent. They are not filled in as null. An empty
`accessList` stays `[]`. An empty `storageKeys` stays `[]`. Neither empty
array is omitted.

Address and storage keys are lowercase. `gasUsed` is canonical QUANTITY:
`0x` plus lowercase hex, no leading zeros, zero written `0x0`. A spelling
that already rejects a leading zero still rejects it. `error` is a JSON
string and stays as written. Array order is the response order and is not
sorted. The object uses the encoder struct's field order, compact JSON, and
`SetEscapeHTML(false)`. Value comes from the encoder. It is not rebuilt by
deserializing the comparison key, and it is not rebuilt from `float64`.

The order is the one already in the resolver. EncodeCheck runs on each source
first. A failure is a Fault, the source stays in the denominator, and it does
not vote. Resolve then runs once on the existing access-list keys of the
sources that passed. EncodeCommit writes the canonical object when every
supporter in the winning cluster encoded the same bytes. If those bytes
differ, the result is Unknown, `ErrMalformedResponse`, and the reason
contains `result encoding disagrees within cluster`. Do not select another
source's original payload and do not vote again.

The method-rule index records `result=canonical` for `eth_createAccessList`
only. Representative stays the first captured supporter and does not decide
the spelling. Pending stays a node-local observation. It may encode the
selected source. Representative stays at its zero value there, and the status
stays Selected. Median and Local are not promoted to Corroborated. The
denominator is not shrunk and the floor is not lowered. Scalar, feeHistory,
and log cluster keys stay unchanged. This method uses the existing
`WithCanonicalObject`. There is no encoder registry. The encoder lives in
`rpc/internal/objects/accesslist/encode.go`.



## 0045. Canonical eth_getTransactionReceipt

Status: Accepted (2026-09-28). `eth_getTransactionReceipt` only. Decisions
0041, 0042, 0043, and 0044 are not amended and do not cover this method.
Transactions, block receipts, block re-encoding, and the `eth_call` envelope
stay out.

The comparison key stays the method's existing `normalizeReceiptObject` /
`PruneMethod` result. It is not the canonical JSON of the whole result. A
migrated scalar still clusters on its canonical JSON bytes (0041).
`eth_feeHistory` still clusters on its feeHistory key (0042). `eth_getLogs`
still clusters on its existing log key (0043). `eth_createAccessList` still
clusters on its existing access-list key (0044). `eth_getTransactionReceipt`
does not take any of those branches.

The protected fields are the fields the existing mask retains except `from`.
The comparison key drops `from` after `PruneMethod`. `from` stays outside
Value, as section 14.3 of `docs/design/return-value-design.md` requires. The
transaction hash does not constrain it, and there is no CPU measurement that
defines it as a derived field. A disagreement on `from` does not split the
cluster and does not reject the receipt. The protected
fields are `transactionHash`, `transactionIndex`, `blockHash`, `blockNumber`,
`cumulativeGasUsed`, `gasUsed`, `effectiveGasPrice`, `logsBloom`, `logs`,
`status` or `root`, `type`, `contractAddress`, `to`, `blobGasUsed`, and
`blobGasPrice`. This decision does not add a second field table. It does not
build an Extensions diff and does not build Provenance. A field left outside
this set has nowhere to go. That gap stays open. It is not recorded as retained.

A missing required receipt field is an EncodeCheck failure. The source is a
Fault, it stays in the denominator, and it does not vote. `logsBloom` must
equal `CreateBloom(logs)`. A disagreement is an EncodeCheck failure, not an
omitted field. `contractAddress`, `to`, `blobGasUsed`, and `blobGasPrice` are
omitted when absent. A JSON null `contractAddress` is omitted. It is not filled
in as null. An empty `logs` stays `[]`. Both `status` and `root` absent is a
failure. When both are present, `status` is encoded and `root` stays out.
JSON null remains a legal absent receipt and encodes as `null`.

Addresses and hashes are lowercase. Quantities are canonical QUANTITY: `0x`
plus lowercase hex, no leading zeros, zero written `0x0`. Log `data` keeps its
leading zeros. Array order is the response order and is not sorted. The object
uses the encoder struct's field order, compact JSON, and `SetEscapeHTML(false)`.
Value comes from the encoder. It is not rebuilt by deserializing the comparison
key, and it is not rebuilt from `float64`.

The order is the one already in the resolver. EncodeCheck runs on each source
first. A failure is a Fault, the source stays in the denominator, and it does
not vote. Resolve then runs once on the existing receipt keys of the sources
that passed. EncodeCommit writes the canonical object when every supporter in
the winning cluster encoded the same bytes. If those bytes differ, the result
is Unknown, `ErrMalformedResponse`, and the reason contains `result encoding
disagrees within cluster`. Do not select another source's original payload and
do not vote again.

The method-rule index records `result=canonical` for `eth_getTransactionReceipt`
only. Representative stays the first captured supporter and does not decide
the spelling. Median and Local are not promoted to Corroborated. The
denominator is not shrunk and the floor is not lowered. Scalar, feeHistory,
log, and access-list cluster keys stay unchanged. This method uses the existing
`WithCanonicalObject`. There is no encoder registry. The encoder lives in
`rpc/internal/objects/receipt/encode.go`.

## 0046. Canonical eth_getBlockReceipts

Status: Accepted (2026-09-30). `eth_getBlockReceipts` only. Decisions
0041–0045 keep their existing scope. Transactions, block re-encoding,
Provenance/Extensions, and the `eth_call` envelope stay out.

Each source's whole receipt array is one Strict vote. The comparison key
stays `normalizeBlockReceiptList` / `PruneMethod`, with `from` removed from
each receipt after pruning. It is not replaced by canonical result JSON.
Array order is retained, and receipts are never assembled across sources.

Value reuses the single-receipt protected field model in
`rpc/internal/objects/receipt/encode.go` (0045). `from` stays outside both
key and Value. Log `blockTimestamp`, when present, is canonical QUANTITY;
missing/null timestamps are omitted. Required `removed` must be a boolean,
and missing/null does not become false. Other receipt field rules, bloom
checks, omission rules, and canonical spelling follow the same encoder.

Top-level JSON null remains `null`; an empty array remains `[]`. An array
element cannot be null. Failure of any element invalidates the source's
whole array. The source contributes no support but stays in the invocation's
fixed denominator. `receipt.AdmitBlock` still binds every receipt to the
requested block hash or number. This does not prove list completeness and
does not add verification against receiptsRoot.

The existing `WithCanonicalObject` path performs EncodeCheck per source,
then one Resolve over the existing method keys. EncodeCommit writes Value
only when the winning supporters' canonical bytes agree; disagreement is
Unknown / `ErrMalformedResponse` with `result encoding disagrees within
cluster`. No source is removed for another vote. Representative is the
first captured supporter, and Evidence stays from that source. Changing
capture order or JSON spelling does not change canonical Value.

Pending remains rejected locally during Prepare, before anchoring or
provider requests. Shared receipt admission and binding now decode JSON string
escapes into temporary semantic JSON before geth validation. `UseNumber`
preserves numeric tokens; source bytes and the protected field model are
unchanged. This accepts alternate legal spellings of protected hash, quantity,
and log-data values without projecting fields during admission.

The method-rule index changes only this method's result
to canonical. Fields outside the protected domain have no newly retained
channel; that gap remains open.

## 0047. One comparison key: the canonical bytes

Status: Accepted (2026-10-01). `eth_feeHistory`, `eth_getLogs`,
`eth_createAccessList`, `eth_getTransactionReceipt`, and
`eth_getBlockReceipts`. Decisions 0042–0046 are amended as named below and
otherwise stand.

The comparison key of these five methods is the canonical result JSON itself.
Each method moves from `WithCanonicalObject` to `WithCanonicalValue`, so
`cluster()` takes the key from the encoder's output rather than from the
normalizer's. Key and Value are one product instead of two: a disagreement is
a disagreement about the bytes the caller will receive, not about an
intermediate projection that may be coarser or stricter than what ships.
A migrated scalar (0041) already clustered this way, so this extends the same
rule to these five object results rather than introducing a new one.

This supersedes exactly one sentence in each of the five prior decisions, the
sentence that named the retained key:

- 0042, "The comparison key stays the method's existing feeHistory key"
- 0043, "The comparison key stays the method's existing `normalizeLogs` /
  `PruneMethod`"
- 0044, "The comparison key stays the method's existing `normalizeAccessList`
  / …"
- 0045, "The comparison key stays the method's existing
  `normalizeReceiptObject` / …"
- 0046, "The comparison key stays `normalizeBlockReceiptList` /
  `PruneMethod`"

Nothing else in 0042–0046 changes. Their protected field sets, canonical
rules, the treatment of `from`, the section 4e projection, and their admission
bindings all stand as written. `from` is now excluded from key and Value by
construction rather than by a separate deletion step, because the encoders do
not collect it; the observable result is the one 0045 and 0046 already
specified. The normalizers themselves, and `Normalize`'s signature and
semantics, are untouched: `usableAnswer`, the anchor validation paths, the
pending path, and the public `Client.Normalize` all still call them, and
`pending.go` still depends on `Normalize` failing softly where
`CanonicalOf` fails hard.

The block methods are the constraint that makes this safe to state. When
`eth_getBlockByHash` and `eth_getBlockByNumber` are wired to an encoder, they
attach it with `WithCanonicalObject` and keep their `number|hash`
comparison key. A block key states which block was read, not the whole block
body, and two sources that agree on the block identity are expected to differ
in the body's vendor fields. Making the key the canonical bytes would split
every such pair. So `WithCanonicalObject` stays, `cluster()` keeps reading
`f.encode` rather than inferring the key source, and the encoding guard in
`finish()` stays load-bearing for a method that needs it. A decision to move
the block methods onto canonical bytes is a separate decision with its own
argument about block bodies.

Two obligations come with the change and are recorded here because the key is
now the encoder's output.

Classification equivalence. For any two payloads the cluster must be the same
before and after, and the same as the encoder's own classification. The field
sets are already equal to the protected field sets. The value normalizations
are not identical in form, so each method is argued separately: the receipt
encoders are stricter than `PruneMethod` on quantities, and the log, access
list, and feeHistory encoders normalize the same values the same way.

Acceptance-domain containment. Anything the encoder accepts, the normalizer
must also accept, because `cluster()` stops calling the normalizer and the
admission set would otherwise widen. The argument was made in 574bfd9, the
commit that moved these five methods onto the canonical bytes, and the relation
is now checked per method by `TestAdmissionAcceptanceDomain` in
`rpc/methods/admission_suite_test.go` rather than restated here, so that the
proof runs instead of going stale.

The consequence worth stating: because the key is computed only for payloads
that were admitted and that passed EncodeCheck, the key never sees a payload
the encoder rejected. The guard that used to be a second, independent
classification is now the first one, and the normalizer is no longer part of
the clustering path for these five methods.

### 0047 unresolved

The block constraint is recorded but not yet tested against a real policy.
0047 states that `eth_getBlockByHash` and `eth_getBlockByNumber` will attach an
encoder with `WithCanonicalObject` and keep the `number|hash` key, and that is
what makes the encoding guard in `finish()` worth keeping. The `KeySource`
column already tells the two cases apart, a migrated method keeping a narrow
key as normalizer with a canonical result against an unmigrated one as
normalizer with a raw result, so the column does not have to wait for the
wiring. What is missing is a test: no block method is wired to an encoder yet,
so nothing exercises the constraint through a block policy, and only
`TestClusterKeySourceGuardrail` covers the mechanism, with a synthetic folding
normalizer. Whoever wires block re-encoding must add a test that goes through
the real block policy and shows a narrower key clustering two payloads that
encode differently.

The `KeySource` column is review friction, not an unbypassable guard. It holds
because `TestMethodRulesMatchIndex` compares the generated table against the
committed `method-rules.md` byte for byte, so changing the wiring without
regenerating the table turns the test red. Someone who changes the wiring *and*
regenerates the table in the same commit leaves it green, and the only thing
left is the diff a reviewer reads. This column must not be described as
guaranteeing that the wiring is correct.

Closed. The resolve path now has a committed benchmark,
`BenchmarkStrictResolveReceipt`, which builds the narrow-key and
canonical-bytes wirings itself so the comparison cannot drift when a method is
rewired. Run it with `-benchmem -benchtime=200ms -count=1`. The committed
benchmark is the reference, not the figures quoted in 574bfd9: its
canonical-bytes side reproduces their 388 allocs/op, but its narrow-key side
reports about 1,130 allocs/op against the 901 quoted there, so the throwaway
run did not measure the same narrow-key path.

## 0048. The evidence channel keeps no representative-source Raw

Status: Accepted (2026-10-01). Amends the locked sections 6.5, 6.6, 14.2,
14.3 and 14.6 of `docs/design/return-value-design.md`. The documentation
change is 5a0f53b; this entry is its decision record. The API-break direction
below was completed during T08.6 and is recorded concretely by 0054.

Provenance holds only `Representative`, that source's admission evidence, and
the bytes 4e withheld. It keeps no raw payload, so it has no byte limit;
section 14.6 is withdrawn. Non-core fields are evaluated against the fixed
voting basis. Only one value whose support reaches the dynamic threshold may
enter `Decision.Extensions`; residual and conflicting values stay in
`Decision.Diagnostics`. Raw source material remains available only through the
invocation-scoped Uncertain capture.

With no Raw, `eth_call` revert code and message have no place after stage 3a.
The direction is to drop `RevertError.Code`, `Message` and `ErrorCode()`, and
rename `Decision.Evidence` to `Provenance`, as one recorded API break.
Dropping `ErrorCode()` stops `RevertError` satisfying geth `rpc.Error`; it still
implements the narrower geth `rpc.DataError` interface, while helpers that
require both interfaces (such as `ethclient.RevertErrorData`) no longer match.
`ErrorData()` stays as EthGuard's protected-data accessor. `Decision.Provenance`
is the current evidence-channel name; the old `Evidence` field is not retained.

## 0049. Raw transaction broadcast uses relative trust without lifecycle management

Status: Accepted (2026-10-08). This records the write-path contract that was
previously only present in `write.go`, `rpc/write.go`, and the pool broadcast
implementation. It stays within 0003: EthGuard broadcasts signed bytes and
classifies provider responses; it does not sign, retry, replace, queue, or
wait for a receipt.

`eth_sendRawTransaction` is the only write method in this contract. The client
decodes the signed bytes and derives their transaction hash before contacting a
source. In majority or unanimity mode, `pool.Broadcast` contacts the full
requestable membership in one wave without the read freshness gate. The client
passes the membership snapshot into that broadcast, so the voting basis and
contacted members stay fixed for the invocation. The required support is
`max(floor(n/2)+1, H)`. A hash cluster that reaches that bound is `Accepted`;
other hash answers remain `Dissent`, protocol error objects remain `Rejected`,
and transport silence remains `Silent` or a collection fault. A dissenting
minority does not overturn an accepted cluster. Error text such as “already
known” is never promoted into acceptance without a hash answer.

Forwarded mode uses `pool.Forward`, which tries one source at a time and stops
on the first protocol answer. Its write basis and required support are one, so
a matching hash is a successful forwarded write with no corroboration claim;
a protocol error is `Rejected`, and transport failure is `Unreachable`.
Regardless of mode, a winning hash that differs from the locally derived hash
fails closed with `ErrConflict`; the foreign hash is retained in the decision
for diagnosis and is never used as a receipt binding.

The zero `WriteStatus` is `Unknown`, and `WriteResult.Accepted()` also requires
a concrete hash, so local input errors cannot look like successful writes.

The public result describes propagation only. Receipt lookup and any retry or
confirmation policy remain separate caller operations.

## 0050. Standard fields are the protected core; non-core fields are observations

Status: Accepted (2026-10-11). This decision starts T07 in
`docs/design/project-roadmap.md`.

The protected result for a registered method is the set of fields declared by
the pinned `ethereum/execution-apis` result schema and applicable protocol
conditions. A provider response cannot enlarge that set. Method-specific code
may enforce request binding, fork applicability, and content integrity for
those fields, but it may not promote a vendor or future field into the
protected result merely because providers return it.

Fields outside that core are observations. They do not create a core conflict,
do not participate in typed-read acceptance, and do not acquire standard
meaning from appearing on more than one endpoint. The normal RPC surface
returns one core result or its existing error/status; source lists and raw
extension values remain in the opt-in diagnostic path.

For an extension path, the implementation may compute one internal acceptance
decision: a single canonical value is eligible for optional exposure only when
its support count reaches the invocation's dynamically computed threshold over
the fixed voting basis. Values below the threshold, missing values, and
multiple threshold-reaching values remain diagnostic observations. The public
model does not expose separate all/partial/single-source categories; those are
derived counts in evidence.

The acceptance threshold is a library decision, not user configuration. The
existing per-invocation basis snapshot and `Corroboration.Required(n)` are the
starting implementation seam. Public quorum, mode, and Byzantine-model
options are not part of the target interface and will be removed directly;
there is no compatibility layer for them. No provider observation can update
the official standard bundle. Only a pinned upstream `execution-apis` release
can promote an extension into the next protected core after schema, admission,
encoding, and replay checks pass.

This is provider-backed cross-source evidence. It is not an Ethereum consensus
claim, a BFT protocol, a canonicality claim, or a chain-finality claim.

T07 supersedes the caller-facing configuration portions of older decisions
0028–0030. Their fixed-membership and denominator safety constraints remain
internal invariants; their public mode, floor, and runtime-switch surfaces are
retired because the project has no released compatibility contract.

## 0051. Official receipt fields stay in the canonical protected result

Status: Accepted (2026-10-11). This amends the receipt portions of 0045, 0046,
and the corresponding current-result descriptions in the return-value design.

The pinned execution-apis result schema is the authority for protected receipt
fields. `from` is an official receipt field, so the receipt and block-receipts
canonical encoders retain its normalized value when a response supplies it;
the field is part of the comparison result and a disagreement is a conflict.
The encoders do not delete it after the official mask has retained it. Unknown
provider fields remain outside the protected result and are handled by the T07
diagnostic path.

The same schema-driven coverage checks used by production projectors inspect
the receipt, block-receipts, log, fee-history, and access-list encoders. A
future official field that is absent from one of these canonical encoders or
projectors fails the migration check until its path is explicitly handled.

## 0052. eth_call revert context is separate from the protected Value

Status: Accepted (2026-10-11). This starts T08 and supersedes the current-result
wording that treated the full JSON-RPC revert envelope as `Decision.Value`.

`eth_call` keeps its two internal dimensions: execution agreement and the
abstainable data dimension. A successful call still returns canonical DATA.
For a corroborated revert, `Decision.Value` contains only the accepted data
projection: a `data` member when the data cluster reaches the dynamic
threshold, or an empty object when data is missing, null, split, or withheld.
The provider error `code` and `message` are carried in `Decision.Revert` as
context selected from the winning representative. They do not participate in
the comparison key and do not become protected Core fields.

`RevertContext` preserves typed adapter compatibility by rebuilding the public
`RevertError` without reintroducing provider context into the protected Value.
Missing data, JSON null, empty `0x`, structured data, and concrete hex data keep
their existing distinct dimension semantics. Replay checks compare the
context-free Value against one source payload after applying the data
projection; they never splice fields across sources.

## 0053. Transaction Value keeps the existing context key without claiming inclusion proof

Status: Accepted (2026-10-11). This resolves T08.4's transaction encoding
choice in favor of the existing comparison key.

`eth_getTransactionByHash` retains its method-specific comparison key, which
includes the transaction's execution fields and the response's block context
when that context is present. The canonical Value is produced from the same
pinned execution-apis result shape after typed transaction admission; unknown
provider fields do not enter Value. The block hash, block number, and
transaction index in that Value are provider-backed context corroboration, not
an inclusion proof and not Ethereum consensus evidence. EthGuard does not
fetch a block proof or derive one from the transaction response.

Pending remains a response-shape distinction: a missing or JSON-null
`blockNumber` means the typed `DecodeTransaction` result is pending. The
encoder preserves that context shape, so pending does not become a mined
transaction and mined context is not synthesized for it. The adapter continues
to return the existing `(transaction, pending, error)` contract.

## 0054. Complete the evidence-channel API break

Status: Accepted (2026-10-11). This records the T08.6 compatibility break
described by 0048.

`rpc.Decision.Evidence` is now `Provenance`, carrying the selected source's
admission evidence and any rule-4e withheld bytes. `ethadapter.RevertError`
no longer exposes provider `Code` or `Message`, and it no longer implements
go-ethereum's `rpc.Error` or `ErrorCode()`. `ErrorData()` remains available for
protected revert data, and the provider context remains available only through
the internal decision evidence path and `Decision.Revert`.
`rpc.Observation.Evidence` remains the per-source admission-evidence channel;
only the Decision-layer `Evidence` field was retired.

## 0055. Replay goldens retain canonical Value digests

Status: Accepted (2026-10-11). This closes T08 audit leftover 2.

The `block-receipt-tx` replay golden keeps SHA-256 digests for canonical block
Values rather than embedding the full bytes. The digest makes byte changes
reviewable without duplicating large payloads; the runtime replay path still
compares the exact canonical bytes through `replayValueAgrees`. The choice does
not weaken the source records or typed/policy assertions.

## 0056. WSS raw error-data preservation is not feasible at the current seam

Status: Accepted (2026-10-11). This closes T08 audit leftover 4 with the
infeasible branch of its two-way exit.

HTTP preserves the raw JSON-RPC response body through `capturingTransport` and
`preservedDataError`, so missing `error.data`, JSON `null`, and concrete data
remain distinguishable before `observationRPCError` builds `rpc.RPCError`.
`TestPreserveErrorDataDistinguishesMissingAndNull` locks that HTTP input seam
together with the existing replay assertions.

The WSS path uses go-ethereum's private `websocketCodec` behind
`ethclient.DialContext`. Its public client options expose a dialer and message
limit, but no per-call raw-frame hook. A wrapper around the shared socket
cannot safely associate response frames with concurrent `CallContext` calls,
and a second socket/request would change the observed RPC operation and violate
the single long-lived source connection contract. Replacing the source client
abstraction with a raw-frame-aware WSS transport is a new transport seam and
trust-model project, outside T08.

The WSS missing/`null` collapse therefore remains an explicit limitation:
WSS goldens stay rejected, while HTTP retains the four-state replay contract.

### 0056.1 Supplement: the collapse is at `decodeError`, not the codec

Status: Accepted supplement (2026-10-12). Same decision, corrected technical
scope. Does not change 0056's exit conditions: WSS goldens stay rejected and
HTTP keeps the four-state replay contract until a fidelity fix is implemented
and this decision is upgraded.

The root cause analysis above must be narrowed. The collapse does not happen in
go-ethereum's `websocketCodec`: `jsonrpcMessage.Error` is a `json.RawMessage`
(`rpc/json.go`), and the raw error bytes stay present through
`handler.handleResponses` -> `op.resp` all the way back to the caller goroutine
in `Client.CallContext`. The precision is lost one step later, when
`resp.decodeError()` unmarshals `error` into `jsonError.Data interface{}`, which
maps both a missing member and a JSON `null` to `nil`.

However, "the raw bytes exist inside geth" does not mean EthGuard can obtain
them through public API. `rpc.ServerCodec` is exported in name, but its methods
(`readBatch`/`close`/`peerInfo`) and the `*jsonrpcMessage` parameter type are
all unexported, so an external package cannot implement it (`rpc/types.go`,
`rpc/json.go`). `DialOptions(...)` returns a geth `Client`, and `decodeError()`
is executed inside `Client.CallContext`, so replacing `WithWebsocketDialer` does
not bypass that step. The earlier "implement the public ServerCodec / 100-150
lines" reading was wrong and must not be used as an implementation basis.

The accurate statement is therefore: the loss point is at `decodeError`; the
repair direction is to establish EthGuard's own call interface inside pool and
then evaluate self-managed WSS request/response handling or an upstream
extension point, with cost still to be assessed. No line-count estimate is
valid before that evaluation. Establishing the seam does not itself mean
missing/null is recovered.

The near-term minimal slice is to express the unknown correctly: when
`ErrorData() == nil`, the fact is "cannot tell whether the upstream omitted
`data` or returned an explicit `null`", not "confirmed missing". This belongs
in call-level diagnostics first, without changing verdict behavior and without
adding a new comparison key. If an `RPCError` field is ever chosen, its default
value and compatibility with existing `RPCError{}` literals must be defined
first. Full analysis: `docs/design/wss-error-data-presence.md`; roadmap
dependencies: `docs/design/project-roadmap.md` T08 audit leftovers 3.1 and 4.

### 0056.2 Supplement: approved raw WSS production scope and unified Source

Status: Accepted production-scope supplement (2026-11-01, user authorized).
This authorizes implementation; it does not assert runtime wiring or passing
checks. The historical geth limitation above remains applicable to that adapter.

Approve explicit opt-in raw WSS sources in the same read/write pool as HTTP,
preserving missing, JSON `null`, `"0x"`, and concrete `error.data` values without
an integration-layer downgrade to unknown. Explicit null may therefore become
`reverted|null` rather than geth's `reverted|missing`; both abstain in the data
dimension, but comparison keys and evidence can differ. This finite production
behavior upgrade does not change the HTTP four-state contract.

The provider-backed WSS golden gate remains separate and in force. Real
provider null is still unobserved; deterministic in-process or synthetic
responses are implementation evidence, not provider-backed golden evidence.
This supplement does not claim that W4 or that evidence gate has passed.

WSS is not readonly. Existing fixed-member write broadcast includes configured
WSS sources; do not add read-only roles, separate read-only combinations, or
change fixed members, frozen basis, denominator, thresholds, or unit weights.
Unify error interpretation and shared read/write health, not fault distribution.
HTTP and WSS endpoints for the same backend are not independent trust sources.

Unsupported method `-32601` is per-method capability/rejection evidence, not a
global provider failure: record healthy success and reset consecutive failures.
RPC `429`, `-32005`, and `-32016` are rate-limit failures and slow scheduling
pace under common rules. A `WriteRejected` result can coexist with unknown
transport delivery; it proves neither transaction invalidity nor non-submission.
Health failure counts are per attempted emission, not per socket disconnect;
unattempted scheduling gates do not create failures or shrink the basis.

Distinguish explicit Close, pending-response cancellation, failed/interrupted
frame write, read failure, and read limit. Pending-response cancellation keeps
the socket; cancellation before an actual frame write also must not break it.
Only a failed/interrupted actual frame write requires abort for write-integrity
reasons. Read failure/read limit independently invalidate the connection, and
explicit Close ends it. Never replay the invocation; pool-owned lazy dialing on
the next independent call is not background reconnect. Do not add queues,
active keepalive, background reconnect, automatic fallback, or replay.

Transport selection is explicit per source, defaulting to `native-http`.
Composition-root dispatch owns adapter selection using the existing source
identity; no business-method URL-scheme routing or second source registry.
The approved decisions and implementation acceptance contract are recorded in
`docs/design/wss-unified-source-write-path.md` and
`docs/design/wss-productionization-decisions.md`. Earlier recommendations to
keep WSS adapter-only or use an independent read-only combination are resolved
in favor of this unified Source direction, not retained as implementation gates.

## 0057. No external consumers exist; API breaks need no deprecation window

Status: Accepted (2026-10-18). This closes the T08 open item "does any external
user reference this module via `replace` / `go.work` (decides whether API
breaks need a deprecation window)" with a written negative conclusion.

Verification performed (2026-10-18):

1. `go.mod` declares `module github.com/codermaybe/ethguard` and contains no
   `replace` directive, neither pointing at this repository nor at any other
   consumer path.
2. No `go.work` file exists in this repository or its parent directories; the
   development setup is a single main module.
3. The local module cache `$(go env GOPATH)/pkg/mod/cache/download/` contains
   zero occurrences of the string `ethguard`. This module has never been
   published to a module proxy and has never been fetched as a dependency by
   any other module on this machine.
4. The repository carries no git tags, so no released version exists for an
   external consumer to pin.
5. The only importers of the module path are packages inside `ethguard` itself
   (README and `examples/` use `github.com/codermaybe/ethguard/...` as
   documented usage, not external consumption).

Conclusion: there are no external consumers of this module. The API breaks
recorded in 0048 and 0054 (`rpc.Decision.Evidence` renamed to `Provenance`,
`RevertError` losing `Code`, `Message`, and `ErrorCode()`/`rpc.Error`) needed
no deprecation window, and none was granted.

This conclusion is conditional, not permanent. It holds only while (a) the
module remains unpublished and (b) no external `replace` / `go.work` consumer
appears. The first release of this module, or the first appearance of an
external consumer, invalidates both premises; from that point on, subsequent
API breaks must re-apply standard deprecation-window discipline (retain the
removed identifiers for one release cycle with a deprecation marker before
deletion).

## 0058. Provider weighting is rejected; reputation and failure-domain stay deferred

Status: Accepted (2026-10-12).

EthGuard treats every configured source as equally untrusted. Provider
weighting is therefore **rejected as a matter of principle**, not deferred as
an unfinished feature. Weights create a trust lever an attacker can exploit
without forging a value: by shaping which source looks "more reliable", an
attacker needs fewer resources to steer the decision. Removing weights removes
that lever entirely, so no source can earn extra influence through observed
behavior. This is also what keeps the `Unknown`/`Conflict` boundary honest —
with weights there is always a "the weighted majority passed anyway" argument
that would pressure a fabricated conclusion into place.

This is distinct from two related but separate items, which remain **deferred**
and are not decided against here:

- provider **reputation** models;
- **failure-domain** models (independent-failure grouping).

Both are open trust-model questions; rejecting weighting does not reject them.
They stay under "暂不推进" in `project-roadmap.md`. The roadmap carries the
conclusion and the pointer; this decision is the rule body.

## 0059. Live canary is an observation contract, not a proof

Status: Accepted (2026-10-23). Freezes T10.0. The rule body is
`docs/design/live-canary-contract.md`.

A live canary has exactly three run states: `passed`, `failed`, and
`inconclusive`, with precedence `failed > inconclusive > passed`. `inconclusive`
is not success: a workflow that uploads an inconclusive artifact does not
produce a passed canary and cannot satisfy a release gate. `passed` means the
fixed plan completed, expected statuses were met, evidence conservation held,
and no failed or inconclusive reason exists. It does not mean providers agreed,
values are correct, or the result is canonical.

Membership is fixed per run at a minimum of 3 and a maximum of 12. Members are
selected once from a Chainlist snapshot by the closed `chainlist-sorted-v1`
algorithm: HTTPS only, credential filtering, pool-equivalent endpoint
deduplication, normalized-endpoint-ID byte-order sort, then a cap. The voting
basis and denominator are frozen before the first business RPC; failed members
stay in the denominator and are never replaced. Chainlist remains discovery
only and never a trust ranking or weight (0058).

Amendment (2026-10-23, T10.6): the first real run found selected URLs carrying
path-embedded credentials. The contract required an algorithm-version bump, so
selection is now `chainlist-sorted-v2`, which adds the path credential rule
without changing the trust model, denominator semantics, or plan.

The fixed plan `mainnet-canary-v1` covers chain identity, a provider-reported
finalized-tag reference establishment and state read, a pinned block, a
feeHistory height rewrite, a typed block adapter, and a corroborated-null
receipt that maps to typed `NotFound`. Each moving-tag read establishes its own
reference; cross-call anchor caching remains forbidden (0026/0037). The
`finalized` tag is a provider report, not finality.

Reference scope is frozen: the **run reference** is the one established by
`reference.finalized-balance`, and `$reference.hash` always means that hash.
Other moving-tag steps (for example feeHistory) establish their own **step
reference**, bound only within that step; they do not refresh or replace the
run reference. Equality between a step reference and the run reference is
permitted but is not required and must not be asserted. No second placeholder
is added in v1.

Failure classification is closed. Code or contract failures (request binding,
illegal state, missing evidence, denominator change, identity mismatch,
schema/typed decode) make the run `failed`. External availability conditions
(registry, member count, provider unreachable/429/timeout, reference/identity
not corroborated, quorum, run timeout) make it `inconclusive`; semantic or
shape faults make it inconclusive only when the expected status is not met. A
minority reject is a recorded observation and does not by itself make the run
inconclusive; provider availability faults do, even when the decision still met
its expected status.

The report must record observed prepared requests and reference evidence, not
reconstructed ones. Per-source fault attribution must come from a structured
evidence channel, never error-string guessing. The manifest/report examples are
synthetic shapes, not evidence.

This decision changes no reference policy, no `expect/v1` or `batch.json`
schema, no method count, no WSS presence behavior, and no production
adjudication. Even an externally published live artifact with digests is
provider-backed observation: it is not consensus, finality, canonicality,
provider independence, or proof of future reliability.

## 0060. Execution API is normative; client-library dependence is a tracked migration debt

Status: Recorded requirement, solution open (2026-10-24).

The Execution APIs specifications are the normative reference for Ethereum
Execution JSON-RPC method names, parameter forms, response fields, and the
standard boundary. They are the reliable source for what EthGuard may claim as
an official method contract.

There is no equally complete, normative specification for the provider-side
transport behavior, error decoding, WebSocket details, typed client behavior,
or compatibility conventions that sit below that method contract. EthGuard
therefore uses go-ethereum as a de facto implementation and type reference,
not as an authority that defines upstream truth. `ethclient` and the related
go-ethereum packages are useful adapters, but their behavior and dependency
graph can change independently of the Execution APIs contract.

This creates a tracked architecture debt with two separate parts:

1. **semantic reference debt**: provider behavior outside the Execution APIs
   is observed and classified, not standardized by the library;
2. **implementation coupling debt**: the pool and transport seam currently
   expose concrete go-ethereum client types, while typed values and codecs use
   go-ethereum packages across the adapter and object encoders.

The required direction is gradual: keep the public ethclient-shaped
compatibility surface, establish a small internal RPC connection seam, and
evaluate transport and type replacement behind that seam. A full removal of
go-ethereum is not approved by this record. It must not be started as a
big-bang rewrite, and it must not be mixed into T10 evidence or used to claim
that a new implementation is a stronger upstream standard.

Any future migration proposal must separately quantify transport, wire-error,
WebSocket, Ethereum-type, cryptographic, and test-fixture replacement; keep
the Execution APIs contract as the normative oracle; and pass the existing
offline, adapter, and external live evidence gates at each slice.

Scope clarification (2026-10-24): the compatibility surface and Ethereum
semantic types remain aligned with go-ethereum. EthGuard does not create a
parallel `Block`/`Receipt`/`Transaction` type system, hex codec, or consensus
encoding merely to remove a dependency. The migration target is the internal
connection and RPC transport seam used to interact with upstream nodes:
connection lifetime, HTTP/WSS behavior, request deadlines, raw error-data
presence, and source-attributed evidence. That seam must preserve the
go-ethereum-facing API and types while allowing EthGuard to control and test
the provider-facing behavior. This is an ownership boundary, not a claim that
EthGuard's transport becomes a new Ethereum standard.

## 0061. Revert data spelling and local whole-answer shape are canonical/admissible

Status: Accepted (2026-10-24). This is a representation and admission fix, not
a change to clustering, thresholds, voting modes, or the protected field set.
It supersedes the pre-3a wording in `return-value-design.md` section 14.2 that
let an accepted revert data spelling follow the representative source.

`eth_call` already separates provider `code`/`message` into `Decision.Revert`
(0052). For a corroborated revert whose data cluster reaches the threshold, the
`data` member of `Decision.Value` is now rendered in one canonical spelling:
valid hex bytes are lowercased while preserving the `0x` prefix, and non-hex
JSON data is reduced through the same generic JSON decode already used by the
data comparison key. The representative still selects which admitted envelope
supplies the accepted data projection; it no longer decides whether `0xDEAD`
or `0xdead` appears in Value. Withheld, missing, null, split, and empty data
keep rule 4e's existing deletion/abstain behavior; `code` and `message` stay
out of Value.

`eth_syncing` and `net_listening` are upstream-local whole-answer methods.
Their policies now admit only the wire shapes the method contract defines:
`eth_syncing` accepts `false` or a progress object, and `net_listening` accepts
a boolean. JSON `null`, `true` for syncing, scalars, and other top-level shapes
are normalization faults. Legal answers still resolve as `Selected` and never
become `Corroborated`; no threshold or denominator changes. The syncing
progress object is admitted as a whole answer: its members are not
individually validated at the policy boundary, and a wrong-typed nested member
is reported by the typed projection (`Client.Syncing` returns
`ErrMalformedResponse`). T09 does not synthesize the object form; pipeline
5.1.1 keeps it a capture gap. This boundary is therefore pinned by the focused
shape test and the existing typed decoder, not by a T09 field-lifecycle claim.

Why: T09.2's protected-Value invariant cannot hold if rotating capture order
moves the `eth_call` data spelling, and T09.1's notfound scenario cannot
distinguish absence from a negative local state if `null` unmarshals to
`false`. Alternatives considered: keep representative spelling and mark the
gap (rejected: contradicts the canonical-Value direction of 0041/0047 and the
T09 invariant); add a second runtime field registry (rejected by 0040); change
the generic Local resolver for every method (rejected: peer counts and future
local methods have their own shape gates). The fix stays at the method's
normalizer/canonical data projection.

Focused evidence:
`TestCallRevertCanonicalDataValue` (rotated hex/non-hex spellings produce one
Value, representative still moves), `TestLocalWholeAnswerShapeAdmission`
(`eth_syncing`/`net_listening` admit legal shapes and fault null/wrong types),
and `TestRepresentativeIsFirstCapturedSource` (representative/provenance rules
unchanged where the value key is not canonical).

## 0062. Pool membership is fixed at construction; health only gates scheduling

Status: Implemented (2026-10-29; `pool.NewWithMembers`, no public `Join`/`Remove`; `CollectVoting` retains every configured member in the basis).

A Client's voting membership is admitted exactly once when its pool is
constructed. There is no runtime add/remove API and no configuration hot
reload; changing members requires a new Client or process. The pool may update
health, cooldown, rate limiting, tip freshness, and request pacing from each
response, and those signals may pause or resume individual requests, but they
never add, remove, replace, or reweight a voting member. Every configured
member keeps its slot in the invocation's frozen basis; failure or a scheduling
gate reduces support, never the denominator or the threshold.

Why: an external remove can shrink the denominator and lower the effective
majority; an external add can change N and the trust set. Health-driven
membership or accuracy weighting would let an upstream, or a colluding
majority, influence who is eligible to vote. Accuracy is adjudicated from
untrusted observations, not from a per-source health metric. Per-invocation
freeze (0025), unit votes (0028), and health-only scheduling remain; only
0027's runtime membership operations are superseded. The pool remains
reachable through `Client.Pool` for diagnostics; that surface exposes no
membership mutation, and no health signal can change the basis.

Focused evidence:
`TestNewWithMembersAdmitsFixedMembership`,
`TestNewWithMembersDeduplicatesEndpointsAndRejectsNameCollisions`,
`TestCollectVotingKeepsCoolingMemberInBasis`,
`TestFixedMembershipAndModeChanges`, and
`TestRefusesWithoutDegradation`.

## 0063. Keep the resolver policy seam as a deep module

Status: Accepted (2026-10-31). This closes the "continue flattening the resolver
seam" decision with the retain-deep-module branch; it records an architectural
boundary, not a behavior change.

Method-stage orchestration is already owned by explicit `rpc.ReadPlan` values:
validate/prepare, reference establishment, collect, admit, resolve, and project
no longer traverse a decorator chain, and the default runtime registry is
assembled only from plans. What remains behind `ReadPlan.Resolver` is a small
number of resolver-owned semantics: normalization into the comparison key,
plain and corroborated resolution, optional per-source outcome, canonical value
selection, resolver-domain errors, agreement/RPC-error capabilities, the
resolver columns of `MethodRule`, and the block-specific result wrapper. These
are the behaviors RS0 inventoried and RS1 froze; RS2 kept `blockPolicy` as a
deep module and RS4 quarantined the legacy constructors behind the
establishment seam.

Decision: keep `rpc.Policy` as the resolver deep module. Do not split it
further, and do not introduce a parallel ResolverPlan value model, solely to
reach zero decorator-shaped composition. The plan path reads capabilities once
from the resolver value and from the plan's declared kind; it neither traverses
nor reconstructs a decorator chain, and the legacy constructor families remain
compatibility and plan-equivalence surfaces rather than runtime facts.

Why: the current seam carries no request stage, no side effect, and no network
callback; it is small, testable, and shared by strict, median, local, call
revert, and block-specific resolution. Splitting it by capability would move
knowledge out of the resolver value into a second registry, duplicate the
`MethodRule` columns, and make the plan/legacy equivalence checks report on two
different shapes. The maintenance risk that motivated flattening was
stage-carrying wrappers; RS4's quarantine and RS3's capability interlock pin
that boundary without forbidding a deep resolver.

Revisit triggers: a resolver wrapper regains Prepare/reference/network control
or request-scoped side effects; the plan/legacy behavior matrix diverges in a
way the shared helpers cannot remove; a required capability cannot be expressed
by the resolver value's method set without decorator traversal; or the optional
interface surface of `Policy` grows beyond the single checked-read point in the
plan pipeline. Any of these starts a new decision with its own migration,
equivalence evidence, and rollback.

Impact: documentation only. No resolver, plan, aggregator, quorum, reference,
typed, or method-count behavior changes. Decision 0040's amendment (ReadPlan
supersedes "decorator composition is the only executable fact") and RS2's
blockPolicy record remain in force.

Rollback: revert this record; there is no behavioral state to restore. A future
split must be proposed as a new decisions entry and may not cite this decision
as authorization.

Open questions: the shape of a future ResolverPlan (only if a revisit trigger
fires); final ownership of `MethodRuleSource` columns; whether the agreement
and RPC-error capabilities should ever converge into fewer interfaces (no
current evidence; do not pre-design).

Focused evidence:
`docs/design/capture-golden-contract.md` (consolidated dated observations),
`docs/design/resolver-seam-contract.md`,
`rpc/methods/resolver_capability_interlock_test.go`,
`aggregator/resolver_capability_interlock_test.go`,
`internal/runtime/legacy_quarantine_interlock_test.go`,
`TestFeeHistoryPlanPathOwnsTheFullOutcome`,
`TestFeeHistoryPlanAndWrapperBehaveAlike`.

## 0064. HTTP and explicit raw WSS share one fixed Source model

Status: Accepted and implemented (2026-11-01, user authorized).

Transport does not determine read/write roles. Explicit raw WSS sources enter
the same pool, read plans, write routing, evidence and health classification as
HTTP. Broadcast includes every requestable fixed member; forwarded mode retains
its existing one-source behavior. No read-only role, alternate registry,
transport-specific write branch, membership change or denominator reduction.
Different transports may have different correlated failure distributions.

`config.Upstream.Transport` selects `native-http` or `wss`; omitted transport
keeps native HTTP, or the existing explicitly injected compatibility dialer.
Explicit selections must match their endpoint scheme and cannot coexist with
an injected pool-wide dialer. The composition root binds `pool.Member.Dialer`
once; nil inherits `pool.WithDialer`. Source owns that immutable factory through
its ordinary lazy-dial lifecycle. Business methods do not inspect URL schemes.

An unsupported method is request-level capability evidence, not a global health
failure. `-32601` is healthy and resets consecutive failures. Recognized rate
limits, including code-only `429`, `-32005`, `-32016`, fail health and slow pace.
Read/write health is shared; each attributable attempted emission contributes
one failure, not one per physical disconnect. Three consecutive failures open
the existing 30-second gate, without deleting members or reducing thresholds.
Scheduling gates create no new health failures. Long-term method capability
mismatch belongs to construction-time source selection, not health eviction.

Unknown transaction delivery is never replayed automatically. `WriteRejected`
can coexist with silent transport outcomes and proves neither invalidity nor
non-submission. Close drains existing pending calls; cancellation before a frame
write or while awaiting a response does not poison a healthy socket. Actual
frame-write failure, read failure and read limit abort it. Read-limit errors
retain both body-too-large and connection-closed classifications so pool drops
the unusable transport immediately and the next independent invocation can dial.

Raw presence production approval is 0056.2; provider-backed WSS four-state
goldens remain prohibited while real null evidence is absent. Same-backend
HTTP/WSS endpoints are not independent trust sources. No automatic fallback,
background reconnect, active keepalive, subscription or internal queue is added.

Behavioral evidence: `TestUnifiedSourceWriteOutcomes`,
`TestMixedSourcesPreserveCallErrorData`, `TestRateLimitHealthAcrossTransports`,
`TestRateLimitCooldownRetainsReadWriteMembership`,
`TestSharedDisconnectCountsAttemptedEmissionsAndRedials`,
`TestReadLimitDiscardsClosedTransportBeforeNextInvocation`, and
`internal/transport/wss/lifecycle_test.go`. Full checks and live-observation
limits are recorded in `docs/design/roadmap-completion-report.md`.

Rollback: remove explicit WSS configuration by constructing a new Client with
the desired trust set. Never silently drop WSS members from a running Client.

## 0065. One Client, Geth-shaped typed reads, and the pre-release break policy

Status: Accepted and implemented (2026-11-05).

`ethguard.Client` is the module's only public client. The `ethadapter`
package, `Wrap`, `Unwrap` and every shim or alias surface are deleted with no
deprecation window; the adapter's Geth-shaped methods, parameter conversion,
request-answer binding and `RevertError` mapping moved onto the root Client
verbatim. This supersedes the surface split of decisions 0011 and 0018: the
call shapes they froze survive, their two-surface carrier does not. Decision
0057's "no external consumers" premise is void — the pre-release policy below
replaces it.

The public typed surface is Geth-shaped per the frozen execution-plan matrix:
`ChainID`, `BalanceAt`, `BlockByHash`, `BlockByNumber`, `BlockNumber`,
`BlockReceipts(gethrpc.BlockNumberOrHash)`, `TransactionReceipt`,
`TransactionByHash` (with the pending flag), `NonceAt`, `StorageAt`, `CodeAt`,
`SuggestGasTipCap`, `SuggestGasPrice`, `CallContract`, `EstimateGas`,
`FilterLogs`, `PeerCount`, `SyncProgress`, `FeeHistory(*ethereum.FeeHistory)`,
`BlobBaseFee`, `NetworkID`, and the retained EthGuard extension
`CreateAccessList` without decision evidence in its return value.
`net_listening` has no typed method — its full decision comes from `Call`.
The old decision-bearing typed methods are deleted; `Call` stays the generic
decision entry. Classification keeps the EthGuard sentinel surface and
fail-closed semantics: `ethereum.NotFound` for corroborated absence,
`ErrConflict` under an unmet corroboration requirement, `RevertError` as a
`gethrpc.DataError` that is not a `gethrpc.Error`.

Evidence stays a four-layer API with no new parallel entry points: (1)
typed classified errors on clean-value returns, (2) generic `Call` returning
the full `rpc.Decision`, (3) opt-in invocation-scoped `WithUncertain` raw
source material, (4) `observe.Recorder` events for audit and operations — the
recorder is never a synchronous business return channel. No
`*WithDecision`, `*WithEvidence` or `LastDecision` API exists.

The typed corroboration requirement rides the invocation, not the context and
not the request: typed facade methods aggregate through
`aggregator.AggregateStrict`, which records the requirement when the
invocation is built, and the resolution gate reads
`Invocation.RequireCorroboration()`. `Call` never sets it. Forwarded mode and
the pending-local route keep their exemptions. The `rpc.RequireCorroborated`
context input is removed; `refcontext` keeps only the `Capture` that carries
partial reference evidence on establishment failure.

Construction gains the multi-source entries: `config.FromEndpoints` (errors
carry the field path, endpoint index and a fix hint), root `Dial` (two or
more distinct endpoints, default configuration, no implicit ChainID, lazy),
`DialContext` (context bounds construction), `DialUncorroborated` (the
explicit single-source Forwarded entry per 0030), `LoadFile`, and
`WithChainID` with Go-option precedence. The anchor facade is query-only:
the resolver injection aliases and constructors are deleted; `Client` owns
its runtime-built resolver, and `AnchorBlockHashForTag` passes its tag
explicitly.

`gethcompat` and `internal/transport/geth` remain the explicit transport
compatibility seam and nothing more: default construction does not link
them, they cannot alter pool/Decision/reference/quorum semantics, they own no
second typed decoder, and they do not reintroduce a second client surface.
The frozen `BlockNumberOrHash` parameter makes the root facade link
go-ethereum/rpc — and transitively gorilla/websocket — for the type only;
the link gate pins that exception to go-ethereum's type surface while the
WSS production path stays absolute.

Pre-release break policy: until the first stable (v1) release, a beta or
minor-version increment may break the public API without a deprecation
window, provided the break lands in the release notes with a migration note
and the release gate passes. Decision 0057's no-consumer rationale no longer
applies, so post-v1 breaks follow ordinary semver with a deprecation window.

Behavioral evidence: the root typed suite (`typed_*_test.go`), the
architecture interlocks (`TestArchitectureDependencyInterlock`,
`TestDefaultBuildExcludesEthclient`), the corroboration-gate replay fixtures
(`TestReplayTypedReadGateRejectsUncorroboratedCall`), and the verification
integration matrix.

## 0066. Dual facade with one execution owner: CallResult, ResultCapture, and the EthClient view

Status: Accepted and implemented (2026-11-06).

This decision partially supersedes 0065. One runtime owner, the pre-release
break policy, and the gethcompat transport-seam boundaries remain. The single
public Client surface is replaced by two independent method facades: native
result-bearing methods and a view with official Geth signatures. The former
four-layer evidence API is replaced by one CallResult model and two delivery
forms; raw-material capture and generic read routing also change.
Where 0065 said the typed methods return clean values with classified errors
and evidence stays behind `Call` and `WithUncertain`, this decision replaces
that carrier split with one execution result delivered at every public
operation, and it narrows the generic entry to declared reads.

### Root native and the private view

The root `Client` keeps every business method and gains result-bearing
signatures: each of the 21 Geth-shaped typed reads appends a `CallResult`
before the final error, the writes return `(CallResult, error)`, and the
native extensions (`CreateAccessList`, the three anchor methods) carry the
result too. A second facade `EthClient` is reachable through
`(*Client).EthClient()` and holds a private `owner *Client` field — never an
anonymous embedding — exposing exactly the official go-ethereum-shaped
surface: the 21 typed reads with their locked-version signatures,
`SendTransaction(ctx, tx) error`, and `Close`. It adds no anchor, Call, Pool,
Mode, Normalize, raw-write, or CreateAccessList surface. The view performs no
networking of its own and builds no second pool; it is a thin projection of
the same shared execution path, and no pointer-identity or zero-allocation
promise is made for it. `Close` exists on both; both reach the same
lifecycle. The view satisfies `bind/v2.ContractCaller` and
`bind/v2.DeployBackend` at the locked go-ethereum version and nothing more —
it is not `*ethclient.Client`, and documentation must not promise universal
SDK drop-in.

### CallResult and the two-layer fact split

`CallResult` carries at most one of `Decision` (reads) or `WriteDecision`
(writes), an optional `UncertainResult` when source-evidence collection is
enabled, and `Err` — the call's final business conclusion, identical to the
method's trailing error. `IsCorroborated` tests only `Decision.Status`;
`IsWriteAccepted` tests status plus a non-empty hash and never claims mining.
Read and write decisions never mix in one result. The `Decision` inside a
failed call keeps the aggregation facts that actually formed — a failed
establishment keeps its reference evidence, a confirmed receipt-null keeps
its corroborated null, a revert keeps its aggregated classification and
data — while the public failure path clears only `Value` on a main
aggregation failure. The old outer rule "any error forces Unknown" is
retired: `Status` states what the invocation established, the trailing error
states why the business call did not succeed, and `CallResult.Err` equals
that trailing error.

### One execution owner

Every public operation runs through one shared implementation that owns
validation, reference establishment, aggregation, adjudication, typed
projection, capture binding, and the single final publication of the result.
The two facades differ only in input shape and delivery; internal helpers
call shared private implementations with explicit state, never re-enter a
public facade. A capture binds atomically at the public entry: a second
independent call on the same `ResultCapture` handle permanently invalidates
it (`ErrCaptureReused` on subsequent `Result`), while the second call itself
still executes under the normal contract. A call that exits abnormally —
panic — propagates and marks the capture aborted (`ErrCaptureAborted`);
capture errors never enter business errors and never replace
`CallResult.Err`. A zero-value or nil capture reads as zero result, false,
nil.

### Raw material and budgets

`WithResult(ctx)` creates the opt-in `ResultCapture` on the context;
`WithSourceEvidence(ctx, budgetBytes)` only configures immutable retention
(budget > 0, else a wrapped `ErrInvalidRequest`; last configuration on a
derived chain wins). Collection stays opt-in and invocation-scoped, replaces
the `WithUncertain`/`UncertainCapture` public surface, and never changes
business outcomes: budget exhaustion stops retention only, never a source
request, a quorum, or a vote. The retention budget and the transport response
limits stay independent. Enabled collection yields a non-nil (possibly
empty) `UncertainResult`; without it the field is nil.

### Isolation and request facts

Every known mutable result graph — `ReferenceEvidence`, `Decision`,
`WriteDecision`, `UncertainResult`, extensions, diagnostics, dimensions,
write rejections — gets an explicit recursive `Clone`; top-level slice copies
and reflect deep-copies are banned. `Decision.Prepared` becomes
`*rpc.PreparedRequest` carrying `Method` and the frozen parameter JSON
(`Params json.RawMessage`) captured from the actually prepared request —
including reference rewrites and one controlled serialization for custom
marshalers — never a reconstruction or the caller's live objects. Errors
stay uncloned interfaces with `errors.Is/As` preserved; library-owned errors
with mutable payloads freeze before publication. The `IsCorroborated(err)`
helper is deleted; callers check the aggregation error and `Status`
explicitly.

### Lifecycle

The root `Client` owns a cancellation signal. Every public operation derives
its context from both the caller's context and the owner's lifecycle, so an
owner `Close` converges in-flight HTTP, WSS, reference, read, and broadcast
work; new calls fail with the pool's existing `ErrPoolClosed` before any
network contact. User cancellation that wins first keeps its `context`
cause. Completed results are never rewritten by a later close. Concurrent
and repeated `Close` share one completion signal and wait for the pool's own
background commitments (the tip sampler) — without holding locks across RPC
or rewriting correct pool internals.

### Generic Call routing

`Call(ctx, method, params...)` becomes a result-bearing read-only operation:
the allow-list is the existing catalog/read-plan registry (one source of
truth), acceptance is checked before any network contact, and write,
subscription, and unknown methods fail locally with `ErrInvalidRequest`
(`eth_sendRawTransaction` points at `SendRawTransaction`). Declared reads
keep their own selection, pending-local, and explicit single-source
Forwarded semantics. `CallInto` and the public uncertain-capture aliases are
deleted with no shims; repository consumers and the documentation set
migrate in the same change.

Evidence: the dual-facade execution plan
(`docs/design/dual-facade-execution-plan.md`, the acceptance matrix A01—A15
with its review-fix round), the API-contract and view-surface tests
(`ethclient_view_test.go`, `call_result_facts_test.go`, `call_route_test.go`,
`client_lifecycle_test.go`, `result_capture_test.go`, the budget collector
suite), and the full G2/G3 gate results recorded in the execution plan.

Historical-document note (2026-11-11 cleanup): the completed execution plan is
retained in Git, not as a current instruction document. Its ongoing obligations
now live in the topology, compatibility and method-verification contracts.

## 0067. EthClient view includes synchronous writes and subscriptions

Status: Accepted and implemented (2026-11-07).

The implemented view surface is larger than the initial 0066 inventory: in
addition to the official typed reads, `EthClient` exposes `SendTransactionSync`,
`SendRawTransactionSync`, `SubscribeNewHead`, `SubscribeFilterLogs`,
`SubscribeTransactionReceipts`, and `Close`. These methods remain projections
of the same owner and do not create a second execution or evidence surface.

The WSS transport provides an opt-in bounded notification stream. Root
subscription aggregation fixes its source snapshot and quorum, performs
generation-checked per-source resubscription, and stops on owner close or
unsubscribe. Transport-level keepalive and replay remain deferred. `SimulateV1`
remains outside the default `EthClient` surface as recorded by the compatibility
policy.

Evidence: the production surface is implemented in `ethclient_view.go`,
`subscription.go`, `internal/subscription`, and `internal/transport/wss`.
Coverage includes the client view tests, subscription aggregation tests, WSS
notification tests, and the full CI test, vet, build, and lint gates. Receipt
Pulls reconstruct the complete block batch with `eth_getBlockReceipts`; transport
keepalive/replay remain deferred, and `SimulateV1` remains exposed only through
`gethcompat`.

## 0068. Receipt wire fidelity and declared semantic equivalence

Status: Accepted and implemented (2026-11-11). Supersedes receipt optional-requiredness,
null omission and status-over-root projection in 0045/0046/0051; other object
contracts are unchanged.

Official result shape, compatibility input spelling, method semantics,
comparison equivalence and typed projection are separate obligations. Shape
validity does not establish equal values. Equivalence must preserve every
protected claim: hex case, JSON escapes and object order may normalize;
different DATA bytes or quantity values may not. A method that compares only
a coarser conclusion cannot return one source's distinct payload as though
that payload was corroborated.

Receipt Value keeps the pinned official fields. `from` and `effectiveGasPrice`
are required, non-null, source-provided and compared. Missing fields are not
derived from a transaction, borrowed from another source or silently defaulted.
`type` is optional but, when supplied, must be a non-null hex byte. Optional
nonnullable quantities/hashes do not treat explicit null as absence. Nullable
`to` and `contractAddress` retain missing/null/address separately; no implicit
zero address and no equivalence between those states is asserted. When both
`status` and `root` are supplied, both are validated, compared and delivered;
at least one remains required by the method contract. This does not infer fork
applicability or establish a state-root proof.

The official `status` description permits only failure (0) or success (1),
although its machine pattern accepts any QUANTITY. Both method admission and
direct typed projection reject other outcomes; they do not collapse arbitrary
nonzero values into success. `status:0x2` is a schema-valid counterexample used
to verify semantic rejection and the unchanged denominator. Existing embedded
log `blockTimestamp:null` compatibility still normalizes to omission before the
official receipt constructor; the log objects validated for bloom and binding
are the ones delivered, not metadata from a second source or interpretation.

Admit binds the transaction/block request; Encode checks canonical protected
fields and bloom/log consistency; the canonical bytes are the comparison key
for both receipt methods. Faults cannot vote and stay in the frozen denominator.
No cross-source assembly or representative metadata restoration is permitted.
Existing complete-log requirements and zero-log-hash tolerance remain explicit
project acceptance policy, not full official-input coverage or unconditional
parent binding. Receipt-set completeness, trie inclusion, canonicality and
execution correctness are not proved.

The official Geth `types.Receipt` projection does not carry sender/recipient
information or every wire-presence distinction. Those remain in the protected
Decision.Value, not invented typed fields. Typed projection must retain the
fields its upstream type actually exposes. SyncProgress separately retains all
seven previously omitted upstream synchronization/index counters so upstream
`Done()` sees the reported remaining work.

Verification (2026-11-11): targeted `-run` checks passed for receipt objects,
wire receipt parity/HexByte, method receipt/admission behavior, direct typed
receipt/SyncProgress, public facade receipt/SyncProgress, receipt integration
and field lifecycle/mutations/typed round-trips, synchronous-write receipts,
the existing block-receipt-tx capture replay, and root receipt subscription
aggregation. Consumer fixtures were corrected to supply the required sender
and omit Geth's typed-only empty `root:"0x"`; production does not repair such
malformed source claims. Obsolete error-wording/stage and null-omission pins
were removed; evidence, classification and fixed-denominator assertions remain.

`TestReceiptWireOfficialVectors` and `TestReceiptWireCapturedReplay` validate
input/output against the independently decoded pinned schema and compare typed
values with the original payload projection through native HTTP/raw WSS.
The capture loader checks the original archive hashes. The latter replays the
dated 2026-09-23 receipt-one/receipt-null records; re-transporting and synthetic
spelling changes do not create provider observations. Syncing object cases are
synthetic, not observed provider samples. No live RPC, Anvil, full release,
repository-wide or race gate was run for this bounded change.

## 0069. Autonomous method definitions and whole-key state branches

Status: Accepted design (2026-11-11). The two-method organization pilot and
preceding runtime slice were archived in separate commits on 2026-11-12;
the switch refinement and full migration remain planned. Refines the per-method
ownership direction in 0005; its historical facade/file layout is not revived.

Each formal method owns its RPC name, public business mapping, existing
MethodSpec, read-only descriptor, preparation, compatibility and admission
assembly. Inventory and catalog collect definitions. Public Go signatures
stay on the facade; shared object checks and codecs stay with their existing
owners. Methods do not reuse sibling preparation or correction functions.
One RPC policy may serve several public wrappers, and existing extensions or
non-read families are not removed or turned into read policies by relocation.

Audited compatibility is expressed as an outer switch on an official direct
key and, where needed, an inner switch on that key's whole-value state.
Context is read from an unchanged same-source snapshot; corrections go into
a separate candidate. Missing-rule keys and present keys are dispatched once.
No nested-path or array-element correction registry, state framework, second
field schema or empty switch for methods without special rules is introduced.
Unmatched official values still undergo validation, encoding and comparison.

Official schema validation follows bounded compatibility conversion; shared
object and request constraints remain mandatory before voting. Projection
membership alone does not validate a value. Typed encoding must not silently
drop protected official fields or restore unvalidated fields by merging.
Original evidence, whole-source comparison, existing protection domains,
fixed membership/denominators and health ownership remain unchanged.

Reason: method exceptions and refusal conditions should be readable together,
while shared correctness has one owner. Explicit state branches make audited
alternatives reviewable without introducing a rule language or broadening the
correction unit. Organization moves and semantic changes are delivered
separately, in small batches accepted by the controller with at most two
active agents. Temporary execution checklists are kept locally and removed
after migration; permanent documents do not depend on them. The
[roadmap](design/project-roadmap.md) records remaining work, and object
contracts own individual rules.

## 0070. Explicit schema errata before generic generation and runtime schema consumers

Status: Accepted (2026-11-14). Refines 0069's fixed-standard boundary; its
whole-key provider compatibility organization remains in force.

Keep upstream execution-apis bundles, vectors and their source hashes intact.
Reviewed standard corrections live separately in `internal/spec/errata/*.json`
as RFC 6902 patches with a source version/commit, a single request-parameter
or result target, input/output schema digests, reasons, references and an exit
condition. `internal/executionapi.Read` applies the complete set atomically;
`ReadOriginal` preserves an independent upstream oracle. Generation, masks
and standard-field projection consume the same effective view. The generator
translates that schema without RPC-specific AST changes.

An upstream pin/input change, failed patch precondition, duplicate application,
unchanged schema document, wrong output digest or incomplete audit record is
an error requiring review or retirement. Do not silently skip or automatically
rewrite a stale correction. Generated source records applied correction IDs
and file digests; freshness checks bind those data changes to generated code.
The pending-query correction moves out of the generator without changing its
four-field scope, requiredness, embedded-transaction rules or method binding.
Prefer official upstream fixes over adding equivalent local corrections.

Reason: the machine schema cannot currently express every supported legitimate
response, but hidden generator exceptions obscure both the standard and the
project's interpretation. Keeping explicit, bounded correction data makes that
trade-off externally reviewable and allows its removal when upstream catches
up. JSON Pointer here addresses static schema data, not provider responses.
This does not authorize blanket response-pattern warnings, invalid protected
values voting, or unknown fields entering Core. Existing Extensions,
Diagnostics and budgeted original-source evidence keep their separate roles.

## 0071. Native SimulateV1 entry and retirement of the public geth adapter

Status: Accepted (2026-11-14). Supersedes the forward-looking gethcompat
retention and SimulateV1 exposure statements in 0066 and the pre-migration
transport assumptions in 0065. Those decisions remain accurate descriptions
of the architecture and evidence at their acceptance dates.

`SimulateV1` uses the native method registration and shared root/view execution
owner. Its current public request is `json.RawMessage`, result is
`[]ethapi.SimulateBlock`, and base is `*gethrpc.BlockNumberOrHash` with nil
meaning latest. This is an entry and transport migration only. Generated strong
request types and method-specific semantic verification remain follow-up work;
method-set closure at 47 business methods does not prove semantic completeness
or by itself satisfy stable-release review. The current public `ethapi` shape
is retained, and this change does not imply wholesale migration of geth
business types.

Retire the public `gethcompat` construction and single-source Simulate routes,
and remove the production geth HTTP adapter and `HTTPAdapterGeth` option.
`HTTPAdapterNative` / `WithHTTPAdapter` and the generic `DialerOption` remain.
The internal comparison oracle belongs in `internal/testkit/gethoracle` for
tests and explicit `cmd/nativesmoke` diagnostics; it is not a production
fallback and is excluded from the native execution graph. Historical geth
captures retain their original adapter identity and are never relabeled as
native evidence.

The prerelease exception that accepted exactly one missing `SimulateV1` method
is retired. Release checks require the complete locked-version method set;
separate method-level evidence review remains necessary before a compatibility
claim or stable release.

## 0072. Generated Simulate requests and explicit preparation before reference

Status: Accepted (2026-11-14). Replaces the temporary JSON request and geth
selector signatures in 0071 without changing the shared execution owner or
the read pipeline's phase order.

The root and view accept `ethapi.SimulateV1Request` and
`*ethapi.SimulateBlockReference`. Both models and their nested values come from
the fixed effective schema. Native execution accepts its five selector
branches, including the two EIP-1898 objects added by the current upstream
baseline. A nil or omitted base defaults to latest. Moving string tags retain
the existing bare-hash pin; explicit objects retain their shape and the
presence/value of `requireCanonical`. The official blockNumber object permits
quantities, not moving tags. No selector claims independent chain canonicality.

Replace the existing `MethodSpec.Validate` / `rpc.ReadPlan.Validate` hook with
`Prepare(context.Context, Request) (Request, error)`. This is one explicit
request-preparation declaration, not an additional policy dimension or a
parallel registry. The aggregator consumes the returned request and rejects a
changed method identity. Existing validate-only methods return their original
request after the same checks. Local failures still precede reference and
business network requests.

Simulate preparation snapshots caller-owned inputs once, checks and normalizes
them through the generated constructors, and returns owned JSON values. Raw
Call and typed entries share that preparation. Reference rewriting and final
wire freezing consume the owned values; caller MarshalJSON functions are not
re-entered by the final freeze. Prepared evidence and each source request carry
the same final bytes. This distinguishes the initial caller snapshot from the
final executable snapshot; it does not claim only one JSON encoding operation.

New request models distinguish closed schemas from open schemas. Closed
objects reject unknown keys. Open objects retain unknown input in generated
RawMessage maps without overwriting declared fields or rounding numbers.
Result projection and existing CallMsg construction keep their prior
strategies. This adds neither a universal response structure nor a runtime
schema interpreter. Unsupported generator vocabulary fails explicitly.

These are public type and low-level hook signature changes. They do not alter
quorum, pending-local, Forwarded, response admission, write or stream semantics,
and do not complete all method-level compatibility or public type migration.


## 0073. Two response fact domains and complete replacement of flat outcomes

Status: Accepted and implemented (2026-11-21); whole-repository tests, race,
vet and build checks passed. Supersedes the compatibility-retention assumptions
in 0065/0066 for this migration, the read/write exclusivity of 0066, and the
classification of every unmet support threshold as a conflict. Existing
request binding, fixed voting membership, method protection, capture lifecycle
and immutable error ownership remain independent requirements.

The project currently has no user or compatibility burden. Replace affected
interfaces and their consumers together; do not add V2 APIs, deprecated aliases,
permanent projections to the old representation, or a later cleanup dependency.
Preserve established domain knowledge without preserving representations that
lose it.

A response has two fact domains: communication exchange and answer meaning.
Native transports record observed progress and termination; rpcwire interprets
the associated envelope; method owners interpret its value. Method refusal
cannot erase a completed exchange or turn an actual answer into silence. A legal
null and a legal protocol error are answers. Scheduling an attempt and starting
the business RPC exchange are different facts: connection or identity checks
can fail before the latter. Local cancellation never proves remote nonexecution.

Resolvers must return their source judgments with their decision. Downstream
health, observability and evidence consumers use that output without running
normalization again. Unprocessed sources remain unassessed; internal contract
failures do not become provider failures. Public source summaries retain the
exchange, protocol kind, method judgment and decision relation without copying
every source result body. Original payload retention remains optional and
bounded. A new scenario must have a clear owner, a fact must be formed once,
and invalid combinations must be prevented or rejected at the boundary.

Adjudication records the fixed basis, support requirement, candidate groups and
reason. No candidate, insufficient support, actual differing candidates, an unmet
typed guarantee and a transaction-hash binding failure have distinct meanings.
Minority disagreement can coexist with acceptance under a majority rule. Read
assurance and write propagation retain their separate domain semantics. A
malformed hash answer cannot be classified as an unreachable source.

Synchronous writes compose the original broadcast with the last receipt attempt
and the most recent formed receipt observation. Each has its own round identity;
an interrupted last attempt cannot overwrite an earlier observation or inherit
its votes. Retention stays bounded in polling count. The operation's final
termination does not wrap an earlier NotFound or conflict as if it persisted;
those facts belong to their recorded observations. The existing single execution
owner serves root, view and capture, broadcasts once, and starts receipt timeout
after broadcast acceptance. A full event journal and subscription lifecycle
redesign are outside this migration.

The topology stays within existing owners: neutral facts and adjudication in
rpc, actual I/O in transport, envelope handling in rpcwire, method meaning in
methods/objects, scheduling and health in pool, orchestration in aggregator and
runtime, and operation composition at the root. No layer-manager package is
introduced. The return-value, transport and method documents describe the
implemented contract. Canary and replay consumers use the same source judgments;
historical provider captures are unchanged. These checks do not replace a new
external-provider observation or subscription-lifecycle acceptance.


## 0074. Construction-time corroboration and one canonical execution contract

Status: Accepted and implemented (2026-11-27). Refines decision 0025's
configuration mechanism; its fixed membership and per-invocation voting basis
remain requirements. The historical decision text remains unchanged.

The SDK fixes members and corroboration mode/floor at construction. Aggregator
and runtime accept a Corroboration value; there is no shared mutable container,
Set/Snapshot API, nil configuration, or optional snapshot execution branch.
Every invocation still freezes member identities and a copied rule into Basis
before requests. Failed, gated, malformed and unattempted members keep their
slots and cannot lower Q.

Canonical plans contain a processor and a processed-result resolver, with one
explicit corroboration entry. Normalize remains an independent method
capability. Missing or mixed execution contracts fail before reference or
business network work. Raw Strict, CallRevert and reference consumers retain
their actual direct construction rules; they are not migration fallbacks.

Field observations keep eligible original Answer.Result bytes and the same
fixed Basis. Forwarded skips field aggregation and projection; eth_call revert
does not gain an agreement claim. Current ownership and method semantics are
maintained in design/codebase-topology.md and design/method-contracts.md.


## 0075. Remove retired transport and capture configuration

Status: Accepted and implemented (2026-11-27). Supersedes the retained
HTTPAdapter/WithHTTPAdapter and DialerOption switches in decision 0071, and
the migration-only AnchorCacheTTL setting described in decisions 0026/0037.
Historical decision and provider evidence records remain unchanged.

The SDK constructs native HTTP or raw WSS from each source's Transport.
HTTP has one production implementation, so the facade and runtime no longer
expose adapter selection or dialer injection. The retired cache field and its
special validation are removed; the configuration parser still rejects unknown
YAML fields. References continue to be established per invocation.

Livecanary always records native for new runs. Its Executor, CLI and workflows
have no adapter override. Manifest.HTTPAdapter and NormalizeHTTPAdapter remain
historical provenance: geth evidence is readable and retains its identity;
missing, null or blank adapter identity stays unspecified. Only explicitly
recorded native identity passes execution admission. Rerun checks before client
creation, and recheck uses the current tool's offline check before checking out
the historical source commit. Neither path relabels evidence or executes an old
geth adapter. The published manifest schema covers new output and historical
readable forms; validity alone does not authorize execution. The capture collector requires an explicit retention budget; its unused
transitional default is removed.

The current contracts are design/transport-contract.md and
design/codebase-topology.md. These deletions add no new transport, caching or
provider compatibility guarantee.


## 0076. Unified source-count construction and honest business references

Status: Accepted and implemented (2026-11-28). Continues decisions 0030,
0065 and 0074. Historical records remain unchanged.

Dial, DialContext, Open, OpenContext, New and LoadFile share one rule: reject
zero sources, select Forwarded with floor zero for one source, and Majority
with floor two for two or more distinct sources. Duplicate canonical endpoints
are errors, never an implicit collapse into Forwarded. Mode and membership
stay fixed after construction. Open accepts the existing Go options; context
constructors check cancellation at entry and do no network I/O. The pre-v1
DialUncorroborated entry is removed without a compatibility alias.

Moving-tag business reads use the existing reference stage in both modes.
One rpcengine eligibility rule binds Forwarded evidence to the frozen singleton
basis, source identity, successful adjudication, requested level and full hash.
The business request is pinned to that reference; no direct latest passthrough
is introduced. Independent Anchor queries retain their Corroborated guarantee.
Single-source finalized anchoring is rejected after configuration and option
merge, before allocating a pool; ordinary finalized-tag reads remain available.
Failures retain formed evidence and do not change voting thresholds.

The current contracts are design/reference-freshness-policy.md and
design/access-plane-ipc-adapter.md. HTTP/WSS public regressions and focused
core race acceptance passed; IPC, the shared duplex transport and ethadapter
remain subsequent slices with their own acceptance gates.


## 0077. Shared endpoint identity and immutable subscription capability

Status: Accepted and implemented (2026-11-28).

The standard-library-only internal/endpoint package owns endpoint syntax,
transport inference, frozen dial targets and canonical identity. Configuration
normalization is shared by validation and construction. Omitted ids are assigned
rpc-N names after reserving all explicit ids; explicit transport must agree
with the endpoint. Duplicate identities are errors. Relative local paths are
frozen against construction-time cwd without resolving symlinks. Unix identity
is an escaped URI while dialing preserves the literal absolute filename.

Pool membership captures bounded subscription support from the chosen dialer
at construction without network I/O. Subscription selection consumes this
immutable capability instead of guessing from a URL scheme; runtime stream
creation still checks the concrete bounded subscriber port. Health changes
and reconnections cannot change the subscription voting basis.

HTTP/WSS configuration and capability acceptance passed, including independent
race checks. IPC syntax is recognized but runtime IPC dialing remains a later
slice. The current contracts are design/transport-contract.md and
design/access-plane-ipc-adapter.md.


## 0078. Shared duplex RPC ownership and explicit physical write progress

Status: Accepted and implemented (2026-11-28).

internal/transport/streamrpc owns request association, notification leases and
bounds, pre-bind state, subscription setup cleanup, graceful drain and abort.
WSS owns its handshake, frame codec and physical connection, with a thin RPC
binding. The shared owner cannot depend on WSS, IPC or execution modules.

MessageConn transfers independent message buffers and reports whether any
bytes were physically written. Only confirmed pre-write cancellation leaves
the connection reusable. Partial writes, physical errors and invalid write
results terminate it. Short writes become errors; cancellation without a
deadline interrupts physical I/O, and its deadline callback must settle before
the one physical write lock is released. Control frames use the same lock.

Physical Close unblocks I/O immediately. RPC Close rejects new work and drains
existing unary calls; real faults still abort during graceful closing. The
first terminating transition owns failure delivery. Existing notification
FIFO, setup cleanup and exactly-once lease ownership remain unchanged.

Focused ordinary/race acceptance, independent MessageConn tests, Gorilla
interop and two 100000-case WSS fuzz targets passed. This does not claim IPC
dialing, new reconnect/replay behavior or additional real-provider evidence.


## 0079. Bounded local IPC framing on the shared duplex owner

Status: Implemented; Unix local acceptance and Windows named pipe CI passed (2026-11-28).

IPC adds only platform dialing, bounded lexical JSON object boundaries and a
physical MessageConn. Calls and subscriptions reuse streamrpc state and its
write-progress, cancellation, notification and close contracts. Unix uses the
standard library; Windows alone imports go-winio, promoted to a direct pinned
dependency without widening the WSS dependency gate.

The scanner preserves adjacent and fragmented objects, strings and multiline
JSON while rejecting batch, invalid boundaries, excessive nesting, truncation
and oversized messages. Its fixed read buffer and bounded per-message growth
are separate from subscription budgets. Small messages start with a small
allocation so pre-bind accounting reflects retained capacity. Writes copy the
payload before adding a newline and abort on physical errors or short writes.

Real Unix socket and mixed WSS/IPC facade checks passed, including race tests,
frozen source bases, single-source references and construction-time path
freezing. Windows job 140931942348 on commit 3fdb6b7 passed build/vet,
streamrpc/IPC race, adapter race and the explicit real named pipe tests.
The runtime platform gate is closed. No broader execution-client
interoperability claim follows from these fixtures.


## 0080. Peripheral geth business adapter on the native execution owner

Status: S5 non-subscription implementation accepted locally (2026-11-28); subsequent S6 acceptance is recorded in ADR 0081.

The public ethadapter consumes only root, ethapi and rpc contracts. Its 44
non-subscription methods match the locked geth signatures while all execution,
source membership and capture remain owned by the shared core. Native packages
cannot import the adapter or link ethclient/bind. Algorithm and signature-type
dependencies are explicitly allowlisted only at the peripheral boundary.

Conversions reject malformed or unrepresentable values and failed signed
payload/header/body commitments. Complete blocks reconstruct and revalidate
uncle evidence carried by the same call's public Provenance. Arbitrary-precision
amounts remain arbitrary precision; historical signature values are not
silently restricted by an unavailable chain configuration. Structural omissions
are reported through pure conversion results or the optional observer, with no
new policy switches. Native capture and adapter conversion errors remain
separate, and observer panics cannot turn successful broadcasts into retries.

Independent HTTP, signature, official simulation vector and bind deployment
consumer tests passed alongside focused ordinary/race, lint and architecture
gates. These tests exposed and corrected the shared typed FeeHistory quantity
encoding and negative-tag mapping. Raw Call's prior input domain is unchanged.
Windows test cross-compilation is not Windows runtime acceptance. Channel
subscriptions, measured defaults and the shared close barrier were assigned
to S6 and are covered by ADR 0081.


## 0081. Bounded geth subscriptions with native ownership and shared close barriers

Status: Implemented and accepted locally (2026-11-28); Windows adapter race and real named pipe CI also passed on 3fdb6b7 (job 140931942348).

The adapter's three subscriptions use the locked geth signatures and fixed
native defaults. No reorg mode, buffer option or second typed stream API is
introduced. Any native Retracted path, including a zero-match Logs block,
establishes ErrReorgDetected before conversion allocation or observer calls.
The first established terminal cause wins. A send already competing with
cancellation may finish; no send occurs after Err closure or a completed
Unsubscribe/client Close barrier. Applications still own rollback and rescan.

internal/subscription owns default policy values. Root exposes transparent
Default*SubscriptionPolicy constructors; explicitly zero policies still fail.
Head admission is 32 MiB; Logs and Receipts content admission is 1 GiB and
2 GiB respectively, with 1 MiB responses and two concurrent content requests.
These are logical ownership budgets, not preallocated memory or RSS bounds.
Existing decoding and winner-reservation multipliers remain unchanged.
The defaults passed continuous 240-transaction/720-log blocks, an atomic
20-block reorg and actual concurrent content calls, with zero ledgers after
Close. Measurements and workload limits belong to the subscription contract.

NextWithBudget reserves destination ownership before releasing source leases.
Rejected transfer preserves retryable payload ownership, and a receiver lease
can outlive native Close. Terminated/TerminalError publishes a stable producer
cause independently of FIFO drain and network cleanup; it is not EventQueue.Done.
The adapter separately bounds native events, conversion workspace and outgoing
objects with two queued batches and a 256 MiB ledger. Budget or queue exhaustion
terminates explicitly, and an independent terminal observer can stop an unread
caller channel. Caller channels are never closed by the library.

Root AttachSubscription accepts only Stop/Done lifecycle capabilities. The
adapter registers before native setup; registration and Client.Close seal under
one lock. Stop, pool closure and Done waits occur outside that lock. Done covers
native Close, delivery workers and Err closure; early detach cannot evade the
barrier. Direct native streams retain their own Close completion contract.
The root never imports the adapter or becomes a general task manager.

Subscription audit carries setup/event/terminal, fixed Basis and native events,
including empty blocks and proofs. It does not fabricate unary CallResult.
WithAudit takes precedence over WithLogger; absent observers add no audit event
or timing construction. Callbacks must return promptly and cannot reenter Close;
retained callback data becomes caller ownership. Panic isolation and mutation
tests preserve already established conversion and reorg conclusions.

Independent contracts, full signatures, required ecosystem interfaces and
bind/v2 watch consumption passed. Acceptance found and fixed streamrpc's typed
nil setup result, intentional Head close publishing queue failure before its
stable nil cause, and an overextended reader lock causing concurrent Close to
hang. Final frozen ordinary and race runs each passed 59 test packages and
10,433 test/subtest events, with no failures or skipped tests. Static, generation,
workflow and cross-compilation gates also passed. Real Windows execution,
additional provider observations, live Anvil and release approval are separate.

Current contracts: [subscriptions](design/subscription-contract.md),
[geth compatibility](design/go-ethereum-compatibility-policy.md) and
[access-plane acceptance](design/access-plane-ipc-adapter.md).

Same-day independent review identified two adapter boundary omissions:
EarliestBlockNumber (-5) was missing from the adapter's reference conversion,
and event/terminal audit callbacks retained setup cancellation and deadlines.
The minimal correction maps earliest to genesis (0x0) and derives one
observer-only WithoutCancel context, preserving values and the original setup
callback context. Deterministic ordering checks confirmed the existing native
terminal/adapter-stop priority; Err ownership ends at buffered publication,
without an application receive acknowledgement. The post-fix adapter race run
passed 208 test/subtest events, with lint/vet clean. The earlier 10,433-event
whole-tree runs remain evidence for the pre-fix baseline; they were not repeated
for these two adapter-only changes.
