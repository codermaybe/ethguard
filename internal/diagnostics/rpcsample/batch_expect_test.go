package rpcsample_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/diagnostics/rpcsample"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

func TestBlockReceiptTxBatchMatchesExpect(t *testing.T) {
	if err := matchCapturedExpect(t, "block-receipt-tx"); err != nil {
		t.Fatal(err)
	}
}

// These four digest changes are audited against unchanged archived sources,
// not copied from a newly recorded replay. Complete official values retain
// source size and omit the old geth encoder's fabricated optional null. The
// filled block additionally adopts the official generated withdrawal field
// order; every original field and array element remains semantically equal.
func TestCapturedBlockValueDigestMigrationPreservesSourceDeclarations(t *testing.T) {
	type transition struct{ before, after, size string }
	empty := transition{"0a65860908f65abc926bc32d4289c763d9fab9893a3cca979323254f7a9ea9ef", "5ec66c86bdefe6b32c0fd609e6f9ea5d1b9c276da3f2d872bae6865431192a59", "0x219"}
	filled := transition{"2707926ac8920dcb7a80d4c26eb3acc0d90b819a90ff08817208ac36cf121f88", "8808768e9b156a65121d3a495076d212c88192650a46a21b0610346d84107f5b", "0x20311"}
	transitions := map[string]transition{"block-empty-hash": empty, "block-empty-number": empty, "block-filled-hash": filled, "block-filled-number": filled}
	_, records, err := rpcsample.LoadBatch(batchDir("block-receipt-tx"))
	if err != nil {
		t.Fatal(err)
	}
	checked := map[string]int{}
	for _, record := range records {
		want, ok := transitions[record.RequestID]
		if !ok {
			continue
		}
		t.Run(record.RequestID+"/"+record.Source.ID, func(t *testing.T) {
			observation := observationFromRecord(t, record)
			if observation.Response.Err() != nil {
				t.Fatal(observation.Response.Err())
			}
			plan, err := methods.PlanFor(record.Method)
			if err != nil {
				t.Fatal(err)
			}
			req := requestOf(t, record)
			_, admission, faults, _, result := classifySource(t, plan, req, &observation)
			if admission != "passed" || len(faults) != 0 || plan.Canonical == nil {
				t.Fatalf("source did not pass canonical processing: %s %v", admission, faults)
			}
			processed, err := adjudication.NewCanonicalObservation(observation, result)
			if err != nil {
				t.Fatal(err)
			}
			decision, err := resolveCaptured(plan, req, nil, adjudication.Corroboration{Floor: 1}, []rpc.Observation{observation}, []adjudication.CanonicalObservation{processed})
			if err != nil || decision.Status != rpc.Selected || len(decision.Value) == 0 {
				t.Fatalf("source cannot produce a valid value: %s, %v", decision.Status, err)
			}
			model, err := ethapi.NewBlock(decision.Value)
			if err != nil {
				t.Fatalf("value violates complete official Block: %v", err)
			}
			if string(model.Size) != want.size {
				t.Fatalf("size=%s want %s", model.Size, want.size)
			}
			// This independent source oracle canonicalizes JSON without the generated
			// model, object encoder, or comparison normalizer. No captured source
			// member can disappear or change its value behind the new digest.
			independent := canonicalJSON(t, observation.Response.Answer.Result)
			if string(decision.Value) != independent {
				t.Fatalf("canonical value differs from complete original declarations")
			}
			if got := capturedValueSHA256(record.Method, decision.Value); got != want.after {
				t.Fatalf("new digest=%s want=%s", got, want.after)
			}
			var historical map[string]json.RawMessage
			if err := json.Unmarshal(observation.Response.Answer.Result,
				&historical); err != nil {
				t.Fatal(err)
			}
			if _, exists := historical["blockAccessListHash"]; exists {
				t.Fatal("archived source now declares blockAccessListHash; review transition")
			}
			delete(historical, "size")
			historical["blockAccessListHash"] = json.RawMessage(`null`)
			if raw, exists := historical["withdrawals"]; exists {
				var source []map[string]json.RawMessage
				if err := json.Unmarshal(raw, &source); err != nil {
					t.Fatal(err)
				}
				// The retired geth withdrawal encoder used this fixed field order.
				type oldWithdrawal struct {
					Index          json.RawMessage `json:"index"`
					ValidatorIndex json.RawMessage `json:"validatorIndex"`
					Address        json.RawMessage `json:"address"`
					Amount         json.RawMessage `json:"amount"`
				}
				old := make([]oldWithdrawal, len(source))
				for i, entry := range source {
					old[i] = oldWithdrawal{entry["index"], entry["validatorIndex"], entry["address"], entry["amount"]}
				}
				encoded, err := json.Marshal(old)
				if err != nil {
					t.Fatal(err)
				}
				historical["withdrawals"] = encoded
			}
			before, err := json.Marshal(historical)
			if err != nil {
				t.Fatal(err)
			}
			if got := capturedValueSHA256(record.Method, before); got != want.before {
				t.Fatalf("historical digest=%s want=%s; transition changed beyond reviewed size/null/order", got, want.before)
			}
			t.Logf("unchanged archived source: %s -> %s; size %s retained, synthetic optional null removed, withdrawal fields ordered", want.before, want.after, want.size)
			checked[record.RequestID]++
		})
	}
	for id := range transitions {
		if checked[id] != 2 {
			t.Fatalf("%s checked %d archived sources, want 2", id, checked[id])
		}
	}
}

