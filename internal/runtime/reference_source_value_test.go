package runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/chainpath"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

func TestForwardedReferencePreservesSourceWireSpelling(t *testing.T) {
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
	round := commonHeadRound{tips: map[string]chainpath.PathNode{source.ID: tip}}
	outcome, err := referenceTipOutcome(round, observations, adjudication.Corroboration{Mode: rpc.CorroborationForwarded})
	decision := outcome.Decision
	if err != nil || decision.Status != rpc.Forwarded || decision.Representative != source || !bytes.Equal(decision.Value, raw) {
		t.Fatalf("forwarded reference lost source spelling or identity: %+v, %v", decision, err)
	}
	if got := round.tips[decision.Representative.ID]; got.Hash != hash || got.Number != 0 {
		t.Fatalf("verified reference = %+v, want %q/0", got, hash)
	}
}

// Header admission precedes this seam. Provider metadata and body spelling
// cannot split a head cluster or force another business-block processing pass.
func TestReferenceUsesVerifiedIdentityAndSameSourceEvidence(t *testing.T) {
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
		single, resolveErr := referenceTipOutcome(round, []rpc.Observation{input}, adjudication.Corroboration{Floor: 1})
		if resolveErr != nil || single.Decision.Representative != input.Source || !bytes.Equal(single.Decision.Value, input.Response.Answer.Result) || !bytes.Equal(single.Decision.Provenance, input.Evidence) || single.Decision.Sources[0].Source != input.Source || !single.Decision.Sources[0].Attempted || single.Decision.Sources[0].Exchange != input.Response.Exchange {
			t.Fatalf("reference pairing changed facts/material: %+v, %v", single, resolveErr)
		}
	}
	outcome, err := referenceTipOutcome(round, observations, adjudication.Corroboration{Floor: 2})
	if err != nil || outcome.Decision.Status != rpc.Corroborated || !slices.Equal(outcome.Decision.Support, []rpc.SourceRef{observations[0].Source, observations[1].Source}) || !bytes.Equal(outcome.Decision.Value, observations[0].Response.Answer.Result) || !bytes.Equal(outcome.Decision.Provenance, observations[0].Evidence) {
		t.Fatalf("reference identity cluster = %+v, %v", outcome.Decision, err)
	}
	// A later equal candidate cannot donate its proof to the representative.
	observations[0].Evidence = nil
	withoutProof, err := referenceTipOutcome(round, observations, adjudication.Corroboration{Floor: 2})
	if err != nil || withoutProof.Decision.Provenance != nil || withoutProof.Decision.Representative != observations[0].Source {
		t.Fatalf("proof donor changed representative material: %+v, %v", withoutProof.Decision, err)
	}
	// Verified identity is the handoff: no source re-decoding at this seam.
	observations[0].Response.Answer.Result = json.RawMessage(`"already processed"`)
	replay, err := referenceTipOutcome(round, observations, adjudication.Corroboration{Floor: 2})
	if err != nil || replay.Decision.Status != rpc.Corroborated || len(replay.Decision.Support) != 2 || !bytes.Equal(replay.Decision.Value, observations[0].Response.Answer.Result) {
		t.Fatalf("reference reparsed the source: %+v, %v", replay.Decision, err)
	}
}

func TestReferenceRejectsMissingVerifiedTipAndKeepsFailedSlots(t *testing.T) {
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
	if failed, err := referenceTipOutcome(commonHeadRound{}, observations, adjudication.Corroboration{Floor: 2}); !errors.Is(err, rpc.ErrInvalidCanonicalResult) || failed.Decision.Adjudication.Reason != rpc.ReasonInternalFailure {
		t.Fatalf("unverified header accepted: %+v, %v", failed, err)
	}
	outcome, err := referenceTipOutcome(commonHeadRound{tips: map[string]chainpath.PathNode{"a": tip}}, observations, adjudication.Corroboration{Floor: 2})
	if !errors.Is(err, rpc.ErrInsufficientSupport) || outcome.Decision.Status != rpc.Unknown || outcome.Decision.Adjudication.Basis != 3 || outcome.Decision.Adjudication.Required != 2 || len(outcome.Verdicts) != 3 || len(outcome.Decision.Support) != 1 || !errors.Is(adjudication.SourceCause(outcome.Decision.Sources[1], false), observations[1].Response.Exchange.Cause) || outcome.Decision.Sources[2].Attempted {
		t.Fatalf("failed sources shrank reference basis or lost facts: %+v, %v", outcome, err)
	}
	if err := outcome.Validate(observations); err != nil {
		t.Fatal(err)
	}
	observations[0].Evidence = json.RawMessage(`not JSON`)
	if failed, err := referenceTipOutcome(commonHeadRound{tips: map[string]chainpath.PathNode{"a": tip}}, observations, adjudication.Corroboration{Floor: 2}); !errors.Is(err, rpc.ErrInvalidCanonicalResult) || failed.Decision.Adjudication.Reason != rpc.ReasonInternalFailure {
		t.Fatalf("invalid same-source proof accepted: %+v, %v", failed, err)
	}
}

func TestReferenceCandidateTieUsesIdentityAndFrozenRepresentative(t *testing.T) {
	first, _ := equivHeader(t, 0, "0x1")
	second, _ := equivHeader(t, 0, "0x2")
	left, err := decodeReferenceNode(first)
	if err != nil {
		t.Fatal(err)
	}
	right, err := decodeReferenceNode(second)
	if err != nil {
		t.Fatal(err)
	}
	if left.Hash > right.Hash {
		left, right, first, second = right, left, second, first
	}
	// A tie picks the lower identity, not the earliest group or source ID.
	ids := []string{"early-loser", "z-first-winner", "a-later-winner", "late-loser", "absent"}
	round := commonHeadRound{tips: make(map[string]chainpath.PathNode)}
	observations := make([]rpc.Observation, len(ids))
	for i, id := range ids {
		observations[i].Source = rpc.SourceRef{ID: id}
		if i == 4 {
			continue
		}
		tip, raw := right, second
		if i == 1 || i == 2 {
			tip, raw = left, first
		}
		round.tips[id] = tip
		observations[i].Attempted = true
		observations[i].Response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}
	}
	outcome, err := referenceTipOutcome(round, observations, adjudication.Corroboration{Floor: 3})
	if !errors.Is(err, rpc.ErrConflict) || outcome.Decision.Representative != observations[1].Source || !slices.Equal(outcome.Decision.Support, []rpc.SourceRef{observations[1].Source, observations[2].Source}) || !slices.Equal(outcome.Decision.Reject, []rpc.SourceRef{observations[0].Source, observations[3].Source}) || !bytes.Equal(outcome.Decision.Value, first) {
		t.Fatalf("unstable candidate tie: %+v, %v", outcome.Decision, err)
	}
}
