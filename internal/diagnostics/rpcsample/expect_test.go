package rpcsample_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/diagnostics/rpcsample"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/verification/testkit/adjudicationfixture"
	"github.com/codermaybe/ethguard/rpc"
)

// expectSchemaV1 is the golden data format. The file pins a request, the
// corroboration configuration, and the measured outcome. It is not a test
// language: no conditions, inheritance, or wildcards.
const expectSchemaV1 = "ethguard.expect/v1"

// Golden replay for the first archived batch. Transport http is the only
// replay this file asserts. WSS still collapses a missing data field into
// null, so a WSS golden is rejected instead of compared. Abstain and
// reductive projection are part of the compared document.
func TestRevertDataBatchMatchesExpect(t *testing.T) {
	dir := batchDir("revert-data")
	raw, err := os.ReadFile(filepath.Join(dir, "expect.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := matchBatchExpect(t, dir, raw); err != nil {
		t.Fatal(err)
	}
}

func TestExpectTamperProducesReviewableDiff(t *testing.T) {
	dir := batchDir("revert-data")
	raw, err := os.ReadFile(filepath.Join(dir, "expect.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file expectFile
	if err := decodeExpect(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Cases) == 0 || len(file.Cases[0].Sources) == 0 || len(file.Cases[0].Dimensions) == 0 {
		t.Fatal("expect.json has nothing to tamper")
	}
	cases := []struct {
		name   string
		mutate func(*expectFile) (before, after string)
	}{
		{
			name: "comparison key",
			mutate: func(file *expectFile) (string, string) {
				original := file.Cases[0].Sources[0].ComparisonKey
				file.Cases[0].Sources[0].ComparisonKey = original + "|tampered"
				return original, "|tampered"
			},
		},
		{
			name: "abstain",
			mutate: func(file *expectFile) (string, string) {
				file.Cases[0].Dimensions[0].Abstain = append(append([]string{}, file.Cases[0].Dimensions[0].Abstain...), "tampered")
				return `"abstain"`, "tampered"
			},
		},
		{
			name: "deleted fields",
			mutate: func(file *expectFile) (string, string) {
				file.Cases[0].Projection.DeletedFields = append(append([]string{}, file.Cases[0].Projection.DeletedFields...), "tampered")
				return `"data"`, "tampered"
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var current expectFile
			if err := decodeExpect(raw, &current); err != nil {
				t.Fatal(err)
			}
			before, after := tc.mutate(&current)
			tampered, err := json.Marshal(current)
			if err != nil {
				t.Fatal(err)
			}
			err = matchBatchExpect(t, dir, tampered)
			if err == nil {
				t.Fatal("tampered expect matched the replay")
			}
			diff := err.Error()
			if !strings.Contains(diff, "\n- ") || !strings.Contains(diff, "\n+ ") || !strings.Contains(diff, before) || !strings.Contains(diff, after) {
				t.Fatalf("diff is not reviewable:\n%s", diff)
			}
		})
	}
}

func TestExpectTransportRejectsWSS(t *testing.T) {
	err := validateExpectHeader("revert-data", "2026-09-23", expectFile{
		SchemaVersion: expectSchemaV1,
		BatchID:       "2026-09-23",
		Feature:       "revert-data",
		Transport:     "wss",
		Cases:         []expectCase{{RequestID: "x", Method: methods.MethodCall, Mode: "majority", Floor: 2, N: 1}},
	})
	if err == nil || !strings.Contains(err.Error(), "wss") || !strings.Contains(err.Error(), "null") {
		t.Fatalf("err = %v", err)
	}
}

func matchBatchExpect(t *testing.T, dir string, raw []byte) error {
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
	_, records, err := rpcsample.LoadBatch(dir)
	if err != nil {
		return err
	}
	groups := groupRecords(records)
	if len(groups) != len(want.Cases) {
		return fmt.Errorf("cases = %d, requests = %d", len(want.Cases), len(groups))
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
			return fmt.Errorf("case %d request_id = %s, index has %s", i, pinned.RequestID, group[0].RequestID)
		}
		snap, err := snapshotOf(pinned.Mode, pinned.Floor)
		if err != nil {
			return fmt.Errorf("%s: %w", pinned.RequestID, err)
		}
		measured, err := replayRevertCase(t, snap, group)
		if err != nil {
			return err
		}
		measured.Mode = pinned.Mode
		measured.Floor = pinned.Floor
		got.Cases = append(got.Cases, measured)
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

func replayRevertCase(t *testing.T, snap adjudication.Corroboration, records []rpcsample.Record) (expectCase, error) {
	t.Helper()
	if len(records) == 0 {
		return expectCase{}, errors.New("empty request group")
	}
	id := records[0].RequestID
	for _, record := range records {
		if record.Method != methods.MethodCall || record.RequestID != id {
			return expectCase{}, fmt.Errorf("%s/%s is not one eth_call request", record.RequestID, record.Source.ID)
		}
	}
	requestRaw, err := sameRequest(records)
	if err != nil {
		return expectCase{}, err
	}
	plan, err := methods.PlanFor(methods.MethodCall)
	if err != nil {
		return expectCase{}, err
	}
	engine := plan.Engine
	if !engine.Corroborating() {
		return expectCase{}, errors.New("eth_call engine is not corroborating")
	}
	obs := make([]rpc.Observation, len(records))
	slots := make([]adjudication.SlotObservation, len(records))
	sources := make([]expectSource, len(records))
	payloads := make([]json.RawMessage, len(records))
	frozen := freezeCapturedRequest(t, requestOf(t, records[0]))
	for i, record := range records {
		item := observationFromRecord(t, record)
		obs[i] = item
		payload, admission, faults, key, slot := classifySource(t, plan, frozen, &item)
		payloads[i] = payload
		slots[i] = slot
		sources[i] = expectSource{ID: record.Source.ID, ComparisonKey: key, Admission: admission, Faults: faults}
	}
	policyDecision, policyErr := adjudication.Resolve(engine, &snap, false, slots)
	// Captured outcomes are replayed through the production content resolver.
	// Their original latest reference was not captured, so complete execution is
	// unassessed; no synthetic reference is attached to historical responses.
	deleted := append([]string{}, policyDecision.Decision.DeletedFields...)
	if deleted == nil {
		deleted = []string{}
	}
	if err := replayValueAgrees(t, engine, policyDecision.Decision, payloads, sources, deleted, false, slots...); err != nil {
		return expectCase{}, fmt.Errorf("%s %w", id, err)
	}
	archivedError, err := archivedDecisionError(policyDecision.Decision, policyErr)
	if err != nil {
		return expectCase{}, fmt.Errorf("%s: %w", id, err)
	}
	return expectCase{
		RequestID:  id,
		Method:     records[0].Method,
		Request:    requestRaw,
		N:          len(records),
		Sources:    sources,
		Dimensions: expectDimensions(policyDecision.Decision.Dimensions),
		Projection: expectProjection{Reductive: len(deleted) > 0, DeletedFields: deleted},
		Decision: expectDecision{
			Status:         policyDecision.Decision.Status.String(),
			Error:          archivedError,
			Representative: representativeOf(policyDecision.Decision, records),
		},
	}, nil
}

func freezeCapturedRequest(t testing.TB, req rpc.Request) *adjudication.FrozenRequest {
	t.Helper()
	frozen, err := adjudication.FreezeRequest(req, adjudication.RequestLimits{
		MaxBytes: jsonsafe.MaxBodyBytes,
		MaxItems: 2 * jsonsafe.MaxValues,
		MaxDepth: jsonsafe.MaxNestingDepth,
	})
	if err != nil {
		t.Fatal(err)
	}
	return frozen
}

// classifySource keeps the archived admission and comparison-key stages
// distinct. Canonical processing runs once; its saved result also feeds replay
// resolution. Normalize remains an independent check of the archived key.
func classifySource(t *testing.T, plan adjudication.ReadPlan, frozen *adjudication.FrozenRequest, item *rpc.Observation) (json.RawMessage, string, []string, string, adjudication.SlotObservation) {
	t.Helper()
	req := frozen.Request()
	faults := []string{}
	if item.Response.Err() == nil {
		payload := append(json.RawMessage(nil), item.Response.Answer.Result...)
		view, parseErr := jsonsafe.Parse(item.Response.Answer.Result)
		if parseErr != nil {
			err := fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, parseErr)
			item.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: fmt.Errorf("admission: %w", err)}
			return payload, "rejected", []string{err.Error()}, "", adjudication.SlotObservation{Source: adjudication.SourceFacts(*item)}
		}
		slot := plan.Engine.Process(context.Background(), req, *item, view, refuseCaller(t))
		if slot.Value == nil {
			err := slot.Source.Answer.Interpretation.Cause
			item.Response.Answer.Interpretation = slot.Source.Answer.Interpretation
			errStr := ""
			if err != nil {
				errStr = strings.TrimPrefix(err.Error(), "admission: ")
			}
			return payload, "rejected", []string{errStr}, "", slot
		}
		item.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
		key, keyErr := plan.Normalize(item.Response.Answer.Result)
		if keyErr != nil {
			return payload, "passed", []string{keyErr.Error()}, "", slot
		}
		return payload, "passed", faults, key, slot
	}
	if item.Response.Answer.RPCError == nil {
		return nil, "not_applicable", []string{"fault"}, "", adjudication.SlotObservation{Source: adjudication.SourceFacts(*item)}
	}
	payload := item.Response.Answer.RPCError.Raw()
	var slot adjudication.SlotObservation
	if plan.Engine.AcceptsProtocolError() {
		if raw, err := item.Response.Candidate(true); err == nil {
			if view, parseErr := jsonsafe.Parse(raw); parseErr == nil {
				slot = plan.Engine.Process(context.Background(), req, *item, view, refuseCaller(t))
			} else {
				slot = adjudication.SlotObservation{Source: adjudication.SourceFacts(*item)}
			}
		} else {
			slot = adjudication.SlotObservation{Source: adjudication.SourceFacts(*item)}
		}
	} else {
		slot = adjudication.SlotObservation{Source: adjudication.SourceFacts(*item)}
	}
	key, err := plan.Normalize(payload)
	if err != nil {
		return payload, "not_applicable", []string{err.Error()}, "", slot
	}
	return payload, "not_applicable", faults, key, slot
}

func snapshotOf(mode string, floor int) (adjudication.Corroboration, error) {
	var parsed rpc.CorroborationMode
	switch mode {
	case "majority":
		parsed = rpc.CorroborationMajority
	case "unanimity":
		parsed = rpc.CorroborationUnanimity
	case "forwarded":
		parsed = rpc.CorroborationForwarded
	default:
		return adjudication.Corroboration{}, fmt.Errorf("unknown corroboration mode %q", mode)
	}
	if _, err := adjudication.NewCorroboration(parsed, floor); err != nil {
		return adjudication.Corroboration{}, err
	}
	return adjudication.Corroboration{Mode: parsed, Floor: floor}, nil
}

func decisionError(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, rpc.ErrConflict):
		return "conflict"
	case errors.Is(err, rpc.ErrInsufficientSupport):
		return "insufficient_support"
	case errors.Is(err, rpc.ErrGuaranteeNotMet):
		return "guarantee_not_met"
	case errors.Is(err, rpc.ErrNoValidResponse):
		return "no_valid_response"
	case errors.Is(err, rpc.ErrMalformedResponse):
		return "malformed"
	case errors.Is(err, rpc.ErrInvalidRequest):
		return "invalid_request"
	default:
		return "unexpected"
	}
}

