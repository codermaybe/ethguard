package verification

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func releaseBash(t *testing.T, tools ...string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the release workflow runs on Ubuntu")
	}
	testTool(t, "jq")
	for _, tool := range tools {
		testTool(t, tool)
	}
	return testTool(t, "bash")
}

func releaseFixture(t *testing.T, files ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"bin", "scripts"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, file), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// Run the production gate against local git/gh responses, without credentials.
func TestReleaseCandidateGate(t *testing.T) {
	bash := releaseBash(t)
	const sha = "cdb8f2b9b0b321136d1d6bf2245dce543b7c7693"
	const version = "v1.2.3-beta.4"
	ciRun := func(number, attempt int, runSHA, branch, event, status, conclusion string) string {
		return fmt.Sprintf(`{"run_number":%d,"run_attempt":%d,"head_sha":%q,"head_branch":%q,"event":%q,"status":%q,"conclusion":%q}`,
			number, attempt, runSHA, branch, event, status, conclusion)
	}
	ciRuns := func(runs ...string) string {
		return fmt.Sprintf(`{"workflow_runs":[%s]}`, strings.Join(runs, ","))
	}
	success := ciRun(10, 1, sha, "master", "push", "completed", "success")
	olderFailure := ciRun(9, 1, sha, "master", "push", "completed", "failure")
	newerFailure := ciRun(11, 1, sha, "master", "push", "completed", "failure")
	pending := ciRun(11, 1, sha, "master", "push", "in_progress", "")
	rerun := ciRun(10, 2, sha, "master", "push", "completed", "cancelled")
	otherRuns := ciRuns(
		ciRun(11, 1, strings.Repeat("0", 40), "master", "push", "completed", "success"),
		ciRun(12, 1, sha, "release", "push", "completed", "success"),
		ciRun(13, 1, sha, "master", "pull_request", "completed", "success"),
	)
	type response struct {
		out  string
		err  string
		code int
	}
	denied := response{err: "gh: HTTP 403", code: 1}
	tests := []struct {
		name       string
		version    string
		ref        string
		endpoint   string
		response   response
		existing   string
		allow      bool
		noPrevious bool
	}{
		{name: "prerelease", allow: true},
		{name: "first release", endpoint: "releases", response: response{out: `[[]]`}, allow: true, noPrevious: true},
		{name: "no pages", endpoint: "releases", response: response{out: `[]`}, allow: true, noPrevious: true},
		{name: "untagged drafts only", endpoint: "releases", response: response{out: `[[{"draft":true,"tag_name":null},{"draft":true,"tag_name":""}]]`}, allow: true, noPrevious: true},
		{name: "published after untagged draft", endpoint: "releases", response: response{out: `[[{"draft":true,"tag_name":""}],[{"draft":false,"tag_name":"v1.2.2"}]]`}, allow: true},
		{name: "stable version", version: "v1.2.3", allow: true},
		{name: "numeric prerelease zero", version: "v1.2.3-0", allow: true},
		{name: "non-master dispatch", ref: "refs/heads/feature"},
		{name: "tag dispatch", ref: "refs/tags/master"},
		{name: "missing version prefix", version: "1.2.3-beta.4"},
		{name: "build metadata", version: "v1.2.3+build"},
		{name: "numeric leading zero", version: "v1.2.3-beta.04"},
		{name: "checkout mismatch", endpoint: "head", response: response{out: strings.Repeat("0", 40)}},
		{name: "checkout read failure", endpoint: "head", response: response{err: "fatal: not a git repository", code: 128}},
		{name: "dirty checkout", endpoint: "status", response: response{out: "?? unexpected-file"}},
		{name: "status read failure", endpoint: "status", response: response{err: "fatal: unreadable index", code: 128}},
		{name: "existing build directory", existing: "dist"},
		{name: "master advanced", endpoint: "master", response: response{out: strings.Repeat("1", 40)}},
		{name: "master API denied", endpoint: "master", response: denied},
		{name: "push CI API denied", endpoint: "ci", response: denied},
		{name: "no CI runs", endpoint: "ci", response: response{out: ciRuns()}},
		{name: "unrelated CI", endpoint: "ci", response: response{out: otherRuns}},
		{name: "latest success", endpoint: "ci", response: response{out: ciRuns(olderFailure, success)}, allow: true},
		{name: "newer failure", endpoint: "ci", response: response{out: ciRuns(success, newerFailure)}},
		{name: "newer run pending", endpoint: "ci", response: response{out: ciRuns(pending, success)}},
		{name: "rerun cancelled", endpoint: "ci", response: response{out: ciRuns(success, rerun)}},
		{name: "existing tag", endpoint: "tag", response: response{out: sha + "\trefs/tags/" + version}},
		{name: "tag lookup failed", endpoint: "tag", response: response{err: "fatal: remote unavailable", code: 128}},
		{name: "release API denied", endpoint: "releases", response: denied},
		{name: "invalid release response", endpoint: "releases", response: response{out: `[[{}]]`}},
		{name: "no release response", endpoint: "releases"},
		{name: "invalid page", endpoint: "releases", response: response{out: `[{}]`}},
		{name: "non-string draft tag", endpoint: "releases", response: response{out: `[[{"draft":true,"tag_name":17}]]`}},
		{name: "empty published tag", endpoint: "releases", response: response{out: `[[{"draft":false,"tag_name":""}]]`}},
		{name: "null published tag", endpoint: "releases", response: response{out: `[[{"draft":false,"tag_name":null}]]`}},
		{name: "occupied draft after untagged draft", endpoint: "releases", response: response{out: `[[{"draft":true,"tag_name":null}],[{"draft":true,"tag_name":"v1.2.3-beta.4"}]]`}},
		{name: "draft release exists", endpoint: "releases", response: response{out: `[[{"tag_name":"v1.2.3-beta.4","draft":true}]]`}},
		{name: "release on later page", endpoint: "releases", response: response{out: `[[],[{"tag_name":"v1.2.3-beta.4","draft":false}]]`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := releaseFixture(t, "scripts/release_candidate.sh", "scripts/release_previous.sh")
			bin := filepath.Join(root, "bin")
			for _, tool := range []string{"git", "gh"} {
				if err := os.WriteFile(filepath.Join(bin, tool), []byte("#!"+bash+"\n"+releaseCandidateStub), 0755); err != nil {
					t.Fatal(err)
				}
			}
			if tt.existing != "" {
				if err := os.Mkdir(filepath.Join(root, tt.existing), 0755); err != nil {
					t.Fatal(err)
				}
			}
			if tt.version == "" {
				tt.version = version
			}
			if tt.ref == "" {
				tt.ref = "refs/heads/master"
			}
			outputPath := filepath.Join(root, "github-output")
			summaryPath := filepath.Join(root, "github-summary")
			cmd := exec.CommandContext(t.Context(), bash, "scripts/release_candidate.sh")
			cmd.Dir = root
			cmd.Env = []string{
				"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
				"VERSION=" + tt.version, "EXPECTED_SHA=" + sha, "GITHUB_REF=" + tt.ref,
				"GITHUB_REPOSITORY=fixture/ethguard", "GH_TOKEN=fixture-only",
				"GITHUB_OUTPUT=" + outputPath, "GITHUB_STEP_SUMMARY=" + summaryPath,
				"CI_RUNS=" + ciRuns(success), "OVERRIDE=" + tt.endpoint,
				"OUT=" + tt.response.out, "ERR=" + tt.response.err, fmt.Sprintf("STATUS=%d", tt.response.code),
			}
			output, runErr := cmd.CombinedOutput()
			if !tt.allow {
				if runErr == nil || !strings.Contains(string(output), tt.response.err) {
					t.Fatalf("expected rejection preserving upstream error %q, got %v: %s", tt.response.err, runErr, output)
				}
				for _, path := range []string{outputPath, summaryPath} {
					if _, err := os.Stat(path); !os.IsNotExist(err) {
						t.Fatalf("rejected candidate wrote success output %s: %v", path, err)
					}
				}
				return
			}
			if runErr != nil {
				t.Fatalf("candidate failed: %v: %s", runErr, output)
			}
			previous := "v1.2.2"
			if tt.noPrevious {
				previous = ""
			}
			got, err := os.ReadFile(outputPath)
			lines := strings.Split(strings.TrimSuffix(string(got), "\n"), "\n")
			slices.Sort(lines)
			want := []string{"previous=" + previous, "sha=" + sha, "version=" + tt.version}
			if err != nil || !slices.Equal(lines, want) {
				t.Fatalf("candidate outputs: got %q, want %q: %v", got, want, err)
			}
		})
	}
}

