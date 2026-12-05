package wiremask

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
)

// The decoded-tree path is an independent compatibility oracle. Production
// traverses borrowed spans and never constructs this representation.
func decodedPruningKey(t testing.TB, raw []byte, mask *MaskNode) string {
	t.Helper()
	var data any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&data); err != nil {
		t.Fatal(err)
	}
	pruned := Prune(data, mask)
	codec.CanonicalizeHex(&pruned)
	encoded, err := json.Marshal(pruned)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestPruneEncodingMatchesDecodedTree(t *testing.T) {
	leaf := &MaskNode{Wildcard: true}
	masks := []*MaskNode{
		nil, {}, leaf,
		{Properties: map[string]*MaskNode{}},
		{Properties: map[string]*MaskNode{"a": leaf, "b": nil, "items": {Items: &MaskNode{Properties: map[string]*MaskNode{"value": leaf}}}}},
		{Items: &MaskNode{Properties: map[string]*MaskNode{"value": leaf}}},
		{Items: leaf},
	}
	methods, err := MethodMasks()
	if err != nil {
		t.Fatal(err)
	}
	for _, mask := range methods {
		masks = append(masks, mask)
	}
	for _, raw := range []string{
		`null`, `[]`, `{}`, `true`, `-0`, `1E+400`, `9007199254740993`,
		`""`, `"0X00ABCD"`, `"0XNOT-HEX"`, `"0X\u00c9\u0130ABC"`,
		`"\ud800\u0000\n\t/<>&\u2028\u2029"`,
		"\"invalid utf8 \xff\"",
		`{"z":"0XFF","\u0061":"0XAB","b":"drop","items":[null,{"value":"0X00AB","vendor":{"x":2}},false,[],{},3]}`,
		`[{"value":"0XFF"},null,"0XAA",[null,"0XBB"],false,1E+400]`,
		`{"input":"0XAB","to":null,"accessList":[{"address":"0XAA","storageKeys":[null,"0XBB"]}],"vendor":{"deep":[1,2,3]}}`,
		`{"gasUsedRatio":[0.1234567890123456789,null],"reward":[["0X00AB",null],[],null]}`,
		`{"<>&\u2028":"0XAB","\ud800":"\ud800","space /":"literal"}`,
	} {
		value, err := jsonsafe.Parse([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		for _, mask := range masks {
			got, err := encodePruned(value, mask)
			want := decodedPruningKey(t, []byte(raw), mask)
			if err != nil || got != want {
				t.Fatalf("raw %s mask %+v: got %s / %v, want %s", raw, mask, got, err, want)
			}
		}
	}
}

func TestPruneMethodValidatesDiscardedSubtrees(t *testing.T) {
	for _, raw := range []string{
		`{"vendor":{"a":1,"a":2}}`,
		`{"vendor":[null,]}`,
		`{"vendor":` + strings.Repeat(`[`, jsonsafe.MaxNestingDepth) + `0` + strings.Repeat(`]`, jsonsafe.MaxNestingDepth) + `}`,
	} {
		if key, err := PruneMethod("eth_getTransactionByHash", []byte(raw)); err == nil {
			t.Fatalf("invalid discarded subtree accepted: %s", key)
		}
	}
}

func FuzzPruneEncodingMatchesDecodedTree(f *testing.F) {
	for _, raw := range []string{
		`null`, `"0XabCD"`, `{"to":null,"vendor":["0XBB"]}`,
		`{"accessList":[{"address":"0XAB","storageKeys":[null,"0XFF"]}]}`,
		`[{"number":"0X1","calls":[{"status":"0X1","returnData":"0XAB"}]}]`,
	} {
		f.Add([]byte(raw), uint8(0))
	}
	f.Fuzz(func(t *testing.T, raw []byte, selector uint8) {
		value, err := jsonsafe.Parse(raw)
		if err != nil {
			return
		}
		masks, err := MethodMasks()
		if err != nil {
			t.Fatal(err)
		}
		methods := [...]string{"eth_getTransactionByHash", "eth_getLogs", "eth_feeHistory", "eth_simulateV1", "eth_blockNumber"}
		mask := masks[methods[int(selector)%len(methods)]]
		got, err := encodePruned(value, mask)
		want := decodedPruningKey(t, raw, mask)
		if err != nil || got != want {
			t.Fatalf("got %s / %v, want %s", got, err, want)
		}
	})
}

func BenchmarkPruneMethodDiscardedPayload(b *testing.B) {
	for _, size := range []int{16, 1 << 20} {
		name := "small"
		if size > 16 {
			name = "1MiB"
		}
		b.Run(name, func(b *testing.B) {
			raw := []byte(`{"to":null,"vendor":"` + strings.Repeat("x", size) + `"}`)
			if _, err := PruneMethod("eth_getTransactionByHash", raw); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if key, err := PruneMethod("eth_getTransactionByHash", raw); err != nil || key != `{"to":null}` {
					b.Fatalf("key=%s err=%v", key, err)
				}
			}
		})
	}
}