// Archived expect/v1 used "conflict" for both disagreement and a lone group
// below its support bound. Keep that frozen report vocabulary only here, after
// verifying the current, distinct adjudication. Runtime layer parity uses
// decisionError, so an incorrect ErrConflict cannot hide behind this projection.
func archivedDecisionError(decision rpc.Decision, err error) (string, error) {
	a := decision.Adjudication
	if errors.Is(err, rpc.ErrInsufficientSupport) {
		if errors.Is(err, rpc.ErrConflict) || a.Reason != rpc.ReasonInsufficientSupport ||
			len(a.Candidates) != 1 || len(a.Candidates[0].Sources) == 0 || len(a.Candidates[0].Sources) >= a.Required {
			return "", fmt.Errorf("insufficient support contradicts adjudication: %+v", a)
		}
		return "conflict", nil
	}
	if errors.Is(err, rpc.ErrConflict) && (a.Reason != rpc.ReasonConflictingCandidates || len(a.Candidates) < 2) {
		return "", fmt.Errorf("conflict without distinct candidates: %+v", a)
	}
	return decisionError(err), nil
}

func validateExpectHeader(feature, batchID string, file expectFile) error {
	if file.SchemaVersion != expectSchemaV1 {
		return fmt.Errorf("schema_version = %s", file.SchemaVersion)
	}
	if file.Feature != feature || file.BatchID != batchID {
		return fmt.Errorf("golden names %s/%s, directory is %s/%s", file.Feature, file.BatchID, feature, batchID)
	}
	if file.Transport != "http" {
		return fmt.Errorf("transport %s cannot use this HTTP golden; on WSS a missing data field collapses into null", file.Transport)
	}
	if len(file.Cases) == 0 {
		return errors.New("expect.json has no cases")
	}
	for _, item := range file.Cases {
		if item.RequestID == "" || item.Method == "" || item.N < 1 || item.N != len(item.Sources) {
			return fmt.Errorf("%s n = %d, sources = %d", item.RequestID, item.N, len(item.Sources))
		}
		if _, err := snapshotOf(item.Mode, item.Floor); err != nil {
			return fmt.Errorf("%s: %w", item.RequestID, err)
		}
		if item.Projection.DeletedFields == nil || len(item.Dimensions) == 0 {
			return fmt.Errorf("%s projection or dimensions are missing", item.RequestID)
		}
		if item.Decision.Representative != nil {
			rep := item.Decision.Representative
			if rep.ID == "" || rep.Ordinal < 0 || rep.Ordinal >= len(item.Sources) {
				return fmt.Errorf("%s representative %+v is outside the captured slice", item.RequestID, rep)
			}
			if item.Sources[rep.Ordinal].ID != rep.ID {
				return fmt.Errorf("%s representative %s is not source %d", item.RequestID, rep.ID, rep.Ordinal)
			}
		}
		for _, source := range item.Sources {
			if source.Faults == nil || source.ID == "" || source.Admission == "" {
				return fmt.Errorf("%s source %s is incomplete", item.RequestID, source.ID)
			}
		}
		for _, dim := range item.Dimensions {
			if dim.Name == "" || dim.Support == nil || dim.Reject == nil || dim.Abstain == nil {
				return fmt.Errorf("%s dimension %s is incomplete", item.RequestID, dim.Name)
			}
		}
	}
	return nil
}