func TestEIP1898ObjectBatchMatchesExpect(t *testing.T) {
	if err := matchCapturedExpect(t, "eip1898-object"); err != nil {
		t.Fatal(err)
	}
}

// TestReadLocalBatchMatchesExpect runs the read-local batch's own expect
// replay entry. Without this entry the expect.json would exist but never be
// executed (capture-tasks.md T1.5).
func TestReadLocalBatchMatchesExpect(t *testing.T) {
	if err := matchCapturedExpect(t, "read-local"); err != nil {
		t.Fatal(err)
	}
}

func TestReadVolatileBatchMatchesExpect(t *testing.T) {
	if err := matchCapturedExpect(t, "read-volatile"); err != nil {
		t.Fatal(err)
	}
}

func TestReadBlockrefBatchMatchesExpect(t *testing.T) {
	if err := matchCapturedExpect(t, "read-blockref"); err != nil {
		t.Fatal(err)
	}
}

func TestCapturedExpectTamperProducesReviewableDiff(t *testing.T) {
	for _, feature := range []string{"block-receipt-tx", "eip1898-object", "read-local", "read-volatile", "read-blockref"} {
		t.Run(feature, func(t *testing.T) {
			dir := batchDir(feature)
			raw, err := os.ReadFile(filepath.Join(dir, "expect.json"))
			if err != nil {
				t.Fatal(err)
			}
			cases := []struct {
				name   string
				mutate func(*expectFile) string
			}{
				{
					name: "comparison key",
					mutate: func(file *expectFile) string {
						file.Cases[0].Sources[0].ComparisonKey += "|tampered"
						return "|tampered"
					},
				},
				{
					name: "abstain",
					mutate: func(file *expectFile) string {
						file.Cases[0].Dimensions[0].Abstain = append(append([]string{}, file.Cases[0].Dimensions[0].Abstain...), "tampered")
						return "tampered"
					},
				},
				{
					name: "deleted fields",
					mutate: func(file *expectFile) string {
						file.Cases[0].Projection.DeletedFields = append(append([]string{}, file.Cases[0].Projection.DeletedFields...), "tampered")
						return "tampered"
					},
				},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					var current expectFile
					if err := decodeExpect(raw, &current); err != nil {
						t.Fatal(err)
					}
					token := tc.mutate(&current)
					tampered, err := json.Marshal(current)
					if err != nil {
						t.Fatal(err)
					}
					err = matchCapturedExpectRaw(t, dir, tampered)
					if err == nil {
						t.Fatal("tampered expect matched the replay")
					}
					diff := err.Error()
					if !strings.Contains(diff, "\n- ") || !strings.Contains(diff, "\n+ ") || !strings.Contains(diff, token) {
						t.Fatalf("diff is not reviewable:\n%s", diff)
					}
				})
			}
		})
	}
}

func TestCapturedExpectTransportRejectsWSS(t *testing.T) {
	for _, feature := range []string{"block-receipt-tx", "eip1898-object", "read-local", "read-volatile", "read-blockref"} {
		err := validateExpectHeader(feature, "2026-09-23", expectFile{
			SchemaVersion: expectSchemaV1,
			BatchID:       "2026-09-23",
			Feature:       feature,
			Transport:     "wss",
			Cases:         []expectCase{{RequestID: "x", Method: methods.MethodGetBalance, Mode: "majority", Floor: 2, N: 1}},
		})
		if err == nil || !strings.Contains(err.Error(), "wss") || !strings.Contains(err.Error(), "null") {
			t.Fatalf("%s err = %v", feature, err)
		}
	}
}

// TestRegisteredMethodSampleStatus pins which registered methods have an
// archived capture and which do not. Uncaptured methods stay without an
// expect.json; a synthetic body must not be described as a provider capture.
func TestRegisteredMethodSampleStatus(t *testing.T) {
	archived := map[string]string{}
	for _, feature := range []string{"revert-data", "block-receipt-tx", "eip1898-object", "read-local", "read-volatile", "read-blockref"} {
		_, records, err := rpcsample.LoadBatch(batchDir(feature))
		if err != nil {
			t.Fatal(err)
		}
		for _, record := range records {
			archived[record.Method] = feature
		}
	}
	// These methods were added after the archived capture batches. Keep the
	// absence explicit until a real provider capture is recorded; synthetic
	// payloads must not be presented as live evidence.
	noCapture := map[string]bool{
		methods.MethodSimulateV1:                        true,
		methods.MethodGetBlockTransactionCountByHash:    true,
		methods.MethodGetBlockTransactionCountByNumber:  true,
		methods.MethodGetTransactionByBlockHashAndIndex: true,
	}
	for _, name := range methods.RegisteredNames() {
		feature, has := archived[name]
		if noCapture[name] == has {
			t.Fatalf("%s archive=%q declared-uncaptured=%v", name, feature, noCapture[name])
		}
	}
}

