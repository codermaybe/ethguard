package ethguard_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

// TestVerificationMethodScenarioCoverage runs the cases that account for each
// registered method. Expectations belong to the cases, not the resolver.
func TestVerificationMethodScenarioCoverage(t *testing.T) {
	suites := map[string]func(*testing.T, t09ScenarioSuite){
		methods.MethodChainID:                           t09ChainIDScenarios,
		methods.MethodGetBlockByHash:                    t09GetBlockByHashScenarios,
		methods.MethodGetBlockByNumber:                  t09GetBlockByNumberScenarios,
		methods.MethodGetBalance:                        t09GetBalanceScenarios,
		methods.MethodGetTransactionReceipt:             t09GetTransactionReceiptScenarios,
		methods.MethodGetTransactionByHash:              t09GetTransactionByHashScenarios,
		methods.MethodGetBlockReceipts:                  t09GetBlockReceiptsScenarios,
		methods.MethodGetTransactionCount:               t09GetTransactionCountScenarios,
		methods.MethodGetBlockTransactionCountByHash:    t09GetBlockTransactionCountByHashScenarios,
		methods.MethodGetBlockTransactionCountByNumber:  t09GetBlockTransactionCountByNumberScenarios,
		methods.MethodGetTransactionByBlockHashAndIndex: t09GetTransactionByBlockHashAndIndexScenarios,
		methods.MethodGetStorageAt:                      t09GetStorageAtScenarios,
		methods.MethodGetCode:                           t09GetCodeScenarios,
		methods.MethodCall:                              t09CallScenarios,
		methods.MethodEstimateGas:                       t09EstimateGasScenarios,
		methods.MethodGetLogs:                           t09GetLogsScenarios,
		methods.MethodFeeHistory:                        t09FeeHistoryScenarios,
		methods.MethodGasPrice:                          t09GasPriceScenarios,
		methods.MethodMaxPriorityFeePerGas:              t09MaxPriorityFeePerGasScenarios,
		methods.MethodBlobBaseFee:                       t09BlobBaseFeeScenarios,
		methods.MethodBlockNumber:                       t09BlockNumberScenarios,
		methods.MethodCreateAccessList:                  t09CreateAccessListScenarios,
		methods.MethodSimulateV1:                        t09SimulateV1Scenarios,
		methods.MethodPeerCount:                         t09PeerCountScenarios,
		methods.MethodSyncing:                           t09SyncingScenarios,
		methods.MethodNetVersion:                        t09NetVersionScenarios,
		methods.MethodListening:                         t09ListeningScenarios,
	}
	for _, method := range methods.RegisteredNames() {
		run, ok := suites[method]
		if !ok {
			t.Errorf("registered method %q has no scenario suite or is registered twice", method)
			continue
		}
		delete(suites, method)
		t.Run(method, func(t *testing.T) {
			required := t09ScenarioNames
			if method == methods.MethodBlockNumber {
				required = []string{"all-agree", "staggered", "single-ahead", "insufficient", "malformed-reference"}
			}
			suite := t09ScenarioSuite{method: method, remaining: make(map[string]bool, len(required))}
			for _, name := range required {
				suite.remaining[name] = true
			}
			run(t, suite)
			for name := range suite.remaining {
				t.Errorf("missing scenario %q", name)
			}
		})
	}
	for method := range suites {
		t.Errorf("scenario suite names unregistered method %q", method)
	}
}