func decodeExpect(raw []byte, file *expectFile) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(file); err != nil {
		return fmt.Errorf("expect.json: %w", err)
	}
	return nil
}

func canonicalExpect(file expectFile) (string, error) {
	for i := range file.Cases {
		if len(file.Cases[i].Request) == 0 {
			continue
		}
		var buf bytes.Buffer
		if err := json.Compact(&buf, file.Cases[i].Request); err != nil {
			return "", fmt.Errorf("%s request: %w", file.Cases[i].RequestID, err)
		}
		file.Cases[i].Request = append(json.RawMessage(nil), buf.Bytes()...)
	}
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}

func groupRecords(records []rpcsample.Record) [][]rpcsample.Record {
	var order []string
	grouped := map[string][]rpcsample.Record{}
	for _, record := range records {
		if _, ok := grouped[record.RequestID]; !ok {
			order = append(order, record.RequestID)
		}
		grouped[record.RequestID] = append(grouped[record.RequestID], record)
	}
	out := make([][]rpcsample.Record, 0, len(order))
	for _, id := range order {
		out = append(out, grouped[id])
	}
	return out
}

func sameRequest(records []rpcsample.Record) (json.RawMessage, error) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(records[0].Request)); err != nil {
		return nil, fmt.Errorf("%s request: %w", records[0].RequestID, err)
	}
	first := buf.String()
	for _, record := range records[1:] {
		buf.Reset()
		if err := json.Compact(&buf, []byte(record.Request)); err != nil {
			return nil, err
		}
		if buf.String() != first {
			return nil, fmt.Errorf("%s request differs across sources", record.RequestID)
		}
	}
	return json.RawMessage(first), nil
}

