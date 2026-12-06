package accesslist

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// mustEncode renders one accepted result's canonical bytes.
func mustEncode(t *testing.T, raw string) string {
	t.Helper()
	out, err := Encode(json.RawMessage(raw))
	if err != nil {
		t.Fatalf("Encode(%s) = %v", raw, err)
	}
	return string(out)
}

func TestAccessListVendorMembersNeverRewriteTheValue(t *testing.T) {
	duplicate := `{"accessList":[],"error":"a","Error":"b"}`
	want := mustEncode(t, duplicate)
	if !strings.Contains(want, `"error":"a"`) {
		t.Fatalf("case-variant members must not override the exact key, got %s", want)
	}
	for _, vendor := range []string{`null`, `"x"`, `{"v":1}`, `[1,2]`} {
		withVendor := `{"accessList":[],"error":"a","Error":"b","vendor":` + vendor + `}`
		if got := mustEncode(t, withVendor); got != want {
			t.Fatalf("vendor member %s changed the value:\n without %s\n with    %s", vendor, want, got)
		}
	}
}

func TestAccessListUsesExactMemberNames(t *testing.T) {
	for _, raw := range []string{`{"ACCESSLIST":[]}`, `{"accessList":[{"ADDRESS":"0x` + strings.Repeat("a", 40) + `","storageKeys":[]}]}`, `{"accessList":[{"address":"0x` + strings.Repeat("a", 40) + `","STORAGEKEYS":[]}]}`} {
		if _, err := Encode(json.RawMessage(raw)); err == nil {
			t.Fatalf("alias supplied required member: %s", raw)
		}
	}
	if got := mustEncode(t, `{"accessList":[],"GASUSED":null,"ERROR":{},"ACCESSLIST":123}`); got != `{"accessList":[]}` {
		t.Fatalf("aliases entered official value: %s", got)
	}
}

func TestAccessListFieldOrderDoesNotChangeTheValue(t *testing.T) {
	first := mustEncode(t, `{"accessList":[],"gasUsed":"0x1","error":"e"}`)
	second := mustEncode(t, `{"error":"e","accessList":[],"gasUsed":"0x1"}`)
	if first != second {
		t.Fatalf("field order changed the value: %s vs %s", first, second)
	}
}

func TestAccessListItemPresencePrecedesValueValidation(t *testing.T) {
	_, err := Encode(json.RawMessage(`{"accessList":[{"address":"bad"}]}`))
	if err == nil || !strings.Contains(err.Error(), "missing required field storageKeys") {
		t.Fatalf("item with an invalid address and no storageKeys must report the missing member first, got %v", err)
	}
	_, err = Encode(json.RawMessage(`{"accessList":[{"storageKeys":[]}]}`))
	if err == nil || !strings.Contains(err.Error(), "missing required field address") {
		t.Fatalf("item without an address must report the missing member, got %v", err)
	}
	_, err = Encode(json.RawMessage(`{"accessList":[5]}`))
	if err == nil || !strings.Contains(err.Error(), "expected a non-null object") {
		t.Fatalf("non-object item must report the shape, got %v", err)
	}
}

func TestAccessListDistinguishesOmittedAndNullMembers(t *testing.T) {
	if got := mustEncode(t, `{"accessList":[]}`); got != `{"accessList":[]}` {
		t.Fatal(got)
	}
	for _, raw := range []string{`{"accessList":[],"error":null}`, `{"accessList":[],"gasUsed":null}`, `{"accessList":null,"ACCESSLIST":[]}`} {
		if _, err := Encode(json.RawMessage(raw)); err == nil {
			t.Fatalf("nonnullable member null accepted: %s", raw)
		}
	}
	if got := mustEncode(t, `{"accessList":[],"error":""}`); got != `{"accessList":[],"error":""}` {
		t.Fatalf("empty error omitted: %s", got)
	}
}

func TestAccessListEmptyArraysStayArrays(t *testing.T) {
	got := mustEncode(t, `{"accessList":[{"address":"`+"0x"+strings.Repeat("a", 40)+`","storageKeys":[]}],"gasUsed":"0x0"}`)
	if !bytes.Contains([]byte(got), []byte(`"storageKeys":[]`)) || !strings.Contains(got, `"gasUsed":"0x0"`) {
		t.Fatalf("empty storageKeys must stay [], got %s", got)
	}
	if got := mustEncode(t, `{"accessList":[]}`); got != `{"accessList":[]}` {
		t.Fatalf("empty accessList must stay [], got %s", got)
	}
}

func TestAccessListRejectsDuplicateDecodedKeys(t *testing.T) {
	for _, raw := range []string{`{"accessList":[],"error":"first","error":"second"}`, `{"accessList":[],"error":5,"\u0065rror":"x"}`} {
		if _, err := Encode(json.RawMessage(raw)); err == nil {
			t.Fatalf("duplicate decoded key accepted: %s", raw)
		}
	}
}

func TestAccessListValidatesOnlyExactDeclaredItemMembers(t *testing.T) {
	address := "0x" + strings.Repeat("11", 20)
	if got := mustEncode(t, `{"accessList":[{"address":"`+address+`","StorageKeys":123,"storageKeys":[]}]}`); strings.Contains(got, "StorageKeys") {
		t.Fatal(got)
	}
	for _, raw := range []string{
		`{"accessList":[{"address":"` + address + `","storageKeys":123,"StorageKeys":[]}]}`,
		`{"accessList":[{"storageKeys":123}]}`,
		`{"accessList":[{"address":"bad","storageKeys":123}]}`,
		`{"accessList":[{"address":"` + address + `","storageKeys":{}}]}`,
		`{"accessList":[{"address":"` + address + `","storageKeys":"0x` + strings.Repeat("b", 64) + `"}]}`,
	} {
		if _, err := Encode(json.RawMessage(raw)); err == nil {
			t.Fatalf("invalid official item accepted: %s", raw)
		}
	}
}

func TestAccessListItemErrorsFollowDocumentOrder(t *testing.T) {
	// Items validate one at a time: an earlier item's value error surfaces
	// before a later item's missing member, exactly as the per-item pass has
	// always reported.
	first, err := Encode(json.RawMessage(`{"accessList":[{"address":"bad","storageKeys":[]},{}]}`))
	if err == nil || !strings.Contains(err.Error(), "accessList[0]") || !strings.Contains(err.Error(), "address") {
		t.Fatalf("item 0's value error must come first, got out=%s err=%v", first, err)
	}
	second, err := Encode(json.RawMessage(`{"accessList":[{"address":"bad","storageKeys":[]},{"address":"0x` + strings.Repeat("11", 20) + `"}]}`))
	if err == nil || !strings.Contains(err.Error(), "accessList[0]") || !strings.Contains(err.Error(), "address") {
		t.Fatalf("item 0's value error must precede item 1's missing member, got out=%s err=%v", second, err)
	}
}

func TestAccessListAliasesCannotRepairOrEraseOfficialValues(t *testing.T) {
	if got := mustEncode(t, `{"accessList":[],"error":"a","Error":null,"ACCESSLIST":null}`); got != `{"accessList":[],"error":"a"}` {
		t.Fatal(got)
	}
	for _, raw := range []string{`{"accessList":[],"error":null,"Error":"b"}`, `{"accessList":null,"ACCESSLIST":[]}`, `{"accessList":[],"error":5,"Error":"x"}`} {
		if _, err := Encode(json.RawMessage(raw)); err == nil {
			t.Fatalf("alias repaired official value: %s", raw)
		}
	}
}
