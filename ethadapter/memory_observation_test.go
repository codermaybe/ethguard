package ethadapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/rpc"
)

func TestMemoryObservationUsesCommittedStatus(t *testing.T) {
	var logs bytes.Buffer
	var event AuditEvent
	c := &Client{logger: slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})), audit: func(_ context.Context, e AuditEvent) { event = e }}
	initial := ethguard.CallResult{Decision: &rpc.Decision{Status: rpc.Forwarded}}
	prepared := c.prepareObservation("HeaderByNumber", initial, ConversionReport{})
	final := ethguard.CallResult{Decision: &rpc.Decision{Status: rpc.Unknown}, Err: context.Canceled}
	c.observePrepared(t.Context(), "HeaderByNumber", time.Now(), &prepared, final, adapterbridge.Outcome{Handled: true, NativeStarted: true, CoreErr: context.Canceled})
	var row map[string]any
	if err := json.Unmarshal(logs.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if row["status"] != "unknown" || row["core_error"] != context.Canceled.Error() || event.CallResult.Decision.Status != rpc.Unknown || event.EvidenceScope.Forwarded || !errors.Is(event.CoreErr, context.Canceled) {
		t.Fatalf("observation retained pre-commit state: %s %+v", logs.Bytes(), event)
	}
}

// Fixed structural omissions fit Xfixed regardless of transaction/log counts.
// A new field/reason must explicitly revisit this catalog and its memory bound.
var memoryOmissionCatalog = [...]ConversionOmission{
	{"Decision.Extensions", "provider extensions remain in CallResult and are not embedded in geth objects"},
	{"address", "absent becomes Go zero value"},
	{"baseFeePerBlobGas", "ethereum.FeeHistory has no blob fee field"},
	{"blobGasUsed", "absent becomes Go zero value"},
	{"blobGasUsedRatio", "ethereum.FeeHistory has no blob ratio field"},
	{"blobSidecar", "ethapi exposes signed blob hashes but does not carry a blob sidecar"},
	{"blobSidecar", "sender lookup consumes signed payload only; sidecar remains on caller transaction"},
	{"blockHash", "RPC context is not carried by types.Transaction"},
	{"blockHash", "absent becomes Go zero value"},
	{"blockNumber", "RPC context is not carried by types.Transaction"},
	{"blockNumber", "absent becomes Go zero value"},
	{"blockTimestamp", "RPC context is not carried by types.Transaction"},
	{"blockTimestamp", "absent becomes Go zero value"},
	{"calls.error.data", "the standard simulation error model carries code/message; provider data visibility belongs to CallResult evidence"},
	{"calls.maxUsedGas", "absent becomes Go zero value"},
	{"contractAddress", "absent or null becomes Go zero address"},
	{"currentBlock", "absent standard counter becomes Go zero value"},
	{"from", "RPC context is not carried by types.Transaction"},
	{"from", "RPC sender is not carried by types.Receipt"},
	{"gas", "Go zero is omitted; explicit zero and unset cannot be distinguished"},
	{"gasPrice", "effective RPC gas price is not a signed dynamic-fee transaction field"},
	{"gasUsedRatio", "exact decimal ratios are represented as float64, with IEEE-754 rounding"},
	{"gethSyncCounters", "geth-specific state/indexing counters are outside the standard ethapi model; zero does not prove completion"},
	{"highestBlock", "absent standard counter becomes Go zero value"},
	{"input", "empty data follows geth's omission convention"},
	{"logIndex", "absent becomes Go zero value"},
	{"removed", "absent becomes Go false"},
	{"simulationBlockFields", "ethclient.SimulateBlockResult omits transactions, uncles, withdrawals and header fields outside its result surface"},
	{"size", "provider-reported size is not retained; types.Block computes its encoded size"},
	{"startingBlock", "absent standard counter becomes Go zero value"},
	{"status", "absent becomes Go zero value"},
	{"to", "RPC destination is not carried by types.Receipt"},
	{"transactionIndex", "RPC context is not carried by types.Transaction"},
	{"transactionIndex", "absent becomes Go zero value"},
	{"type", "absent becomes legacy type zero"},
}

func TestMemoryConversionReportFiniteCatalog(t *testing.T) {
	allowed := make(map[ConversionOmission]bool)
	for _, omission := range memoryOmissionCatalog {
		allowed[omission] = true
	}
	if len(allowed) != 35 {
		t.Fatal("review the fixed omission allowance before changing its catalog")
	}
	seen := make(map[ConversionOmission]bool)
	record := func(field, reason string) {
		omission := ConversionOmission{field, reason}
		if !allowed[omission] {
			t.Errorf("unbudgeted structural omission: %+v", omission)
		}
		seen[omission] = true
	}
	literal := func(e ast.Expr) (string, bool) {
		v, ok := e.(*ast.BasicLit)
		if !ok || v.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(v.Value)
		return s, err == nil
	}
	isAdd := func(n ast.Node) (*ast.CallExpr, bool) {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return nil, false
		}
		fn, ok := call.Fun.(*ast.SelectorExpr)
		return call, ok && fn.Sel.Name == "add"
	}
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".go") || strings.HasSuffix(file.Name(), "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file.Name(), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || file.Name() == "conversion.go" && fn.Name.Name == "merge" {
				continue
			}
			handled := make(map[token.Pos]bool)
			// The only nonliteral fields come from finite literal range tables.
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				loop, ok := n.(*ast.RangeStmt)
				if !ok {
					return true
				}
				variable, ok := loop.Value.(*ast.Ident)
				values, fixed := loop.X.(*ast.CompositeLit)
				if !ok || !fixed {
					return true
				}
				ast.Inspect(loop.Body, func(n ast.Node) bool {
					call, ok := isAdd(n)
					if !ok {
						return true
					}
					field := call.Args[0]
					if selectField, ok := field.(*ast.SelectorExpr); ok && selectField.Sel.Name == "name" {
						field = selectField.X
					}
					id, dynamic := field.(*ast.Ident)
					reason, constant := literal(call.Args[1])
					if !dynamic || id.Name != variable.Name || !constant {
						return true
					}
					for _, value := range values.Elts {
						if row, ok := value.(*ast.CompositeLit); ok && len(row.Elts) > 0 {
							value = row.Elts[0]
						}
						name, ok := literal(value)
						if !ok {
							t.Errorf("%s has nonliteral omission range", file.Name())
						} else {
							record(name, reason)
						}
					}
					handled[call.Pos()] = true
					return true
				})
				return true
			})
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := isAdd(n)
				if !ok || handled[call.Pos()] {
					return true
				}
				field, fieldOK := literal(call.Args[0])
				reason, reasonOK := literal(call.Args[1])
				if !fieldOK || !reasonOK {
					t.Errorf("%s.%s has an unbounded omission expression", file.Name(), fn.Name.Name)
				} else {
					record(field, reason)
				}
				return true
			})
		}
	}
	if len(seen) != len(allowed) {
		t.Fatalf("catalog drift: saw %d entries, want %d", len(seen), len(allowed))
	}
	var repeated ConversionReport
	for i := 0; i < 100; i++ {
		repeated.merge(ConversionReport{Omissions: memoryOmissionCatalog[:]})
	}
	if len(repeated.Omissions) != len(memoryOmissionCatalog) {
		t.Fatalf("report grew with repeated rows: %d", len(repeated.Omissions))
	}
}
