package config

import (
	"math"
	"strings"
	"testing"
)

func TestMemoryYAMLStrictIntegerAndMerge(t *testing.T) {
	suffix := "\nupstreams:\n  - endpoint: http://localhost:8545\n"
	for _, tc := range []struct {
		text string
		want uint64
	}{
		{"", 0}, {"max_memory_bytes: 0", 0}, {"max_memory_bytes: 18446744073709551615", math.MaxUint64},
		{"max_memory_bytes: 0x100", 256}, {"max_memory_bytes: 1_024", 1024},
		{"<<: &base {max_memory_bytes: 1024}", 1024},
		{"<<: [{max_memory_bytes: 1024}, {max_memory_bytes: 2048}]", 1024},
		{"<<: {max_memory_bytes: 1.5}\nmax_memory_bytes: 10", 10},
		{"max_memory_bytes: &limit 1024\n<<: {max_memory_bytes: *limit}", 1024},
	} {
		cfg, err := ParseYAML([]byte(tc.text + suffix))
		if err != nil || cfg.MaxMemoryBytes != tc.want {
			t.Fatalf("%q: %d %v", tc.text, cfg.MaxMemoryBytes, err)
		}
		normalized, err := Normalize(cfg)
		if err != nil || normalized.MaxMemoryBytes != tc.want {
			t.Fatalf("Normalize lost limit: %+v %v", normalized, err)
		}
	}
	for _, value := range []string{"-1", "-0", "1.0", "1.5", "1e3", "18446744073709551616", "null", "~", "\"1024\"", "true", "[1]", "{value: 1}"} {
		for _, input := range []string{"max_memory_bytes: " + value, "<<: {max_memory_bytes: " + value + "}", "<<: [{max_memory_bytes: " + value + "}, {max_memory_bytes: 3}]"} {
			_, err := ParseYAML([]byte(input + suffix))
			if err == nil || err.Error() != memoryYAMLError().Error() {
				t.Fatalf("accepted/unbounded error for %q: %v", input, err)
			}
		}
	}
}

func TestMemoryYAMLPreservesOldParserErrorAndChainID(t *testing.T) {
	_, err := ParseYAML([]byte("upstreams: ["))
	if err == nil || !strings.HasPrefix(err.Error(), "config: parse yaml:") {
		t.Fatalf("parser error changed: %v", err)
	}
	cfg, err := ParseYAML([]byte("chain_id: 1.5\nupstreams:\n - endpoint: http://localhost:8545\n"))
	if err != nil || cfg.ChainID != 1 {
		t.Fatalf("legacy ChainID changed: %+v %v", cfg, err)
	}
}
