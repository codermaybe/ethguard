package ethguard_test

import (
	"testing"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/config"
)

func TestDefaultClientInfersWSSSelection(t *testing.T) {
	cfg := config.Config{Upstreams: []config.Upstream{{ID: "ws", Endpoint: "wss://provider.example"}}}
	client, err := ethguard.Open(ethguard.Config{ChainID: cfg.ChainID, Upstreams: cfg.Upstreams})
	if err != nil {
		t.Fatalf("New must infer WSS transport: %v", err)
	}
	t.Cleanup(client.Close)
}