// replayValueAgrees keeps the source-payload check for unmigrated methods and
// for canonical values that still happen to equal one original. A migrated
// quantity or successful DATA value that is no longer any original must be
// the canonical encoding of the representative payload, or of the one source
// Local / ResolveLocal selected. Canonical plans use saved processed results.
// An empty value is a failed decision: batch replay does not add a new
// must-match-an-original assertion for it.
func replayValueAgrees(t *testing.T, engine adjudication.ReadEngine, decision rpc.Decision, payloads []json.RawMessage, sources []expectSource, deleted []string, allowEmpty bool, slots ...adjudication.SlotObservation) error {
	t.Helper()
	if isCallRevertEngine(engine) && len(decision.Value) > 0 && containsObjectFields(t, decision.Value, []string{"code", "message"}) {
		return fmt.Errorf("eth_call decision Value contains provider envelope fields")
	}
	if decision.Revert != nil {
		contextDeleted := append([]string{"code", "message"}, deleted...)
		if projectionMatches(t, decision.Value, payloads, contextDeleted) {
			return nil
		}
		return fmt.Errorf("revert decision value is not one source payload without provider context and %v", deleted)
	}
	if len(decision.Value) == 0 {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("decision value is not one source payload with %v removed", deleted)
	}
	if projectionMatches(t, decision.Value, payloads, deleted) {
		return nil
	}
	if len(slots) > 0 {
		id := decision.Representative.ID
		if id == "" && len(decision.Support) == 1 {
			id = decision.Support[0].ID
		}
		for _, item := range slots {
			if item.Source.Source.ID == id && item.Value != nil {
				single, err := adjudication.Resolve(engine, &adjudication.Corroboration{Floor: 1}, false, []adjudication.SlotObservation{item})
				if err == nil && bytes.Equal(single.Decision.Value, decision.Value) {
					return nil
				}
			}
		}
		return fmt.Errorf("decision value differs from its selected source's saved canonical result")
	}
	return fmt.Errorf("decision value is not one source payload with %v removed", deleted)
}