func t09ChainIDScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	mc := t09MethodCase{Typed: t09TypedChainID, TypedWant: t09TypedWantBig}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, ValueExact: `"0x1"`, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Representative: 0, Faults: 1, SourceFaults: []int{4}, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1, TypedErr: rpc.ErrNoValidResponse}},
		{Scenario: "pending-local", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, CheckNoPending: true, Note: "eth_chainId has no block parameter, so no pending form exists"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09GetBlockByHashScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	null := json.RawMessage(`null`)
	mc := t09MethodCase{Params: row.params, Typed: t09TypedBlockByHash, TypedWant: t09TypedWantBlock}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Faults: 2, SourceFaults: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, Note: "a different block cannot satisfy the requested hash; the dissent is an admission fault, not a legal Reject"}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, null, null, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{2, 3}, Reject: []int{0, 1}, Faults: 1, SourceFaults: []int{4}, Representative: 2, ValueFrom: 2, TypedFrom: -1, Note: "the requested block and absence are legal answers; equal-size clusters use canonical byte order, where null sorts before the complete object"}},
		{Scenario: "notfound", Answers: t09Repeat(null, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1, TypedErr: rpc.ErrNotFound}},
		{Scenario: "pending-local", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, CheckNoPending: true, Note: "hash-addressed read has no pending form"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09GetBlockByNumberScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	null := json.RawMessage(`null`)
	mc := t09MethodCase{Params: row.params, Typed: t09TypedBlockByNumber, TypedWant: t09TypedWantBlock}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(null, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1, TypedErr: rpc.ErrNotFound}},
		{Scenario: "pending-local", Params: []any{"pending", true}, Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, TypedWantHeader: true, PreparedPending: true, Note: "pending stays node-local; the typed adapter rejects -1 while the generic Call decision value decodes the header"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09GetBalanceScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	// A conflict value whose canonical spelling sorts after a, so the 2|2
	// tie-break is predictable and the a-cluster is the one retained.
	conflictOther := json.RawMessage(`"0x65"`)
	mc := t09MethodCase{Params: row.params, Typed: t09TypedBalance, TypedWant: t09TypedWantBig}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, conflictOther, conflictOther, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1, TypedErr: rpc.ErrNoValidResponse}},
		{Scenario: "pending-local", Params: []any{t09Address, "pending"}, Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true, Note: "no adapter method expresses pending; the generic Call decision value carries the selected wire object"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09GetTransactionReceiptScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	// gasUsed sorts after the canonical answer, so a 2|2 tie retains the
	// a-cluster deterministically.
	b = t09SetField(t, b, "gasUsed", "0x9999")
	mc := t09MethodCase{Params: row.params, Typed: t09TypedReceipt, TypedWant: t09TypedWantReceipt}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1, TypedErr: rpc.ErrNotFound}},
		{Scenario: "pending-local", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, CheckNoPending: true, Note: "receipt is addressed by transaction hash; no pending block parameter exists"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09GetTransactionByHashScenarios(t *testing.T, suite t09ScenarioSuite) {
	chain := t09NewChain(t)
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	pending := chain.txObject(false, "", 0, 0)
	mc := t09MethodCase{Params: row.params, Typed: t09TypedTransaction, TypedWant: t09TypedWantTransaction}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1, TypedErr: rpc.ErrNotFound}},
		{Scenario: "pending-local", Params: row.params, Answers: t09Repeat(pending, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, Note: "a pending transaction is still content-addressed and corroborated; the typed adapter reports pending=true"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09GetBlockReceiptsScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	// gasUsed sorts after the canonical answer, so a 2|2 tie retains the
	// a-cluster deterministically.
	b = t09SetNestedField(t, b, 0, "gasUsed", "0x9999")
	mc := t09MethodCase{Params: row.params, Typed: t09TypedBlockReceipts, TypedWant: t09TypedWantReceipts}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1, TypedErr: rpc.ErrNotFound}},
		{Scenario: "pending-local", Params: []any{"pending"}, Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInvalidRequest}, Participants: 0, Faults: 0, Representative: -1, ValueFrom: -1, TypedFrom: -1, NoProvider: true, Note: "rejected locally before any provider or anchor call"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09GetTransactionCountScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	mc := t09MethodCase{Params: row.params, Typed: t09TypedNonce, TypedWant: t09TypedWantQuantity}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1, TypedErr: rpc.ErrNoValidResponse}},
		{Scenario: "pending-local", Params: []any{t09Address, "pending"}, Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09GetBlockTransactionCountByHashScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	null := json.RawMessage(`null`)
	mc := t09MethodCase{Params: row.params, Typed: t09TypedTransactionCount, TypedWant: t09TypedWantQuantity}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(null, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: -1, ValueExact: "null", TypedFrom: -1, TypedErr: rpc.ErrNotFound}},
		{Scenario: "pending-local", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, CheckNoPending: true, Note: "hash-addressed count has no pending form"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09GetBlockTransactionCountByNumberScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	mc := t09MethodCase{Params: row.params, Typed: t09TypedPendingTransactionCount, TypedWant: t09TypedWantQuantity}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Faults: 1, SourceFaults: []int{4}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1, TypedErr: rpc.ErrNoValidResponse}},
		{Scenario: "pending-local", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true}},
	})
}

func t09GetTransactionByBlockHashAndIndexScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	mc := t09MethodCase{Params: row.params, Typed: t09TypedTransactionInBlock, TypedWant: t09TypedWantTransaction}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1, TypedErr: rpc.ErrNotFound}},
		{Scenario: "pending-local", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, CheckNoPending: true}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09GetStorageAtScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	mc := t09MethodCase{Params: row.params, Typed: t09TypedStorage, TypedWant: t09TypedWantBytes}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1, TypedErr: rpc.ErrNoValidResponse}},
		{Scenario: "pending-local", Params: []any{t09Address, t09StorageKey, "pending"}, Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09GetCodeScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	mc := t09MethodCase{Params: row.params, Typed: t09TypedCode, TypedWant: t09TypedWantBytes}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1, TypedErr: rpc.ErrNoValidResponse}},
		{Scenario: "pending-local", Params: []any{t09Address, "pending"}, Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09CallScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a := row.variants[0]
	// Sorts after the canonical answer, so a 2|2 tie retains the a-cluster.
	b := json.RawMessage(`"0xdeadbf00"`)
	exec := func(support, reject []int, returned bool) []t09DimensionWant {
		return []t09DimensionWant{{Name: "execution", Support: support, Reject: reject, Returned: returned}}
	}
	mc := t09MethodCase{Params: row.params, Typed: t09TypedCall, TypedWant: t09TypedWantBytes}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, Dimensions: exec([]int{0, 1, 2, 3, 4}, nil, true)}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, Dimensions: exec([]int{0, 1, 2}, []int{3, 4}, true)}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, Dimensions: exec([]int{0, 1, 2, 3}, []int{4}, true)}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, Dimensions: exec([]int{0, 1, 2, 3}, nil, true)}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning execution 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1, Dimensions: exec([]int{0, 1}, []int{2, 3}, false)}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1, TypedErr: rpc.ErrNoValidResponse}},
		{Scenario: "pending-local", Params: []any{map[string]any{"to": t09Address}, "pending"}, Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning execution 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1, Dimensions: exec([]int{0, 1}, nil, false)}},
	})
}

func t09EstimateGasScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b, c := row.variants[0], row.other, json.RawMessage(`"0x520a"`)
	mc := t09MethodCase{Params: row.params, Typed: t09TypedEstimateGas, TypedWant: t09TypedWantQuantity}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, c}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{2, 3}, Reject: []int{0, 1, 4}, Representative: 2, ValueFrom: 2, TypedFrom: 2, Note: "lower median of five samples is the middle value, not the modal value"}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1, TypedErr: rpc.ErrNoValidResponse}},
		{Scenario: "pending-local", Params: []any{map[string]any{"to": t09Address}, "pending"}, Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, Note: "median is not gated by the corroboration floor"}},
	})
}

func t09GetLogsScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	// The data word sorts after the canonical answer, so a 2|2 tie retains
	// the a-cluster deterministically.
	b = t09SetNestedField(t, b, 0, "data", "0x0100")
	mc := t09MethodCase{Params: row.params, Typed: t09TypedLogs, TypedWant: t09TypedWantLogs}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`[]`), t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, Note: "an empty array is a legal answer; JSON null is malformed and is covered separately"}},
		{Scenario: "pending-local", Params: []any{map[string]any{"fromBlock": "pending", "toBlock": "0x10"}}, Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInvalidRequest}, Participants: 0, Faults: 0, Representative: -1, ValueFrom: -1, TypedFrom: -1, NoProvider: true, Note: "range pending is rejected locally before any provider or anchor call"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09FeeHistoryScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	// Rewards may differ without contradicting the header-committed ratio.
	mc := t09MethodCase{Params: row.params, Typed: t09TypedFeeHistory, TypedWant: t09TypedWantFee}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1, TypedErr: rpc.ErrNoValidResponse}},
		{Scenario: "pending-local", Params: []any{uint64(2), "pending", []float64{50}}, Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true, Note: "the root FeeHistory wrapper has no pending form; the generic Call decision value carries the selected wire object"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09GasPriceScenarios(t *testing.T, suite t09ScenarioSuite) {
	a, b, c := json.RawMessage(`"0x3b9aca00"`), json.RawMessage(`"0x3b9aca01"`), json.RawMessage(`"0x3b9aca02"`)
	mc := t09MethodCase{Typed: t09TypedGasPrice, TypedWant: t09TypedWantBig}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, c}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{2, 3}, Reject: []int{0, 1, 4}, Representative: 2, ValueFrom: 2, TypedFrom: 2, Note: "lower median is the middle value, not the modal value"}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1, TypedErr: rpc.ErrNoValidResponse}},
		{Scenario: "pending-local", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, CheckNoPending: true, Note: "eth_gasPrice has no block parameter"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, Note: "median is not gated by the corroboration floor"}},
	})
}

