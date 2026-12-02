# coder/websocket upstream patch review

## Scope and submission status

Prepared for **github.com/coder/websocket v1.8.15**, native Go (`!js`, upstream minimum Go 1.23). These are local issue/PR drafts and independently applicable source-plus-test bundles. **Nothing has been submitted upstream.** No issue, PR, comment, release, or external repository was created or modified. Production transport selection, project `go.mod`, and Source chainID caching are outside this review.

Each file under `internal/sources/transport/wss/testdata/upstream-*.patch` starts from a pristine v1.8.15 tree. Do not stack them to demonstrate independence. Each contains its own library-package regression and all helpers it needs, using only the standard library and existing upstream internals. None imports ethguard or depends on `candidate_parse_test.go`, another bundle, Go 1.26 `synctest`, or an additional parser/scheduler. The original `coder-v1.8.15-*.patch` files and the combined candidate have not been changed by this review.

Project-side comparison and candidate tests live in the test-only package `internal/sources/transport/wss/adapters/coder`; run them from the repository root with `go test -race -tags=coder_candidate ./internal/sources/transport/wss/adapters/coder -run='TestCoderCandidate|TestCoderControl|TestMessageConn|TestBackendPoolAndSubscriptionOwner'`. Library-local regressions in these patch bundles still run inside the isolated upstream source copy. Production remains the native adapter; patches remain under `internal/sources/transport/wss/testdata/`.

## 1. Mask direction

**Issue title:** `Client accepts masked server frames instead of rejecting the mask direction`

**PR title:** `fix(read): enforce masking direction for both connection roles`

**Problem / actual (source review):** v1.8.15 rejects unmasked client frames only on the server role. A client accepts a masked server header; its data-message path also does not unmask that payload. The server's existing invalid-mask rejection does not send a protocol-error close.

**Expected:** Reject either wrong direction immediately after the complete frame header, without waiting for the declared data payload, and send status 1002. Legal masked client messages and unmasked server messages remain readable.

**Minimal boundary:** Replace the one-sided condition in `readLoop`, and use the existing protocol-error close path. Do not normalize or accept wrongly masked frames.

**Bundle:** `upstream-mask.patch`; `TestUpstreamMaskDirection`. The native public `Read` assertions cover both roles and legal inputs. Invalid fixtures omit the payload; the peer verifies the close status and outbound mask direction.

**Compatibility risk:** Intentionally rejects nonconforming servers previously tolerated. Invalid client frames now incur the existing bounded close-write attempt, so failure latency can differ if a peer refuses to read the close. No exported API change.

## 2. Close reason UTF-8

**Issue title:** `Invalid UTF-8 close reasons are accepted as valid close frames`

**PR title:** `fix(close): reject invalid UTF-8 close reasons with status 1007`

**Problem / actual (source review):** `parseClosePayload` checks wire status codes but not the UTF-8 close reason. `Read` can expose a `CloseError` with an invalid string and echo the malformed reason.

**Expected:** Reject malformed UTF-8 and send status 1007. A too-short payload or reserved wire code remains a protocol error (1002); empty payloads, empty reasons, ASCII and multibyte Unicode retain their existing close semantics.

**Minimal boundary:** Add UTF-8 validation after wire-code validation; distinguish only this internal error when selecting the existing close response. Do not introduce a public error or change outbound application close validation in this patch.

**Bundle:** `upstream-close-reason.patch`; `TestUpstreamCloseReasonUTF8`. Every case goes through public native `Read` and a real pipe peer. It checks malformed leading bytes, overlong encodings, surrogates, out-of-range code points, truncated sequences, legal Unicode, empty payloads, short payloads and reserved codes, together with the wire response.

**Compatibility risk:** Malformed reasons cease to appear as valid received `CloseError` values. This patch only addresses received close reasons; it does not claim to validate all text-message or outbound close payloads.

## 3. Header-first read limits

**Issue title:** `Oversized uncompressed frame headers wait for payload before enforcing SetReadLimit`

**PR title:** `fix(read): enforce uncompressed frame budgets before reading payload`

**Problem / actual (source review):** v1.8.15 checks the message budget through the payload reader. A declared oversized initial or continuation frame without its payload can leave the reader waiting for transport input instead of immediately reporting `ErrMessageTooBig`.

**Expected:** Reject an uncompressed frame whose declared payload exceeds the remaining message budget and send status 1009. Preserve exact-limit messages, including fragmentation. For permessage-deflate, enforce the **decoded** message size, not encoded frame length.