func matchCapturedExpect(t *testing.T, feature string) error {
	t.Helper()
	dir := batchDir(feature)
	raw, err := os.ReadFile(filepath.Join(dir, "expect.json"))
	if err != nil {
		return err
	}
	return matchCapturedExpectRaw(t, dir, raw)
}

func matchCapturedExpectRaw(t *testing.T, dir string, raw []byte) error {
	t.Helper()
	var want expectFile
	if err := decodeExpect(raw, &want); err != nil {
		return err
	}
	feature := filepath.Base(filepath.Dir(dir))
	batchID := filepath.Base(dir)
	if err := validateExpectHeader(feature, batchID, want); err != nil {
		return err
	}
	got, err := measureCapturedExpect(t, feature, want)
	if err != nil {
		return err
	}
	// Old eth_blockNumber samples are scalar decoding material only. Its
	// former median decision is not an assertion about current reference projection.
	for _, file := range []*expectFile{&want, &got} {
		for i := range file.Cases {
			if file.Cases[i].Method == methods.MethodBlockNumber {
				file.Cases[i].Dimensions = nil
				file.Cases[i].Projection = expectProjection{}
				file.Cases[i].Decision = expectDecision{}
			}
		}
	}
	wantCanon, err := canonicalExpect(want)
	if err != nil {
		return err
	}
	gotCanon, err := canonicalExpect(got)
	if err != nil {
		return err
	}
	if wantCanon == gotCanon {
		return nil
	}
	return fmt.Errorf("golden mismatch\n%s", reviewableDiff(wantCanon, gotCanon))
}

func measureCapturedExpect(t *testing.T, feature string, want expectFile) (expectFile, error) {
	t.Helper()
	dir := batchDir(feature)
	index, batch, err := rpcsample.LoadBatch(dir)
	if err != nil {
		return expectFile{}, err
	}
	meta, err := rpcsample.LoadBatchMeta(dir)
	if err != nil {
		return expectFile{}, err
	}
	records, err := rpcsample.BusinessRecords(meta, index, batch)
	if err != nil {
		return expectFile{}, err
	}
	groups := groupRecords(records)
	if len(groups) != len(want.Cases) {
		return expectFile{}, fmt.Errorf("cases = %d, requests = %d", len(want.Cases), len(groups))
	}
	got := expectFile{
		SchemaVersion: want.SchemaVersion,
		BatchID:       want.BatchID,
		Feature:       want.Feature,
		Transport:     want.Transport,
	}
	for i, group := range groups {
		pinned := want.Cases[i]
		if pinned.RequestID != group[0].RequestID {
			return expectFile{}, fmt.Errorf("case %d request_id = %s, index has %s", i, pinned.RequestID, group[0].RequestID)
		}
		measured, err := capturedCase(t, meta, batch, pinned.Mode, pinned.Floor, group)
		if err != nil {
			return expectFile{}, err
		}
		got.Cases = append(got.Cases, measured)
	}
	return got, nil
}

// capturedCase resolves the batch reference_context entry for one business
// request and replays the case with it. A block-reference case (contract G2:
// getLogs / feeHistory with a moving tag) without an entry is a replay
// failure, not a fallback to an offline simulated height.
func capturedCase(t *testing.T, meta rpcsample.BatchMeta, batch []rpcsample.Record, mode string, floor int, group []rpcsample.Record) (expectCase, error) {
	t.Helper()
	entry := lookupReferenceContext(meta, group[0].RequestID)
	if entry == nil && requiresReferenceContext(group) {
		return expectCase{}, fmt.Errorf("%s is a block-reference case with no reference_context", group[0].RequestID)
	}
	return replayCapturedCase(t, mode, floor, group, batch, entry)
}

func lookupReferenceContext(meta rpcsample.BatchMeta, requestID string) *rpcsample.BatchReferenceContext {
	if len(meta.ReferenceContext) == 0 {
		return nil
	}
	entry, ok := meta.ReferenceContext[requestID]
	if !ok {
		return nil
	}
	return &entry
}

// requiresReferenceContext reports whether contract G2 pins this captured
// case to a batch reference_context entry: only block-reference methods with
// a moving tag in the recorded request do.
func requiresReferenceContext(group []rpcsample.Record) bool {
	if len(group) == 0 {
		return false
	}
	switch group[0].Method {
	case methods.MethodGetLogs, methods.MethodFeeHistory:
	default:
		return false
	}
	var wire struct {
		Params []any `json:"params"`
	}
	if err := json.Unmarshal([]byte(group[0].Request), &wire); err != nil {
		return false
	}
	for _, param := range wire.Params {
		if _, moving := movingReference(param); moving {
			return true
		}
	}
	return false
}