func t09MaxPriorityFeePerGasScenarios(t *testing.T, suite t09ScenarioSuite) {
	a, b, c := json.RawMessage(`"0x5f5e100"`), json.RawMessage(`"0x5f5e101"`), json.RawMessage(`"0x5f5e102"`)
	mc := t09MethodCase{Typed: t09TypedMaxPriorityFee, TypedWant: t09TypedWantBig}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, c}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{2, 3}, Reject: []int{0, 1, 4}, Representative: 2, ValueFrom: 2, TypedFrom: 2, Note: "lower median is the middle value, not the modal value"}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1, TypedErr: rpc.ErrNoValidResponse}},
		{Scenario: "pending-local", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, CheckNoPending: true, Note: "eth_maxPriorityFeePerGas has no block parameter"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, Note: "median is not gated by the corroboration floor"}},
	})
}

func t09BlobBaseFeeScenarios(t *testing.T, suite t09ScenarioSuite) {
	a, b, c := json.RawMessage(`"0x1"`), json.RawMessage(`"0x2"`), json.RawMessage(`"0x3"`)
	mc := t09MethodCase{Typed: t09TypedBlobBaseFee, TypedWant: t09TypedWantBig}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, c}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{2, 3}, Reject: []int{0, 1, 4}, Representative: 2, ValueFrom: 2, TypedFrom: 2, Note: "lower median is the middle value, not the modal value"}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1, TypedErr: rpc.ErrNoValidResponse}},
		{Scenario: "pending-local", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, CheckNoPending: true, Note: "eth_blobBaseFee has no block parameter"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, Note: "median is not gated by the corroboration floor"}},
	})
}

// BlockNumber is a projection of the frozen common reference, so provider
// scalar median/mutation scenarios no longer describe its acceptance model.
func t09BlockNumberScenarios(t *testing.T, suite t09ScenarioSuite) {
	for _, tc := range []struct {
		Scenario string
		heights  []uint64
		want     uint64
		broken   int
		slow     int
	}{
		{Scenario: "all-agree", heights: []uint64{16, 16, 16}, want: 16, slow: -1},
		{Scenario: "staggered", heights: []uint64{18, 17, 16}, want: 17, slow: 2},
		{Scenario: "single-ahead", heights: []uint64{24, 16, 16}, want: 16, slow: 0},
		{Scenario: "insufficient", heights: []uint64{16, 16, 16}, broken: 2, slow: -1},
		{Scenario: "malformed-reference", heights: []uint64{16, 16, 16}, broken: 3, slow: -1},
	} {
		suite.run(t, tc.Scenario, func(t *testing.T) {
			client, nodes := fleet(t, 1, 0, len(tc.heights))
			chain := commonHeads(t, nodes, tc.heights)
			for _, node := range nodes {
				node.ReturnRaw(suite.method, json.RawMessage(`"0xgarbage"`))
			}
			if tc.slow >= 0 {
				nodes[tc.slow].Hang(methods.MethodGetBlockByNumber, time.Second)
			}
			for i := range tc.broken {
				nodes[i].ReturnRaw(methods.MethodGetBlockByNumber, json.RawMessage(`{"number":"0x10","hash":"0x01"}`))
			}
			ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
			defer cancel()
			value, result, err := client.BlockNumber(ctx)
			if tc.broken > 0 {
				if err == nil || value != 0 || result.Decision == nil || result.Decision.Reference == nil || len(result.Decision.Reference.Participants) != 3 {
					t.Fatalf("unproven reference yielded height: %d %+v %v", value, result, err)
				}
			} else {
				d := result.Decision
				if err != nil || value != tc.want || d == nil || d.Status != rpc.Corroborated || d.Reference == nil || d.Reference.Hash != chain[tc.want].Hash().Hex() || d.Reference.Height != tc.want || len(d.Reference.Support) < 2 {
					t.Fatalf("projection=%d result=%+v err=%v", value, result, err)
				}
				rawResult, rawErr := client.Call(ctx, suite.method)
				raw := rawResult.Decision.Value
				if rawErr != nil || string(raw) != fmt.Sprintf(`"0x%x"`, tc.want) || rawResult.Decision.Status != rpc.Corroborated {
					t.Fatalf("raw/typed mismatch: %s %+v %v", raw, rawResult, rawErr)
				}
			}
			for _, node := range nodes {
				if countMethod(node.Calls(), suite.method) != 0 {
					t.Fatal("unbound scalar RPC was queried")
				}
			}
		})
	}
}

