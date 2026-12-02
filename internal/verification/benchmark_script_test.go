package verification

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestProtocolBenchmarkInputGate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the benchmark runner uses bash and sha256sum on Linux")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("benchmark runner requires bash")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("benchmark input gate requires git")
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("benchmark runner requires sha256sum")
	}
	script, err := os.ReadFile("scripts/bench_protocol.sh")
	if err != nil {
		t.Fatal(err)
	}
	const official = "internal/protocol/spec/vectors/official-python.json"
	for _, tc := range []struct {
		name, path string
		staged     bool
		allow      bool
		goFlags    string
		configured bool
	}{
		{name: "clean", allow: true},
		{name: "unstaged official vector", path: official},
		{name: "staged official vector", path: official, staged: true},
		{name: "source provenance", path: "internal/protocol/spec/SOURCE.json"},
		{name: "local reference vector", path: "internal/protocol/testdata/reference-vectors.json"},
		{name: "reference builder", path: "internal/protocol/testdata/generate_reference_vectors.py"},
		{name: "module definition", path: "go.mod"},
		{name: "staged module checksums", path: "go.sum", staged: true},
		{name: "untracked package source", path: "internal/protocol/extra_test.go"},
		{name: "untracked primitive source", path: "internal/protocol/rlp/extra.go"},
		{name: "runner modified", path: "scripts/bench_protocol.sh"},
		{name: "environment Go flags", goFlags: "-modfile=/tmp/alternate.mod"},
		{name: "configured Go flags", goFlags: "-overlay=/tmp/alternate.json", configured: true},
		{name: "unrelated RPC bridge", path: "internal/protocol/fromrpc/extra.go", allow: true},
		{name: "unrelated unstaged change", path: "unrelated.go", allow: true},
		{name: "unrelated staged change", path: "unrelated.go", staged: true, allow: true},
		{name: "unrelated untracked file", path: "docs/notes.md", allow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			work, bin := filepath.Join(root, "work"), filepath.Join(root, "bin")
			write := func(path string, data []byte, mode os.FileMode) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, mode); err != nil {
					t.Fatal(err)
				}
			}
			for _, path := range []string{
				"go.mod", "go.sum", "unrelated.go", official,
				"internal/protocol/spec/SOURCE.json",
				"internal/protocol/primitives_bench_test.go",
				"internal/protocol/testdata/reference-vectors.json",
				"internal/protocol/testdata/generate_reference_vectors.py",
			} {
				write(filepath.Join(work, path), []byte("fixed input\n"), 0644)
			}
			write(filepath.Join(work, "scripts/bench_protocol.sh"), script, 0644)
			// Real local Git exercises both index and working-tree state. No
			// inherited Git config, hooks, credentials or network are needed.
			env := []string{
				"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
				"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
				"GIT_AUTHOR_NAME=fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid",
				"GIT_COMMITTER_NAME=fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid",
				"BENCH_GO_CALLS=" + filepath.Join(root, "go-calls"),
			}
			if tc.configured {
				env = append(env, "GOFLAGS=", "BENCH_CONFIG_GOFLAGS="+tc.goFlags)
			} else {
				env = append(env, "GOFLAGS="+tc.goFlags)
			}
			runGit := func(args ...string) string {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), git, args...)
				cmd.Dir, cmd.Env = work, env
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v: %s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			runGit("init", "--quiet")
			runGit("add", ".")
			runGit("commit", "--quiet", "-m", "fixed benchmark inputs")
			commit := runGit("rev-parse", "HEAD")
			if tc.path != "" {
				data := []byte("changed input\n")
				if tc.path == "scripts/bench_protocol.sh" {
					data = append(append([]byte(nil), script...), []byte("\n# changed runner\n")...)
				}
				write(filepath.Join(work, tc.path), data, 0644)
				if tc.staged {
					runGit("add", "--", tc.path)
				}
			}
			write(filepath.Join(bin, "go"), []byte("#!"+bash+"\n"+protocolBenchmarkGoStub), 0755)
			outputPath := filepath.Join(root, "benchmark.txt")
			write(outputPath, []byte("existing evidence\n"), 0644)
			cmd := exec.CommandContext(t.Context(), bash, "scripts/bench_protocol.sh", outputPath)
			cmd.Dir, cmd.Env = work, env
			out, runErr := cmd.CombinedOutput()
			result, err := os.ReadFile(outputPath)
			if err != nil {
				t.Fatal(err)
			}
			calls, callsErr := os.ReadFile(filepath.Join(root, "go-calls"))
			if !tc.allow {
				wantRejection := "benchmark inputs must match HEAD"
				if tc.goFlags != "" {
					wantRejection = "benchmark inputs require empty effective GOFLAGS"
				}
				if runErr == nil || !strings.Contains(string(out), wantRejection) || !strings.Contains(string(out), tc.path) {
					t.Fatalf("missing actionable rejection: %v: %s", runErr, out)
				}
				if string(result) != "existing evidence\n" {
					t.Fatalf("rejection overwrote output: %q", result)
				}
				if tc.goFlags != "" {
					if callsErr != nil || string(calls) != "env GOFLAGS\n" {
						t.Fatalf("flag rejection invoked Go beyond reading its configuration: calls %q, error %v", calls, callsErr)
					}
				} else if !os.IsNotExist(callsErr) {
					t.Fatalf("dirty input rejection ran Go: calls %q, error %v", calls, callsErr)
				}
				return
			}
			if runErr != nil || callsErr != nil || !strings.Contains(string(result), "commit: "+commit) || !strings.Contains(string(result), "PASS") {
				t.Fatalf("allowed checkout failed: %v: %s; result %s; Go calls %s (%v)", runErr, out, result, calls, callsErr)
			}
		})
	}
}

const protocolBenchmarkGoStub = `set -euo pipefail
printf '%s\n' "$*" >> "$BENCH_GO_CALLS"
case "$*" in
  'env GOFLAGS') printf '%s\n' "${GOFLAGS:-${BENCH_CONFIG_GOFLAGS:-}}" ;;
  version) printf 'go version fixture linux/amd64\n' ;;
  'test -mod=readonly ./internal/protocol -run ^$ -bench ^BenchmarkProtocolPrimitives$ -benchmem -benchtime=500ms -count=5 -cpu=1')
    [[ "$GOWORK" == off && "$GOMAXPROCS" == 1 ]]
    printf 'PASS\n'
    ;;
  *) printf 'unexpected Go invocation: %s\n' "$*" >&2; exit 97 ;;
esac
`
