package ethguard_test

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/codermaybe/ethguard"
)

func TestPublicMemoryConfigurationAndStatus(t *testing.T) {
	for _, limit := range []uint64{0, math.MaxUint64} {
		cfg := ethguard.Config{Endpoints: []string{"http://127.0.0.1:1"}, MaxMemoryBytes: limit}
		c, err := ethguard.Open(cfg)
		if err != nil {
			t.Fatal(err)
		}
		var memory ethguard.MemoryStatus = c.Status().Memory
		if memory.Enforcing != (limit != 0) || memory.BaselineBytes == 0 || !memory.Nominal || !memory.Incomplete {
			t.Fatalf("public memory: %+v", memory)
		}
		c.Close()
		if !c.Status().Memory.Closed {
			t.Fatal("closed status lost")
		}
	}
	_, err := ethguard.Open(ethguard.Config{Endpoints: []string{"http://127.0.0.1:1"}, MaxMemoryBytes: 1})
	if !errors.Is(err, ethguard.ErrInvalidRequest) {
		t.Fatalf("configuration refusal: %v", err)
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