func t09CreateAccessListScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	mc := t09MethodCase{Params: row.params, Typed: t09TypedAccessList, TypedWant: t09TypedWantAccess}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1, TypedErr: rpc.ErrNoValidResponse}},
		{Scenario: "pending-local", Params: []any{map[string]any{"to": t09Address}, "pending"}, Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09SimulateV1Scenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a, b := row.variants[0], row.other
	mc := t09MethodCase{Params: row.params, Typed: t09TypedSimulate, TypedWant: t09TypedWantSimulate}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1, TypedErr: rpc.ErrNoValidResponse}},
		{Scenario: "pending-local", Params: []any{map[string]any{"blockStateCalls": []any{map[string]any{}}}, "pending"}, Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, PreparedPending: true}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09PeerCountScenarios(t *testing.T, suite t09ScenarioSuite) {
	a, b, c := json.RawMessage(`"0x5"`), json.RawMessage(`"0x6"`), json.RawMessage(`"0x7"`)
	mc := t09MethodCase{Typed: t09TypedPeerCount, TypedWant: t09TypedWantQuantity}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, Note: "the first healthy source is the observation; later answers are not Reject"}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Faults: 1, SourceFaults: []int{4}, Representative: -1, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, c}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`"0x0"`), t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, Note: "zero peers is a legal local answer; JSON null is rejected by the normalizer and covered separately"}},
		{Scenario: "pending-local", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, CheckNoPending: true, Note: "net_peerCount has no block parameter and is inherently node-local"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: -1, ValueFrom: 0, TypedFrom: 0}},
	})
}

func t09SyncingScenarios(t *testing.T, suite t09ScenarioSuite) {
	row := t09FieldRowFor(t, suite.method)
	a := row.variants[0]
	mc := t09MethodCase{Typed: t09TypedSyncing, TypedWant: t09TypedWantSync}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, Note: "the only other legal shape is the progress object, which T09 does not synthesize; local selection ignores later answers"}},
		{Scenario: "outlier", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Faults: 1, SourceFaults: []int{4}, Representative: -1, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, Note: "no second legal shape is synthesized; the local answer is not compared"}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`false`), t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, Note: "false means fully synced; JSON null is rejected by the shape gate and covered separately"}},
		{Scenario: "pending-local", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, CheckNoPending: true, Note: "eth_syncing has no block parameter and is inherently node-local"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: -1, ValueFrom: 0, TypedFrom: 0}},
	})
}

func t09NetVersionScenarios(t *testing.T, suite t09ScenarioSuite) {
	a, b := json.RawMessage(`"1"`), json.RawMessage(`"2"`)
	mc := t09MethodCase{Typed: t09TypedNetVersion, TypedWant: t09TypedWantDecimal}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, ValueExact: `"1"`, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2}, Reject: []int{3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Reject: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Faults: []int{4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrConflict}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Reject: []int{2, 3}, Faults: 1, SourceFaults: []int{4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`null`), t09MatrixN), Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1, TypedErr: rpc.ErrNoValidResponse}},
		{Scenario: "pending-local", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Corroborated, Participants: 5, Support: []int{0, 1, 2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: 0, CheckNoPending: true, Note: "net_version has no block parameter"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrInsufficientSupport}, ErrText: "required support 3, winning cluster 2 of 5", Participants: 5, Support: []int{0, 1}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: 0, ValueFrom: 0, TypedFrom: -1}},
	})
}

