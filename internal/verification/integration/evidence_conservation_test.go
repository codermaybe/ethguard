package ethguard_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

// Official keys outside the active legacy branch remain protected in full.
// No rule authorizes folding their explicit null into a missing member.
func TestVerificationTransactionNullPresence(t *testing.T) {
	chain := t09NewChain(t)
	_, hash := chain.block(t09AnchorHeight, 1_700_000_000, 21_000)
	base := chain.txObject(true, hash, t09AnchorHeight, 0)
	for _, method := range []string{methods.MethodGetTransactionByHash, methods.MethodGetTransactionByBlockHashAndIndex} {
		params := []any{chain.txHash}
		if method == methods.MethodGetTransactionByBlockHashAndIndex {
			params = []any{hash, "0x0"}
		}
		t.Run(method, func(t *testing.T) {
			for _, field := range []string{"maxFeePerGas", "maxPriorityFeePerGas"} {
				t.Run(field, func(t *testing.T) {
					withNull := t09SetField(t, base, field, nil)
					missing := t09DeleteField(t, base, field)
					for _, preserveNull := range []bool{true, false} {
						t.Run(fmt.Sprintf("null_majority_%t", preserveNull), func(t *testing.T) {
							majority, minority := withNull, missing
							if !preserveNull {
								majority, minority = missing, withNull
							}
							fleet := t09NewFleet(t, 3)
							fleet.nodes[0].ReturnRaw(method, majority)
							fleet.nodes[1].ReturnRaw(method, majority)
							fleet.nodes[2].ReturnRaw(method, minority)
							decision, err := callDecision(fleet.client.Call(fleet.context(t), method, params...))
							if err != nil {
								t.Fatal(err)
							}
							if decision.Status != rpc.Corroborated || len(decision.Support) != 2 || len(decision.Reject) != len(t09ObservedIndices(decision, fleet, []int{2})) || len(decision.Faults) != 0 || len(decision.Participants) != 3 {
								t.Fatalf("null/missing must be legal distinct answers: %+v", decision)
							}
							if len(decision.Reject) > 0 && decision.Reject[0].Name != fleet.names[2] {
								t.Fatalf("reject = %+v, want minority %q", decision.Reject, fleet.names[2])
							}
							value, present := t09FirstObject(t, decision.Value)[field]
							if present != preserveNull || (present && !bytes.Equal(bytes.TrimSpace(value), []byte("null"))) {
								t.Fatalf("%s presence = %t, value = %s, want null presence %t", field, present, value, preserveNull)
							}
						})
					}
				})
			}
			// Legacy gasPrice and nonce are active, non-nullable fields.
			for _, field := range []string{"gasPrice", "nonce"} {
				t.Run(field+"_null_rejected", func(t *testing.T) {
					// Both sources are required so the null response must be assessed.
					fleet := t09NewFleet(t, 2)
					fleet.nodes[0].ReturnRaw(method, base)
					fleet.nodes[1].ReturnRaw(method, t09SetField(t, base, field, nil))
					decision, err := callDecision(fleet.client.Call(fleet.context(t), method, params...))
					if !errors.Is(err, rpc.ErrInsufficientSupport) || decision.Status != rpc.Unknown || len(decision.Support) != 1 || len(decision.Reject) != 0 || len(decision.Faults) != 1 || len(decision.Participants) != 2 {
						t.Fatalf("active non-nullable %s: decision = %+v, err = %v", field, decision, err)
					}
					if len(decision.SourceFaults) != 1 || decision.SourceFaults[0].Source.Name != fleet.names[1] {
						t.Fatalf("active non-nullable %s source fault = %+v", field, decision.SourceFaults)
					}
					t09AssertSourceAbsent(t, method, fleet.names[1], decision.Support, decision.Reject)
				})
			}
		})
	}
}

// T09.2 conservation traces every field of every observation, including every
// array element and nested object, to one declared destination. Nothing is
// checked only on payload[0] or only at the top level.