func TestReplayValueAgreesAllowsEmptyCallValue(t *testing.T) {
	plan, err := methods.PlanFor(methods.MethodCall)
	if err != nil {
		t.Fatal(err)
	}
	if err := replayValueAgrees(t, plan.Engine, rpc.Decision{}, nil, nil, nil, true); err != nil {
		t.Fatalf("empty call decision was rejected: %v", err)
	}
}

func TestReplayValueAgreesAllowsCanonicalCallData(t *testing.T) {
	value := json.RawMessage(`"0xdead"`)
	plan, planErr := methods.PlanFor(methods.MethodCall)
	if planErr != nil {
		t.Fatal(planErr)
	}
	if err := replayValueAgrees(t, plan.Engine, rpc.Decision{Value: value}, []json.RawMessage{value}, nil, nil, false); err != nil {
		t.Fatalf("canonical call data was rejected: %v", err)
	}
}

func isCallRevertEngine(engine adjudication.ReadEngine) bool {
	return engine != nil && engine.MethodRule().Resolver == adjudication.RuleResolverCallRevert
}

func containsObjectFields(t *testing.T, raw json.RawMessage, fields []string) bool {
	t.Helper()
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	return containsFields(t, trimmed, fields)
}

func projectionMatches(t *testing.T, value json.RawMessage, payloads []json.RawMessage, deleted []string) bool {
	t.Helper()
	if len(value) == 0 || containsFields(t, value, deleted) {
		return false
	}
	got := canonicalJSON(t, value)
	for _, payload := range payloads {
		if payload == nil {
			continue
		}
		reduced := payload
		if len(deleted) > 0 {
			var err error
			reduced, err = deleteFields(payload, deleted)
			if err != nil {
				continue
			}
		}
		if canonicalJSON(t, reduced) == got {
			return true
		}
	}
	return false
}