func t09ListeningScenarios(t *testing.T, suite t09ScenarioSuite) {
	a, b := json.RawMessage(`true`), json.RawMessage(`false`)
	boolText := func(t *testing.T, raw json.RawMessage) string {
		t.Helper()
		var value bool
		if err := json.Unmarshal(raw, &value); err != nil {
			t.Fatalf("decode expected listening: %v", err)
		}
		return fmt.Sprint(value)
	}
	mc := t09MethodCase{Typed: t09TypedListening, TypedWant: boolText}
	suite.runRows(t, mc, []t09Row{
		{Scenario: "all-agree", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "minority-dissent", Answers: []json.RawMessage{a, a, a, b, b}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "outlier", Answers: []json.RawMessage{a, a, a, a, b}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "single-fault", Answers: t09Repeat(a, t09MatrixN), Faults: []int{4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Faults: 1, SourceFaults: []int{4}, Representative: -1, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "all-fault", Faults: []int{0, 1, 2, 3, 4}, Want: t09Want{Status: rpc.Unknown, ErrIs: []error{rpc.ErrNoValidResponse}, Participants: 5, Faults: 5, SourceFaults: []int{0, 1, 2, 3, 4}, Representative: -1, ValueFrom: -1, TypedFrom: -1}},
		{Scenario: "conflict", Answers: []json.RawMessage{a, a, b, b, a}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0}},
		{Scenario: "notfound", Answers: t09Repeat(json.RawMessage(`false`), t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, Note: "false is a legal local answer; JSON null is rejected by the shape gate and covered separately"}},
		{Scenario: "pending-local", Answers: t09Repeat(a, t09MatrixN), Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Representative: -1, ValueFrom: 0, TypedFrom: 0, CheckNoPending: true, Note: "net_listening has no block parameter and is inherently node-local"}},
		{Scenario: "quorum-boundary", Answers: t09Repeat(a, t09MatrixN), Faults: []int{2, 3, 4}, Want: t09Want{Status: rpc.Selected, Participants: 5, Support: []int{0}, Faults: 3, SourceFaults: []int{2, 3, 4}, Representative: -1, ValueFrom: 0, TypedFrom: 0}},
	})
}

// TestVerificationMethodScenarioLocalShapeRejection pins the boundary between a legal local zero and
// an illegal JSON null for the three upstream-local methods.
func TestVerificationMethodScenarioLocalShapeRejection(t *testing.T) {
	for _, tc := range []struct {
		method string
		typed  func(*testing.T, *t09Fleet, []any) (string, error)
	}{
		{methods.MethodPeerCount, t09TypedPeerCount},
		{methods.MethodSyncing, t09TypedSyncing},
		{methods.MethodListening, t09TypedListening},
	} {
		t.Run(tc.method, func(t *testing.T) {
			fleet := t09NewFleet(t, t09MatrixN)
			for _, node := range fleet.nodes {
				node.ReturnRaw(tc.method, json.RawMessage(`null`))
			}
			decision, err := callDecision(fleet.client.Call(fleet.context(t), tc.method))
			if !errors.Is(err, rpc.ErrNoValidResponse) || decision.Status != rpc.Unknown || len(decision.Value) != 0 {
				t.Fatalf("null local answer = status %v value %s err %v", decision.Status, decision.Value, err)
			}
			if len(decision.Faults) != t09MatrixN || len(decision.Support) != 0 || len(decision.Reject) != 0 {
				t.Fatalf("null local faults/support/reject = %d/%v/%v", len(decision.Faults), decision.Support, decision.Reject)
			}
		})
	}
}