// replayCapturedCase checks only material present in a historical capture:
// request syntax, payload admission/canonicalization, and the fixed sample's
// resolver outcome. It deliberately does not invoke Aggregate: older captures
// lack the reference/inclusion/parent-path dependencies required by execution.
// A passing content replay is never a successful complete RPC invocation.
func replayCapturedCase(t *testing.T, mode string, floor int, group []rpcsample.Record, batch []rpcsample.Record, entry *rpcsample.BatchReferenceContext) (expectCase, error) {
	t.Helper()
	if len(group) == 0 {
		return expectCase{}, fmt.Errorf("empty request group")
	}
	id, method := group[0].RequestID, group[0].Method
	for _, record := range group {
		if record.Method != method || record.RequestID != id {
			return expectCase{}, fmt.Errorf("%s/%s is not one %s request", record.RequestID, record.Source.ID, method)
		}
	}
	requestRaw, err := capturedRequest(group)
	if err != nil {
		return expectCase{}, err
	}
	snap, err := snapshotOf(mode, floor)
	if err != nil {
		return expectCase{}, err
	}
	req := requestOf(t, group[0])
	if entry != nil {
		if entry.LogicalRequest.Method != method {
			return expectCase{}, fmt.Errorf("%s reference context is for %s, record is %s", id, entry.LogicalRequest.Method, method)
		}
		names := make([]string, len(group))
		for i, record := range group {
			names[i] = record.Source.ID
		}
		if err := membersMatchCase(names, entry.Members); err != nil {
			return expectCase{}, err
		}
		// This validates historical record identity only, not a current reference.
		if err := rpcsample.MatchesPreparedRecord(*entry, requestRaw); err != nil {
			return expectCase{}, fmt.Errorf("%s prepared request does not match the record: %w", id, err)
		}
	}
	plan, err := methods.PlanFor(method)
	if err != nil {
		return expectCase{}, err
	}
	policy := plan.Resolver
	prepared := req
	var prepErr error
	if plan.Prepare != nil {
		prepared, prepErr = plan.Prepare(context.Background(), req)
	}
	if prepErr == nil && plan.PendingReject != nil {
		prepErr = plan.PendingReject(prepared)
	}
	if prepErr == nil && plan.Reference.EIP1898 && len(plan.Reference.Positions) > 0 {
		pos := plan.Reference.Positions[0]
		if pos < len(prepared.Params) {
			if obj, ok := prepared.Params[pos].(map[string]any); ok {
				_, _, _, prepErr = rpc.ValidateEIP1898Object(method, obj)
			}
		}
	}
	obs := make([]rpc.Observation, len(group))
	var processed []adjudication.CanonicalObservation
	if plan.Canonical != nil {
		processed = make([]adjudication.CanonicalObservation, len(group))
	}
	sources := make([]expectSource, len(group))
	payloads := make([]json.RawMessage, len(group))
	// Content admission uses the actual recorded request. Reference
	// establishment, inclusion dependencies and parent paths are unassessed.
	admitReq := prepared
	for i, record := range group {
		item := observationFromRecord(t, record)
		payload, admission, faults, key, result := classifySource(t, plan, admitReq, &item)
		payloads[i] = payload
		if requestDiffers(record, requestRaw) {
			faults = append(append([]string{}, faults...), "request_differs")
		}
		sources[i] = expectSource{ID: record.Source.ID, ComparisonKey: key, Admission: admission, Faults: faults}
		if plan.Canonical != nil {
			processed[i], err = adjudication.NewCanonicalObservation(item, result)
			if err != nil {
				return expectCase{}, err
			}
		}
		obs[i] = item
	}
	policyDecision, policyErr := resolveCaptured(plan, prepared, prepErr, snap, obs, processed)

	if method == methods.MethodBlockNumber {
		return expectCase{RequestID: id, Method: method, Request: requestRaw, Mode: mode, Floor: floor, N: len(group), Sources: sources}, nil
	}
	deleted := append([]string{}, policyDecision.DeletedFields...)
	if deleted == nil {
		deleted = []string{}
	}
	if err := replayValueAgrees(t, policy, policyDecision, payloads, sources, deleted, true, processed...); err != nil {
		return expectCase{}, fmt.Errorf("%s %w", id, err)
	}
	archivedError, err := archivedDecisionError(policyDecision, policyErr)
	if err != nil {
		return expectCase{}, fmt.Errorf("%s: %w", id, err)
	}
	dims := capturedDimensions(policyDecision, policyErr)
	return expectCase{
		RequestID:  id,
		Method:     method,
		Request:    requestRaw,
		Mode:       mode,
		Floor:      floor,
		N:          len(group),
		Sources:    sources,
		Dimensions: expectDimensions(dims),
		Projection: expectProjection{Reductive: len(policyDecision.DeletedFields) > 0, DeletedFields: deleted},
		Decision: expectDecision{
			Status:         policyDecision.Status.String(),
			Error:          archivedError,
			Representative: representativeOf(policyDecision, group),
			ValueSHA256:    capturedValueSHA256(method, policyDecision.Value),
		},
	}, nil
}

