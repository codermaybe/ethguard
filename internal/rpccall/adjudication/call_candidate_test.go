package adjudication

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestCallCandidateCanonicalStorage(t *testing.T) {
	p := callCandidateResolver()
	item := obs(`"0x` + strings.Repeat("AB", 2048) + `"`)
	saved := p.Process(context.Background(), rpc.Request{}, item, parsedView(t, item), nil)
	if callSlotValue(saved) == nil {
		t.Fatalf("processing failed: %+v", saved.Source)
	}
	result := callSlotValue(saved)
	want := bytes.ToLower(item.Response.Answer.Result)
	if !bytes.Equal(result.canonical, want) || result.execution != "" {
		t.Fatal("canonical success retained a full string key or lost its canonical body")
	}
	if result.executionDigest != sha256.Sum256(want) {
		t.Fatal("saved digest does not index the canonical body")
	}
	if &result.value[0] != &result.canonical[0] || saved.Source.Answer.Kind != rpc.AnswerResult || saved.Source.Answer.Validate(saved.Source.Exchange) != nil {
		t.Fatal("saved value does not borrow the canonical body or source facts changed")
	}
	item.Response.Answer.Result[1] = 'x'
	if !bytes.Equal(result.canonical, want) {
		t.Fatal("saved canonical body aliases the input buffer")
	}
}

func TestCallCandidateDigestCollision(t *testing.T) {
	for _, tc := range []struct {
		name         string
		values       []string
		support      []int
		corroborated bool
	}{
		{name: "distinct-same-length", values: []string{`"0xbb"`, `"0xaa"`}, support: []int{1}},
		{name: "matching-bytes", values: []string{`"0xbb"`, `"0xAA"`, `"0xaa"`}, support: []int{1, 2}, corroborated: true},
		{name: "distinct-lengths", values: []string{`"0xaabb"`, `"0xaa"`}, support: []int{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := callCandidateResolver()
			var saved []SlotObservation
			for _, value := range tc.values {
				item := processCall(p, obs(value))
				if callSlotValue(item) == nil {
					t.Fatalf("processing %s failed", value)
				}
				// Force collisions without a global hash hook or a production option.
				callSlotValue(item).executionDigest = [sha256.Size]byte{7}
				saved = append(saved, item)
			}
			var wantSupport []rpc.SourceRef
			for _, index := range tc.support {
				wantSupport = append(wantSupport, saved[index].Source.Source)
			}
			check := func(stage string, decision rpc.Decision, err error) {
				t.Helper()
				if tc.corroborated {
					if err != nil || decision.Status != rpc.Corroborated {
						t.Fatalf("%s: matching bytes failed to corroborate: %+v %v", stage, decision, err)
					}
				} else if !errors.Is(err, rpc.ErrConflict) || decision.Status != rpc.Unknown {
					t.Fatalf("%s: digest collision manufactured agreement: %+v %v", stage, decision, err)
				}
				if len(decision.Adjudication.Candidates) != 2 || !reflect.DeepEqual(decision.Support, wantSupport) || decision.Representative != wantSupport[0] {
					t.Fatalf("%s: collision changed groups or source order: %+v", stage, decision)
				}
			}
			decision, err := p.Evaluate(&Corroboration{Floor: 2}, saved)
			check("evaluate", decision, err)
			outcome, err := Resolve(p, &Corroboration{Floor: 2}, false, saved)
			check("resolve", outcome.Decision, err)
			if string(outcome.Decision.Value) != `"0xaa"` {
				t.Fatalf("resolution selected the wrong canonical bytes: %s", outcome.Decision.Value)
			}
		})
	}
}

func TestCallCandidateTieUsesCanonicalBytes(t *testing.T) {
	for _, values := range [][]string{
		{`"0xbb"`, `"0xaa"`, `"0xbb"`, `"0xaa"`},
		{`"0xaa"`, `"0xbb"`, `"0xaa"`, `"0xbb"`},
	} {
		p := callCandidateResolver()
		var saved []SlotObservation
		var wantSupport []rpc.SourceRef
		for _, value := range values {
			item := processCall(p, obs(value))
			if callSlotValue(item) == nil {
				t.Fatalf("processing %s failed", value)
			}
			// Reverse the lexical order in the digest; only the original bytes
			// may decide a tie, and supporters retain their input order.
			callSlotValue(item).executionDigest = [sha256.Size]byte{}
			if value == `"0xaa"` {
				callSlotValue(item).executionDigest[0] = 255
				wantSupport = append(wantSupport, item.Source.Source)
			}
			saved = append(saved, item)
		}
		decision, err := p.Evaluate(&Corroboration{Floor: 2}, saved)
		if !errors.Is(err, rpc.ErrConflict) || !reflect.DeepEqual(decision.Support, wantSupport) || decision.Representative != wantSupport[0] {
			t.Fatalf("tie used digest or arrival order: %+v %v", decision, err)
		}
		outcome, err := Resolve(p, &Corroboration{Floor: 2}, false, saved)
		if !errors.Is(err, rpc.ErrConflict) || string(outcome.Decision.Value) != `"0xaa"` || !reflect.DeepEqual(outcome.Decision.Support, decision.Support) || outcome.Decision.Representative != decision.Representative {
			t.Fatalf("resolution changed evaluated tie: %+v %v", outcome.Decision, err)
		}
	}
}

