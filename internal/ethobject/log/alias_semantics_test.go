package log

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func logBase() string {
	return `{"address":"0x` + strings.Repeat("11", 20) + `","topics":[],"data":"0x","blockNumber":"0x1",` +
		`"transactionHash":"0x` + strings.Repeat("22", 32) + `","transactionIndex":"0x0",` +
		`"blockHash":"0x` + strings.Repeat("33", 32) + `","logIndex":"0x0","removed":false`
}

func TestCaseAliasesRemainUnknownAtEveryLogEntry(t *testing.T) {
	want, err := EncodeOne(json.RawMessage(logBase() + `}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range []string{`,"Address":"0x` + strings.Repeat("22", 20) + `"`, `,"BlockTimestamp":"oops"`, `,"BlockTimestamp":"0x2"`, `,"Data":"oops"`, `,"Topics":null`, `,"TOPICS":0,"Topics":[]`, `,"Address":"bad","TOPICS":0,"Topics":[]`, `,"TOPICS":[null],"Topics":[]`, `,"TOPICS":[],"Topics":[null]`, `,"Topicſ":null`} {
		raw := json.RawMessage(fullLog(extra))
		if err := Validate(raw); err != nil {
			t.Fatalf("unknown member affected validation: %s %v", extra, err)
		}
		got, err := EncodeOne(raw)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("unknown member changed official log: %s %+v %v", extra, got, err)
		}
	}
}

func TestAliasOnlyDocumentsStillFailTheAdmissionKernel(t *testing.T) {
	// A member present only under its alias is missing for the exact-key
	// admission contract, at every stage.
	aliasOnly := `{"ADDRESS":"0x` + strings.Repeat("11", 20) + `","topics":[],"data":"0x","blockNumber":"0x1",` +
		`"transactionHash":"0x` + strings.Repeat("22", 32) + `","transactionIndex":"0x0",` +
		`"blockHash":"0x` + strings.Repeat("33", 32) + `","logIndex":"0x0","removed":false}`
	if err := Validate(json.RawMessage(aliasOnly)); err == nil || !strings.Contains(err.Error(), "missing address") {
		t.Fatalf("alias-only member must stay missing for the admission kernel, got %v", err)
	}
	if _, err := EncodeOne(json.RawMessage(aliasOnly)); err == nil || !strings.Contains(err.Error(), "missing address") {
		t.Fatalf("alias-only member must fail the encode stage's kernel pass too, got %v", err)
	}
}
