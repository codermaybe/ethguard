package ethguard_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

func TestPendingTransactionCountPreservesNativeUintWidth(t *testing.T) {
	for _, test := range []struct {
		name string
		wire string
		want uint
		fail bool
	}{
		{name: "zero", wire: "0x0"},
		{name: "maximum", wire: "0x" + strconv.FormatUint(uint64(^uint(0)), 16), want: ^uint(0)},
		{name: "overflow", wire: "0x1" + strings.Repeat("0", strconv.IntSize/4), fail: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, nodes := fleet(t, 1)
			nodes[0].Return(methods.MethodGetBlockTransactionCountByNumber, test.wire)
			count, result, err := client.PendingTransactionCount(context.Background())
			if result.Err != err || result.Decision == nil { //nolint:errorlint // The result must retain the exact error returned to the caller.
				t.Fatalf("pending count lost native conclusion or evidence: %+v, %v", result, err)
			}
			if test.fail {
				if count != 0 || !errors.Is(err, ethguard.ErrMalformedResponse) {
					t.Fatalf("overflow = %d, %v", count, err)
				}
			} else if err != nil || count != test.want {
				t.Fatalf("pending count = %d, %v; want %d", count, err, test.want)
			}
		})
	}
}
func TestTransactionCountCorroborates(t *testing.T) {
	client, nodes := fleet(t, 3)
	for _, node := range nodes {
		node.Return(methods.MethodGetBlockTransactionCountByHash, "0x2")
	}
	ctx := context.Background()
	hash := ethapi.Hash("0x" + strings.Repeat("0", 62) + "11")
	count, result, err := client.TransactionCount(ctx, hash)
	if err != nil || count != 2 || result.Decision == nil || result.Decision.Status != rpc.Corroborated {
		t.Fatalf("root TransactionCount = %d, result=%+v, err=%v", count, result, err)
	}

}

func TestTransactionCountNullMapsToNotFound(t *testing.T) {
	client, nodes := fleet(t, 3)
	for _, node := range nodes {
		node.Return(methods.MethodGetBlockTransactionCountByHash, nil)
	}
	hash := ethapi.Hash("0x" + strings.Repeat("0", 62) + "22")
	count, result, err := client.TransactionCount(context.Background(), hash)
	if count != 0 || result.Decision == nil || !errors.Is(err, ethguard.ErrNotFound) {
		t.Fatalf("root null TransactionCount = %d, result=%+v, err=%v", count, result, err)
	}

}

func TestTransactionCountMultiSourceConflictKeepsEvidence(t *testing.T) {
	client, nodes := fleet(t, 2)
	nodes[0].Return(methods.MethodGetBlockTransactionCountByHash, "0x1")
	nodes[1].Return(methods.MethodGetBlockTransactionCountByHash, "0x2")

	count, result, err := client.TransactionCount(context.Background(), ethapi.Hash("0x"+strings.Repeat("0", 62)+"23"))
	if count != 0 || !errors.Is(err, ethguard.ErrConflict) || result.Decision == nil {
		t.Fatalf("conflict = count:%d result:%+v err:%v", count, result, err)
	}
	if result.Decision.Status != rpc.Unknown || len(result.Decision.Support) != 1 || len(result.Decision.Reject) != 1 {
		t.Fatalf("conflict decision = %+v, want unknown with one support and one reject", result.Decision)
	}
	if result.Decision.Support[0].ID == "" || result.Decision.Reject[0].ID == "" || result.Decision.Support[0].ID == result.Decision.Reject[0].ID {
		t.Fatalf("conflict sources = support:%+v reject:%+v", result.Decision.Support, result.Decision.Reject)
	}
}

func TestTransactionCountMultiSourceMalformedFailsWithoutValue(t *testing.T) {
	client, nodes := fleet(t, 3)
	for _, node := range nodes {
		node.ReturnRaw(methods.MethodGetBlockTransactionCountByHash, []byte(`"not-a-quantity"`))
	}

	count, result, err := client.TransactionCount(context.Background(), ethapi.Hash("0x"+strings.Repeat("0", 62)+"24"))
	if count != 0 || !errors.Is(err, ethguard.ErrNoValidResponse) || result.Decision == nil {
		t.Fatalf("malformed = count:%d result:%+v err:%v", count, result, err)
	}
	requireMalformedTransactionCountEvidence(t, client, result, 2)
}

func requireMalformedTransactionCountEvidence(t *testing.T, client *ethguard.Client, result ethguard.CallResult, required int) {
	t.Helper()
	d := result.Decision
	if d == nil || d.Status != rpc.Unknown || len(d.Value) != 0 || len(d.Support) != 0 || len(d.Reject) != 0 || d.Extensions != nil || d.Adjudication.Basis != 3 || d.Adjudication.Required != required || len(d.Participants) != 3 || len(d.Sources) != 3 || len(d.Faults) != 3 || len(d.SourceFaults) != 3 || len(d.CollectionFaults) != 0 {
		t.Fatalf("malformed count lost its fixed source basis or fault attribution: %+v", d)
	}
	seen := make(map[string]bool)
	for _, source := range d.Sources {
		if source.Source.ID == "" || seen[source.Source.ID] || !source.Attempted || source.Exchange.Progress != rpc.ExchangeCompleted || source.Exchange.Cause != nil || source.Answer.Kind != rpc.AnswerResult || source.Answer.Interpretation.State != rpc.InterpretationRejected || !errors.Is(source.Answer.Interpretation.Cause, rpc.ErrMalformedResponse) || source.Relation != rpc.VerdictUnusable {
			t.Fatalf("malformed count changed provider response facts: %+v", source)
		}
		seen[source.Source.ID] = true
	}
	for _, fault := range d.SourceFaults {
		if !seen[fault.Source.ID] || !errors.Is(fault.Err, rpc.ErrMalformedResponse) {
			t.Fatalf("malformed count fault lacks its rejected source: %+v", fault)
		}
	}
	for _, source := range client.Sources() {
		if source.Health.Failures != 1 || source.Health.RequestInFlight != 0 {
			t.Fatalf("malformed provider response was treated as a local refusal: %+v", source)
		}
	}
}
