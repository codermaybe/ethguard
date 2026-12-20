package read

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/verification/testkit/adjudicationfixture"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	nativhttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"

	rpctest "github.com/codermaybe/ethguard/rpctest"
)

// accessListBenchValue builds one createAccessList-shaped result over n
// items: an empty list, a typical three-item list, and a 64-item list.
func accessListBenchValue(n int) json.RawMessage {
	items := make([]string, n)
	for i := range items {
		items[i] = fmt.Sprintf(`{"address":"0x%040x","storageKeys":["0x%064x","0x%064x"]}`, i+1, i+1, i+2)
	}
	return json.RawMessage(fmt.Sprintf(
		`{"accessList":[%s],"gasUsed":"0x5208","error":"execution reverted"}`,
		strings.Join(items, ",")))
}

// baselineAccessListEncode is a benchmark-only struct encoder for the fixture
// shapes below. It does not define the production response acceptance rules.
func baselineAccessListEncode(value json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 || trimmed[0] != '{' || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("accessList: expected an object")
	}
	var raw struct {
		AccessList json.RawMessage `json:"accessList"`
		Error      json.RawMessage `json:"error"`
		GasUsed    json.RawMessage `json:"gasUsed"`
	}
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return nil, fmt.Errorf("accessList: malformed response")
	}
	if !codec.PresentNonNull(raw.AccessList) {
		return nil, fmt.Errorf("accessList: missing accessList")
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(raw.AccessList, &rows); err != nil || rows == nil {
		return nil, fmt.Errorf("accessList: expected an array")
	}
	items := make([]baselineAccessListEntry, len(rows))
	for i, row := range rows {
		item, err := baselineAccessListEncodeItem(row)
		if err != nil {
			return nil, fmt.Errorf("accessList[%d]: %w", i, err)
		}
		items[i] = item
	}
	out := baselineAccessListObject{AccessList: items}
	if codec.PresentNonNull(raw.Error) {
		var text string
		if err := json.Unmarshal(raw.Error, &text); err != nil {
			return nil, fmt.Errorf("accessList: error must be a string")
		}
		out.Error = &text
	}
	if codec.PresentNonNull(raw.GasUsed) {
		gas, err := codec.CanonicalQuantity(raw.GasUsed)
		if err != nil {
			return nil, fmt.Errorf("accessList: gasUsed: %w", err)
		}
		out.GasUsed = &gas
	}
	return codec.MarshalNoEscape(out)
}

func baselineAccessListEncodeItem(value json.RawMessage) (baselineAccessListEntry, error) {
	var raw struct {
		Address     json.RawMessage   `json:"address"`
		StorageKeys []json.RawMessage `json:"storageKeys"`
	}
	if err := json.Unmarshal(value, &raw); err != nil {
		return baselineAccessListEntry{}, fmt.Errorf("expected an object")
	}
	if !codec.PresentNonNull(raw.Address) {
		return baselineAccessListEntry{}, fmt.Errorf("missing address")
	}
	if raw.StorageKeys == nil {
		return baselineAccessListEntry{}, fmt.Errorf("missing storageKeys")
	}
	address, err := codec.ValidateWireFixedHex(raw.Address, 40, "address")
	if err != nil {
		return baselineAccessListEntry{}, fmt.Errorf("address: %w", err)
	}
	keys := make([]string, len(raw.StorageKeys))
	for i, key := range raw.StorageKeys {
		keys[i], err = codec.ValidateWireFixedHex(key, 64, "hash")
		if err != nil {
			return baselineAccessListEntry{}, fmt.Errorf("storageKeys[%d]: %w", i, err)
		}
	}
	return baselineAccessListEntry{Address: address, StorageKeys: keys}, nil
}

type baselineAccessListObject struct {
	AccessList []baselineAccessListEntry `json:"accessList"`
	Error      *string                   `json:"error,omitempty"`
	GasUsed    *string                   `json:"gasUsed,omitempty"`
}

type baselineAccessListEntry struct {
	Address     string   `json:"address"`
	StorageKeys []string `json:"storageKeys"`
}

// BenchmarkAccessListRoute compares the production plan and a separate
// struct encoder using the same request, fixture and fleet. Each iteration
// includes collection, adjudication and result delivery.
func BenchmarkAccessListRoute(b *testing.B) {
	plan, err := methods.PlanFor(methods.MethodCreateAccessList)
	if err != nil {
		b.Fatal(err)
	}
	// The baseline also normalizes the input separately from encoding it.
	baselinePlan := plan
	baselinePlan.Engine = adjudicationfixture.Strict(func(raw json.RawMessage) (json.RawMessage, error) {
		encoded, err := baselineAccessListEncode(raw)
		if err != nil {
			return nil, err
		}
		_, err = plan.Normalize(raw)
		return encoded, err
	})
	sizes := []struct {
		name  string
		items int
	}{
		{"empty", 0},
		{"typical", 3},
		{"items-64", 64},
	}
	for _, size := range sizes {
		body := accessListBenchValue(size.items)
		for _, sources := range []int{1, 3, 5} {
			b.Run(fmt.Sprintf("%s/sources-%d", size.name, sources), func(b *testing.B) {
				members := make([]pool.Member, sources)
				for i := range members {
					node := accessListBenchNode(b, body)
					members[i] = pool.Member{Name: fmt.Sprintf("access-%d", i), URL: node}
				}
				p, err := pool.NewWithMembers(0, members, pool.WithDialer(nativhttp.NewDialer()))
				if err != nil {
					b.Fatal(err)
				}
				b.Cleanup(p.Close)
				// The floor follows the fleet size: one member resolves as a
				// single-source Selected read, larger fleets corroborate.
				floor := 2
				wantStatus := rpc.Corroborated
				if sources == 1 {
					floor, wantStatus = 1, rpc.Selected
				}
				shared, err := adjudication.NewCorroboration(rpc.CorroborationMajority, floor)
				if err != nil {
					b.Fatal(err)
				}
				request := rpc.Request{Method: methods.MethodCreateAccessList, Params: []any{
					map[string]any{"from": "0x" + strings.Repeat("11", 20), "gas": "0x5208"},
					"0x1", // an explicit height pins the read: no moving reference is established
				}}
				for _, variant := range []struct {
					name string
					plan adjudication.ReadPlan
				}{
					{"baseline-encode", baselinePlan},
					{"production-encode", plan},
				} {
					b.Run(variant.name, func(b *testing.B) {
						agg := New(p, shared)
						warm, warmErr := agg.ExecutePlan(context.Background(), request, variant.plan, false, receiveLimitsForTests())
						if warmErr != nil || warm.Status != wantStatus || len(warm.Support) != sources {
							b.Fatalf("warm-up = %v, %v (sources %d)", warm.Status, warmErr, sources)
						}
						b.ReportAllocs()
						b.ResetTimer()
						for range b.N {
							decision, aggErr := agg.ExecutePlan(context.Background(), request, variant.plan, false, receiveLimitsForTests())
							if aggErr != nil || decision.Status != wantStatus || len(decision.Support) != sources {
								b.Fatalf("aggregate = %v, %v", decision.Status, aggErr)
							}
						}
					})
				}
			})
		}
	}
}

func accessListBenchNode(b *testing.B, body json.RawMessage) string {
	b.Helper()
	node := rpctest.NewNode(0)
	node.ReturnRaw(methods.MethodCreateAccessList, body)
	b.Cleanup(node.Close)
	return node.URL()
}