// TestVerificationEvidenceConservationPerObservation assigns one representation variant to
// each source and traces each source's own payload into the canonical Value.
// Local methods select one source, so each variant is exercised alone.
func TestVerificationEvidenceConservationPerObservation(t *testing.T) {
	for _, row := range t09FieldRows(t) {
		t.Run(row.method, func(t *testing.T) {
			if row.resolution == t09Local {
				for index, variant := range row.variants {
					fleet := t09NewFleet(t, 1)
					fleet.returnOne(row.method, variant)
					decision, err := callDecision(fleet.client.Call(fleet.context(t), row.method, row.params...))
					if err != nil {
						t.Fatalf("variant %d: %v", index, err)
					}
					t09TraceConservation(t, row, variant, decision.Value, decision)
				}
				return
			}
			fleet := t09NewFleet(t, len(row.variants))
			fleet.returnRaw(row.method, row.variants)
			decision, err := callDecision(fleet.client.Call(fleet.context(t), row.method, row.params...))
			if err != nil {
				t.Fatalf("variants: %v", err)
			}
			for _, variant := range row.variants {
				t09TraceConservation(t, row, variant, decision.Value, decision)
			}
		})
	}
}

// TestVerificationEvidenceOutsideDiagnosticsPerObservation gives each source a distinct
// out-of-domain value. Every value must stay out of Value and appear in
// Diagnostics with exactly its own source, so attribution is per observation,
// not borrowed from the winning response.
func TestVerificationEvidenceOutsideDiagnosticsPerObservation(t *testing.T) {
	for _, row := range t09FieldRows(t) {
		if !row.projector || !containsString(row.outside, "vendor") {
			continue
		}
		t.Run(row.method, func(t *testing.T) {
			fleet := t09NewFleet(t, len(row.variants))
			if row.method == methods.MethodFeeHistory {
				installFeePath(fleet.nodes)
			}
			path := "/vendor"
			for index, variant := range row.variants {
				if strings.HasPrefix(strings.TrimSpace(string(variant)), "[") {
					path = "/0/vendor"
					variant = t09SetNestedField(t, variant, 0, "vendor", fleet.names[index])
				} else {
					variant = t09SetField(t, variant, "vendor", fleet.names[index])
				}
				fleet.returnAt(row.method, index, variant)
			}
			decision, err := callDecision(fleet.client.Call(fleet.context(t), row.method, row.params...))
			if err != nil {
				t.Fatal(err)
			}
			if bytesContain(decision.Value, []byte(`"vendor"`)) {
				t.Fatalf("vendor entered Value: %s", trimValue(decision.Value))
			}
			seen := 0
			for _, residual := range decision.Diagnostics.Residuals {
				if residual.Path != path {
					continue
				}
				seen++
				if len(residual.Sources) != 1 {
					t.Fatalf("residual %s has sources %v, want exactly one", path, t09SourceNames(residual.Sources))
				}
				name := residual.Sources[0].Name
				var value string
				if err := json.Unmarshal(residual.Value, &value); err != nil || value != name {
					t.Fatalf("residual %s value = %s, want %q", path, residual.Value, name)
				}
			}
			if seen != len(t09ObservedIndices(decision, fleet, t09AllIndices(len(row.variants)))) {
				t.Fatalf("residuals for %s = %d, want one per observation %d: %+v", path, seen, len(row.variants), decision.Diagnostics.Residuals)
			}
		})
	}
}

