package runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/chainpath"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

func TestForwardedReferenceRestoresSourceWireSpelling(t *testing.T) {
	raw, hash := equivHeader(t, 0, "0xabcdef")
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	obj["hash"] = json.RawMessage(`"\u0030x` + hash[2:] + `"`)
	raw, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	tip, err := decodeReferenceNode(raw)
	if err != nil {
		t.Fatal(err)
	}
	source := rpc.SourceRef{ID: "node", Name: "node", URL: "http://node"}
	response := rpc.Response{
		Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted},
		Answer:   rpc.Answer{Kind: rpc.AnswerResult, Result: raw},
	}
	observations := []rpc.Observation{{Attempted: true, Source: source, Response: response}}
	processed, err := canonicalReferenceObservations(commonHeadRound{tips: map[string]chainpath.PathNode{source.ID: tip}}, observations)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := adjudication.Resolve(adjudication.NewCanonicalEngine(nil, adjudication.RuleCompareMethodSpecific), &adjudication.Corroboration{Mode: rpc.CorroborationForwarded}, false, processed)
	if err != nil {
		t.Fatal(err)
	}
	decision := restoreAnchorSourceValue(outcome.Decision, observations)
	if decision.Status != rpc.Forwarded || decision.Representative != source || !bytes.Equal(decision.Value, raw) {
		t.Fatalf("forwarded reference lost source spelling or identity: %+v, value=%s", decision, decision.Value)
	}
	gotHash, gotHeight, err := blockRefFromDecision(decision)
	if err != nil || gotHash != hash || gotHeight != 0 {
		t.Fatalf("reference = %q/%d, %v; want %q/0", gotHash, gotHeight, err, hash)
	}
}

// Header admission precedes this seam. Reference comparison consumes the
// verified identity, so provider metadata and block body spelling cannot split
// a head cluster or force a second business-block processing pass.
func TestCanonicalReferenceUsesVerifiedIdentityAndSameSourceEvidence(t *testing.T) {
	raw, _ := equivHeader(t, 100, "0x1234")
	tip, err := decodeReferenceNode(raw)
	if err != nil {
		t.Fatal(err)
	}
	round := commonHeadRound{tips: map[string]chainpath.PathNode{"a": tip, "b": tip}}
	observations := make([]rpc.Observation, 2)
	for i, id := range []string{"a", "b"} {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		fields["providerMetadata"], _ = json.Marshal(id)
		value, err := json.MarshalIndent(fields, "", strings.Repeat(" ", i+1))
		if err != nil {
			t.Fatal(err)
		}
		observations[i] = rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: id}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: value}}, Evidence: json.RawMessage(`"proof-` + id + `"`)}
	}
	for _, input := range observations {
		if input.Response.Validate() != nil || !bytes.Contains(input.Response.Answer.Result, []byte("providerMetadata")) {
			t.Fatal("raw reference fixture lost its complete response")
		}
	}
	processed, err := canonicalReferenceObservations(round, observations)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"hash":"` + tip.Hash + `","number":"0x64"}`
	for i, item := range processed {
		single, resolveErr := adjudication.Resolve(adjudication.NewCanonicalEngine(nil, adjudication.RuleCompareMethodSpecific), &adjudication.Corroboration{Floor: 1}, false, []adjudication.SlotObservation{item})
		if resolveErr != nil {
			t.Fatal(resolveErr)
		}
		if string(single.Decision.Value) != want || !bytes.Equal(single.Decision.Provenance, observations[i].Evidence) || item.Source.Source != observations[i].Source || !item.Source.Attempted || item.Source.Exchange != observations[i].Response.Exchange || item.Source.Answer.Kind != rpc.AnswerResult {
			t.Fatalf("reference pairing changed identity/facts/evidence: %+v / %s", item.Source, single.Decision.Value)
		}
	}
	outcome, err := adjudication.Resolve(adjudication.NewCanonicalEngine(nil, adjudication.RuleCompareMethodSpecific), &adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}, false, processed)
	if err != nil || outcome.Decision.Status != rpc.Corroborated || len(outcome.Decision.Support) != 2 || string(outcome.Decision.Value) != want || !bytes.Equal(outcome.Decision.Provenance, observations[0].Evidence) {
		t.Fatalf("reference identity cluster = %+v, %v", outcome.Decision, err)
	}
	decision := restoreAnchorSourceValue(outcome.Decision, observations)
	if !bytes.Equal(decision.Value, observations[0].Response.Answer.Result) || decision.Representative != observations[0].Source {
		t.Fatalf("reference did not retain its representative: %+v", decision)
	}
	hash, height, err := blockRefFromDecision(decision)
	if err != nil || hash != tip.Hash || height != tip.Number {
		t.Fatalf("reference identity = %s/%d, %v", hash, height, err)
	}
	// The verified tip is the handoff. Projection must not decode raw again.
	observations[0].Response.Answer.Result = json.RawMessage(`"already processed"`)
	again, err := canonicalReferenceObservations(round, observations)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := adjudication.Resolve(adjudication.NewCanonicalEngine(nil, adjudication.RuleCompareMethodSpecific), &adjudication.Corroboration{Floor: 1}, false, again)
	if err != nil || string(replay.Decision.Value) != want {
		t.Fatalf("reference reparsed the source: %v", err)
	}
}

func TestCanonicalReferenceRejectsMissingVerifiedTipAndKeepsFailedSlots(t *testing.T) {
	raw, _ := equivHeader(t, 1, "0x1234")
	tip, err := decodeReferenceNode(raw)
	if err != nil {
		t.Fatal(err)
	}
	observations := []rpc.Observation{
		{Attempted: true, Source: rpc.SourceRef{ID: "a"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}},
		{Attempted: true, Source: rpc.SourceRef{ID: "failed"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("transport failed")}}},
		{Source: rpc.SourceRef{ID: "absent"}},
	}
	if _, err := canonicalReferenceObservations(commonHeadRound{}, observations); !errors.Is(err, rpc.ErrInvalidCanonicalResult) {
		t.Fatalf("unverified header accepted by reference projection: %v", err)
	}
	processed, err := canonicalReferenceObservations(commonHeadRound{tips: map[string]chainpath.PathNode{"a": tip}}, observations)
	if err != nil {
		t.Fatal(err)
	}
	if len(processed) != len(observations) || processed[1].Value != nil || processed[2].Value != nil || !errors.Is(adjudication.SourceCause(processed[1].Source, false), observations[1].Response.Exchange.Cause) || processed[2].Source.Attempted {
		t.Fatalf("reference projection lost failed or absent slots: %+v", processed)
	}
	outcome, err := adjudication.Resolve(adjudication.NewCanonicalEngine(nil, adjudication.RuleCompareMethodSpecific), &adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}, false, processed)
	if err == nil || outcome.Decision.Status != rpc.Unknown || outcome.Decision.Adjudication.Basis != 3 || len(outcome.Verdicts) != 3 {
		t.Fatalf("failed sources shrank the reference basis: %+v, %v", outcome, err)
	}
	if err := outcome.Validate(observations); err != nil {
		t.Fatal(err)
	}
}
