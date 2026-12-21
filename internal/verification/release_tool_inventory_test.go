package verification

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the read-only gate using the public download names, independently
// of the format of the build configuration. None of the files are executable.
func TestReleaseToolInventoryAndArtifactGate(t *testing.T) {
	bash := releaseBash(t, "sha256sum")
	const target = "specsync_linux_arm64"
	var checksums strings.Builder
	var names []string
	for _, command := range []string{"soak", "rpcsample", "shapeprobe", "specbundle", "specdiff", "specsync"} {
		for _, platform := range []string{"linux_amd64", "linux_arm64", "darwin_arm64"} {
			name := command + "_" + platform
			names = append(names, name)
			fmt.Fprintf(&checksums, "%x  %s\n", sha256.Sum256([]byte(name)), name)
		}
	}
	complete := checksums.String()
	entry := fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(target)), target)
	missing := strings.Replace(complete, entry, "", 1)
	for _, tc := range []struct {
		name     string
		manifest string
		change   string
		allow    bool
	}{
		{"complete", complete, "", true},
		{"missing binary", complete, "omit", false},
		{"binary and checksum both missing", missing, "omit", false},
		{"missing checksum", missing, "", false},
		{"duplicate checksum", complete + entry, "", false},
		{"changed bytes", complete, "corrupt", false},
		{"unexpected asset", complete, "extra", false},
		{"symlink to correct bytes", complete, "symlink", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := releaseFixture(t, "scripts/release_build.sh", "scripts/ci_tools.sh", "scripts/release_matrix.go", ".goreleaser.yaml", "go.mod")
			dir := filepath.Join(root, "dist", "assets")
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			write := func(name string, data []byte) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), data, 0644); err != nil {
					t.Fatal(err)
				}
			}
			write("checksums.sha256", []byte(tc.manifest))
			for _, name := range names {
				if name != target {
					write(name, []byte(name))
				}
			}
			switch tc.change {
			case "omit":
			case "corrupt":
				write(target, []byte("changed"))
			case "symlink":
				write("../target", []byte(target))
				if err := os.Symlink("../target", filepath.Join(dir, target)); err != nil {
					t.Fatal(err)
				}
			default:
				write(target, []byte(target))
				if tc.change == "extra" {
					write(".extra", nil)
				}
			}
			cmd := exec.CommandContext(t.Context(), bash, "scripts/release_build.sh", "--verify-artifacts")
			cmd.Dir = root
			if output, err := cmd.CombinedOutput(); (err == nil) != tc.allow {
				t.Fatalf("verify: %v: %s", err, output)
			}
		})
	}
}

func TestReleaseDraftAssets(t *testing.T) {
	bash := releaseBash(t, "sha256sum")
	const name = "soak_linux_amd64"
	const data = "candidate bytes"
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(data)))
	checksums := fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(data)), name)
	manifest := fmt.Sprintf(`{"name":"checksums.sha256","state":"uploaded","id":42,"digest":"sha256:%x"}`, sha256.Sum256([]byte(checksums)))
	for _, tc := range []struct {
		name     string
		filename string
		state    string
		digest   string
		allow    bool
	}{
		{"matching digests", name, "uploaded", digest, true},
		{"same count wrong file", "other", "uploaded", digest, false},
		{"unfinished upload", name, "starter", digest, false},
		{"reported mismatch", name, "uploaded", "sha256:wrong", false},
		{"missing digest", name, "uploaded", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := releaseFixture(t, "scripts/release_upload.sh")
			dir := filepath.Join(root, "dist", "assets")
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			for filename, content := range map[string]string{name: data, "checksums.sha256": checksums} {
				if err := os.WriteFile(filepath.Join(dir, filename), []byte(content), 0644); err != nil {
					t.Fatal(err)
				}
			}
			bin := filepath.Join(root, "bin")
			if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!"+bash+"\n"+releaseUploadStub), 0755); err != nil {
				t.Fatal(err)
			}
			draft := fmt.Sprintf(`{"draft":true,"tag_name":"v1.0.0","assets":[%s,{"name":%q,"id":41,"state":%q,"digest":%q}]}`,
				manifest, tc.filename, tc.state, tc.digest)
			cmd := exec.CommandContext(t.Context(), bash, "scripts/release_upload.sh")
			cmd.Dir = root
			cmd.Env = []string{
				"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
				"GITHUB_REPOSITORY=fixture/ethguard", "VERSION=v1.0.0",
				"DRAFT=" + draft,
			}
			if output, err := cmd.CombinedOutput(); (err == nil) != tc.allow {
				t.Fatalf("verify draft: %v: %s", err, output)
			}
		})
	}
}

const releaseUploadStub = `set -euo pipefail
case "$*" in
  'release upload v1.0.0 '*) [[ $# == 5 && -f $4 && -f $5 && $4 != "$5" ]] ;;
  'release view v1.0.0 '*) echo 123 ;;
  'api repos/fixture/ethguard/releases/123') echo "$DRAFT" ;;
  *) exit 97 ;;
esac
`
