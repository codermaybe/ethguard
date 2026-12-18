package verification

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const modulePath = "github.com/codermaybe/ethguard"
const subscriptionBridgePath = modulePath + "/internal/subscription/bridge"
const clientPath = modulePath + "/internal/client"

// Repository-level tests share paths relative to the module root.
func TestMain(m *testing.M) {
	if err := os.Chdir("../.."); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func inPackageTree(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+"/")
}

// Production packages are core unless they belong to an explicit consumer
// tree. New helpers and subpackages inherit the diagnostic dependency ban
// without requiring another package-by-package registration.
func isCorePackage(path string) bool {
	if !inPackageTree(path, modulePath) {
		return false
	}
	for _, consumer := range []string{
		"/cmd", "/examples", "/rpctest", "/internal/diagnostics", "/ethadapter",
		"/internal/verification",
	} {
		if inPackageTree(path, modulePath+consumer) {
			return false
		}
	}
	return true
}

func banDiagnosticImports(t *testing.T, pkg packageImports, imports map[string]bool) {
	t.Helper()
	for imp := range imports {
		if inPackageTree(imp, modulePath+"/internal/diagnostics") {
			t.Errorf("%s imports diagnostic package %s; core production packages must not depend on diagnostics", pkg.ImportPath, imp)
		}
	}
}

type packageImports struct {
	ImportPath   string
	Imports      []string
	TestImports  []string
	XTestImports []string
}

