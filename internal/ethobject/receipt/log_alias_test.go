package receipt

import (
	"encoding/json"
	"strings"
	"testing"
)

// aliasReceipt appends an undeclared case variant to a log. A supplied
// bloom projection deliberately tests whether it can affect commitment checks.
func aliasReceipt(t *testing.T, aliasMember string, projected func(row map[string]any)) json.RawMessage {
	t.Helper()
	raw := receiptFixture(t, logFixture())
	projection := logFixture()
	if projected != nil {
		projected(projection)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	var logs []json.RawMessage
	if err := json.Unmarshal(obj["logs"], &logs); err != nil || len(logs) != 1 {
		t.Fatal(err)
	}
	logJSON := string(logs[0])
	obj["logs"] = json.RawMessage(`[` + logJSON[:len(logJSON)-1] + aliasMember + `}]`)
	obj["logsBloom"] = json.RawMessage(`"` + strings.Trim(bloomOf(projection), `"`) + `"`)
	out, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestReceiptLogAliasesDoNotChangeOfficialValues(t *testing.T) {
	want, err := Encode(receiptFixture(t, logFixture()))
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range []string{`,"Address":"0x` + strings.Repeat("77", 20) + `"`, `,"BlockTimestamp":"0x2"`, `,"Data":"0xbeef"`, `,"Data":"oops"`, `,"BlockTimestamp":"oops"`} {
		got, err := Encode(aliasReceipt(t, extra, nil))
		if err != nil || string(got) != string(want) {
			t.Fatalf("unknown log member changed receipt: %s %v", got, err)
		}
	}
}

func TestReceiptBloomCannotUseAliasAddress(t *testing.T) {
	raw := aliasReceipt(t, `,"Address":"0x`+strings.Repeat("77", 20)+`"`, func(row map[string]any) { row["address"] = "0x" + strings.Repeat("77", 20) })
	if _, err := Encode(raw); err == nil || !strings.Contains(err.Error(), "logsBloom disagrees") {
		t.Fatalf("alias address affected committed bloom: %v", err)
	}
}
