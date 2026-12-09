package subscription

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/verification/testkit/protocoloracle"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/core/types"
)

func TestContentControlledResolverAdmitsWithAllCandidatesResident(t *testing.T) {
	block := makeLogsBlock(t, nil, 100, 1, 1)
	head := protocoloracle.Header(t, block.head)
	txs, err := verifyBlockTransactions(t.Context(), head, block.block, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw := logsJSON(t, block.receipts)
	value, err := proveSelectedReceipts(head, txs, []int{0}, raw)
	if err != nil {
		t.Fatal(err)
	}
	result, err := adjudication.NewCanonicalResult(value, nil)
	if err != nil {
		t.Fatal(err)
	}
	budget := NewMemoryBudget(8 << 20)
	resources := &headResourceFixture{t: t}
	specs, err := ContentResourceSpecs(16384, 16384, 3)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := resources.Prepare(specs.Resolve)
	if err != nil {
		t.Fatal(err)
	}
	answers := make([]receiptContentResult, 3)
	for i := range answers {
		id := fmt.Sprintf("source-%d", i)
		held, err := budget.Reserve(uint64(len(raw))*subscriptionRetainedMultiplier + 4096)
		if err != nil {
			t.Fatal(err)
		}
		answers[i] = receiptContentResult{canonical: result, release: held, supplier: ObjectSupplier{Epoch: SourceEpoch{SourceID: id}}, observation: rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: id}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}}}
	}
	before := budget.Used()
	resources.await = func(r *headRoundFixture) error {
		if budget.Used() != before || resources.active.Load() != 0 {
			t.Error("candidate ownership or previous A was lost before resolve")
		}
		return nil
	}
	s := &ReceiptsSubscription{contentSubscription: &contentSubscription[ReceiptsEvent]{life: t.Context(), budget: budget, rounds: &contentRounds{resolve: prepared}}, rule: adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}, resolver: adjudication.CanonicalStrict(adjudication.RuleCompareMethodSpecific)}
	values, support, hold, err := s.resolveReceiptAnswers(t.Context(), answers, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != 1 || len(support.Suppliers) != 3 || resources.active.Load() != 0 || resources.processing.Load() != 0 || budget.Used() <= before {
		t.Fatal("resolver did not transfer independent typed winner")
	}
	for _, answer := range answers {
		answer.release()
	}
	if budget.Used() == 0 {
		t.Fatal("typed winner lost its owner with candidates")
	}
	hold()
	if budget.Used() != 0 {
		t.Fatal("resolver ownership leaked")
	}
}

func controlledLogsFixture(t *testing.T, resources *headResourceFixture, policy LogsSubscriptionPolicy, lookup func(context.Context, string, ...any) (json.RawMessage, error)) (*LogsSubscription, *newHeadTestFeed) {
	t.Helper()
	source, feed := newHeadSource("controlled")
	s, err := NewLogs(t.Context(), t.Context(), func() ([]Source, error) { return []Source{&headLookupSource{source, lookup}}, nil }, logsQuery(t, `{}`), policy, rpc.CorroborationForwarded, resources)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, feed
}

func TestContentResourceSpecsRejectOverflowAndCoverIndependentHeader(t *testing.T) {
	specs, err := ContentResourceSpecs(32768, 4096, 3)
	if err != nil {
		t.Fatal(err)
	}
	if specs.Header.WorkingBytes <= specs.Head.WorkingBytes || specs.Header.ResponseLimit != 32768 || specs.Fetch.ResponseLimit != 4096 || specs.Resolve.WorkingBytes <= specs.Fetch.WorkingBytes {
		t.Fatalf("incomplete round declarations: %+v", specs)
	}
	for _, input := range [][3]uint64{{0, 1, 1}, {1, 0, 1}, {1, 1, 0}, {math.MaxInt64, 1, 1}, {1, math.MaxInt64, 1}, {1, math.MaxUint64, 1}} {
		if _, err := ContentResourceSpecs(input[0], input[1], int(input[2])); !errors.Is(err, ErrMemoryBudget) {
			t.Fatalf("accepted %v: %v", input, err)
		}
	}
}

func TestContentControlledCombinedResidentRejectsBeforeSubscribe(t *testing.T) {
	for _, receipts := range []bool{false, true} {
		t.Run(map[bool]string{false: "logs", true: "receipts"}[receipts], func(t *testing.T) {
			source, _ := newHeadSource("a")
			resources := &headResourceFixture{t: t, residentError: ErrMemoryBudget}
			load := func() ([]Source, error) { return []Source{source}, nil }
			var err error
			if receipts {
				_, err = NewReceipts(t.Context(), t.Context(), load, nil, testReceiptsPolicy(), rpc.CorroborationForwarded, resources)
			} else {
				_, err = NewLogs(t.Context(), t.Context(), load, logsQuery(t, `{}`), testLogsPolicy(), rpc.CorroborationForwarded, resources)
			}
			if !errors.Is(err, ErrMemoryBudget) || resources.subscriptions.Load() != 0 || resources.residents.Load() != 0 {
				t.Fatalf("construction leaked: err=%v resources=%+v", err, resources)
			}
		})
	}
}