// TestArchitectureDependencyInterlock keeps the topology's one-way package
// rules executable in CI. It inspects production Imports only; verification
// tests are allowed to consume production seams, while production code may
// not depend on verification or testkit.
func TestArchitectureDependencyInterlock(t *testing.T) {
	for _, retired := range []string{
		"rpc/internal/objects", "rpc/internal/wire",
		"internal/livecanary", "internal/shapeprobe", "internal/rpcsample", "internal/chainlist",
	} {
		if _, err := os.Stat(retired); !os.IsNotExist(err) {
			t.Errorf("retired package tree %s must not exist (stat: %v)", retired, err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "go", "list", "-json", "./...")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(out)
	seen := 0
	rootUsesClient := false
	clientUsesRuntime := false
	for {
		var pkg packageImports
		err := dec.Decode(&pkg)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("decode go list: %v", err)
		}
		seen++
		imports := make(map[string]bool, len(pkg.Imports))
		for _, imp := range pkg.Imports {
			imports[imp] = true
			if inPackageTree(imp, modulePath+"/internal/verification") &&
				!(inPackageTree(pkg.ImportPath, modulePath+"/internal/verification/testkit") && inPackageTree(imp, modulePath+"/internal/verification/testkit")) &&
				!(pkg.ImportPath == modulePath+"/cmd/nativesmoke" && imp == modulePath+"/internal/verification/testkit/gethoracle") {
				t.Errorf("production package %s imports verification-only package %s", pkg.ImportPath, imp)
			}
		}
		// The differential oracle and peripheral ethadapter may import
		// ethclient. gethrpc additionally serves cmd/* diagnostics; core
		// execution and transport packages cannot import either client.
		if imports["github.com/ethereum/go-ethereum/ethclient"] && pkg.ImportPath != modulePath+"/internal/verification/testkit/gethoracle" && pkg.ImportPath != modulePath+"/ethadapter" {
			t.Errorf("%s imports ethclient; it is confined to the differential oracle and ethadapter", pkg.ImportPath)
		}
		if imports["github.com/ethereum/go-ethereum/rpc"] {
			switch {
			case pkg.ImportPath == modulePath+"/internal/verification/testkit/gethoracle", pkg.ImportPath == modulePath+"/ethadapter",
				strings.HasPrefix(pkg.ImportPath, modulePath+"/cmd/"):
			default:
				t.Errorf("%s imports gethrpc; production imports are confined to ethadapter, the oracle and cmd/*", pkg.ImportPath)
			}
		}

		if inPackageTree(pkg.ImportPath, modulePath+"/ethadapter") {
			for imp := range imports {
				if inPackageTree(imp, modulePath+"/internal") && imp != subscriptionBridgePath {
					t.Errorf("adapter %s imports private package %s", pkg.ImportPath, imp)
				}
			}
		}
		// Diagnostics consume the core runtime. The whole diagnostic tree,
		// including future packages, is forbidden in core production imports.
		if isCorePackage(pkg.ImportPath) {
			banDiagnosticImports(t, pkg, imports)
			for imp := range imports {
				if inPackageTree(imp, "github.com/ethereum/go-ethereum") {
					t.Errorf("core package %s imports %s; geth is confined to adapters and test oracles", pkg.ImportPath, imp)
				}
			}
			for imp := range imports {
				if inPackageTree(imp, modulePath+"/ethadapter") {
					t.Errorf("core package %s imports peripheral adapter %s", pkg.ImportPath, imp)
				}
			}
		}

		switch pkg.ImportPath {
		case modulePath + "/internal/protocol", modulePath + "/internal/protocol/rlp":
			for imp := range imports {
				if inPackageTree(imp, modulePath) && imp != modulePath+"/internal/protocol/rlp" {
					t.Errorf("protocol primitive %s imports %s", pkg.ImportPath, imp)
				}
			}
		case modulePath + "/internal/protocol/fromrpc":
			for imp := range imports {
				if inPackageTree(imp, modulePath) && imp != modulePath+"/ethapi" && imp != modulePath+"/internal/protocol" {
					t.Errorf("RPC-to-protocol mapping imports %s", imp)
				}
			}
		}

		// Objects own representation, integrity and request binding in one
		// tree. They may consume rpc data contracts, never the execution
		// engine or the facade that assembles it.
		if strings.HasPrefix(pkg.ImportPath, modulePath+"/internal/ethobject/") {
			for _, imp := range pkg.Imports {
				if imp == modulePath {
					t.Errorf("object package %s imports the root facade", pkg.ImportPath)
				}
				for _, engine := range []string{
					"/internal/rpccall", "/internal/sources", "/internal/runtime", "/internal/client", "/internal/subscription",
				} {
					if imp == modulePath+engine || strings.HasPrefix(imp, modulePath+engine+"/") {
						t.Errorf("object package %s imports execution package %s", pkg.ImportPath, imp)
					}
				}
			}
		}

		switch pkg.ImportPath {
		case modulePath + "/ethadapter":
			for _, imp := range pkg.Imports {
				if !strings.Contains(strings.Split(imp, "/")[0], ".") {
					continue
				}
				switch imp {
				case modulePath, modulePath + "/ethapi", modulePath + "/rpc", subscriptionBridgePath,
					"github.com/ethereum/go-ethereum", "github.com/ethereum/go-ethereum/common",
					"github.com/ethereum/go-ethereum/core/types", "github.com/ethereum/go-ethereum/crypto",
					"github.com/ethereum/go-ethereum/trie", "github.com/ethereum/go-ethereum/ethclient", "github.com/ethereum/go-ethereum/rpc",
					"github.com/holiman/uint256":
				default:
					t.Errorf("ethadapter imports unapproved production dependency %s", imp)
				}
			}
		case modulePath + "/internal/sources/endpoint":
			// Endpoint syntax and identity are shared data concerns. Keep the
			// parser independent of configuration, transports and execution.
			for _, imp := range pkg.Imports {
				if inPackageTree(imp, modulePath) || strings.Contains(strings.Split(imp, "/")[0], ".") {
					t.Errorf("endpoint parser imports non-standard dependency %s", imp)
				}
			}
		case modulePath:
			rootUsesClient = imports[clientPath]
			for imp := range imports {
				if !inPackageTree(imp, modulePath+"/internal") {
					continue
				}
				switch imp {
				case clientPath, modulePath + "/internal/client/values", modulePath + "/internal/subscription":
					// Explicit client methods, pure decoders and subscription
					// type/default exports remain a facade, not execution assembly.
				default:
					t.Errorf("root facade imports implementation package %s directly", imp)
				}
			}
		case clientPath:
			clientUsesRuntime = imports[modulePath+"/internal/runtime"]
			for _, execution := range []string{"internal/rpccall/read", "internal/rpccall/adjudication"} {
				if imports[modulePath+"/"+execution] {
					t.Errorf("internal/client imports %s; runtime owns the assembled executor", execution)
				}
			}

			if imports[modulePath+"/internal/sources/transport/http"] || imports[modulePath+"/internal/sources/transport/wss"] || imports[modulePath+"/internal/sources/transport/ipc"] {
				t.Error("internal/client imports a concrete transport; internal/runtime assembles transports")
			}
		case modulePath + "/rpc":
			for _, execution := range []string{"rpccall", "sources", "runtime", "chainpath", "subscription", "client"} {
				for imp := range imports {
					if inPackageTree(imp, modulePath+"/internal/"+execution) {
						t.Errorf("rpc data contracts import execution package %s", imp)
					}
				}
			}
		case modulePath + "/internal/rpcschema/response":
			// Generated shapes and handwritten opaque-value storage are lower
			// owners. Neither may depend on execution, public typed models,
			// diagnostics or test implementations. Adjudication may consume
			// response.CanonicalDocument, never the reverse.
			for imp := range imports {
				if imp == modulePath {
					t.Errorf("response imports the root facade %s", imp)
				}
				for _, owner := range []string{"internal/rpccall", "internal/sources", "internal/runtime", "internal/client", "internal/subscription", "internal/chainpath", "internal/ethobject", "ethapi", "internal/diagnostics", "internal/verification", "rpctest"} {
					if inPackageTree(imp, modulePath+"/"+owner) {
						t.Errorf("response imports upper-layer or test dependency %s", imp)
					}
				}
			}
		case modulePath + "/internal/rpccall/adjudication":
			for _, owner := range []string{"rpccall/methods", "rpccall/read", "rpccall/broadcast", "sources/pool", "runtime"} {
				if imports[modulePath+"/internal/"+owner] {
					t.Errorf("adjudication imports its consumer %s", owner)
				}
			}
		case modulePath + "/internal/rpccall/broadcast":
			for imp := range imports {
				if inPackageTree(imp, modulePath) && imp != modulePath+"/rpc" && imp != modulePath+"/internal/rpccall/adjudication" {
					t.Errorf("broadcast imports %s outside the adjudication and response contracts", imp)
				}
			}
		case modulePath + "/internal/runtime":
			for imp := range imports {
				if inPackageTree(imp, clientPath) || imp == modulePath+"/ethapi" {
					t.Errorf("runtime imports typed projection dependency %s; client owns public models", imp)
				}
			}
		case modulePath + "/internal/client/values":
			if imports[clientPath] || imports[modulePath+"/internal/runtime"] {
				t.Error("value decoders depend on their client or runtime consumer")
			}
		case modulePath + "/internal/rpccall/sourcecapture":
			if imports[modulePath+"/internal/rpccall/adjudication"] {
				t.Error("sourcecapture imports adjudication; the capture satisfies the invocation capture port directly")
			}
		case modulePath + "/internal/subscription":
			for _, imp := range pkg.Imports {
				if inPackageTree(imp, clientPath) {
					t.Errorf("subscription imports client delivery package %s; use shared object admission", imp)
				}
			}
			// The owner orchestrates injected source capabilities. It may use
			// adjudication and the neutral transport port, including in tests.
			allImports := append(append(append([]string(nil), pkg.Imports...), pkg.TestImports...), pkg.XTestImports...)
			for _, imp := range allImports {
				if imp == modulePath || strings.HasPrefix(imp, modulePath+"/internal/sources/transport/") {
					t.Errorf("subscription imports connection implementation or facade %s", imp)
				}
				for _, implementation := range []string{"/pool", "/internal/sources/pool", "/aggregator", "/internal/rpccall/read", "/rpc/methods", "/internal/rpccall/methods", "/internal/runtime"} {
					if imp == modulePath+implementation || strings.HasPrefix(imp, modulePath+implementation+"/") {
						t.Errorf("subscription imports concrete implementation %s; inject source capabilities", imp)
					}
				}
			}
		case modulePath + "/internal/chainpath":
			// Shared RPC/subscription path selection consumes validated identities;
			// method semantics, concrete objects and I/O belong to its callers.
			for _, imp := range pkg.Imports {
				if inPackageTree(imp, modulePath) || strings.Contains(strings.Split(imp, "/")[0], ".") {
					t.Errorf("reference path selection imports non-standard dependency %s", imp)
				}
			}

		case modulePath + "/internal/rpccall/read":
			if imports[modulePath+"/internal/runtime"] {
				t.Error("read imports internal/runtime; runtime composes read, never the reverse")
			}
		case modulePath + "/internal/sources/pool", modulePath + "/internal/rpccall/methods":
			for _, imp := range pkg.Imports {
				if strings.HasPrefix(imp, "github.com/ethereum/go-ethereum") {
					t.Errorf("%s imports %s; core packages stay on the transport Port", pkg.ImportPath, imp)
				}
			}
		case modulePath + "/internal/sources/transport/wss", modulePath + "/internal/sources/transport/wss/adapters/native":
			// The WSS adapter is a transport-only seam: it must not reach into
			// method plans, adjudication, reference establishment, or typed
			// projection.
			for banned := range map[string]string{
				modulePath + "/internal/rpccall/read":         "aggregator",
				modulePath + "/internal/rpccall/methods":      "internal/rpccall/methods",
				modulePath + "/internal/runtime":              "internal/runtime",
				modulePath + "/internal/chainpath":            "internal/chainpath",
				modulePath + "/internal/client/values":        "internal/client/values",
				modulePath + "/internal/rpccall/adjudication": "internal/rpccall/adjudication",
				modulePath + "/internal/rpcschema/response":   "internal/rpcschema/response",
			} {
				if imports[banned] {
					t.Errorf("%s imports %s; WSS owns only the raw-call transport seam", pkg.ImportPath, banned)
				}
			}
		case modulePath + "/internal/sources/transport/jsonrpc/streamrpc":
			for _, imp := range pkg.Imports {
				if !strings.Contains(strings.Split(imp, "/")[0], ".") {
					continue
				}
				switch imp {
				case modulePath + "/internal/sources/transport/jsonrpc/rpcwire", modulePath + "/internal/sources/transport", modulePath + "/rpc":
				default:
					t.Errorf("streamrpc imports %s; duplex RPC must depend only on its wire codec and neutral ports", imp)
				}
			}
		case modulePath + "/internal/sources/transport/ipc":
			for _, imp := range pkg.Imports {
				if !strings.Contains(strings.Split(imp, "/")[0], ".") {
					continue
				}
				switch imp {
				case modulePath + "/internal/sources/endpoint", modulePath + "/internal/jsonsafe", modulePath + "/internal/sources/transport", modulePath + "/internal/sources/transport/jsonrpc/streamrpc", "github.com/Microsoft/go-winio":
				default:
					t.Errorf("ipc imports %s; local framing must not reach execution or another transport", imp)
				}
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("go list: %v", err)
	}
	if seen == 0 {
		t.Fatal("go list returned no packages")
	}
	if !rootUsesClient || !clientUsesRuntime {
		t.Error("the root facade must use internal/client, which assembles execution through internal/runtime")
	}
}

// TestDefaultBuildExcludesGeth checks the complete native dependency graph.
// All geth packages and the peripheral ethadapter remain outside this graph.
func TestDefaultBuildExcludesGeth(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".", "./internal/runtime", "./internal/sources/pool", "./internal/rpccall/adjudication", "./rpc", "./ethapi", "./internal/sources/transport/wss").Output()
	if err != nil {
		t.Fatalf("go list -deps root/runtime: %v", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if inPackageTree(line, modulePath+"/ethadapter") {
			t.Fatalf("the core dependency graph links ethadapter: %s", line)
		}
		if inPackageTree(line, "github.com/ethereum/go-ethereum") {
			t.Fatalf("the core dependency graph links geth package: %s", line)
		}
		if line == "github.com/coder/websocket" {
			t.Fatal("the default build links the experimental coder WebSocket library")
		}
		for _, development := range []string{"/internal/verification", "/internal/protocol/gen", "/internal/protocol/spec", "/internal/rpcschema/gen", "/internal/rpcschema/builder", "/internal/rpcschema/conformance", "/internal/rpcschema/sync"} {
			if inPackageTree(line, modulePath+development) {
				t.Fatalf("the root/runtime dependency graph links development-only package %s", line)
			}
		}
		if line == "github.com/ethereum/go-ethereum/accounts/abi/bind" ||
			line == "github.com/ethereum/go-ethereum/accounts/abi/bind/v2" {
			t.Fatal("the default build links the abi/bind backend set; the bind/v2 view commitments are a test-only check")
		}
	}
	importers, err := gorillaImporters(t, ".")
	if err != nil {
		t.Fatalf("inspect gorilla/websocket importers: %v", err)
	}
	if len(importers) != 0 {
		t.Fatalf("native build links gorilla/websocket from %v", importers)
	}
	wire, err := exec.CommandContext(t.Context(), "go", "list", "-deps", "./internal/sources/transport/jsonrpc/streamrpc", "./internal/sources/transport/wss", "./internal/sources/transport/wss/adapters/native", "./cmd/wsscapture").Output()
	if err != nil {
		t.Fatalf("go list -deps wss/capture: %v", err)
	}
	for _, line := range strings.Split(string(wire), "\n") {
		if line == "github.com/gorilla/websocket" || line == "github.com/coder/websocket" {
			t.Fatalf("the WSS production path links third-party WebSocket library %s", line)
		}
	}
	if _, err := os.Stat("gethcompat"); !os.IsNotExist(err) {
		if err != nil {
			t.Fatalf("inspect gethcompat: %v", err)
		}
		t.Fatal("public gethcompat package must not exist")
	}
}

// gorillaImporters names every package in the build graph of the given
// patterns that imports gorilla/websocket.
func gorillaImporters(t *testing.T, pattern string) ([]string, error) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", "-json", pattern).Output()
	if err != nil {
		return nil, err
	}
	var importers []string
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var pkg packageImports
		if err := dec.Decode(&pkg); err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
		for _, imp := range pkg.Imports {
			if imp == "github.com/gorilla/websocket" {
				importers = append(importers, pkg.ImportPath)
			}
		}
	}
	return importers, nil
}

func TestInternalAuditDomains(t *testing.T) {
	entries, err := os.ReadDir("internal")
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, entry.Name())
		}
	}
	want := []string{"chainpath", "client", "diagnostics", "ethobject", "jsonsafe", "protocol", "rpccall", "rpcschema", "runtime", "sources", "subscription", "verification"}
	if !slices.Equal(dirs, want) {
		t.Errorf("internal audit domains = %v, want %v", dirs, want)
	}
}

