package ethguard_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpctest"
	"github.com/ethereum/go-ethereum/common"
)

// Compare native and adapter delivery with optional per-call capture and source
// evidence. Nodes run in-process; timings describe relative delivery overhead,
// not provider latency. Every requested evidence graph is invocation-scoped.

// balanceDeliveryFleet builds a three-member fleet whose anchor
// establishment and balance read answer deterministically.
func balanceDeliveryFleet(b *testing.B) (*ethguard.Client, []*rpctest.Node) {
	b.Helper()
	client, nodes := benchFleet(b, 3)
	for _, node := range nodes {
		node.Handle(methods.MethodGetBlockByNumber, func(c rpctest.Call) (any, error) {
			var ref string
			if len(c.Params) > 0 {
				_ = json.Unmarshal(c.Params[0], &ref)
			}
			var full bool
			if len(c.Params) > 1 {
				_ = json.Unmarshal(c.Params[1], &full)
			}
			if full || ref != "latest" {
				return nil, rpctest.RPCError(-32602, "unexpected anchor probe "+ref)
			}
			return wireHeader(referenceHeader(16)), nil
		})
		node.Return(methods.MethodGetBalance, "0x64")
	}
	return client, nodes
}

// balanceDeliveryConfig is one caller-chosen delivery configuration.
type balanceDeliveryConfig struct {
	name     string
	evidence bool
	capture  bool
}

func benchmarkBalanceAtDelivery(b *testing.B, adapter bool, cfg balanceDeliveryConfig) {
	client, nodes := balanceDeliveryFleet(b)
	account := ethapi.Address("0x0000000000000000000000000000000000000dad")
	bridge := ethadapter.New(client)
	run := func(ctx context.Context) error {
		if adapter {
			_, err := bridge.BalanceAt(ctx, common.HexToAddress(string(account)), nil)
			return err
		}
		_, _, err := client.BalanceAt(ctx, account, nil)
		return err
	}

	requestsBefore := 0
	for _, node := range nodes {
		requestsBefore += len(node.Calls())
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx := context.Background()
		if cfg.evidence {
			derived, err := ethguard.WithSourceEvidence(ctx, 1<<20)
			if err != nil {
				b.Fatal(err)
			}
			ctx = derived
		}
		if cfg.capture {
			ctx, _ = ethguard.WithResult(ctx)
		}
		if err := run(ctx); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	requestsAfter := 0
	for _, node := range nodes {
		requestsAfter += len(node.Calls())
	}
	b.ReportMetric(float64(requestsAfter-requestsBefore)/float64(b.N), "upstream-requests/op")
}

// BenchmarkBalanceAtDeliveryConfigurations runs the anchored balance read
// through both facades and every caller-chosen delivery configuration.
func BenchmarkBalanceAtDeliveryConfigurations(b *testing.B) {
	for _, surface := range []struct {
		name    string
		adapter bool
	}{
		{"native", false},
		{"adapter", true},
	} {
		for _, cfg := range []balanceDeliveryConfig{
			{name: "no-capture-no-evidence"},
			{name: "result-capture", capture: true},
			{name: "source-evidence-no-capture", evidence: true},
			{name: "source-evidence-with-capture", evidence: true, capture: true},
		} {
			b.Run(surface.name+"/"+cfg.name, func(b *testing.B) {
				benchmarkBalanceAtDelivery(b, surface.adapter, cfg)
			})
		}
	}
}