// TestVerificationMethodScenarioGetLogsNullIsMalformed separates an empty result from JSON null:
// empty logs are legal, null is an admission fault on every source.
func TestVerificationMethodScenarioGetLogsNullIsMalformed(t *testing.T) {
	fleet := t09NewFleet(t, t09MatrixN)
	for _, node := range fleet.nodes {
		node.ReturnRaw(methods.MethodGetLogs, json.RawMessage(`null`))
	}
	decision, err := callDecision(fleet.client.Call(fleet.context(t), methods.MethodGetLogs, map[string]any{"blockHash": t09AnchorHash}))
	if !errors.Is(err, rpc.ErrNoValidResponse) || decision.Status != rpc.Unknown || len(decision.Value) != 0 {
		t.Fatalf("null logs = status %v value %s err %v", decision.Status, decision.Value, err)
	}
	if len(decision.Faults) != t09MatrixN || len(decision.SourceFaults) != t09MatrixN {
		t.Fatalf("null logs faults = %d/%d, want one per source", len(decision.Faults), len(decision.SourceFaults))
	}
}

// t09CallRevertDimensionMatrix keeps eth_call's second dimension in the
// matrix: three sources carry the same data, two omit it. An observed
// omission abstains. The data is returned when all three concrete votes arrive.
func TestVerificationMethodScenarioCallRevertDimensions(t *testing.T) {
	fleet := t09NewFleet(t, t09MatrixN)
	for i, node := range fleet.nodes {
		if i < 3 {
			node.FailWithData(methods.MethodCall, 3, "execution reverted", json.RawMessage(`"0xdead"`), true)
		} else {
			node.FailWithData(methods.MethodCall, 3, "execution reverted", nil, false)
		}
	}
	decision, err := callDecision(fleet.client.Call(fleet.context(t), methods.MethodCall,
		map[string]any{"to": t09Address}, fmt.Sprintf("0x%x", t09AnchorHeight)))
	if err != nil {
		t.Fatal(err)
	}
	if decision.Status != rpc.Corroborated || decision.Revert == nil || decision.Adjudication.Required != 3 || len(decision.Faults) != 0 {
		t.Fatalf("revert decision = %+v", decision)
	}
	if len(decision.Dimensions) != 2 {
		t.Fatalf("dimensions = %+v", decision.Dimensions)
	}
	execution, data := decision.Dimensions[0], decision.Dimensions[1]
	if execution.Name != "execution" || len(execution.Support) != t09ObservedCount(t, decision, t09MatrixN) || len(execution.Reject) != 0 || !execution.Returned {
		t.Fatalf("execution dimension = %+v", execution)
	}
	t09AssertSourceRefs(t, "call revert", "execution support", execution.Support, fleet, t09ObservedIndices(decision, fleet, t09AllIndices(t09MatrixN)))
	support := t09ObservedIndices(decision, fleet, []int{0, 1, 2})
	abstain := t09ObservedIndices(decision, fleet, []int{3, 4})
	returned := len(support) == 3
	wantValue := `{}`
	if returned {
		wantValue = `{"data":"0xdead"}`
	}
	if data.Name != "data" || len(data.Reject) != 0 || data.Returned != returned || string(decision.Value) != wantValue {
		t.Fatalf("data dimension = %+v, value = %s, want %s", data, decision.Value, wantValue)
	}
	t09AssertSourceRefs(t, "call revert", "data support", data.Support, fleet, support)
	t09AssertSourceRefs(t, "call revert", "data abstain", data.Abstain, fleet, abstain)
}