// TestVerificationEvidenceNestedDeclaredHashBinding checks the original embedded
// transaction hash against its signed payload. A false declaration faults its
// source before clustering, while two honest sources retain the full value.
func TestVerificationEvidenceNestedDeclaredHashBinding(t *testing.T) {
	chain := t09NewChain(t)
	block, hash := chain.block(t09AnchorHeight, 1_700_000_000, 21_000)
	tampered := "0x" + strings.Repeat("77", 32)
	transactions := t09SetNestedField(t, fieldOf(t, block, "transactions"), 0, "hash", tampered)
	payload := t09SetField(t, block, "transactions", transactions)
	fleet := t09NewFleet(t, 3)
	// The invalid source precedes the representative in frozen order, so it
	// must be assessed before a representative-stable majority can finish.
	fleet.nodes[0].ReturnRaw(methods.MethodGetBlockByHash, payload)
	fleet.nodes[1].ReturnRaw(methods.MethodGetBlockByHash, block)
	fleet.nodes[2].ReturnRaw(methods.MethodGetBlockByHash, block)
	decision, err := callDecision(fleet.client.Call(fleet.context(t), "eth_getBlockByHash", hash, true))
	if err != nil {
		t.Fatal(err)
	}
	if decision.Status != rpc.Corroborated || len(decision.Support) != 2 || len(decision.Faults) != 1 {
		t.Fatalf("decision = %+v", decision)
	}
	t09AssertSourceAbsent(t, methods.MethodGetBlockByHash, fleet.names[0], decision.Support, decision.Reject)
	if !strings.Contains(decision.Faults[0].Error(), "hash does not match signed payload") {
		t.Fatalf("wrong fault: %v", decision.Faults)
	}
	if bytesContain(decision.Value, []byte(tampered)) {
		t.Fatalf("tampered nested hash entered Value")
	}
	var decoded struct {
		Transactions []struct {
			Hash string `json:"hash"`
		} `json:"transactions"`
	}
	if err := json.Unmarshal(decision.Value, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Transactions) != 2 || decoded.Transactions[0].Hash != chain.txHash || decoded.Transactions[1].Hash != chain.txHash2 {
		t.Fatalf("checked declared transaction hashes = %+v, want %q and %q", decoded.Transactions, chain.txHash, chain.txHash2)
	}
}

// t09TraceConservation recursively compares one observation with Value.
func t09TraceConservation(t *testing.T, row t09FieldRow, payload, value json.RawMessage, decision rpc.Decision) {
	t.Helper()
	rawTree := decodeJSONTree(t, t09SemanticJSON(t, payload))
	valueTree := decodeJSONTree(t, value)
	extensions := extensionPaths(decision)
	residuals := residualPaths(decision)
	var walk func(path string, raw, canonical any)
	walk = func(path string, raw, canonical any) {
		switch rawValue := raw.(type) {
		case map[string]any:
			canonicalObject, ok := canonical.(map[string]any)
			if !ok {
				t.Fatalf("%s: raw is an object, Value is %T", path, canonical)
			}
			for key, rawChild := range rawValue {
				childPath := joinPath(path, key)
				if t09OutsideField(row, key) {
					if _, present := canonicalObject[key]; present {
						t.Fatalf("%s: outside field entered Value", childPath)
					}
					t09AssertOutsideDestination(t, row, childPath, rawChild, extensions, residuals)
					continue
				}
				canonicalChild, present := canonicalObject[key]
				if rawChild == nil {
					if row.nullPreserved && !containsString(row.nullOmitted, key) {
						if !present || canonicalChild != nil {
							t.Fatalf("%s: null protected field was not preserved", childPath)
						}
					} else if present {
						t.Fatalf("%s: null protected field entered Value", childPath)
					}
					continue
				}
				if !present {
					t.Fatalf("%s: protected field disappeared from Value", childPath)
				}
				walk(childPath, rawChild, canonicalChild)
			}
			for key := range canonicalObject {
				if _, present := rawValue[key]; !present && !t09OutsideField(row, key) {
					t.Fatalf("%s: Value carries field %q absent from the observation", path, key)
				}
			}
		case []any:
			canonicalArray, ok := canonical.([]any)
			if !ok {
				t.Fatalf("%s: raw is an array, Value is %T", path, canonical)
			}
			if len(rawValue) != len(canonicalArray) {
				t.Fatalf("%s: array length %d in raw, %d in Value", path, len(rawValue), len(canonicalArray))
			}
			for index := range rawValue {
				walk(fmt.Sprintf("%s/%d", path, index), rawValue[index], canonicalArray[index])
			}
		default:
			if !semanticJSONEqual(raw, canonical) {
				t.Fatalf("%s: Value %v differs from observation %v", path, canonical, raw)
			}
		}
	}
	walk("", rawTree, valueTree)
	if row.whole {
		t09AssertWholeCanonical(t, row.method, payload, decision.Value)
	}
}

