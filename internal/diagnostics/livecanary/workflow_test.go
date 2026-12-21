package livecanary

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLiveCanaryPolicyMatrix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the live canary workflow runs on Ubuntu")
	}
	script := filepath.Join("..", "..", "..", "scripts", "live_canary.sh")
	tests := []struct {
		name      string
		event     string
		refType   string
		refName   string
		state     string
		exitCode  string
		wantExit  int
		wantToken string
	}{
		{name: "passed scheduled", event: "schedule", state: "passed", exitCode: "0", wantExit: 0},
		{name: "inconclusive scheduled is report only", event: "schedule", state: "inconclusive", exitCode: "2", wantExit: 0, wantToken: "Scheduled observation is inconclusive"},
		{name: "failed scheduled still fails", event: "schedule", state: "failed", exitCode: "1", wantExit: 1},
		{name: "inconclusive prerelease is report only", event: "workflow_call", refType: "tag", refName: "v1.2.3-rc.1", state: "inconclusive", exitCode: "2", wantExit: 0, wantToken: "Prerelease canary was inconclusive"},
		{name: "passed stable release", event: "workflow_call", refType: "tag", refName: "v1.2.3", state: "passed", exitCode: "0", wantExit: 0},
		{name: "inconclusive stable release fails", event: "workflow_call", refType: "tag", refName: "v1.2.3", state: "inconclusive", exitCode: "2", wantExit: 1},
		{name: "failed prerelease still fails", event: "workflow_call", refType: "tag", refName: "v1.2.3-rc.1", state: "failed", exitCode: "1", wantExit: 1},
		{name: "inconclusive manual fails", event: "workflow_dispatch", refType: "branch", refName: "main", state: "inconclusive", exitCode: "2", wantExit: 1},
		{name: "failed manual fails", event: "workflow_dispatch", refType: "branch", refName: "main", state: "failed", exitCode: "1", wantExit: 1},
		{name: "state and exit mismatch", event: "schedule", state: "failed", exitCode: "2", wantExit: 1, wantToken: "does not match"},
		{name: "passed with failure exit", event: "schedule", state: "passed", exitCode: "1", wantExit: 1, wantToken: "does not match"},
		{name: "unknown state", event: "schedule", state: "unknown", exitCode: "0", wantExit: 1, wantToken: "does not match"},
		{name: "unknown exit", event: "workflow_call", refType: "tag", refName: "v1-rc", state: "inconclusive", exitCode: "23", wantExit: 1, wantToken: "does not match"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "bash", script, "enforce")
			cmd.Env = []string{
				"PATH=" + os.Getenv("PATH"),
				"EVENT_NAME=" + test.event,
				"REF_TYPE=" + test.refType,
				"REF_NAME=" + test.refName,
				"OBSERVED_STATE=" + test.state,
				"CANARY_EXIT_CODE=" + test.exitCode,
			}
			output, err := cmd.CombinedOutput()
			gotExit := 0
			if err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					gotExit = exitErr.ExitCode()
				} else {
					t.Fatalf("run policy entry: %v", err)
				}
			}
			if gotExit != test.wantExit {
				t.Fatalf("policy exit = %d, want %d; output: %s", gotExit, test.wantExit, output)
			}
			if test.wantToken != "" && !strings.Contains(string(output), test.wantToken) {
				t.Errorf("policy output %q does not contain %q", output, test.wantToken)
			}
		})
	}
}