func capturedValueSHA256(method string, value json.RawMessage) string {
	if method != methods.MethodGetBlockByHash && method != methods.MethodGetBlockByNumber || len(value) == 0 {
		return ""
	}
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

func resolveCaptured(plan adjudication.ReadPlan, prepared rpc.Request, prepErr error, snap adjudication.Corroboration, obs []rpc.Observation, processed []adjudication.CanonicalObservation) (rpc.Decision, error) {
	if prepErr != nil {
		return rpc.Decision{Status: rpc.Unknown}, prepErr
	}
	var outcome adjudication.Outcome
	var err error
	pending := plan.Pending.Mode == adjudication.PendingObserve && snap.Mode != rpc.CorroborationForwarded && pendingShapeAt(plan.Pending.Pos, prepared)
	// Reuse the classification stage's saved results. Canonical pending must
	// never fall back to the raw resolver or invoke the processor a second time.
	if plan.Canonical != nil {
		if len(processed) != len(obs) {
			return rpc.Decision{Status: rpc.Unknown}, fmt.Errorf("replay canonical observations: %w", rpc.ErrInvalidCanonicalResult)
		}
		if pending {
			outcome, err = plan.Canonical.ResolvePending(processed)
		} else {
			outcome, err = plan.Canonical.Resolver.ResolveCanonicalCorroborated(snap, processed)
		}
	} else if pending {
		outcome, err = adjudication.ResolveLocalObservation(plan.Normalize, plan.Resolver, obs)
	} else if resolver, ok := plan.Resolver.(adjudication.CorroboratingResolver); ok && plan.Corroborating() {
		outcome, err = resolver.ResolveCorroborated(snap, obs)
	} else {
		outcome, err = plan.Resolver.Resolve(obs)
	}
	if invalid := outcome.Validate(obs); invalid != nil {
		return outcome.Decision, fmt.Errorf("replay outcome: %w", invalid)
	}
	return outcome.Decision, err
}

// pendingShapeAt reports whether the prepared request addresses pending
// state at the declared position, in string or EIP-1898 object spelling.
func pendingShapeAt(pos int, prepared rpc.Request) bool {
	if pos < 0 || pos >= len(prepared.Params) {
		return false
	}
	switch ref := prepared.Params[pos].(type) {
	case string:
		return strings.EqualFold(ref, "pending")
	case map[string]any:
		number, ok := ref["blockNumber"].(string)
		return ok && strings.EqualFold(number, "pending")
	}
	return false
}

func capturedDimensions(decision rpc.Decision, decisionErr error) []rpc.DimensionEvidence {
	if decision.Dimensions != nil {
		return decision.Dimensions
	}
	returned := decisionErr == nil && (decision.Status == rpc.Corroborated || decision.Status == rpc.Selected) && len(decision.Value) > 0
	return []rpc.DimensionEvidence{{
		Name:     "value",
		Support:  decision.Support,
		Reject:   decision.Reject,
		Abstain:  []rpc.SourceRef{},
		Returned: returned,
	}}
}

func movingReference(param any) (string, bool) {
	switch value := param.(type) {
	case string:
		tag := strings.ToLower(value)
		if tag == "latest" || tag == "safe" || tag == "finalized" {
			return tag, true
		}
	case map[string]any:
		if _, ok := value["blockHash"]; ok {
			return "", false
		}
		// Logs-style range filters carry the moving tag in fromBlock/toBlock
		// (blockNumber keeps the object/position form used elsewhere).
		keys := []string{"blockNumber", "fromBlock", "toBlock"}
		for _, key := range keys {
			number, ok := value[key].(string)
			if !ok {
				continue
			}
			tag := strings.ToLower(number)
			if tag == "latest" || tag == "safe" || tag == "finalized" {
				return tag, true
			}
		}
	}
	return "", false
}

func capturedRequest(records []rpcsample.Record) (json.RawMessage, error) {
	var first string
	var comparable string
	var raw json.RawMessage
	for _, record := range records {
		if strings.TrimSpace(record.Response.Body) == "" {
			continue
		}
		comparableDoc, err := comparableRequest(record)
		if err != nil {
			return nil, err
		}
		if first == "" {
			first, err = compactRequest(record)
			if err != nil {
				return nil, err
			}
			comparable = comparableDoc
			raw = json.RawMessage(first)
			continue
		}
		// Sources may run different JSON-RPC ids; request identity across
		// sources is method and params only.
		if comparableDoc != comparable {
			return nil, fmt.Errorf("%s request differs across sources", record.RequestID)
		}
	}
	if first == "" {
		return sameRequest(records)
	}
	return raw, nil
}

// membersMatchCase enforces the shared-context contract: the reference
// context's member order is the batch member order (index order), the same
// list and sequence both replay layers are driven with.
func membersMatchCase(names []string, members []string) error {
	if len(names) != len(members) {
		return fmt.Errorf("reference members %v do not match the batch member order %v", members, names)
	}
	for i := range names {
		if names[i] != members[i] {
			return fmt.Errorf("reference member %d = %s, batch member order has %s", i, members[i], names[i])
		}
	}
	return nil
}

func requestDiffers(record rpcsample.Record, pinned json.RawMessage) bool {
	comparable, err := comparableRequest(record)
	if err != nil {
		return true
	}
	pinnedComparable, err := comparableJSONRequest(pinned)
	if err != nil {
		return true
	}
	return comparable != pinnedComparable
}

func compactRequest(record rpcsample.Record) (string, error) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(record.Request)); err != nil {
		return "", fmt.Errorf("%s request: %w", record.RequestID, err)
	}
	return buf.String(), nil
}

