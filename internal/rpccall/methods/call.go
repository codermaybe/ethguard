package methods

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodCall is the JSON-RPC method spelling this file owns: the read-only
// execution observation behind CallContract.
const MethodCall = "eth_call"

// callSpec is the method's compiled contract: the call-revert controlled
// escape (error bodies in, canonical success encoding out) with a moving
// reference riding the block parameter. The resolver owns the value domain
// fixed in compile.go; the spec carries no encoder of its own. No whole-key
// compatibility correction applies to this method beyond the outcome
// classification this file owns.
func callSpec() MethodSpec {
	return MethodSpec{
		Method:         MethodCall,
		Workload:       adjudication.WorkloadDynamic,
		Resolver:       ResolverCallRevert,
		ProcessChecked: processCallOutcome,
		Normalize:      normalizeCallComparisonKey,
		CompareKind:    adjudication.RuleCompareMethodSpecific,
		Reference:      ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1}, EIP1898: true},
		Pending:        PendingSpec{Mode: PendingObserve, Pos: 1},
	}
}

func callDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "CallContract",
		Alignment: "v1.17.10",
	}
}

// normalizeCallComparisonKey preserves the standalone diagnostic key, including
// the distinct missing, null, empty and concrete revert-data states.
func normalizeCallComparisonKey(value json.RawMessage) (string, error) {
	flat, err := normalizeCallOutcome(value)
	if err != nil {
		return "", err
	}
	switch {
	case strings.HasPrefix(flat, "ok|"):
		return "execution:" + flat, nil
	case flat == "reverted|missing":
		return "execution:reverted|data:abstain:missing", nil
	case flat == "reverted|null":
		return "execution:reverted|data:abstain:null", nil
	case strings.HasPrefix(flat, "reverted|"):
		return "execution:reverted|data:" + strings.TrimPrefix(flat, "reverted|"), nil
	default:
		return flat, nil
	}
}

// normalizeCallOutcome reduces one eth_call answer to a comparable key.
// It canonicalizes return data and revert data. It does not admit the call:
// a payload with no canonical form errors, and a non-revert protocol error
// errors so it stays a fault. Method admission is not this function's job.
func normalizeCallOutcome(value json.RawMessage) (string, error) {
	view, err := jsonsafe.Parse(value)
	if err != nil {
		return "", fmt.Errorf("%w: call outcome: unsafe candidate: %w", rpc.ErrMalformedResponse, err)
	}
	processed, err := processCallOutcome(view)
	return processed.Key, err
}

// processCallOutcome keeps the resolver's flat outcome key distinct from the
// standalone diagnostic presentation, and saves canonical data only on success.
func processCallOutcome(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
	if view.Kind() == '"' {
		value, err := standardDataProcessing(MethodCall, 0)(view)
		if err != nil {
			return adjudication.ProcessedValue{}, fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)
		}
		value.Key = "ok|" + value.Key
		return value, nil
	}
	fields := make(map[string]json.RawMessage, 3)
	if err := view.Members(func(name string, child jsonsafe.Value) error {
		switch name {
		case "code", "message", "data":
			fields[name] = child.Raw()
		}
		return nil
	}); err != nil {
		return adjudication.ProcessedValue{}, fmt.Errorf("%w: call outcome: unrecognized payload: %w", rpc.ErrMalformedResponse, err)
	}
	var code int
	var message string
	if raw, ok := fields["code"]; ok {
		if err := json.Unmarshal(raw, &code); err != nil {
			return adjudication.ProcessedValue{}, fmt.Errorf("%w: call outcome: unrecognized payload", rpc.ErrMalformedResponse)
		}
	}
	if raw, ok := fields["message"]; ok && string(bytes.TrimSpace(raw)) != "null" {
		if err := json.Unmarshal(raw, &message); err != nil {
			return adjudication.ProcessedValue{}, fmt.Errorf("%w: call outcome: unrecognized payload", rpc.ErrMalformedResponse)
		}
	}
	if code == 0 && message == "" {
		return adjudication.ProcessedValue{}, fmt.Errorf("%w: call outcome: unrecognized payload", rpc.ErrMalformedResponse)
	}
	state, err := revertDataState(fields)
	if err != nil {
		return adjudication.ProcessedValue{}, fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)
	}
	if isRevertObservation(code, message) || bareHexRevert(code, message, state) {
		return adjudication.ProcessedValue{Key: "reverted|" + state}, nil
	}
	return adjudication.ProcessedValue{}, fmt.Errorf("call outcome: protocol error %d is not an execution observation", code)
}

// encodeCallSuccess canonicalizes a successful eth_call result. The returned
// JSON is the execution key and the committed Value. Non-scalar results are
// refused; only protocol errors may use the resolver's revert path.
func encodeCallSuccess(value json.RawMessage) (json.RawMessage, error) {
	view, err := jsonsafe.Parse(value)
	if err != nil {
		return nil, err
	}
	if view.Kind() != '"' {
		return nil, rpc.ErrNotCanonicalScalar
	}
	processed, err := standardDataProcessing(MethodCall, 0)(view)
	return processed.Canonical, err
}

// revertDataState is the data half of a revert key. Missing, JSON null,
// empty bytes ("0x" in either hex-prefix case), other even-length hex, and
// non-hex JSON each take a different state. An empty JSON string is not
// empty bytes.
func revertDataState(fields map[string]json.RawMessage) (string, error) {
	raw, ok := fields["data"]
	if !ok || len(bytes.TrimSpace(raw)) == 0 {
		return "missing", nil
	}
	trimmed := bytes.TrimSpace(raw)
	if string(trimmed) == "null" {
		return "null", nil
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		if strings.EqualFold(text, "0x") {
			return "empty", nil
		}
		if canonical, ok := canonicalHexData(text); ok {
			return "hex:" + canonical, nil
		}
		encoded, err := json.Marshal(text)
		if err != nil {
			return "", err
		}
		return "raw:" + string(encoded), nil
	}
	var decoded any
	if err := json.Unmarshal(trimmed, &decoded); err != nil {
		return "", fmt.Errorf("call outcome: revert data is not JSON: %w", err)
	}
	encoded, err := json.Marshal(decoded)
	if err != nil {
		return "", err
	}
	return "raw:" + string(encoded), nil
}

func canonicalHexData(text string) (string, bool) {
	if len(text) < 4 || !strings.EqualFold(text[:2], "0x") {
		return "", false
	}
	digits := text[2:]
	if len(digits)%2 != 0 {
		return "", false
	}
	if _, err := hex.DecodeString(digits); err != nil {
		return "", false
	}
	return "0x" + strings.ToLower(digits), true
}

// bareHexRevert keeps the historical empty-message -32000 shape, but only
// when data is hex. A non-hex body is not an execution observation.
func bareHexRevert(code int, message, state string) bool {
	return code == -32000 && message == "" && (state == "empty" || strings.HasPrefix(state, "hex:"))
}

// isRevertObservation classifies revert-class JSON-RPC errors. The geth
// family answers reverts with -32000 and a revert message; legacy parity
// used code 3. Everything else — including geth's own client-side failure
// codes — is a fault, not an execution observation, and the live soak
// refines the boundary as provider families show their shapes.
func isRevertObservation(code int, message string) bool {
	if code == 3 {
		return true
	}
	if code != -32000 {
		return false
	}
	msg := strings.ToLower(message)
	return strings.Contains(msg, "execution reverted") || strings.Contains(msg, "revert")
}
