package broadcast

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

type broadcastProcessingGate chan struct{}

func (g broadcastProcessingGate) Acquire(ctx context.Context) (func(), error) {
	select {
	case g <- struct{}{}:
		var once sync.Once
		return func() { once.Do(func() { <-g }) }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type broadcastHookProbe struct {
	t     *testing.T
	gate  broadcastProcessingGate
	calls map[string]int
	after func(string)
}

func (p *broadcastHookProbe) visit(kind string) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.t.Context(), time.Second)
	defer cancel()
	release, err := p.gate.Acquire(ctx)
	if err != nil {
		p.t.Fatal("write error hook ran while holding D: " + kind)
	}
	release()
	p.calls[kind]++
	if p.after != nil {
		p.after(kind)
	}
}

type broadcastHookProtocol struct{ probe *broadcastHookProbe }

func (e *broadcastHookProtocol) Error() string {
	e.probe.calls["Error"]++
	return "protocol text must not be rendered by write processing"
}
func (e *broadcastHookProtocol) ErrorCode() int {
	e.probe.visit("ErrorCode")
	return -32010
}

type broadcastHookCause struct {
	probe *broadcastHookProbe
	cause error
}

func (e *broadcastHookCause) Error() string {
	e.probe.calls["Error"]++
	return "cause text must not be rendered by write processing"
}
func (e *broadcastHookCause) As(any) bool   { e.probe.visit("As"); return false }
func (e *broadcastHookCause) Is(error) bool { e.probe.visit("Is"); return false }
func (e *broadcastHookCause) Unwrap() error {
	e.probe.visit("Unwrap")
	return e.cause
}

func newBroadcastHookScope(t *testing.T, ctx context.Context) (*broadcastHookProbe, *adjudication.ProcessingScope) {
	t.Helper()
	probe := &broadcastHookProbe{t: t, gate: make(broadcastProcessingGate, 1), calls: make(map[string]int)}
	scope, err := adjudication.BeginProcessing(ctx, probe.gate)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(scope.Close)
	return probe, scope
}

func TestWriteProcessingProtocolHooksOutsideDAndCopiesIndependent(t *testing.T) {
	probe, scope := newBroadcastHookScope(t, t.Context())
	protocol := &broadcastHookProtocol{probe: probe}
	cause := &broadcastHookCause{probe: probe, cause: protocol}
	raw := json.RawMessage(`{ "detail": [1e+09,12345678901234567890] }`)
	response := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted},
		Answer: rpc.Answer{Kind: rpc.AnswerProtocolError, Cause: cause,
			RPCError: &rpc.RPCError{Code: -32010, Message: "nonce too low", Data: raw, DataPresence: rpc.ErrorDataPresenceValue}}}
	answer, err := InterpretSendRawTransactionWithScope(writeSource("a"), &response, scope)
	if err != nil || answer.Rejection == nil || answer.Rejection.DataPresence != rpc.ErrorDataPresenceValue || string(answer.Rejection.Data) != string(raw) {
		t.Fatal("protocol interpretation lost its original rejection data")
	}
	answer.Attempted = true
	faults := []error{cause}
	decision, err := ResolveWriteBroadcastWithScope(1, adjudication.Corroboration{}, "0xaaa", []rpc.SourceAnswer{answer}, faults, scope)
	if !errors.Is(err, rpc.ErrNoValidResponse) || decision.Adjudication.Reason != rpc.ReasonRejected || decision.Status != rpc.WriteUnconfirmed {
		t.Fatal("protocol rejection changed conclusion")
	}
	for _, kind := range []string{"As", "Unwrap", "ErrorCode"} {
		if probe.calls[kind] == 0 {
			t.Fatal("fixture did not exercise " + kind)
		}
	}
	if probe.calls["Error"] != 0 || len(probe.gate) != 1 {
		t.Fatal("processing rendered an arbitrary error or lost D")
	}
	before := make(map[string]int, len(probe.calls))
	for kind, calls := range probe.calls {
		before[kind] = calls
	}
	clone := decision.Clone()
	clone.Sources[0].Rejection.Data[0] = '!'
	clone.Faults[0] = nil
	if !reflect.DeepEqual(before, probe.calls) || string(decision.Sources[0].Rejection.Data) != string(raw) || decision.Faults[0] != cause { //nolint:errorlint // Source facts and pure clones must preserve the exact cause without invoking user error hooks.
		t.Fatal("pure clone invoked error hooks or shared owned payload")
	}
	decision.Sources[0].Rejection.Data[0] = '?'
	decision.Faults[0] = nil
	if string(answer.Rejection.Data) != string(raw) || faults[0] != cause || response.Answer.Cause != cause { //nolint:errorlint // Source facts and pure clones must preserve the exact cause without invoking user error hooks.
		t.Fatal("resolver decision shares caller-owned rejection or fault storage")
	}
	scope.Close()
	if len(probe.gate) != 0 {
		t.Fatal("processing permit leaked")
	}
}