// comparableRequest canonicalizes one recorded request onto method and
// params only. The JSON-RPC id is a transport correlation label and never
// part of the comparison (contract §2.1bis).
func comparableRequest(record rpcsample.Record) (string, error) {
	return comparableJSONRequest(json.RawMessage(record.Request))
}

func comparableJSONRequest(raw json.RawMessage) (string, error) {
	var doc struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", fmt.Errorf("request document: %w", err)
	}
	params := "null"
	if len(doc.Params) > 0 {
		var value any
		if err := json.Unmarshal(doc.Params, &value); err != nil {
			return "", fmt.Errorf("request params: %w", err)
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return "", fmt.Errorf("request params: %w", err)
		}
		params = string(encoded)
	}
	canonical, err := json.Marshal(struct {
		Method string `json:"method"`
		Params string `json:"params"`
	}{Method: doc.Method, Params: params})
	if err != nil {
		return "", fmt.Errorf("request identity: %w", err)
	}
	return string(canonical), nil
}

// Offline block-reference fixture helpers. The synthetic records are in
// memory only: no captured batch is invented, no test touches the network,
// and no expected height is injected into any resolver.
type recordSpec struct {
	requestID string
	sourceID  string
	method    string
	request   string
	response  string
}

// syntheticBatchRecords marshals specs into record structures the way the
// collector would have written them and returns the digest of each record's
// would-be file bytes, so reference_records can pin real stored bytes.
func syntheticBatchRecords(t *testing.T, specs []recordSpec) ([]rpcsample.Record, map[string]string) {
	t.Helper()
	records := make([]rpcsample.Record, 0, len(specs))
	shas := map[string]string{}
	for _, spec := range specs {
		document := map[string]any{
			"schema":      rpcsample.RecordSchema,
			"observed_at": "2026-10-18T12:00:00Z",
			"network":     map[string]any{"chain_id": 1, "fork": "unspecified"},
			"source":      map[string]any{"id": spec.sourceID, "endpoint": "[REDACTED]"},
			"request_id":  spec.requestID,
			"method":      spec.method,
			"request":     spec.request,
			"response":    map[string]any{"http_status": 200, "content_type": "application/json", "body": spec.response},
		}
		encoded, err := json.Marshal(document)
		if err != nil {
			t.Fatal(err)
		}
		var record rpcsample.Record
		if err := json.Unmarshal(encoded, &record); err != nil {
			t.Fatal(err)
		}
		if record.RequestID != spec.requestID || record.Method != spec.method || record.Request != spec.request {
			t.Fatalf("synthetic record lost identity: %+v", record)
		}
		summary := sha256.Sum256(encoded)
		shas[spec.requestID+"/"+spec.sourceID] = hex.EncodeToString(summary[:])
		records = append(records, record)
	}
	return records, shas
}