func containsFields(t *testing.T, raw json.RawMessage, fields []string) bool {
	t.Helper()
	if len(fields) == 0 {
		return false
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(raw, &doc) != nil {
		return true
	}
	for _, field := range fields {
		if _, ok := doc[field]; ok {
			return true
		}
	}
	return false
}

func deleteFields(raw json.RawMessage, fields []string) (json.RawMessage, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return nil, err
	}
	for _, field := range fields {
		delete(doc, field)
	}
	return json.Marshal(doc)
}

func canonicalJSON(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("canonical %s: %v", raw, err)
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func expectDimensions(dims []rpc.DimensionEvidence) []expectDimension {
	out := make([]expectDimension, 0, len(dims))
	for _, dim := range dims {
		out = append(out, expectDimension{
			Name:     dim.Name,
			Support:  nonNilNames(dim.Support),
			Reject:   nonNilNames(dim.Reject),
			Abstain:  nonNilNames(dim.Abstain),
			Returned: dim.Returned,
		})
	}
	return out
}

func nonNilNames(refs []rpc.SourceRef) []string {
	names := namesOf(refs)
	if names == nil {
		return []string{}
	}
	return names
}

func namesOf(refs []rpc.SourceRef) []string {
	out := make([]string, len(refs))
	for i, ref := range refs {
		out[i] = ref.Name
	}
	return out
}

func reviewableDiff(before, after string) string {
	a := strings.Split(strings.TrimSuffix(before, "\n"), "\n")
	b := strings.Split(strings.TrimSuffix(after, "\n"), "\n")
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
				continue
			}
			if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
				continue
			}
			dp[i][j] = dp[i][j+1]
		}
	}
	var buf strings.Builder
	buf.WriteString("--- expect\n+++ replay\n")
	i, j := 0, 0
	for i < n && j < m {
		if a[i] == b[j] {
			i++
			j++
			continue
		}
		if dp[i+1][j] >= dp[i][j+1] {
			buf.WriteString("- " + a[i] + "\n")
			i++
			continue
		}
		buf.WriteString("+ " + b[j] + "\n")
		j++
	}
	for ; i < n; i++ {
		buf.WriteString("- " + a[i] + "\n")
	}
	for ; j < m; j++ {
		buf.WriteString("+ " + b[j] + "\n")
	}
	return buf.String()
}

type expectFile struct {
	SchemaVersion string       `json:"schema_version"`
	BatchID       string       `json:"batch_id"`
	Feature       string       `json:"feature"`
	Transport     string       `json:"transport"`
	Cases         []expectCase `json:"cases"`
}