func TestContentControlledHeadConstructionFailureRollsBackCombinedResident(t *testing.T) {
	source, _ := newHeadSource("a")
	resources := &headResourceFixture{t: t}
	p := testLogsPolicy()
	p.Head.MemoryBytes = 16384 + 256 // control fits, fixed Head state does not.
	p.Head.WireBytes = p.Head.MaxMessageBytes
	if err := validateLogsPolicy(p); err != nil {
		t.Fatal(err)
	}
	_, err := NewLogs(t.Context(), t.Context(), func() ([]Source, error) { return []Source{source}, nil }, logsQuery(t, `{}`), p, rpc.CorroborationForwarded, resources)
	if !errors.Is(err, ErrMemoryBudget) || resources.residentBytes != p.Head.MemoryBytes+p.MemoryBytes || resources.subscriptions.Load() != 0 || resources.residents.Load() != 0 || resources.released.Load() != 1 {
		t.Fatalf("rollback: err=%v resident=%d released=%d subscribed=%d", err, resources.residents.Load(), resources.released.Load(), resources.subscriptions.Load())
	}
}

func TestContentControlledLogsTransfersTransactionsBeforeNextRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		block := makeLogsBlock(t, nil, 100, 1, 2)
		resources := &headResourceFixture{t: t}
		lookup := logsFixtureLookup(t, block)
		var stream *LogsSubscription
		var receiptCalls atomic.Int32
		call := func(ctx context.Context, method string, args ...any) (json.RawMessage, error) {
			if method == "eth_getBlockReceipts" {
				receiptCalls.Add(1)
				if resources.active.Load() != 1 || stream.budget.Used() <= uint64(len(block.block))*subscriptionRetainedMultiplier {
					t.Error("transaction round was not transferred before the receipt round")
				}
			}
			return lookup(ctx, method, args...)
		}
		stream, feed := controlledLogsFixture(t, resources, testLogsPolicy(), call)
		pushLogsHead([]*newHeadTestFeed{feed}, block.head)
		synctest.Wait()
		if resources.residentBytes != stream.policy.MemoryBytes+stream.policy.Head.MemoryBytes {
			t.Fatal("resident was not combined")
		}
		if receiptCalls.Load() != 1 || resources.active.Load() != 0 || resources.processing.Load() != 0 {
			t.Fatal("work did not end before delivery")
		}
		if _, _, err := stream.NextWithBudget(t.Context(), NewMemoryBudget(1)); !errors.Is(err, ErrMemoryBudget) {
			t.Fatalf("destination refusal: %v", err)
		}
		event := nextLogs(t, stream)
		if len(event.Path.Appended) != 1 || len(event.Path.Appended[0].Logs) != 2 {
			t.Fatalf("lost complete event: %+v", event)
		}
		if err := stream.Close(); err != nil {
			t.Fatal(err)
		}
		if resources.residents.Load() != 0 || resources.released.Load() != 1 || stream.budget.Used() != 0 {
			t.Fatal("combined resident did not drain")
		}
	})
}

func TestContentControlledReceiptsKeepProofPresenceAndEscaping(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		block := makeLogsBlock(t, nil, 100, 1, 1)
		// Equivalent escaped member names and nullable optional fields survive
		// the proof route without inventing a different canonical size policy.
		block.receipts[0]["contractAddress"] = nil
		raw := bytes.ReplaceAll(logsJSON(t, block.receipts), []byte(`"transactionHash"`), []byte(`"transact\u0069onHash"`))
		lookup := logsFixtureLookup(t, block)
		source, feed := newHeadSource("a")
		resources := &headResourceFixture{t: t}
		call := func(ctx context.Context, method string, args ...any) (json.RawMessage, error) {
			if method == "eth_getBlockReceipts" {
				return raw, nil
			}
			return lookup(ctx, method, args...)
		}
		p := testReceiptsPolicy()
		s, err := NewReceipts(t.Context(), t.Context(), func() ([]Source, error) { return []Source{&headLookupSource{source, call}}, nil }, nil, p, rpc.CorroborationForwarded, resources)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		pushLogsHead([]*newHeadTestFeed{feed}, block.head)
		event := nextReceipts(t, s)
		if len(event.Path.Appended) != 1 || len(event.Path.Appended[0].Receipts) != 1 || event.Path.Appended[0].Proof != ReceiptsBlockCommitment {
			t.Fatalf("content proof: %+v", event)
		}
		if resources.active.Load() != 0 || resources.processing.Load() != 0 {
			t.Fatal("typed delivery kept A/D")
		}
		if err := boundedCanonical(json.RawMessage(`{"x":"escaped\\value"}`), 1); !errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatalf("canonical limit was not local: %v", err)
		}
	})
}