func anchorSafeResponse(height uint64, hash string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"result":{"number":"0x%x","hash":"%s"}}`, height, hash)
}

func syntheticLogsEntry(shas map[string]string) rpcsample.BatchReferenceContext {
	return rpcsample.BatchReferenceContext{
		LogicalRequest: rpcsample.BatchLogicalRequest{
			Method: methods.MethodGetLogs,
			Params: json.RawMessage(`[{"fromBlock":"safe","toBlock":"safe","topics":null}]`),
		},
		Tag:           "safe",
		EstablishedAt: time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC),
		Members:       []string{"s1", "s2"},
		ReferenceRecords: []rpcsample.BatchRecordRef{
			{RequestID: "anchor-safe", SourceID: "s1", SHA256: shas["anchor-safe/s1"]},
			{RequestID: "anchor-safe", SourceID: "s2", SHA256: shas["anchor-safe/s2"]},
		},
		ExpectedReference: rpcsample.BatchExpectedReference{
			Height:  e2eSafeHeight,
			Hash:    replaySafeHash,
			Status:  "corroborated",
			Support: []string{"s1", "s2"},
		},
	}
}

const e2eSafeHeight = 0x0e // the safe head scriptTaggedHeads pins

func splitSyntheticBatch(t *testing.T, specs []recordSpec) (group []rpcsample.Record, batch []rpcsample.Record, shas map[string]string) {
	t.Helper()
	records, shas := syntheticBatchRecords(t, specs)
	for _, record := range records {
		batch = append(batch, record)
		if record.RequestID == "logs-safe" {
			group = append(group, record)
		}
	}
	if len(group) == 0 {
		t.Fatal("business group lost")
	}
	return group, batch, shas
}

// TestReferenceContextBindsCapturedContentOffline covers the stage-0
// integrity contract for one captured getLogs case: the recorded business
// request agrees with the archived reference context. Current execution and
// its complete parent path are not claimed by this content-only replay.
func TestReferenceContextBindsCapturedContentOffline(t *testing.T) {
	logsSpec := func(requestID int) recordSpec {
		return recordSpec{
			requestID: "logs-safe",
			sourceID:  fmt.Sprintf("s%d", requestID-10),
			method:    methods.MethodGetLogs,
			request:   fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"eth_getLogs","params":[{"fromBlock":"0xe","toBlock":"0xe","topics":null}]}`, requestID),
			response:  `{"jsonrpc":"2.0","id":11,"result":[]}`,
		}
	}
	group, batch, shas := splitSyntheticBatch(t, []recordSpec{
		{requestID: "anchor-safe", sourceID: "s1", method: methods.MethodGetBlockByNumber,
			request:  `{"jsonrpc":"2.0","id":3,"method":"eth_getBlockByNumber","params":["safe",false]}`,
			response: anchorSafeResponse(e2eSafeHeight, replaySafeHash)},
		{requestID: "anchor-safe", sourceID: "s2", method: methods.MethodGetBlockByNumber,
			request:  `{"jsonrpc":"2.0","id":3,"method":"eth_getBlockByNumber","params":["safe",false]}`,
			response: anchorSafeResponse(e2eSafeHeight, replaySafeHash)},
		logsSpec(11),
		logsSpec(12),
	})
	entry := syntheticLogsEntry(shas)
	measured, err := replayCapturedCase(t, "majority", 2, group, batch, &entry)
	if err != nil {
		t.Fatalf("replay failed: %v", err)
	}
	if measured.Decision.Status != rpc.Corroborated.String() {
		t.Fatalf("status = %s, want corroborated", measured.Decision.Status)
	}
	if measured.N != 2 || len(measured.Sources) != 2 {
		t.Fatalf("voting basis n=%d sources=%d, want the two members", measured.N, len(measured.Sources))
	}
	for _, source := range measured.Sources {
		if source.Admission != "passed" {
			t.Fatalf("%s admission = %s", source.ID, source.Admission)
		}
	}
	// The recorded request stays the actual prepared wire request.
	if !bytes.Contains(measured.Request, []byte(`"fromBlock":"0xe"`)) {
		t.Fatalf("recorded request lost the prepared height: %s", measured.Request)
	}
}

