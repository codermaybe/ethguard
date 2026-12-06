package values

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	logobject "github.com/codermaybe/ethguard/internal/ethobject/log"
)

func subLogBase() string {
	return `{"address":"0x` + strings.Repeat("11", 20) + `","topics":["0x` + strings.Repeat("22", 32) + `"],"data":"0xabcd","blockNumber":"0x1",` +
		`"transactionHash":"0x` + strings.Repeat("33", 32) + `","transactionIndex":"0x0",` +
		`"blockHash":"0x` + strings.Repeat("44", 32) + `","logIndex":"0x0","removed":false`
}

func TestSubscriptionLogProjectionTreatsCaseAliasesAsUnknown(t *testing.T) {
	want, err := DecodeLog(json.RawMessage(subLogBase() + `}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range []string{`,"Address":"0x` + strings.Repeat("55", 20) + `"`, `,"Data":"oops"`, `,"BlockTimestamp":"0x2"`, `,"BlockTimestamp":"oops"`} {
		got, err := DecodeLog(json.RawMessage(subLogBase() + extra + `}`))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("unknown member changed log: %+v %v", got, err)
		}
	}
}

func TestAdmittedLogsReuseCanonicalValues(t *testing.T) {
	for _, raw := range []json.RawMessage{
		[]byte(`[]`),
		[]byte(`[` + subLogBase() + `,"Address":"0x` + strings.Repeat("55", 20) + `"}]`),
		[]byte(`[` + subLogBase() + `,"BlockTimestamp":"0x2"}]`),
	} {
		canonical, err := logobject.Encode(raw)
		if err != nil {
			t.Fatal(err)
		}
		want, err := DecodeLogs(raw)
		if err != nil {
			t.Fatal(err)
		}
		got, err := DecodeLogsAdmitted(canonical)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("admitted = %+v, %v; raw = %+v", got, err, want)
		}
		for i := range canonical {
			canonical[i] = ' '
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatal("admitted logs alias input storage")
		}
	}
}

func TestAdmittedLogsKeepTheirDistinctBoundary(t *testing.T) {
	alias := []byte(`[` + subLogBase() + `,"Address":"0x` + strings.Repeat("55", 20) + `"}]`)
	if _, err := DecodeLogs(alias); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeLogsAdmitted(alias); err == nil {
		t.Fatal("admitted projection must not perform provider alias compatibility")
	}
	for _, raw := range []json.RawMessage{
		[]byte(`null`), []byte(" \tnull\n"), []byte(`{}`), []byte(`[null]`),
		[]byte(`[{"transactionHash":"0x` + strings.Repeat("33", 32) + `","removed":false,"removed":false}]`),
		bytes.Repeat([]byte{' '}, 2),
	} {
		if _, err := DecodeLogsAdmitted(raw); err == nil {
			t.Fatalf("invalid admitted JSON accepted: %s", raw)
		}
	}
}
