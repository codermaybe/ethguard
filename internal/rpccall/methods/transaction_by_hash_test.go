package methods

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/core/types"
)

func TestTransactionRequiredFieldsRejectBeforeVoting(t *testing.T) {
	raw := sampleResults(t, "block-receipt-tx", "tx-one")[0]
	for _, field := range []string{"blockTimestamp", "yParity", "accessList", "gasPrice"} {
		t.Run(field, func(t *testing.T) {
			missing := deleteField(t, raw, field)
			request := rpc.Request{Method: MethodGetTransactionByHash, Params: []any{txHash(t, raw)}}
			if _, err := processCanonicalRawForTest(context.Background(), processTransactionByHash, request, missing, nil); !errors.Is(err, rpc.ErrMalformedResponse) {
				t.Fatalf("missing %s admission = %v", field, err)
			}
			if _, err := normalizeTransactionByHash(missing); err == nil {
				t.Fatalf("missing %s contributed a comparison key", field)
			}
			decision, err := resolveCanonical(t, request, adjudication.Corroboration{Floor: 2}, []rpc.Observation{
				{Attempted: true, Source: rpc.SourceRef{ID: "a"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: missing}}},
				{Attempted: true, Source: rpc.SourceRef{ID: "b"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: missing}}},
			})
			if err == nil || decision.Decision.Status == rpc.Corroborated {
				t.Fatalf("identical incomplete objects corroborated: %+v, %v", decision, err)
			}
		})
	}
}

func TestTransactionMethodRulesShareCanonicalOutput(t *testing.T) {
	raw := sampleResults(t, "block-receipt-tx", "tx-one")[0]
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	var from string
	if err := json.Unmarshal(fields["from"], &from); err != nil {
		t.Fatal(err)
	}
	upper := injectField(t, raw, "from", fmt.Sprintf("%q", "0x"+strings.ToUpper(from[2:])))
	upper = injectField(t, upper, "vendorExtension", `{"nonce":9007199254740993}`)
	upper = injectField(t, upper, "maxFeePerBlobGas", `{"opaque":"other transaction branch"}`)
	want, err := normalizeTransactionByHash(raw)
	if err != nil {
		t.Fatal(err)
	}
	request := rpc.Request{Method: MethodGetTransactionByHash, Params: []any{txHash(t, raw)}}
	if _, err := processCanonicalRawForTest(context.Background(), processTransactionByHash, request, upper, nil); err != nil {
		t.Fatalf("legal address spelling rejected: %v", err)
	}
	got, err := normalizeTransactionByHash(upper)
	if err != nil || got != want {
		t.Fatalf("legal address representation = %s, %v; want %s", got, err, want)
	}
	for _, observations := range [][]rpc.Observation{
		{{Attempted: true, Source: rpc.SourceRef{ID: "a"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}}, {Attempted: true, Source: rpc.SourceRef{ID: "b"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: upper}}}},
		{{Attempted: true, Source: rpc.SourceRef{ID: "b"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: upper}}}, {Attempted: true, Source: rpc.SourceRef{ID: "a"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}}},
	} {
		decision, err := resolveCanonical(t, request, adjudication.Corroboration{Floor: 2}, observations)
		if err != nil || decision.Decision.Status != rpc.Corroborated || string(decision.Decision.Value) != want {
			t.Fatalf("canonical decision = %+v, %v; want %s", decision, err, want)
		}
	}
}