**Minimal boundary:** Check initial and continuation headers against the existing remaining uncompressed budget; reuse the existing size error and close response. The existing reader reserves one extra byte for EOF detection. Skip this header shortcut when the message is compressed; retain the decoded `limitReader` enforcement.

**Bundle:** `upstream-limits.patch`:

- `TestUpstreamReadLimitRejectsHeaderBeforePayload`: initial and cumulative continuation overflow, no oversized-frame payload, public error identity and peer 1009.
- `TestUpstreamReadLimitAcceptsExactFragmentedMessage`: legal exact-limit continuation.
- `TestUpstreamReadLimitUsesDecodedBytes`: single and fragmented compressed messages whose encoded length exceeds a valid exact decoded budget, plus compressed expansion exceeding the decoded budget and peer 1009.

**Compatibility risk:** Oversized uncompressed messages fail earlier, possibly before an application receives a reader or any partial payload. Applying wire-length checks to compressed frames would reject legal inputs; this bundle explicitly avoids that regression. It does not alter the public meaning of `SetReadLimit`, disabled limits, or the pre-existing integer representation of the limit.

## 4. Write cancellation ownership

**Issue title:** `Write can return success after its cancellation callback has begun closing the transport`

**PR title:** `fix(write): join cancellation through physical transport shutdown`

**Problem / actual (source review):** The shared write-timeout stop pointer can be cleared by the cancellation callback before an in-flight write finishes. A transport write can still succeed while cancellation-driven shutdown is in progress; the public write then reports success without joining the shutdown it initiated.

**Expected:** Once that write's cancellation callback owns shutdown, its result must wrap its context error and it must wait for physical transport shutdown, even if the underlying in-flight write succeeded. Later writes must fail. Cleanup must still complete after held frame/message/read locks are released.

**Minimal boundary:** Keep the timeout stop function local to the serialized frame write and introduce a signal immediately after `rwc.Close()` returns. Join only that physical-close signal. **Never join the entire cleanup callback while holding the frame gate:** client `msgWriter.close` reacquires the frame gate, message cleanup acquires its write lock, and reader cleanup acquires its read lock. Signaling only after full cleanup self-deadlocks. Retain the context error for canceled close-frame writes rather than suppressing it as a benign close race.

**Bundle:** `upstream-write-cancel.patch`; `TestUpstreamWriteCancellationJoinsPhysicalClose`. It gates native transport `Write` and `Close`, starts public client `Write`, cancels only after transport entry, waits until the cancellation callback enters `Close`, and then allows the real pipe peer to receive the in-flight frame. The public write must not finish before physical close is released, must return `context.Canceled`, and subsequent public write/close operations must terminate with the appropriate failure/no deadlock. Channel barriers order callback entry and peer receipt; a short bounded negative wait checks that `Write` has not returned prematurely. It is not a proof of every scheduler interleaving.

**Compatibility risk:** A canceled write may have delivered bytes before returning its context error; cancellation cannot retract those bytes. A custom transport whose `Close` never returns will now hold that writer until physical shutdown completes. Do not extend this join to full buffer cleanup.

**Important separate blocker:** This cancellation patch is not a general write-error fence. The user has already observed an automatic Pong masking-randomness failure followed by native read failure, then a successful native application write whose data genuinely reached the peer, under three race runs. Treat that observation as established, not something to rerun for confirmation. A complete candidate fix needs failure latched inside the library frame gate before a queued application writer can escape to raw transport, with cleanup initiated after the gate is released. That separate failure-fence design is owned by the candidate integration review; it is not silently folded into this independently reviewable cancellation patch.

## Independent application and validation

Use **four separate writable pristine v1.8.15 copies**, not the module cache and not the combined candidate. From each upstream root, apply only the matching bundle with `patch -p1 < /absolute/path/to/bundle.patch`. No prerequisite regression patch is required. The source hunks preserve the original fixes; offsets in the historical source hunks can differ when applied independently.

| Bundle | Focused native command from its upstream root | Status |
| --- | --- | --- |
| `upstream-mask.patch` | `go test -race . -run '^TestUpstreamMaskDirection$' -count=1 -timeout=10s` | PASS, independent pristine v1.8.15 copy |
| `upstream-close-reason.patch` | `go test -race . -run '^TestUpstreamCloseReasonUTF8$' -count=1 -timeout=10s` | PASS, independent pristine v1.8.15 copy |
| `upstream-limits.patch` | `go test -race . -run '^TestUpstreamReadLimit' -count=1 -timeout=10s` | PASS, independent pristine v1.8.15 copy |
| `upstream-write-cancel.patch` | `go test -race . -run '^TestUpstreamWriteCancellationJoinsPhysicalClose$' -count=1 -timeout=10s` | PASS, independent pristine v1.8.15 copy |

