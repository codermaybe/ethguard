package ethguard_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/codermaybe/ethguard"
)

func TestPublicMemoryConfigurationAndStatus(t *testing.T) {
	for _, limit := range []uint64{0, 64 << 20} {
		cfg := ethguard.Config{Endpoints: []string{"http://127.0.0.1:1"}, MaxMemoryBytes: limit}
		c, err := ethguard.Open(cfg)
		if err != nil {
			t.Fatal(err)
		}
		var memory ethguard.MemoryStatus = c.Status().Memory
		if memory.LimitBytes != limit {
			t.Fatalf("LimitBytes = %d, want %d (status=%+v)", memory.LimitBytes, limit, memory)
		}
		c.Close()
		if !c.Status().Closed {
			t.Fatal("closed status lost")
		}
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("max_memory_bytes: 0\nupstreams:\n - endpoint: http://127.0.0.1:1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := ethguard.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	c, err := ethguard.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}
