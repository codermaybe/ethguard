package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateRejectsDuplicateUpstreamDisplayNames(t *testing.T) {
	cfg := Config{Upstreams: []Upstream{
		{ID: "same", Endpoint: "https://a.example"},
		{ID: "same", Endpoint: "https://b.example"},
	}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate id") {
		t.Fatalf("expected duplicate display name error, got %v", err)
	}
}

// TestValidateDomainMatchesEthguardOpen pins the contract both construction
// paths share: a Config that passes Validate must be usable by ethguard.Open
// without a second failure mode, so every domain decision lives here.
func TestValidateDomainMatchesEthguardOpen(t *testing.T) {
	upstreams := []Upstream{
		{ID: "a", Endpoint: "https://a.example"},
		{ID: "b", Endpoint: "https://b.example"},
	}
	cases := []struct {
		name string
		cfg  Config
		want string // substring of the expected error; empty means valid
	}{
		{"missing upstreams", Config{}, "at least one upstream"},
		{"omitted id", Config{Upstreams: []Upstream{{Endpoint: "https://a.example"}}}, ""},
		{"whitespace id", Config{Upstreams: []Upstream{{ID: "  ", Endpoint: "https://a.example"}}}, "id is required"},
		{"missing endpoint", Config{Upstreams: []Upstream{{ID: "a"}}}, "endpoint is required"},
		{"whitespace endpoint", Config{Upstreams: []Upstream{{ID: "a", Endpoint: "  "}}}, "endpoint is required"},
		{"duplicate endpoint", Config{Upstreams: []Upstream{
			{ID: "a", Endpoint: "https://a.example"},
			{ID: "b", Endpoint: "https://a.example"},
		}}, "same member as upstreams[0]"},
		{"valid minimal", Config{Upstreams: upstreams}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("expected valid, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

// TestParseYAMLValidates pins that the YAML path cannot bypass the
// domain checks the programmatic path enforces (decision 0004).
func TestParseYAMLValidates(t *testing.T) {
	if _, err := ParseYAML([]byte("upstreams: []")); err == nil {
		t.Fatal("expected empty-upstream YAML to fail validation")
	}
	cfg, err := ParseYAML([]byte(
		"chain_id: 1\n" +
			"upstreams:\n  - id: a\n    endpoint: https://a.example\n"))
	if err != nil || cfg.ChainID != 1 || len(cfg.Upstreams) != 1 {
		t.Fatalf("expected minimal YAML to load, got %+v err=%v", cfg, err)
	}
}

// TestParseYAMLRejectsUnknownFields pins strict decoding: a misspelled
// security knob must fail fast instead of silently loading defaults.
func TestParseYAMLRejectsUnknownFields(t *testing.T) {
	input := "chain_id: 1\ncorroboratin: majority\nupstreams:\n  - id: a\n    endpoint: https://a.example\n"
	if _, err := ParseYAML([]byte(input)); err == nil || !strings.Contains(err.Error(), "parse yaml") {
		t.Fatalf("expected unknown-field YAML to fail parsing, got %v", err)
	}
}

func TestRetiredRuntimePolicyFieldsAreRejected(t *testing.T) {
	for _, field := range []string{"collect_timeout: 30s", "anchoring: {preset: finalized}", "tip_tracking: {interval: 10s}", "logger: anything", "recorder: anything"} {
		if _, err := ParseYAML([]byte("upstreams:\n  - endpoint: https://a.example\n" + field + "\n")); err == nil {
			t.Fatalf("accepted retired/runtime field %q", field)
		}
	}
}

func TestParseYAMLMergedIDPresence(t *testing.T) {
	const first = `upstreams:
  - <<: &defaults {id: null}
    id: explicit
    endpoint: https://first.example
`
	cfg, err := ParseYAML([]byte(first))
	if err != nil || len(cfg.Upstreams) != 1 || cfg.Upstreams[0].ID != "explicit" {
		t.Fatalf("explicit override of merged id: %+v, %v", cfg, err)
	}
	cfg, err = ParseYAML([]byte(first + `  - <<: *defaults
    endpoint: https://second.example
`))
	if err == nil || !strings.Contains(err.Error(), "upstreams[1]: explicit id") || cfg.Upstreams != nil {
		t.Fatalf("inherited null id must reject the entire config: %+v, %v", cfg, err)
	}
}

func TestYAMLRejectsTrailingDocuments(t *testing.T) {
	const document = "max_memory_bytes: 1024\nchain_id: 7\nupstreams:\n  - endpoint: https://node.example\n"
	for _, entry := range []string{"ParseYAML", "LoadFile"} {
		for _, tc := range []struct {
			name, suffix string
			valid        bool
		}{
			{"single", "", true},
			{"trailing-comment", "\n# no second configuration\n", true},
			{"document-end", "...\n# no second configuration\n", true},
			{"second-config", "---\nmax_memory_bytes: 4096\nupstreams:\n  - endpoint: https://other.example\n", false},
			{"unknown-second-field", "---\nunknown_security_knob: true\n", false},
			{"empty-second", "---\n", false},
			{"null-second", "---\nnull\n", false},
			{"malformed-second", "---\n[\n", false},
		} {
			t.Run(entry+"/"+tc.name, func(t *testing.T) {
				data := []byte(document + tc.suffix)
				var cfg Config
				var err error
				if entry == "LoadFile" {
					path := filepath.Join(t.TempDir(), "config.yaml")
					if err := os.WriteFile(path, data, 0o600); err != nil {
						t.Fatal(err)
					}
					cfg, err = LoadFile(path)
				} else {
					cfg, err = ParseYAML(data)
				}
				if tc.valid {
					if err != nil || cfg.MaxMemoryBytes != 1024 || cfg.ChainID != 7 || len(cfg.Upstreams) != 1 || cfg.Upstreams[0].Endpoint != "https://node.example" {
						t.Fatalf("single configuration changed: cfg=%+v err=%v", cfg, err)
					}
					return
				}
				if err == nil || !strings.HasPrefix(err.Error(), "config: parse yaml:") || cfg.MaxMemoryBytes != 0 || cfg.ChainID != 0 || cfg.Upstreams != nil {
					t.Fatalf("trailing document was not rejected atomically: cfg=%+v err=%v", cfg, err)
				}
			})
		}
	}
}
