package methods

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/fieldprojection"
	"github.com/codermaybe/ethguard/rpc"
)

func rangeLogRow(height int, hash, vendor string) string {
	return fmt.Sprintf(`{"address":"0x0000000000000000000000000000000000000000","topics":[],"data":"0x","blockNumber":"0x%x","blockHash":%q,"transactionHash":"0x%s","transactionIndex":"0x0","logIndex":"0x0","removed":false,"vendor":%s}`, height, hash, strings.Repeat("01", 32), vendor)
}

func frozenLogRange(t *testing.T, payloads [3]string) (json.RawMessage, error) {
	t.Helper()
	header1, hash1 := bindingHeader(t, 1, "0x0")
	header2, hash2 := bindingHeader(t, 2, hash1)
	header3, hash3 := bindingHeader(t, 3, hash2)
	headers := map[string]json.RawMessage{hash1: header1, hash2: header2, hash3: header3}
	rows := map[string]json.RawMessage{}
	for i, hash := range []string{hash1, hash2, hash3} {
		if payloads[i] == "" {
			rows[hash] = json.RawMessage("[ \n ]")
		} else {
			rows[hash] = json.RawMessage("[" + rangeLogRow(i+1, hash, payloads[i]) + "]")
		}
	}
	call := func(_ context.Context, method string, params []any) (json.RawMessage, error) {
		switch method {
		case MethodGetBlockByHash:
			return headers[params[0].(string)], nil
		case MethodGetLogs:
			return rows[params[0].(map[string]any)["blockHash"].(string)], nil
		default:
			return nil, fmt.Errorf("unexpected dependency %s", method)
		}
	}
	req := rpc.Request{Method: MethodGetLogs, Params: []any{map[string]any{"fromBlock": "0x1", "toBlock": "0x3"}}}
	return readLogsOnReference(t.Context(), req, &rpc.ReferenceEvidence{Height: 3, Hash: hash3}, call)
}

func TestFrozenLogsRangePreservesUnknownTokenVersions(t *testing.T) {
	tokens := []string{`{ "n":1.0, "s":"\u0061", "a":[ true, { "x":2 } ] }`, `{"n":1.0,"s":"\u0061","a":[true,{"x":2}]}`}
	var samples []adjudication.ExtensionSample
	var official json.RawMessage
	for i, token := range tokens {
		raw, err := frozenLogRange(t, [3]string{token, "", token})
		if err != nil {
			t.Fatal(err)
		}
		view, err := jsonsafe.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		var heights []string
		if err := view.Elements(func(_ int, row jsonsafe.Value) error {
			return row.Members(func(key string, value jsonsafe.Value) error {
				switch key {
				case "vendor":
					if !bytes.Equal(value.Raw(), []byte(token)) {
						t.Fatalf("range changed unknown token: %s", value.Raw())
					}
				case "blockNumber":
					heights = append(heights, string(value.Raw()))
				}
				return nil
			})
		}); err != nil {
			t.Fatal(err)
		}
		if strings.Join(heights, ",") != `"0x1","0x3"` {
			t.Fatalf("range changed row order or empty-block semantics: %v", heights)
		}
		canonical, err := normalizeLogs(raw)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			official = json.RawMessage(canonical)
		} else if !bytes.Equal(official, []byte(canonical)) {
			t.Fatal("unknown token spelling changed the official candidate")
		}
		sample, err := fieldprojection.Extract(MethodGetLogs, rpc.SourceRef{ID: fmt.Sprintf("source-%d", i)}, view)
		if err != nil {
			t.Fatal(err)
		}
		samples = append(samples, sample)
	}
	extensions, err := adjudication.CollectExtensions(samples)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/0/vendor", "/1/vendor"} {
		for i, token := range tokens {
			found := false
			for _, field := range extensions.Fields {
				if field.Path == path && bytes.Equal(field.Value, []byte(token)) {
					found = true
					if len(field.Sources) != 1 || field.Sources[0].ID != fmt.Sprintf("source-%d", i) {
						t.Fatalf("range merged distinct source versions: %+v", field)
					}
				}
			}
			if !found {
				t.Fatalf("lost %s token %s", path, token)
			}
		}
	}
	allEmpty, err := frozenLogRange(t, [3]string{})
	if err != nil || string(allEmpty) != "[]" {
		t.Fatalf("empty range = %s, %v", allEmpty, err)
	}
}

func TestFrozenLogsRangeChecksCombinedByteLimit(t *testing.T) {
	_, hash1 := bindingHeader(t, 1, "0x0")
	_, hash2 := bindingHeader(t, 2, hash1)
	t.Run("exact", func(t *testing.T) {
		padding := int(jsonsafe.MaxBodyBytes) - len(rangeLogRow(1, hash1, `""`)) - 2
		vendor := `"` + strings.Repeat("x", padding) + `"`
		raw, err := frozenLogRange(t, [3]string{vendor, "", ""})
		if err != nil || int64(len(raw)) != jsonsafe.MaxBodyBytes {
			t.Fatalf("exact range limit: length=%d err=%v", len(raw), err)
		}
	})
	t.Run("combined-one-byte-over", func(t *testing.T) {
		base := len(rangeLogRow(1, hash1, `""`)) + len(rangeLogRow(2, hash2, `""`)) + 3
		padding := int(jsonsafe.MaxBodyBytes) - base + 1
		first := `"` + strings.Repeat("x", padding/2) + `"`
		second := `"` + strings.Repeat("y", padding-padding/2) + `"`
		raw, err := frozenLogRange(t, [3]string{first, second, ""})
		if !errors.Is(err, rpc.ErrMalformedResponse) || raw != nil {
			t.Fatalf("oversized combined range = %d bytes, %v", len(raw), err)
		}
	})
}

func TestFrozenLogsRangeChecksCombinedValueLimit(t *testing.T) {
	// Opaque unknown content still counts toward the combined JSON budget.
	vendor := "[" + strings.Repeat("null,", jsonsafe.MaxValues/2-1) + "null]"
	raw, err := frozenLogRange(t, [3]string{vendor, vendor, ""})
	if !errors.Is(err, rpc.ErrMalformedResponse) || raw != nil {
		t.Fatalf("combined value limit accepted: %d bytes, %v", len(raw), err)
	}
}