func TestContentControlledRequestAdmissionTimeoutRecovers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		block := makeLogsBlock(t, nil, 100, 1, 1)
		resources := &headResourceFixture{t: t}
		var attempts atomic.Int32
		resources.await = func(r *headRoundFixture) error {
			if r.prepared.spec.Kind == RoundContent && r.prepared.spec.WorkingBytes == testLogsPolicy().MaxResponseBytes*subscriptionWorkMultiplier+subscriptionWorkFixedBytes && attempts.Add(1) == 1 {
				<-r.request.Done()
				return &AdmissionFailure{Reason: AdmissionRequest, Cause: r.request.Err()}
			}
			return nil
		}
		p := testLogsPolicy()
		p.RequestTimeout = 50 * time.Millisecond
		p.RetryDelay = time.Millisecond
		p.MaxRecoveryAttempts = 3
		s, feed := controlledLogsFixture(t, resources, p, logsFixtureLookup(t, block))
		pushLogsHead([]*newHeadTestFeed{feed}, block.head)
		event := nextLogs(t, s)
		if len(event.Path.Appended) != 1 || attempts.Load() < 3 || s.TerminalError() != nil {
			t.Fatalf("request timeout did not recover: attempts=%d err=%v", attempts.Load(), s.TerminalError())
		}
	})
}

func TestContentControlledCommittedResourceSurvivesCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		block := makeLogsBlock(t, nil, 100, 1, 1)
		resources := &headResourceFixture{t: t}
		resources.await = func(r *headRoundFixture) error {
			if r.prepared.spec.Kind == RoundContent && r.prepared.spec.WorkingBytes == testLogsPolicy().MaxResponseBytes*subscriptionWorkMultiplier+subscriptionWorkFixedBytes {
				return &AdmissionFailure{Reason: AdmissionResource, Cause: rpc.ErrMemoryBudget}
			}
			return nil
		}
		s, feed := controlledLogsFixture(t, resources, testLogsPolicy(), logsFixtureLookup(t, block))
		pushLogsHead([]*newHeadTestFeed{feed}, block.head)
		select {
		case <-s.Terminated():
		case <-time.After(time.Second):
			t.Fatal("content did not reach the injected resource refusal")
		}
		if !errors.Is(s.TerminalError(), rpc.ErrMemoryBudget) {
			t.Fatalf("resource cause changed: %v", s.TerminalError())
		}
		if tip, version := s.CommittedTip(); tip != (AnchorNode{}) || version != 0 {
			t.Fatal("failed content advanced committed position")
		}
		if _, err := s.Next(t.Context()); !errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatalf("terminal delivery: %v", err)
		}
	})
}

func TestContentLocalAdmissionKeepsPriorCancellation(t *testing.T) {
	for _, reason := range []AdmissionReason{AdmissionLifecycle, AdmissionParent, AdmissionRequest} {
		t.Run(fmt.Sprint(reason), func(t *testing.T) {
			life, cancelLife := context.WithCancel(t.Context())
			defer cancelLife()
			parent, cancelParent := context.WithCancel(life)
			defer cancelParent()
			request, cancelRequest := context.WithCancel(parent)
			defer cancelRequest()
			var producerCancels int
			s := &contentSubscription[LogsEvent]{life: life, cancel: func() { producerCancels++; cancelLife() }, budget: NewMemoryBudget(1), rounds: &contentRounds{}}
			held, err := s.budget.Reserve(1)
			if err != nil {
				t.Fatal(err)
			}
			defer held()
			switch reason {
			case AdmissionLifecycle:
				cancelLife()
			case AdmissionParent:
				cancelParent()
			case AdmissionRequest:
				cancelRequest()
			}
			_, err = s.reserveContent(parent, request, 1)
			var failure *AdmissionFailure
			if !errors.As(err, &failure) || failure.Reason != reason || !errors.Is(err, context.Canceled) {
				t.Fatalf("local refusal replaced prior cancellation: %v", err)
			}
			for _, input := range []error{err, rpc.ErrMemoryBudget} {
				got := s.commitResourceFailure(parent, request, input)
				if !errors.As(got, &failure) || failure.Reason != reason || s.pendingResource() != nil || producerCancels != 0 {
					t.Fatalf("losing worker escalated cancellation: err=%v pending=%v cancels=%d", got, s.pendingResource(), producerCancels)
				}
			}
			if s.budget.Used() != 1 {
				t.Fatal("refusal changed resident ownership")
			}
		})
	}
}