func t09OutsideField(row t09FieldRow, key string) bool {
	return containsString(row.outside, key) || containsString(row.omitted, key)
}

func t09OmittedField(row t09FieldRow, key string) bool {
	return containsString(row.omitted, key)
}

type t09ObservedField struct {
	value   json.RawMessage
	sources []rpc.SourceRef
}

func t09AssertOutsideDestination(t *testing.T, row t09FieldRow, path string, raw any, extensions, residuals map[string]t09ObservedField) {
	t.Helper()
	omittedKey := strings.TrimPrefix(path[strings.LastIndex(path, "/"):], "/")
	if t09OmittedField(row, omittedKey) || !row.projector {
		// Diagnostics may still carry a non-quorum spelling as evidence; the
		// omission claim is about the accepted set, which must not promote it
		// to an extension.
		if _, present := extensions[path]; present {
			t.Fatalf("%s: encoder-omitted field unexpectedly became an extension", path)
		}
		return
	}
	field, ok := extensions[path]
	if !ok {
		field, ok = residuals[path]
	}
	if !ok {
		keys := make([]string, 0, len(extensions)+len(residuals))
		for key := range extensions {
			keys = append(keys, key)
		}
		for key := range residuals {
			keys = append(keys, key)
		}
		t.Fatalf("%s: outside field has no extension or diagnostic destination (have %v)", path, keys)
	}
	var observed any
	if err := json.Unmarshal(field.value, &observed); err != nil {
		t.Fatalf("%s: destination value: %v", path, err)
	}
	if !semanticJSONEqual(raw, observed) {
		t.Fatalf("%s: destination value %v differs from observation %v", path, observed, raw)
	}
}

func extensionPaths(decision rpc.Decision) map[string]t09ObservedField {
	out := map[string]t09ObservedField{}
	if decision.Extensions != nil {
		for _, field := range decision.Extensions.Fields {
			out[field.Path] = t09ObservedField{value: field.Value, sources: field.Sources}
		}
	}
	return out
}

func residualPaths(decision rpc.Decision) map[string]t09ObservedField {
	out := map[string]t09ObservedField{}
	if decision.Diagnostics != nil {
		for _, field := range decision.Diagnostics.Residuals {
			out[field.Path] = t09ObservedField{value: field.Value, sources: field.Sources}
		}
	}
	return out
}

func decodeJSONTree(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("decode %s: %v", trimValue(raw), err)
	}
	return value
}

func joinPath(path, key string) string {
	key = strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
	return path + "/" + key
}

func semanticJSONEqual(left, right any) bool {
	switch leftValue := left.(type) {
	case nil:
		return right == nil
	case bool:
		rightValue, ok := right.(bool)
		return ok && leftValue == rightValue
	case json.Number:
		rightValue, ok := right.(json.Number)
		if !ok {
			return false
		}
		return compareNumbers(string(leftValue), string(rightValue))
	case string:
		rightValue, ok := right.(string)
		return ok && semanticStringEqual(leftValue, rightValue)
	default:
		return false
	}
}