func observedPendingTransaction(t *testing.T) (rpc.Request, json.RawMessage, []byte) {
	t.Helper()
	data, err := os.ReadFile("testdata/transaction/anvil-1.7.1-pending.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Kind             string `json:"kind"`
		ProviderEvidence bool   `json:"provider_evidence"`
		State            string `json:"state"`
		Request          string `json:"request"`
		Response         string `json:"response"`
		RequestSHA256    string `json:"request_sha256"`
		ResponseSHA256   string `json:"response_sha256"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Kind != "local-anvil-observation" || fixture.ProviderEvidence || fixture.State != "pending" {
		t.Fatalf("unexpected observation provenance: %+v", fixture)
	}
	for _, item := range []struct{ raw, digest string }{
		{fixture.Request, fixture.RequestSHA256},
		{fixture.Response, fixture.ResponseSHA256},
	} {
		if got := fmt.Sprintf("%x", sha256.Sum256([]byte(item.raw))); got != item.digest {
			t.Fatalf("observation SHA256 = %s, want %s", got, item.digest)
		}
	}
	var request struct {
		Method string   `json:"method"`
		Params []string `json:"params"`
	}
	var response struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal([]byte(fixture.Request), &request); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(fixture.Response), &response); err != nil {
		t.Fatal(err)
	}
	if request.Method != MethodGetTransactionByHash || len(request.Params) != 1 || request.Params[0] != txHash(t, response.Result) {
		t.Fatalf("observation request does not bind transaction: %+v", request)
	}
	return rpc.Request{Method: request.Method, Params: []any{request.Params[0]}}, response.Result, []byte(fixture.Response)
}

func TestTransactionByHashPendingTimestampPreservesEvidenceAndPayload(t *testing.T) {
	request, raw, response := observedPendingTransaction(t)
	before, responseBefore := bytes.Clone(raw), bytes.Clone(response)
	var original map[string]json.RawMessage
	if err := json.Unmarshal(raw, &original); err != nil {
		t.Fatal(err)
	}
	if _, exists := original["blockTimestamp"]; exists {
		t.Fatal("raw Anvil observation must omit blockTimestamp")
	}
	for _, key := range []string{"blockHash", "blockNumber", "transactionIndex"} {
		if !bytes.Equal(original[key], []byte("null")) {
			t.Fatalf("raw %s = %s, want explicit null", key, original[key])
		}
	}
	if _, err := prepareTransactionByHash(raw); !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("missing required timestamp acquired canonical value: %v", err)
	}
	if _, err := processCanonicalRawForTest(context.Background(), processTransactionByHash, request, raw, nil); !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("missing required timestamp admitted: %v", err)
	}
	// The recorded provider response remains unchanged. This derived fixture
	// explicitly supplies the required nullable field for valid-path checks.
	explicit := injectField(t, raw, "blockTimestamp", `null`)
	candidate, err := prepareTransactionByHash(explicit)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(candidate, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["blockTimestamp"]) != "null" || len(fields) != len(original)+1 {
		t.Fatalf("canonical explicit timestamp changed: %s", candidate)
	}
	for key, value := range original {
		if !bytes.Equal(fields[key], value) {
			t.Fatalf("official %s changed: %s -> %s", key, value, fields[key])
		}
	}
	var originalTx, candidateTx types.Transaction
	if err := json.Unmarshal(raw, &originalTx); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(candidate, &candidateTx); err != nil {
		t.Fatal(err)
	}
	originalPayload, err := originalTx.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	candidatePayload, err := candidateTx.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(originalPayload, candidatePayload) || originalTx.Hash() != candidateTx.Hash() || originalTx.Hash().Hex() != request.Params[0] {
		t.Fatal("explicit inclusion field changed signed payload or hash")
	}
	if _, err := processCanonicalRawForTest(context.Background(), processTransactionByHash, request, explicit, nil); err != nil {
		t.Fatal(err)
	}
	decision, err := resolveCanonical(t, request, adjudication.Corroboration{Floor: 2}, []rpc.Observation{
		{Attempted: true, Source: rpc.SourceRef{ID: "a"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: explicit}}},
		{Attempted: true, Source: rpc.SourceRef{ID: "b"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: explicit}}},
	})
	if err != nil || decision.Decision.Status != rpc.Corroborated || !bytes.Equal(decision.Decision.Value, candidate) {
		t.Fatalf("pending canonical Value = %+v, %v", decision, err)
	}
	if !bytes.Equal(raw, before) || !bytes.Equal(response, responseBefore) || bytes.Contains(raw, []byte("blockTimestamp")) {
		t.Fatal("valid-path fixture construction mutated raw evidence")
	}
}

func TestTransactionByHashPendingTimestampRequiresExplicitPendingState(t *testing.T) {
	request, observed, _ := observedPendingTransaction(t)
	raw := injectField(t, observed, "blockTimestamp", `null`)
	for _, key := range []string{"blockHash", "blockNumber", "transactionIndex"} {
		for _, form := range []string{"missing", "non-null"} {
			t.Run(key+"/"+form, func(t *testing.T) {
				mutated := deleteField(t, raw, key)
				if form == "non-null" {
					value := `"0x1"`
					if key == "blockHash" {
						value = fmt.Sprintf("%q", request.Params[0])
					}
					mutated = injectField(t, raw, key, value)
				}
				if _, err := prepareTransactionByHash(mutated); !errors.Is(err, rpc.ErrMalformedResponse) {
					t.Fatalf("invalid context acquired canonical Value: %v", err)
				}
				if _, err := processCanonicalRawForTest(context.Background(), processTransactionByHash, request, mutated, nil); !errors.Is(err, rpc.ErrMalformedResponse) {
					t.Fatalf("invalid context admitted: %v", err)
				}
			})
		}
	}
	for _, value := range []string{`"0x1"`, `false`, `0`} {
		if _, err := prepareTransactionByHash(injectField(t, raw, "blockTimestamp", value)); !errors.Is(err, rpc.ErrMalformedResponse) {
			t.Fatalf("explicit non-null timestamp %s was repaired: %v", value, err)
		}
	}
	mined := injectField(t, observed, "blockHash", fmt.Sprintf("%q", request.Params[0]))
	mined = injectField(t, mined, "blockNumber", `"0x1"`)
	mined = injectField(t, mined, "transactionIndex", `"0x0"`)
	if _, err := prepareTransactionByHash(mined); !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("mined missing timestamp was repaired: %v", err)
	}
}

func TestTransactionByHashLegacyChainIDMatchesSignedPayload(t *testing.T) {
	request, observed, _ := observedPendingTransaction(t)
	raw := injectField(t, observed, "blockTimestamp", `null`)
	if _, err := processCanonicalRawForTest(context.Background(), processTransactionByHash, request, raw, nil); err != nil {
		t.Fatalf("valid baseline: %v", err)
	}
	conflicting := injectField(t, raw, "chainId", `"0x1"`)
	if _, err := processCanonicalRawForTest(context.Background(), processTransactionByHash, request, conflicting, nil); !errors.Is(err, rpc.ErrMalformedResponse) {
		var tx types.Transaction
		if decodeErr := json.Unmarshal(conflicting, &tx); decodeErr != nil {
			t.Fatal(decodeErr)
		}
		decision, resolveErr := resolveCanonical(t, request, adjudication.Corroboration{Floor: 2}, []rpc.Observation{
			{Attempted: true, Source: rpc.SourceRef{ID: "a"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: conflicting}}},
			{Attempted: true, Source: rpc.SourceRef{ID: "b"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: conflicting}}},
		})
		t.Fatalf("declared chainId=1 conflicts with signed chainId=%s but admission returned %v; status=%v support=%d resolveErr=%v Value=%s", tx.ChainId(), err, decision.Decision.Status, len(decision.Decision.Support), resolveErr, decision.Decision.Value)
	}
}

func TestTransactionByHashPendingContextDoesNotRescueInvalidPayload(t *testing.T) {
	request, observed, _ := observedPendingTransaction(t)
	raw := injectField(t, observed, "blockTimestamp", `null`)
	if _, err := processCanonicalRawForTest(context.Background(), processTransactionByHash, request, raw, nil); err != nil {
		t.Fatalf("valid baseline: %v", err)
	}
	for _, edit := range []struct{ key, value string }{
		{"hash", `"0x0000000000000000000000000000000000000000000000000000000000000001"`},
		{"r", `"0x1"`},
		{"type", `"0x7f"`},
	} {
		t.Run(edit.key, func(t *testing.T) {
			invalid := injectField(t, raw, edit.key, edit.value)
			before := bytes.Clone(invalid)
			_, admissionErr := processCanonicalRawForTest(context.Background(), processTransactionByHash, request, invalid, nil)
			if !errors.Is(admissionErr, rpc.ErrMalformedResponse) {
				t.Fatalf("pending context rescued invalid %s: %v", edit.key, admissionErr)
			}
			decision, err := resolveCanonical(t, request, adjudication.Corroboration{Floor: 2}, []rpc.Observation{
				{Attempted: true, Source: rpc.SourceRef{ID: "a"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}},
				{Attempted: true, Source: rpc.SourceRef{ID: "b"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}},
				{Attempted: true, Source: rpc.SourceRef{ID: "c"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage("null")}}},
				{Attempted: true, Source: rpc.SourceRef{ID: "d"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: admissionErr}}},
			})
			if !errors.Is(err, rpc.ErrConflict) || decision.Decision.Status == rpc.Corroborated || len(decision.Decision.Support) != 2 {
				t.Fatalf("invalid %s vote shrank fixed denominator: %+v, %v", edit.key, decision, err)
			}
			if !bytes.Equal(invalid, before) {
				t.Fatal("rejection mutated source evidence")
			}
		})
	}
}

func TestTransactionByHashCanonicalEncodingIsIdempotent(t *testing.T) {
	_, observed, _ := observedPendingTransaction(t)
	raw := injectField(t, observed, "blockTimestamp", `null`)
	first, err := normalizeTransactionByHash(raw)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		again, err := normalizeTransactionByHash(json.RawMessage(first))
		if err != nil || again != first {
			t.Fatalf("canonical encoding diverged at round %d: %s, %v", i, again, err)
		}
	}
}

func TestTransactionByHashDoesNotRepairNoncanonicalOfficialValues(t *testing.T) {
	raw := sampleResults(t, "block-receipt-tx", "tx-one")[0]
	request := rpc.Request{Method: MethodGetTransactionByHash, Params: []any{txHash(t, raw)}}
	for name, invalid := range map[string]json.RawMessage{
		"hex case":       json.RawMessage(strings.ReplaceAll(string(raw), `"0x`, `"0X`)),
		"quantity width": injectField(t, raw, "gas", `"0x01"`),
		"null required":  injectField(t, raw, "accessList", `null`),
		"wrong case key": injectField(t, deleteField(t, raw, "from"), "FROM", `"0x0000000000000000000000000000000000000001"`),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := processCanonicalRawForTest(context.Background(), processTransactionByHash, request, invalid, nil); !errors.Is(err, rpc.ErrMalformedResponse) {
				t.Fatalf("invalid official input admitted: %v", err)
			}
			if _, err := normalizeTransactionByHash(invalid); err == nil {
				t.Fatal("invalid official input acquired a comparison key")
			}
		})
	}
}