// TestReferenceContextRecordMismatchFails is the mismatch gate: a recorded
// business request whose height disagrees with the batch reference context
// must fail the replay, not be reinterpreted.
func TestReferenceContextRecordMismatchFails(t *testing.T) {
	logsSpec := func(requestID int) recordSpec {
		return recordSpec{
			requestID: "logs-safe",
			sourceID:  fmt.Sprintf("s%d", requestID-10),
			method:    methods.MethodGetLogs,
			request:   fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"eth_getLogs","params":[{"fromBlock":"0xf","toBlock":"0xf","topics":null}]}`, requestID),
			response:  `{"jsonrpc":"2.0","id":11,"result":[]}`,
		}
	}
	group, batch, shas := splitSyntheticBatch(t, []recordSpec{
		{requestID: "anchor-safe", sourceID: "s1", method: methods.MethodGetBlockByNumber,
			request:  `{"jsonrpc":"2.0","id":3,"method":"eth_getBlockByNumber","params":["safe",false]}`,
			response: anchorSafeResponse(e2eSafeHeight, replaySafeHash)},
		{requestID: "anchor-safe", sourceID: "s2", method: methods.MethodGetBlockByNumber,
			request:  `{"jsonrpc":"2.0","id":3,"method":"eth_getBlockByNumber","params":["safe",false]}`,
			response: anchorSafeResponse(e2eSafeHeight, replaySafeHash)},
		logsSpec(11),
		logsSpec(12),
	})
	entry := syntheticLogsEntry(shas)
	_, err := replayCapturedCase(t, "majority", 2, group, batch, &entry)
	if err == nil || !strings.Contains(err.Error(), "does not match the record") {
		t.Fatalf("mismatched record err = %v, want a prepared-vs-record failure", err)
	}
}

// TestBlockRefCaseWithoutContextFails closes the other missing side: a
// block-reference case (moving tag on getLogs) without a batch
// reference_context entry fails outright.
func TestBlockRefCaseWithoutContextFails(t *testing.T) {
	logical := `{"jsonrpc":"2.0","id":11,"method":"eth_getLogs","params":[{"fromBlock":"safe","toBlock":"safe","topics":null}]}`
	specs := []recordSpec{
		{requestID: "logs-safe", sourceID: "s1", method: methods.MethodGetLogs,
			request:  logical,
			response: `{"jsonrpc":"2.0","id":11,"result":[]}`},
	}
	records, _ := syntheticBatchRecords(t, specs)
	_, err := capturedCase(t, rpcsample.BatchMeta{}, records, "majority", 2, records)
	if err == nil || !strings.Contains(err.Error(), "reference_context") {
		t.Fatalf("err = %v, want the missing reference_context failure", err)
	}
}

func TestCapturedAdmissionRetainsResponse(t *testing.T) {
	plan, err := methods.PlanFor(methods.MethodGetTransactionReceipt)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Canonical == nil {
		t.Fatal("receipt plan has no canonical contract")
	}
	original := rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: "receipt", Name: "receipt"}, Response: rpc.Response{
		Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200},
		Answer:   rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`{"status":"0x1"}`)},
	}}
	admitted := original
	_, admission, faults, key, result := classifySource(t, plan, rpc.Request{Method: methods.MethodGetTransactionReceipt, Params: []any{replayHeadHash}}, &admitted)
	if admission != "rejected" || len(faults) != 1 || key != "" || !result.IsZero() {
		t.Fatalf("incomplete receipt classification: %s %v %q", admission, faults, key)
	}
	if admitted.Response.Exchange != original.Response.Exchange || admitted.Response.Answer.Kind != rpc.AnswerResult ||
		!bytes.Equal(admitted.Response.Answer.Result, original.Response.Answer.Result) ||
		admitted.Response.Answer.Interpretation.State != rpc.InterpretationRejected || !errors.Is(admitted.Response.Err(), rpc.ErrMalformedResponse) {
		t.Fatalf("method rejection changed response facts: %+v", admitted)
	}
	if err := admitted.Response.Validate(); err != nil {
		t.Fatal(err)
	}
}

// The historical source oracle may normalize independently for its golden key,
// but canonical processing belongs to classification alone, including pending.
func TestCapturedCanonicalReplayProcessesEachSourceOnce(t *testing.T) {
	for _, pending := range []bool{false, true} {
		t.Run(fmt.Sprintf("pending=%v", pending), func(t *testing.T) {
			calls, normalizations := 0, 0
			plan := adjudication.ReadPlan{
				Method: "captured",
				Normalize: func(json.RawMessage) (string, error) {
					normalizations++
					return "archived-key", nil
				},
				Canonical: &adjudication.CanonicalRead{
					Process: func(_ context.Context, _ rpc.Request, raw jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
						calls++
						if bytes.Equal(raw.Raw(), []byte(`{"bad":true}`)) {
							return adjudication.CanonicalResult{}, rpc.ErrMalformedResponse
						}
						return adjudication.NewCanonicalResult(json.RawMessage(`{"core":1}`), nil)
					},
					Resolver: adjudication.CanonicalStrict("captured"),
				},
			}
			req := rpc.Request{Method: plan.Method}
			if pending {
				plan.Pending = adjudication.PendingSpec{Mode: adjudication.PendingObserve, Pos: 0}
				req.Params = []any{"pending"}
			}
			obs := make([]rpc.Observation, 3)
			processed := make([]adjudication.CanonicalObservation, len(obs))
			payloads := []json.RawMessage{json.RawMessage(`{"bad":true}`), json.RawMessage(`{"core":1,"extension":2}`), json.RawMessage(`{"core":1,"extension":3}`)}
			sources := make([]expectSource, len(obs))
			for i := range obs {
				id := fmt.Sprintf("s%d", i)
				obs[i] = rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: id, Name: id}, Response: rpc.Response{
					Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted},
					Answer:   rpc.Answer{Kind: rpc.AnswerResult, Result: payloads[i]},
				}}
				payload, admission, faults, key, result := classifySource(t, plan, req, &obs[i])
				if !bytes.Equal(payload, payloads[i]) || !bytes.Equal(obs[i].Response.Answer.Result, payloads[i]) {
					t.Fatal("classification changed captured provider bytes")
				}
				if i == 0 {
					if admission != "rejected" || len(faults) != 1 || faults[0] != rpc.ErrMalformedResponse.Error() || key != "" {
						t.Fatalf("rejection lost its archived stage: %s %v %q", admission, faults, key)
					}
				} else if admission != "passed" || len(faults) != 0 || key != "archived-key" {
					t.Fatalf("classification lost its archived comparison: %s %v %q", admission, faults, key)
				}
				sources[i] = expectSource{ID: id, Admission: admission, Faults: faults, ComparisonKey: key}
				var err error
				processed[i], err = adjudication.NewCanonicalObservation(obs[i], result)
				if err != nil {
					t.Fatal(err)
				}
			}
			for repeat := 0; repeat < 2; repeat++ {
				decision, err := resolveCaptured(plan, req, nil, adjudication.Corroboration{Floor: 1}, obs, processed)
				if err != nil {
					t.Fatal(err)
				}
				if pending {
					if decision.Status != rpc.Selected || decision.Representative != (rpc.SourceRef{}) || len(decision.Support) != 1 || decision.Support[0] != obs[1].Source {
						t.Fatalf("canonical pending lost first usable source: %+v", decision)
					}
				} else if decision.Status != rpc.Corroborated || len(decision.Support) != 2 || decision.Representative != obs[1].Source {
					t.Fatalf("canonical replay lost fixed-basis support: %+v", decision)
				}
				if err := replayValueAgrees(t, nil, decision, payloads, sources, nil, false, processed...); err != nil {
					t.Fatal(err)
				}
				if calls != len(obs) || normalizations != 2 {
					t.Fatalf("replay repeated source processing: process=%d normalize=%d", calls, normalizations)
				}
			}
		})
	}
}