func TestWriteProcessingResourceHooksOutsideDWithoutErrorRendering(t *testing.T) {
	probe, scope := newBroadcastHookScope(t, t.Context())
	cause := &broadcastHookCause{probe: probe, cause: rpc.ErrMemoryBudget}
	answer := writeResourceSource("a")
	answer.Exchange.Cause = cause
	decision, err := ResolveWriteBroadcastWithScope(1, adjudication.Corroboration{}, "0xaaa", []rpc.SourceAnswer{answer}, nil, scope)
	if err == nil || decision.Adjudication.Reason != rpc.ReasonResourceLimit || probe.calls["Is"] == 0 || probe.calls["Unwrap"] == 0 || probe.calls["Error"] != 0 || len(probe.gate) != 1 {
		t.Fatal("resource classification lost hooks, rendered Error, or failed to regain D")
	}
	// Inspecting the returned chain belongs to its consumer, outside D too.
	scope.Close()
	if !errors.Is(err, rpc.ErrMemoryBudget) || !errors.Is(err, cause) || probe.calls["Error"] != 0 || len(probe.gate) != 0 {
		t.Fatal("resource error did not retain the original cause without rendering it")
	}
}

func TestWriteProcessingInterruptionPreservesFactsWithoutNewJudgment(t *testing.T) {
	t.Run("interpreter canceled by hook", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		probe, scope := newBroadcastHookScope(t, ctx)
		probe.after = func(string) { cancel() }
		cause := &broadcastHookCause{probe: probe, cause: &broadcastHookProtocol{probe: probe}}
		response := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted},
			Answer: rpc.Answer{Kind: rpc.AnswerProtocolError, Cause: cause, RPCError: &rpc.RPCError{Code: -32010}}}
		answer, err := InterpretSendRawTransactionWithScope(writeSource("a"), &response, scope)
		if !errors.Is(err, context.Canceled) || answer.Hash != "" || answer.Rejection != nil || answer.Answer.Kind != rpc.AnswerProtocolError || answer.Answer.Cause != cause || response.Answer.Interpretation.State != rpc.InterpretationUnassessed || len(probe.gate) != 0 { //nolint:errorlint // Source facts and pure clones must preserve the exact cause without invoking user error hooks.
			t.Fatal("canceled re-entry processed a payload or rewrote source facts")
		}
	})
	t.Run("resolver keeps later attempted source", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		probe, scope := newBroadcastHookScope(t, ctx)
		probe.after = func(string) { cancel() }
		cause := &broadcastHookCause{probe: probe, cause: rpc.ErrMemoryBudget}
		first := rpc.SourceAnswer{SourceSummary: rpc.SourceSummary{Source: writeSource("a"), Exchange: rpc.Exchange{Cause: cause}}}
		later := writeHash("b", "0xaaa")
		decision, err := ResolveWriteBroadcastWithScope(2, adjudication.Corroboration{}, "0xaaa", []rpc.SourceAnswer{first, later}, nil, scope)
		if !errors.Is(err, context.Canceled) || decision.Status != rpc.WriteUnconfirmed || decision.Hash != "" || len(decision.Sources) != 2 || !decision.Sources[1].Attempted || decision.Sources[0].Exchange.Cause != cause || decision.Adjudication.Reason == rpc.ReasonResourceLimit || len(probe.gate) != 0 { //nolint:errorlint // Source facts and pure clones must preserve the exact cause without invoking user error hooks.
			t.Fatal("processing interruption lost attempted facts or manufactured a conclusion")
		}
	})
	t.Run("panic releases permit", func(t *testing.T) {
		probe, scope := newBroadcastHookScope(t, t.Context())
		probe.after = func(string) { panic("write error hook") }
		cause := &broadcastHookCause{probe: probe, cause: rpc.ErrMemoryBudget}
		answer := writeResourceSource("a")
		answer.Exchange.Cause = cause
		func() {
			defer scope.Close()
			defer func() {
				if recover() == nil {
					t.Error("missing hook panic")
				}
			}()
			_, _ = ResolveWriteBroadcastWithScope(1, adjudication.Corroboration{}, "0xaaa", []rpc.SourceAnswer{answer}, nil, scope)
		}()
		if len(probe.gate) != 0 {
			t.Fatal("hook panic leaked D")
		}
	})
}

func TestWriteProcessingNilScopeKeepsOrdinaryResults(t *testing.T) {
	for _, raw := range []string{`"0x` + strings.Repeat("AB", 32) + `"`, `null`, `"invalid"`} {
		ordinaryResponse := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(raw)}}
		scopedResponse := ordinaryResponse.Clone()
		ordinary := InterpretSendRawTransaction(writeSource("a"), &ordinaryResponse)
		scoped, err := InterpretSendRawTransactionWithScope(writeSource("a"), &scopedResponse, nil)
		if err != nil || !reflect.DeepEqual(ordinary, scoped) || !reflect.DeepEqual(ordinaryResponse, scopedResponse) {
			t.Fatal("nil scope changed write interpretation")
		}
		ordinary.Attempted, scoped.Attempted = true, true
		want, wantErr := ResolveWriteBroadcast(1, adjudication.Corroboration{}, "0x"+strings.Repeat("ab", 32), []rpc.SourceAnswer{ordinary}, nil)
		got, gotErr := ResolveWriteBroadcastWithScope(1, adjudication.Corroboration{}, "0x"+strings.Repeat("ab", 32), []rpc.SourceAnswer{scoped}, nil, nil)
		if !reflect.DeepEqual(want, got) || (wantErr == nil) != (gotErr == nil) || wantErr != nil && wantErr.Error() != gotErr.Error() {
			t.Fatal("nil scope changed write resolution")
		}
	}
}
