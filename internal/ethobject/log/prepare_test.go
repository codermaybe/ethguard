package log

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func TestPrepareResponseMatchesAdmittedCanonicalEncoding(t *testing.T) {
	for _, text := range []string{
		`[]`, `[` + fullLog("") + `]`,
		`[` + fullLog(`,"Address":"0x`+strings.Repeat("22", 20)+`","BlockTimestamp":"0X2"`) + `]`,
		`[` + fullLog(`,"Topics":null,"vendor":"<>&"`) + `]`,
		`[` + fullLog(`,"BlockHash":"0x`+strings.Repeat("44", 32)+`","BlockNumber":"0x2"`) + `]`,
		`[` + fullLog("") + `,` + fullLog("") + `]`,
	} {
		for _, filter := range []map[string]any{{}, {"blockHash": "0x" + strings.Repeat("33", 32)}, {"fromBlock": "earliest", "toBlock": "0X1"}} {
			req := rpc.Request{Params: []any{filter}}
			raw := json.RawMessage(text)
			if err := ValidateResponse(req, raw); err != nil {
				t.Fatal(err)
			}
			want, err := Encode(raw)
			if err != nil {
				t.Fatal(err)
			}
			got, err := PrepareResponse(req, raw)
			if err != nil || !bytes.Equal(got, want) || string(raw) != text {
				t.Fatalf("prepared=%s want=%s err=%v", got, want, err)
			}
		}
	}
}

func TestPrepareResponsePreservesAdmissionBindingAndEncodingOrder(t *testing.T) {
	badTimestamp := fullLog(`,"blockTimestamp":"oops"`)
	missingAddress := `{"transactionHash":"0x` + strings.Repeat("22", 32) + `"}`
	for _, test := range []struct {
		name, raw string
		filter    map[string]any
		want      string
	}{
		{"official shape before completeness", `[` + badTimestamp + `,{}]`, map[string]any{}, "expected anyOf branch match"},
		{"later completeness before binding", `[` + fullLog("") + `,` + missingAddress + `]`, map[string]any{"blockHash": "0x" + strings.Repeat("ff", 32)}, "logs[1]: missing address"},
		{"completeness before filter grammar", `[` + missingAddress + `]`, map[string]any{"fromBlock": "bad"}, "logs[0]: missing address"},
		{"official timestamp before binding", `[` + badTimestamp + `]`, map[string]any{"toBlock": "0x0"}, "expected anyOf branch match"},
		{"official timestamp with matching binding", `[` + badTimestamp + `]`, map[string]any{"toBlock": "0x1"}, "expected anyOf branch match"},
		{"empty result still binds", `[]`, map[string]any{"blockHash": "bad"}, "blockHash filter must"},
		{"whole array safety before admission", `[{},` + fullLog(`,"data":"0x"`) + `]`, map[string]any{}, "duplicate object key"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := PrepareResponse(rpc.Request{Params: []any{test.filter}}, json.RawMessage(test.raw))
			if err == nil || !strings.Contains(err.Error(), test.want) || len(got) != 0 {
				t.Fatalf("value=%s error=%v, want %s with no value", got, err, test.want)
			}
		})
	}
}
