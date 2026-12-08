package block_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

type serverConfig struct {
	Fixture fixture
	Members int
}
type serverStats struct {
	Calls           map[string]int
	MaxActive       int
	BarrierTimeouts int
	Active          int
	BarrierReleases int
}
type provider struct {
	Endpoints []string
	client    *http.Client
	tb        testing.TB
}

func startProvider(tb testing.TB, f fixture, n int) *provider {
	tb.Helper()
	path := filepath.Join(tb.TempDir(), "fixture.json")
	if err := os.WriteFile(path, encoded(tb, serverConfig{f, n}), 0600); err != nil {
		tb.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		tb.Fatal(err)
	}
	cmd := exec.CommandContext(context.WithoutCancel(tb.Context()), binary, "-test.run=^TestPipelineBenchProvider$", "-test.count=1", "-test.timeout=0")
	cmd.Env = append(os.Environ(), "ETHGUARD_RESPONSE_PROVIDER="+path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		tb.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		tb.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		_ = stdin.Close()
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				tb.Errorf("provider: %v: %s", err, stderr.String())
			}
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			if err := <-done; err != nil {
				tb.Logf("terminated provider: %v", err)
			}
			tb.Error("provider cleanup timeout")
		}
	})
	var ready struct{ Endpoints []string }
	if err := json.NewDecoder(bufio.NewReader(stdout)).Decode(&ready); err != nil {
		tb.Fatalf("provider ready: %v %s", err, stderr.String())
	}
	if len(ready.Endpoints) != n {
		tb.Fatal("provider endpoint count")
	}
	p := &provider{Endpoints: ready.Endpoints, client: &http.Client{Timeout: 15 * time.Second}, tb: tb}
	tb.Cleanup(p.client.CloseIdleConnections)
	return p
}

func (p *provider) control(path string, out any) {
	p.tb.Helper()
	req, err := http.NewRequestWithContext(p.tb.Context(), http.MethodGet, p.Endpoints[0]+path, nil)
	if err != nil {
		p.tb.Fatal(err)
	}
	res, err := p.client.Do(req)
	if err != nil {
		p.tb.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		p.tb.Fatalf("provider control: %s", res.Status)
	}
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			p.tb.Fatal(err)
		}
	} else {
		_, _ = io.Copy(io.Discard, res.Body)
	}
}

func (p *provider) waitIdle() {
	p.tb.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var stats serverStats
		p.control("/__stats", &stats)
		if stats.Active == 0 {
			return
		}
		if time.Now().After(deadline) {
			p.tb.Fatalf("provider work did not retire: %+v", stats)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestPipelineBenchProvider(t *testing.T) {
	path := os.Getenv("ETHGUARD_RESPONSE_PROVIDER")
	if path == "" {
		t.Skip("provider child only")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg serverConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Members < 1 || len(cfg.Fixture.Blocks) != cfg.Members {
		t.Fatal("invalid provider config")
	}
	var mu sync.Mutex
	stats := serverStats{Calls: map[string]int{}}
	active := 0
	armed := false
	arrivals := make([]int, cfg.Members)
	releases := make([]chan struct{}, cfg.Members)
	endpoints := make([]string, cfg.Members)
	for member := range cfg.Members {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/__stats" {
				mu.Lock()
				defer mu.Unlock()
				stats.Active = active
				_ = json.NewEncoder(w).Encode(stats)
				return
			}
			if r.URL.Path == "/__arm" {
				mu.Lock()
				armed = true
				stats.MaxActive = active
				stats.BarrierTimeouts = 0
				stats.BarrierReleases = 0
				for i := range arrivals {
					arrivals[i] = 0
					releases[i] = make(chan struct{})
				}
				mu.Unlock()
				_, _ = w.Write([]byte("ok"))
				return
			}
			var req struct {
				ID     json.RawMessage
				Method string
				Params []json.RawMessage
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			business := false
			var full bool
			if len(req.Params) > 1 {
				_ = json.Unmarshal(req.Params[1], &full)
			}
			if (req.Method == "eth_getBlockByHash" || req.Method == "eth_getBlockByNumber") && full {
				business = true
			}
			mu.Lock()
			stats.Calls[strconv.Itoa(member)+":"+req.Method]++
			var barrier chan struct{}
			if business {
				stats.Calls[strconv.Itoa(member)+":business"]++
				active++
				if active > stats.MaxActive {
					stats.MaxActive = active
				}
				if armed && arrivals[member] < 2 {
					arrivals[member]++
					barrier = releases[member]
					if arrivals[member] == 2 {
						close(barrier)
						stats.BarrierReleases++
					}
				}
			}
			mu.Unlock()
			if business {
				defer func() { mu.Lock(); active--; mu.Unlock() }()
			}
			if barrier != nil {
				select {
				case <-barrier:
				case <-r.Context().Done():
					return
				case <-time.After(10 * time.Second):
					mu.Lock()
					stats.BarrierTimeouts++
					mu.Unlock()
					http.Error(w, "overlap barrier timeout", 500)
					return
				}
			}
			var raw json.RawMessage
			switch req.Method {
			case "eth_chainId":
				raw = json.RawMessage(`"0x1"`)
			case "eth_blockNumber":
				raw = json.RawMessage(`"0x8"`)
			case "eth_getBlockByHash", "eth_getBlockByNumber":
				if full {
					raw = cfg.Fixture.Blocks[member]
				} else {
					raw = cfg.Fixture.Header
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,`, req.ID)
			if raw == nil {
				_, _ = w.Write([]byte(`"error":{"code":-32601,"message":"unconfigured responsebench route"}}`))
				return
			}
			_, _ = w.Write([]byte(`"result":`))
			_, _ = w.Write(raw)
			_, _ = w.Write([]byte(`}`))
		}))
		defer server.Close()
		endpoints[member] = server.URL
	}
	if err := json.NewEncoder(os.Stdout).Encode(struct{ Endpoints []string }{endpoints}); err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}