func TestExecutionPackagesAreInternal(t *testing.T) {
	for _, retired := range []string{"aggregator", "pool", "rpc/methods", "rpc/projection"} {
		if _, err := os.Stat(retired); !os.IsNotExist(err) {
			t.Errorf("retired execution package %s remains: %v", retired, err)
		}
	}
}

func TestSubscriptionOwnerSurface(t *testing.T) {
	entry, err := parser.ParseFile(token.NewFileSet(), "subscription.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, declaration := range entry.Decls {
		if group, ok := declaration.(*ast.GenDecl); ok {
			for _, spec := range group.Specs {
				if value, ok := spec.(*ast.TypeSpec); ok && !value.Assign.IsValid() {
					t.Errorf("public subscription type %s must alias its owner", value.Name.Name)
				}
			}
		}
		method, ok := declaration.(*ast.FuncDecl)
		if !ok {
			continue
		}
		if method.Recv == nil || len(method.Recv.List) != 1 {
			switch method.Name.Name {
			case "DefaultHeadSubscriptionPolicy", "DefaultLogsSubscriptionPolicy", "DefaultReceiptsSubscriptionPolicy":
			default:
				t.Errorf("root subscription entry retains private helper %s", method.Name.Name)
			}
			continue
		}
		receiver, ok := method.Recv.List[0].Type.(*ast.StarExpr)
		if !ok {
			t.Errorf("unexpected subscription receiver for %s", method.Name.Name)
			continue
		}
		name, ok := receiver.X.(*ast.Ident)
		if !ok || name.Name != "Client" {
			t.Errorf("root owns subscription method %s", method.Name.Name)
		}
	}
}

func TestRootGoFilesAreFacadeFiles(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".go") {
			files = append(files, entry.Name())
		}
	}
	want := []string{"client.go", "doc.go", "result.go", "rpc.go", "subscription.go"}
	if !slices.Equal(files, want) {
		t.Fatalf("root Go sources = %v, want facade files %v", files, want)
	}
}