type expectCase struct {
	RequestID  string            `json:"request_id"`
	Method     string            `json:"method"`
	Request    json.RawMessage   `json:"request"`
	Mode       string            `json:"mode"`
	Floor      int               `json:"floor"`
	N          int               `json:"n"`
	Sources    []expectSource    `json:"sources"`
	Dimensions []expectDimension `json:"dimensions"`
	Projection expectProjection  `json:"projection"`
	Decision   expectDecision    `json:"decision"`
}

type expectSource struct {
	ID            string   `json:"id"`
	ComparisonKey string   `json:"comparison_key"`
	Admission     string   `json:"admission"`
	Faults        []string `json:"faults"`
}

type expectDimension struct {
	Name     string   `json:"name"`
	Support  []string `json:"support"`
	Reject   []string `json:"reject"`
	Abstain  []string `json:"abstain"`
	Returned bool     `json:"returned"`
}

type expectProjection struct {
	Reductive     bool     `json:"reductive"`
	DeletedFields []string `json:"deleted_fields"`
}

type expectDecision struct {
	Status         string                `json:"status"`
	Error          string                `json:"error"`
	Representative *expectRepresentative `json:"representative"`
	ValueSHA256    string                `json:"value_sha256,omitempty"`
}

// expectRepresentative names the source whose payload the decision carried.
// Ordinal is that source's position in the whole captured slice, which is the
// index.json order, not its position among the admitted answers and not an
// ordering by source id. A decision without a representative writes null.
type expectRepresentative struct {
	ID      string `json:"id"`
	Ordinal int    `json:"ordinal"`
}

func representativeOf(decision rpc.Decision, records []rpcsample.Record) *expectRepresentative {
	if decision.Representative.ID == "" {
		return nil
	}
	for i, record := range records {
		if record.Source.ID == decision.Representative.ID {
			return &expectRepresentative{ID: record.Source.ID, Ordinal: i}
		}
	}
	return &expectRepresentative{ID: decision.Representative.ID, Ordinal: -1}
}

func TestArchiveErrorLabelKeepsCurrentAdjudicationDistinct(t *testing.T) {
	for _, distinct := range []bool{false, true} {
		t.Run(fmt.Sprintf("distinct=%t", distinct), func(t *testing.T) {
			obs := []rpc.Observation{
				{Source: rpc.SourceRef{ID: "s1", Name: "s1"}, Attempted: true, Response: rpc.Response{
					Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`1`)}}},
				{Source: rpc.SourceRef{ID: "s2", Name: "s2"}, Attempted: true, Response: rpc.Response{
					Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: context.DeadlineExceeded}}},
				{Source: rpc.SourceRef{ID: "s3", Name: "s3"}, Attempted: true, Response: rpc.Response{
					Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: context.DeadlineExceeded}}},
			}
			if distinct {
				obs[1].Response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`2`)}}
			}
			outcome, resolveErr := adjudication.ResolveObservations(context.Background(), adjudicationfixture.Strict(rpc.EncodeCanonicalJSON), &adjudication.Corroboration{Floor: 2}, false, rpc.Request{}, obs)
			wantCause, wantClass := rpc.ErrInsufficientSupport, "insufficient_support"
			if distinct {
				wantCause, wantClass = rpc.ErrConflict, "conflict"
			}
			if !errors.Is(resolveErr, wantCause) || decisionError(resolveErr) != wantClass {
				t.Fatalf("current error classification: %v", resolveErr)
			}
			label, err := archivedDecisionError(outcome.Decision, resolveErr)
			if err != nil || label != "conflict" {
				t.Fatalf("historical label=%q err=%v", label, err)
			}
			changed := outcome.Decision.Clone()
			changed.Adjudication.Reason = rpc.ReasonUnassessed
			if _, err := archivedDecisionError(changed, resolveErr); err == nil {
				t.Fatal("archive projection hid inconsistent current adjudication")
			}
		})
	}
}