func TestCallCandidateStandaloneWithoutEncoder(t *testing.T) {
	p := NewCallRevertEngine(callCandidateKey, WithRPCErrorBodies())
	first := obs(`"0xAA"`)
	saved := processCall(p, first)
	if callSlotValue(saved) == nil || callSlotValue(saved).execution != "ok|0xaa" || len(callSlotValue(saved).canonical) != 0 {
		t.Fatalf("no-encoder path lost its normalizer key: %+v", callSlotValue(saved))
	}
	outcome, err := ResolveObservations(context.Background(), p, nil, false, rpc.Request{}, []rpc.Observation{first, obs(`"0xaa"`)})
	if err != nil || outcome.Decision.Status != rpc.Corroborated || string(outcome.Decision.Value) != `"0xAA"` || outcome.Decision.Representative != first.Source {
		t.Fatalf("standalone no-encoder policy changed: %+v %v", outcome.Decision, err)
	}
	outcome, err = ResolveObservations(context.Background(), p, &Corroboration{Floor: 2}, false, rpc.Request{}, []rpc.Observation{obs(`"0xbb"`), first})
	if !errors.Is(err, rpc.ErrConflict) || outcome.Decision.Representative != first.Source || string(outcome.Decision.Value) != `"0xAA"` {
		t.Fatalf("no-encoder tie no longer follows normalizer keys: %+v %v", outcome.Decision, err)
	}
}

func TestCallCandidateMixedExecutionTie(t *testing.T) {
	for _, canonical := range []string{`"0xaa"`, `true`} {
		p := NewCallRevertEngine(callCandidateKey, WithRPCErrorBodies(), WithCanonicalValue(func(raw json.RawMessage) (json.RawMessage, error) {
			if len(raw) > 0 && raw[0] == '"' {
				return json.RawMessage(canonical), nil
			}
			return nil, rpc.ErrNotCanonicalScalar
		}))
		reverted := obs(`null`)
		reverted.Response.Answer = rpc.ProtocolAnswer(rpctest.RPCErrorWithData(3, "execution reverted", nil, false))
		succeeded := obs(`"0xaa"`)
		saved := []SlotObservation{processCall(p, reverted), processCall(p, succeeded)}
		want := succeeded.Source
		if canonical > "reverted" {
			want = reverted.Source
		}
		decision, err := p.Evaluate(&Corroboration{Floor: 2}, saved)
		if !errors.Is(err, rpc.ErrConflict) || decision.Representative != want || len(decision.Adjudication.Candidates) != 2 {
			t.Fatalf("mixed tie changed original key order for %s: %+v %v", canonical, decision, err)
		}
	}
}

func TestCallCandidateRevertDataKeepsStringKeys(t *testing.T) {
	p := callCandidateResolver()
	var saved []SlotObservation
	for _, data := range []string{"null", "", `"0xbb"`, `"0xaa"`} {
		item := obs(`null`)
		item.Response.Answer = rpc.ProtocolAnswer(rpctest.RPCErrorWithData(3, "execution reverted", json.RawMessage(data), data != ""))
		processed := p.Process(context.Background(), rpc.Request{}, item, parsedView(t, item), nil)
		if callSlotValue(processed) == nil || callSlotValue(processed).execution != "reverted" || len(callSlotValue(processed).canonical) != 0 {
			t.Fatalf("revert execution key changed: %+v", callSlotValue(processed))
		}
		saved = append(saved, processed)
	}
	for i, key := range []string{"reverted|null", "reverted|missing", `"0xbb"`, `"0xaa"`} {
		if callSlotValue(saved[i]).data != key || callSlotValue(saved[i]).abstain != (i < 2) {
			t.Fatalf("revert data key or abstention changed at %d: %+v", i, callSlotValue(saved[i]))
		}
	}
	outcome, err := Resolve(p, &Corroboration{Floor: 2}, false, saved)
	decision := outcome.Decision
	if err != nil || decision.Status != rpc.Corroborated || decision.Representative != saved[3].Source.Source || len(decision.Dimensions) != 2 {
		t.Fatalf("revert data tie changed: %+v %v", decision, err)
	}
	data := decision.Dimensions[1]
	if data.Returned || len(data.Support) != 1 || data.Support[0] != saved[3].Source.Source || len(data.Reject) != 1 || data.Reject[0] != saved[2].Source.Source || len(data.Abstain) != 2 || string(decision.Value) != `{}` {
		t.Fatalf("revert data keys or abstentions changed projection: %+v", decision)
	}
}

func callCandidateKey(raw json.RawMessage) (string, error) {
	var scalar string
	if json.Unmarshal(raw, &scalar) == nil {
		return "ok|" + strings.ToLower(scalar), nil
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return "", err
	}
	data, present := envelope["data"]
	if !present {
		return "reverted|missing", nil
	}
	key, err := rpc.CanonicalJSON(data)
	return "reverted|" + key, err
}

func callCandidateResolver() callRevertFunc {
	return NewCallRevertEngine(callCandidateKey, WithRPCErrorBodies(), WithCanonicalValue(func(raw json.RawMessage) (json.RawMessage, error) {
		var scalar string
		if json.Unmarshal(raw, &scalar) != nil {
			return nil, rpc.ErrNotCanonicalScalar
		}
		return json.Marshal(strings.ToLower(scalar))
	})).(callRevertFunc)
}
