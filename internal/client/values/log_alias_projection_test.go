package values

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	logobject "github.com/codermaybe/ethguard/internal/ethobject/log"
)

// The typed subscription projection decodes push events through
// typed.DecodeLog, which routes the raw event through the shared log kernel's
// encode stage. The alias semantics the kernel owns survive to this public
// entry: a case-variant alias overrides the projected value, and a malformed
// alias-carried member rejects the event.

func subLogBase() string {
	return `{"address":"0x` + strings.Repeat("11", 20) + `","topics":["0x` + strings.Repeat("22", 32) + `"],"data":"0xabcd","blockNumber":"0x1",` +
		`"transactionHash":"0x` + strings.Repeat("33", 32) + `","transactionIndex":"0x0",` +
		`"blockHash":"0x` + strings.Repeat("44", 32) + `","logIndex":"0x0","removed":false`
}

func TestSubscriptionLogProjectionResolvesTheLastAliasOccurrence(t *testing.T) {
	event, err := DecodeLog(json.RawMessage(subLogBase() + `,"Address":"0x` + strings.Repeat("55", 20) + `"}`))
	if err != nil {
		t.Fatalf("subscription projection must resolve the alias, got %v", err)
	}
	if event.Address == nil || string(*event.Address) != "0x"+strings.Repeat("55", 20) {
		t.Fatalf("the projected log must carry the last occurrence's address, got %v", event.Address)
	}
}

func TestSubscriptionLogProjectionRejectsAliasCarriedMalformedData(t *testing.T) {
	if _, err := DecodeLog(json.RawMessage(subLogBase() + `,"Data":"oops"}`)); err == nil {
		t.Fatal("an alias-carried malformed data must reject the subscription event")
	}
}

func TestSubscriptionLogProjectionKeepsAliasCarriedTimestamp(t *testing.T) {
	event, err := DecodeLog(json.RawMessage(subLogBase() + `,"BlockTimestamp":"0x2"}`))
	if err != nil || event.BlockTimestamp == nil || string(*event.BlockTimestamp) != "0x2" {
		t.Fatalf("the alias-carried timestamp must survive the projection: %+v, %v", event, err)
	}
	if _, err := DecodeLog(json.RawMessage(subLogBase() + `,"BlockTimestamp":"oops"}`)); err == nil {
		t.Fatal("an alias-carried malformed timestamp must reject the subscription event")
	}
}

func TestAdmittedLogsReuseCanonicalValues(t *testing.T) {
	for _, raw := range []json.RawMessage{
		[]byte(`[]`),
		[]byte(`[` + subLogBase() + `,"Address":"0x` + strings.Repeat("55", 20) + `","blockTimestamp":null}]`),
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