All four bundles applied separately to writable pristine v1.8.15 copies and passed the focused `-race` checks above. No known baseline failure was rerun for confirmation. In particular, the reported automatic-Pong randomness failure remains established evidence, not a newly reproduced baseline result. The cancellation test uses a bounded negative wait rather than claiming scheduler-exhaustive proof; the candidate's separate Go 1.25+ `synctest` regressions supply deterministic frame-queue ordering. Broader platform/protocol coverage, combined-candidate behavior and live verification remain separate evidence, not implications of these focused commands.

## Upstream contribution and duplicate review

Public repository reads and search only; no external posting was performed. The [upstream README](https://github.com/coder/websocket/blob/v1.8.15/README.md) points feature/bug discussion to GitHub issues. Current [AGENTS.md](https://github.com/coder/websocket/blob/master/AGENTS.md) requests minimal changes, no additional dependency, native/WASM consideration, conventional commit titles and PR descriptions explaining the cause, alternatives, evidence and non-goals. The inspected [repository tree](https://github.com/coder/websocket/tree/master) and [.github directory](https://github.com/coder/websocket/tree/master/.github) did not present a separate contribution guide or issue/PR template. This is guidance observed from public files, not a claim about maintainer acceptance or authorization to post.

Relevant existing reports:

- [Issue #578](https://github.com/coder/websocket/issues/578), open when inspected, reports truncated fragmented messages being returned as complete on v1.8.15 and master. [PR #579](https://github.com/coder/websocket/pull/579), also open when inspected, addresses that EOF/framing issue. It is **not** the missing-payload read-limit header rejection in this bundle. Do not claim this review fixes #578 or duplicate that PR's work.
- [Issue #382](https://github.com/coder/websocket/issues/382) concerns default message limits and the `NetConn` wrapper; this bundle changes neither default limit nor wrapper policy.
- [Issue #242](https://github.com/coder/websocket/issues/242) concerns the documented connection shutdown on context expiration. The cancellation bundle preserves that policy and fixes completion ownership; it does not propose a reusable connection after cancellation.

Search results did not establish an exact duplicate of all four proposals. That is not evidence that no duplicates exist. Recheck current source, open/closed issues and PRs before any actual submission; these bundles deliberately target v1.8.15 rather than claiming current-master applicability. No submission URL exists for this work.

## Separate candidate failure fence

`coder-v1.8.15-control-failure.patch` applies **after** the existing four candidate source patches, not independently to v1.8.15. Its companion `coder-v1.8.15-control-failure-regressions.patch` adds library-local tests using `testing/synctest` (Go 1.25+); these are not silently included in the upstream-minimum-Go bundles.

The fix latches the first frame error under `writeFrameMu` before releasing the gate. Later frame writers fail without touching raw transport. Only the first failed frame starts asynchronous existing cleanup after releasing the gate; this avoids waiting for cleanup while a streaming writer or control reader still owns a lock cleanup needs. Completed close-handshake cleanup stays synchronous after gate release. Canceled gate acquisition and pre-write cancellation do not retire an otherwise healthy connection.

The per-connection, unexported `maskRand` test seam leaves the normal reader as `crypto/rand.Reader`; tests do not mutate global randomness or add a public adapter injection API. A deliberate observable change removes close-frame error suppression and preserves the original frame error rather than replacing it merely because close raced. This behavior needs explicit review, not accidental acceptance as part of parsing fixes.

`go test -race . -run '^TestCandidateWriteFailure' -count=3 -timeout=10s` passed on the combined candidate. The automatic-Pong test holds the real frame gate, proves the native business writer is queued, fails the mask reader, and holds `closeMu` so zero subsequent raw writes must be due to the sticky fence rather than already-completed retirement. It then observes peer closure with zero bytes. Coverage includes native and a small whole-message gate wrapper, close/protocol replies, streaming writes, compressed writes, short random reads and physical frame stages. The wrapper is **not** the repository adapter; no direct adapter escape is claimed.

Submission remains blocked by the absence of an authenticated publishing channel in this session (`gh` unavailable; no supplied GitHub token). These are review-ready local artifacts, not submitted or accepted upstream patches. A fixed upstream release or separately owned fork maintenance/security-update commitment is still required before production approval.