const releaseCandidateStub = `set -euo pipefail
case "${0##*/}:$*" in
  'git:rev-parse HEAD') response=head ;;
  'git:status --porcelain --untracked-files=all') response=status ;;
  'git:ls-remote --exit-code --tags https://github.com/fixture/ethguard.git refs/tags/'*) response=tag ;;
  'gh:api repos/fixture/ethguard/git/ref/heads/master --jq .object.sha') response=master ;;
  'gh:api repos/fixture/ethguard/actions/workflows/ci.yml/runs?branch=master&event=push&head_sha='*'&status='*) exit 97 ;;
  'gh:api repos/fixture/ethguard/actions/workflows/ci.yml/runs?branch=master&event=push&head_sha='*) response=ci ;;
  'gh:api repos/fixture/ethguard/releases?per_page=100 --paginate --slurp') response=releases ;;
  *) printf 'unexpected release tool invocation: %s %s\n' "$0" "$*" >&2; exit 97 ;;
esac
if [[ $response == "$OVERRIDE" ]]; then
    printf '%s' "$OUT"
    printf '%s' "$ERR" >&2
    exit "$STATUS"
fi
case $response in
  head|master) echo "$EXPECTED_SHA" ;;
  ci) echo "$CI_RUNS" ;;
  tag) exit 2 ;;
  releases) echo '[[{"tag_name":"other","draft":true},{"tag_name":"v1.2.2","draft":false}]]' ;;
esac
`