func TestContentLocalResourceCommitPrecedesLaterCancellation(t *testing.T) {
	life, cancelLife := context.WithCancel(t.Context())
	defer cancelLife()
	request, cancelRequest := context.WithCancel(life)
	defer cancelRequest()
	s := &contentSubscription[LogsEvent]{life: life, cancel: cancelLife, budget: NewMemoryBudget(1), rounds: &contentRounds{}, terminated: make(chan struct{}), notify: make(chan struct{}, 1)}
	_, err := s.reserveContent(life, request, 2)
	if !committedResource(err) || !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("local capacity failure was not committed: %v", err)
	}
	cancelRequest()
	if got := s.commitResourceFailure(life, request, err); got != err || s.pendingResource() != err || life.Err() == nil { //nolint:errorlint // Late cancellation must preserve the exact committed resource failure in both locations.
		t.Fatalf("late request cancellation replaced committed resource: %v", got)
	}
	s.finish(context.Canceled, AuditRange{}, nil, nil)
	if !errors.Is(s.TerminalError(), ErrMemoryBudget) || !committedResource(s.TerminalError()) {
		t.Fatalf("producer cancellation replaced resource terminal: %v", s.TerminalError())
	}
}

func TestContentControlledUncleDependencySuspendsProcessing(t *testing.T) {
	uncle := makeLogsBlock(t, nil, 7, 1).head
	block := makeLogsBlock(t, nil, 9, 1)
	block.head.UncleHash = types.CalcUncleHash([]*types.Header{uncle})
	var fields map[string]any
	if err := json.Unmarshal(block.block, &fields); err != nil {
		t.Fatal(err)
	}
	fields["hash"], fields["sha3Uncles"], fields["uncles"] = block.head.Hash().Hex(), block.head.UncleHash.Hex(), []string{uncle.Hash().Hex()}
	raw := logsJSON(t, fields)
	resources := &headResourceFixture{t: t}
	specs, err := ContentResourceSpecs(16384, 16384, 1)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := resources.Prepare(specs.Fetch)
	if err != nil {
		t.Fatal(err)
	}
	base, _ := newHeadSource("a")
	calls := 0
	source := &headLookupSource{base, func(ctx context.Context, method string, args ...any) (json.RawMessage, error) {
		if resources.processing.Load() != 0 || resources.active.Load() != 1 {
			t.Fatal("dependency held D or reacquired A")
		}
		if method == "eth_getUncleByBlockHashAndIndex" {
			calls++
			return testHeader(uncle), nil
		}
		return raw, nil
	}}
	s := &contentSubscription[LogsEvent]{life: t.Context(), budget: NewMemoryBudget(1 << 20), rounds: &contentRounds{fetch: prepared, response: 16384}}
	reason := ContentRequestFailure
	txs, hold, err := s.fetchControlledBlockTransactions(t.Context(), t.Context(), source, protocoloracle.Header(t, block.head), &reason)
	if err != nil {
		t.Fatal(err)
	}
	if len(txs) != 0 || calls != 1 || resources.active.Load() != 0 || s.budget.Used() == 0 {
		t.Fatal("dependency ownership did not transfer")
	}
	hold.drop()
	if s.budget.Used() != 0 {
		t.Fatal("transaction ownership leaked")
	}
}

func TestRoundWorkingBytesExactOverflowBoundary(t *testing.T) {
	maximum := (uint64(math.MaxUint64) - subscriptionWorkFixedBytes) / subscriptionWorkMultiplier
	for _, input := range []uint64{0, 1, maximum} {
		amount, err := RoundWorkingBytes(input)
		if err != nil || amount != input*subscriptionWorkMultiplier+subscriptionWorkFixedBytes {
			t.Fatalf("working bound %d: %d %v", input, amount, err)
		}
	}
	if _, err := RoundWorkingBytes(maximum + 1); !errors.Is(err, ErrMemoryBudget) {
		t.Fatalf("working overflow accepted: %v", err)
	}
	for _, input := range []uint64{0, maximum + 1, math.MaxUint64} {
		if _, err := HeadResourceSpec(input); !errors.Is(err, ErrMemoryBudget) {
			t.Fatalf("invalid Head message bound %d accepted: %v", input, err)
		}
	}
}