// TestVerificationQuorumFloorInterlock pins the floor behavior from both sides at the
// fixed N=5 basis. It computes the expected quorum independently of
// rpc.Corroboration.Required, then proves that two supporters conflict while
// three corroborate, so a floor regression cannot hide behind error text.
func TestVerificationQuorumFloorInterlock(t *testing.T) {
	want := t09MatrixN/2 + 1
	if want < t09MatrixFloor {
		want = t09MatrixFloor
	}
	if got := t09MatrixQuorum(); got != want {
		t.Fatalf("quorum for N=%d floor=%d = %d, want %d", t09MatrixN, t09MatrixFloor, got, want)
	}
	answer := json.RawMessage(`"0x1"`)
	below := t09NewFleet(t, t09MatrixN)
	below.nodes[0].ReturnRaw(methods.MethodChainID, answer)
	below.nodes[1].ReturnRaw(methods.MethodChainID, answer)
	for _, index := range []int{2, 3, 4} {
		below.failHTTP(methods.MethodChainID, index)
	}
	decision, err := callDecision(below.client.Call(below.context(t), methods.MethodChainID))
	if !errors.Is(err, rpc.ErrInsufficientSupport) || decision.Status != rpc.Unknown {
		t.Fatalf("two supporters = status %v err %v, want conflict", decision.Status, err)
	}
	// The public value is cleared on the aggregation failure (decision 0066);
	// the two supporters stay on the source tables.
	if len(decision.Support) != 2 || decision.Value != nil {
		t.Fatalf("two supporters = support %d value %s, want 2 and a cleared public value", len(decision.Support), decision.Value)
	}
	if err == nil || !strings.Contains(err.Error(), "required support 3") {
		t.Fatalf("two supporters error = %v, want the actual quorum", err)
	}

	at := t09NewFleet(t, t09MatrixN)
	for _, index := range []int{0, 1, 2} {
		at.nodes[index].ReturnRaw(methods.MethodChainID, answer)
	}
	for _, index := range []int{3, 4} {
		at.failHTTP(methods.MethodChainID, index)
	}
	decision, err = callDecision(at.client.Call(at.context(t), methods.MethodChainID))
	if err != nil || decision.Status != rpc.Corroborated {
		t.Fatalf("three supporters = status %v err %v, want corroborated", decision.Status, err)
	}
	if len(decision.Support) != 3 || string(decision.Value) != `"0x1"` {
		t.Fatalf("three supporters = support %d value %s", len(decision.Support), decision.Value)
	}
}

// TestVerificationAnchorSeam exercises the moving-tag production seam once, outside
// the per-method matrix: eth_getBalance("latest") first resolves a corroborated
// head through eth_getBlockByNumber, then all five sources are asked for the
// same rewritten hash. Explicit-reference rows do not contact the anchor.
func TestVerificationAnchorSeam(t *testing.T) {
	chain := t09NewChain(t)
	block, hash := chain.block(t09AnchorHeight, 1_700_000_000, 21_000)
	fleet := t09NewFleet(t, t09MatrixN)
	for _, node := range fleet.nodes {
		node.ReturnRaw(methods.MethodGetBlockByNumber, block)
		node.ReturnRaw(methods.MethodGetBalance, json.RawMessage(`"0x64"`))
	}
	decision, err := callDecision(fleet.client.Call(fleet.context(t), methods.MethodGetBalance, t09Address, "latest"))
	if err != nil {
		t.Fatalf("anchor seam: %v", err)
	}
	if decision.Status != rpc.Corroborated || len(decision.Support) != t09ObservedCount(t, decision, t09MatrixN) {
		t.Fatalf("anchor seam: decision = %+v", decision)
	}
	if decision.BlockRef != hash {
		t.Fatalf("anchor seam: block ref = %q, want %q", decision.BlockRef, hash)
	}
	if decision.Prepared == nil || len(decision.Prepared.Params) == 0 {
		t.Fatalf("anchor seam: prepared = %+v", decision.Prepared)
	}
	var prepared []any
	if err := json.Unmarshal(decision.Prepared.Params, &prepared); err != nil || len(prepared) != 2 {
		t.Fatalf("anchor seam: prepared params %s: %v", decision.Prepared.Params, err)
	}
	if obj, ok := prepared[1].(map[string]any); !ok || obj["blockHash"] != hash {
		t.Fatalf("anchor seam: rewritten param = %#v, want %q", prepared[1], hash)
	}
	if got := fleet.calls(methods.MethodGetBlockByNumber); got < t09MatrixN/2+1 || got > t09MatrixN {
		t.Fatalf("anchor seam: %d anchor calls, want %d", got, t09MatrixN)
	}
	if got := fleet.calls(methods.MethodGetBalance); got < t09MatrixN/2+1 || got > t09MatrixN {
		t.Fatalf("anchor seam: %d subject calls, want %d", got, t09MatrixN)
	}
	value, err := t09DecodeBig(decision.Value)
	if err != nil || value != "100" {
		t.Fatalf("anchor seam: Value = %s (%v), want 100", decision.Value, err)
	}
}
