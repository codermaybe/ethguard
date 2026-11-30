package ethguard_test

import (
	"context"
	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/rpctest"
	"testing"
)

func TestStatusDoesNotStartTipSampling(t *testing.T) {
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)
	client, err := ethguard.Dial(node.URL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	for range 10 {
		status := client.Status()
		if len(status.Sources) != 1 || status.Sources[0].Activity != "idle" {
			t.Fatalf("status: %+v", status)
		}
	}
	if _, _, err := client.ChainID(context.Background()); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		_ = client.Status()
	}
	for _, request := range node.Calls() {
		if request.Method == "eth_blockNumber" {
			t.Fatal("Status started a tip probe")
		}
	}
}
