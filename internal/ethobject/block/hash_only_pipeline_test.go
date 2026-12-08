package block

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/rpc"
)

func hashOnlyFixture(tb testing.TB, count int) (json.RawMessage, rpc.Request) {
	tb.Helper()
	raw, req := completeBenchmarkBlock(tb, count)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		tb.Fatal(err)
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(fields["transactions"], &rows); err != nil {
		tb.Fatal(err)
	}
	hashes := make([]json.RawMessage, len(rows))
	for i, row := range rows {
		hashes[i] = row["hash"]
	}
	fields["transactions"] = marshalBlockBenchmarkValue(tb, hashes)
	req.Params[1] = false
	return marshalBlockBenchmarkValue(tb, fields), req
}

func TestHashOnlyBorrowedEncodingMatchesTypedModelAndOwnsOutput(t *testing.T) {
	base, req := hashOnlyFixture(t, 3)
	for _, raw := range []json.RawMessage{
		base,
		json.RawMessage(strings.ReplaceAll(string(base), `"0x`, `"\u0030x`)),
		json.RawMessage(string(base[:len(base)-1]) + `,"Transactions":[null],"vendor":"<>&"}`),
	} {
		view, err := jsonsafe.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		model, err := prepareBlockChecked(view)
		if err != nil {
			t.Fatal(err)
		}
		want, err := codec.MarshalNoEscape(model)
		if err != nil {
			t.Fatal(err)
		}
		got, err := EncodeForRequestChecked(req, view, true)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("borrowed=%s typed=%s error=%v", got, want, err)
		}
		for i := range raw {
			raw[i] = 'x'
		}
		if !bytes.Equal(got, want) {
			t.Fatal("canonical block retained source bytes")
		}
	}
}

func BenchmarkHashOnlyBlockEncode(b *testing.B) {
	for _, count := range []int{1, 100} {
		b.Run(fmt.Sprintf("transactions-%d", count), func(b *testing.B) {
			raw, req := hashOnlyFixture(b, count)
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))
			b.ResetTimer()
			for range b.N {
				if _, err := EncodeForRequest(req, raw, true); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
