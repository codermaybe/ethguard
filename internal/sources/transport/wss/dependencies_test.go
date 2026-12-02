package wss

// The dependency interlock for the owned WSS wire layer. It is the executable
// form of wire_dependencies.md: production files may import only the Go
// standard library and the listed project packages, no third-party
// websocket library may appear in production anywhere in the WSS tree, and
// the production link graph must never reach the go-ethereum client or its
// rpc package. Test-only adapters do not participate in this graph.

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const modulePath = "github.com/codermaybe/ethguard"

// allowedInternalImports enumerates the project packages the WSS adapter may
// import in production files. Anything else from the module is owned by an
// upper layer and must not be reachable from the transport seam.
var allowedInternalImports = map[string]string{
	modulePath + "/internal/jsonsafe":                              "response-size bound shared with HTTP",
	modulePath + "/internal/sources/transport":                     "transport Port and neutral sentinels",
	modulePath + "/internal/sources/transport/jsonrpc/streamrpc":   "shared duplex RPC owner",
	modulePath + "/internal/sources/transport/wss/adapters/native": "owned handshake, frames and physical connection",
}

// isStdlib reports whether an import path belongs to the Go standard library
// (no dot in the first path element).
func isStdlib(importPath string) bool {
	first := importPath
	if i := strings.IndexByte(importPath, '/'); i >= 0 {
		first = importPath[:i]
	}
	return !strings.Contains(first, ".")
}

// thirdPartyWebSocketLibraries names the libraries this package must never
// link again. gorilla was the transitional binding removed by the owned wire
// replacement; the others were never allowed.
var thirdPartyWebSocketLibraries = []string{
	"github.com/gorilla/websocket",
	"nhooyr.io/websocket",
	"github.com/coder/websocket",
	"golang.org/x/net/websocket",
}

func packageFileImports(t *testing.T, name string) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	var imports []string
	for _, imp := range file.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		imports = append(imports, path)
	}
	return imports
}

// productionGoFiles includes native and future adapter subpackages, but never
// treats retained patch inputs as production source.
func productionGoFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestWireLayerProductionImports(t *testing.T) {
	for _, name := range productionGoFiles(t) {
		if strings.HasPrefix(filepath.ToSlash(name), "adapters/coder/") {
			t.Errorf("%s: coder experiments must remain test-only", name)
		}
		for _, imp := range packageFileImports(t, name) {
			switch {
			case isStdlib(imp):
				continue
			case strings.HasPrefix(imp, modulePath+"/"):
				if _, ok := allowedInternalImports[imp]; !ok {
					t.Errorf("%s imports %s; the WSS seam owns only the raw-call transport layer (see wire_dependencies.md)", name, imp)
				}
			default:
				t.Errorf("%s imports third-party package %s; production WSS code depends only on the standard library and project packages", name, imp)
			}
		}
	}
}

func TestNoThirdPartyWebSocketLibraryEntersTheWireLayer(t *testing.T) {
	for _, name := range productionGoFiles(t) {
		for _, imp := range packageFileImports(t, name) {
			for _, banned := range thirdPartyWebSocketLibraries {
				if imp == banned {
					t.Errorf("%s imports %s; third-party websocket libraries stay out of production WSS code", name, imp)
				}
			}
		}
	}
}

func TestWireLayerLinkGraph(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".", "./adapters/native").Output()
	if err != nil {
		t.Fatalf("go list -deps wss/native: %v", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		switch line {
		case "github.com/ethereum/go-ethereum/rpc", "github.com/ethereum/go-ethereum/ethclient":
			t.Errorf("the WSS package links %s; the transport seam must not reach the go-ethereum client", line)
		case "github.com/gorilla/websocket", "github.com/coder/websocket":
			t.Errorf("the WSS production package links third-party WebSocket library %s", line)
		}
	}
}