func semanticStringEqual(left, right string) bool {
	if left == right {
		return true
	}
	leftHex, leftOK := parseHexQuantity(left)
	rightHex, rightOK := parseHexQuantity(right)
	if leftOK && rightOK {
		return leftHex.Cmp(rightHex) == 0
	}
	if isDecimal(left) && isDecimal(right) {
		leftValue, leftOK := new(big.Int).SetString(left, 10)
		rightValue, rightOK := new(big.Int).SetString(right, 10)
		return leftOK && rightOK && leftValue.Cmp(rightValue) == 0
	}
	return false
}

func parseHexQuantity(text string) (*big.Int, bool) {
	if len(text) < 3 || (text[:2] != "0x" && text[:2] != "0X") {
		return nil, false
	}
	value, ok := new(big.Int).SetString(text[2:], 16)
	return value, ok
}

func isDecimal(text string) bool {
	if text == "" {
		return false
	}
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func compareNumbers(left, right string) bool {
	leftValue, ok := new(big.Rat).SetString(left)
	if !ok {
		return left == right
	}
	rightValue, ok := new(big.Rat).SetString(right)
	return ok && leftValue.Cmp(rightValue) == 0
}

func fieldOf(t *testing.T, raw json.RawMessage, key string) json.RawMessage {
	t.Helper()
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	return object[key]
}

func bytesContain(raw, needle []byte) bool {
	return strings.Contains(string(raw), string(needle))
}

func trimValue(raw json.RawMessage) string {
	if len(raw) > 120 {
		return string(raw[:120]) + "..."
	}
	return string(raw)
}

// Full Block metadata belongs to the same protected value as its commitments.
// This checks a real Call quorum, independent of the private geth projection,
// which does not expose the declared sender or the provider's size member.
func TestVerificationCompleteBlockOriginalDeclarationsAreProtected(t *testing.T) {
	chain := t09NewChain(t)
	block, hash := chain.block(t09AnchorHeight, 1_700_000_000, 21_000)
	changed := t09SetField(t, block, "size", "0x999")
	transactions := t09SetNestedField(t, fieldOf(t, changed, "transactions"), 0, "from", "0x"+strings.Repeat("77", 20))
	changed = t09SetField(t, changed, "transactions", transactions)
	for _, method := range []string{methods.MethodGetBlockByHash, methods.MethodGetBlockByNumber} {
		t.Run(method, func(t *testing.T) {
			fleet := t09NewFleet(t, 3)
			fleet.returnRaw(method, []json.RawMessage{block, changed, changed})
			ref := hash
			if method == methods.MethodGetBlockByNumber {
				ref = fmt.Sprintf("0x%x", t09AnchorHeight)
			}
			decision, err := callDecision(fleet.client.Call(fleet.context(t), method, ref, true))
			if err != nil {
				t.Fatal(err)
			}
			if decision.Status != rpc.Corroborated || len(decision.Support) != 2 || len(decision.Reject) != len(t09ObservedIndices(decision, fleet, []int{0})) || len(decision.Faults) != 0 || (len(decision.Reject) > 0 && decision.Reject[0].Name != fleet.names[0]) {
				t.Fatalf("complete declarations did not form the actual clusters: %+v", decision)
			}
			value, err := ethapi.NewBlock(decision.Value)
			if err != nil || value.Size != "0x999" {
				t.Fatalf("winning official Block = %s: %v", decision.Value, err)
			}
			var output struct {
				Transactions []map[string]json.RawMessage `json:"transactions"`
			}
			if err := json.Unmarshal(decision.Value, &output); err != nil {
				t.Fatal(err)
			}
			var original struct {
				Transactions []map[string]json.RawMessage `json:"transactions"`
			}
			_ = json.Unmarshal(changed, &original)
			for i := range original.Transactions {
				for _, name := range []string{"hash", "from", "blockHash", "blockNumber", "blockTimestamp", "transactionIndex"} {
					if !strings.EqualFold(string(original.Transactions[i][name]), string(output.Transactions[i][name])) {
						t.Fatalf("transaction %d declared %s lost", i, name)
					}
				}
			}
		})
	}
}
