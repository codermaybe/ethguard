package methods

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// Canonical methods compile a processed-only execution contract and keep
// their standalone diagnostic normalizer. TestRegisteredSpecsDeclareOnlyReviewedProcessors below pins the
// reviewed object methods in both directions: every reviewed
// method declares a processor, and no other registered method does.
func processingSpec(method string, mutate func(*MethodSpec)) MethodSpec {
	spec := MethodSpec{
		Method:      method,
		Resolver:    ResolverStrict,
		Normalize:   func(raw json.RawMessage) (string, error) { return string(raw), nil },
		KeySource:   adjudication.RuleKeyCanonicalBytes,
		CompareKind: adjudication.RuleCompareMethodSpecific,
	}
	if mutate != nil {
		mutate(&spec)
	}
	return spec
}

func TestCompilePlanProcessorRequiresStrictCanonicalBytes(t *testing.T) {
	processor := func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		return adjudication.CanonicalResult{}, nil
	}
	cases := []struct {
		name   string
		mutate func(*MethodSpec)
	}{
		{"median-resolver", func(s *MethodSpec) {
			s.Resolver = ResolverMedian
			s.KeySource = ""
			s.CompareKind = adjudication.RuleCompareQuantity
		}},
		{"local-resolver", func(s *MethodSpec) { s.Resolver = ResolverLocal; s.KeySource = "" }},
		{"call-revert-resolver", func(s *MethodSpec) { s.Resolver = ResolverCallRevert; s.KeySource = "" }},
		{"normalizer-key", func(s *MethodSpec) { s.KeySource = adjudication.RuleKeyNormalizer }},
		{"no-normalizer-adapter", func(s *MethodSpec) { s.Normalize = nil }},
		{"raw-encoder", func(s *MethodSpec) { s.Encode = func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil } }},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			spec := processingSpec("test_processor_"+item.name, func(s *MethodSpec) {
				s.ProcessCanonical = processor
				item.mutate(s)
			})
			if _, err := CompilePlan(spec); err == nil {
				t.Fatalf("illegal processing assembly compiled: %+v", spec)
			}
		})
	}
}

func TestCompilePlanCanonicalContractHasIndependentNormalize(t *testing.T) {
	calls, normalizeCalls := 0, 0
	spec := processingSpec("test_processor_valid", func(s *MethodSpec) {
		s.Pending = PendingSpec{Mode: PendingObserve, Pos: 0}
		s.Normalize = func(raw json.RawMessage) (string, error) {
			normalizeCalls++
			return string(raw), nil
		}
		s.ProcessCanonical = func(_ context.Context, _ rpc.Request, view jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
			calls++
			return adjudication.NewCanonicalResult(view.Raw(), nil)
		}
	})
	plan, err := CompilePlan(spec)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Canonical == nil || plan.Resolver != nil {
		t.Fatalf("mixed or absent execution: %+v", plan)
	}
	raw := json.RawMessage(`"probe"`)
	if key, err := plan.Normalize(raw); err != nil || key != string(raw) || calls != 0 {
		t.Fatalf("standalone normalization = %q, %v; processing calls %d", key, err, calls)
	}
	result, err := processCanonicalRawForTest(context.Background(), plan.Canonical.Process, rpc.Request{Method: plan.Method}, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	obs, err := adjudication.NewCanonicalObservation(rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: "a"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}}, result)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := plan.Canonical.Resolver.ResolveCanonicalCorroborated(adjudication.Corroboration{Floor: 1}, []adjudication.CanonicalObservation{obs})
	if err != nil || string(outcome.Decision.Value) != string(raw) || calls != 1 {
		t.Fatalf("canonical resolution = %+v, %v; calls=%d", outcome, err, calls)
	}
	pending, err := plan.Canonical.ResolvePending([]adjudication.CanonicalObservation{obs})
	if err != nil || pending.Decision.Status != rpc.Selected || plan.Pending != spec.Pending || calls != 1 || normalizeCalls != 1 {
		t.Fatalf("pending lost its declaration or repeated processing: %+v, %v; process=%d normalize=%d", pending, err, calls, normalizeCalls)
	}
	if _, err := assembleResolver(spec, nil); err == nil {
		t.Fatal("canonical spec assembled a raw resolver")
	}
}

func TestRegisteredSpecsDeclareOnlyReviewedProcessors(t *testing.T) {
	reviewed := map[string]bool{
		MethodCreateAccessList:                  true,
		MethodSimulateV1:                        true,
		MethodFeeHistory:                        true,
		MethodGetBlockByNumber:                  true,
		MethodGetBlockByHash:                    true,
		MethodGetLogs:                           true,
		MethodGetTransactionByHash:              true,
		MethodGetTransactionByBlockHashAndIndex: true,
		MethodGetTransactionReceipt:             true,
		MethodGetBlockReceipts:                  true,
	}
	for _, spec := range Specs() {
		if got, want := spec.ProcessCanonical != nil, reviewed[spec.Method]; got != want {
			t.Errorf("registered method %s declares processor=%t, reviewed=%t", spec.Method, got, want)
		}
		delete(reviewed, spec.Method)
	}
	for method := range reviewed {
		t.Errorf("reviewed processor method %s is not registered", method)
	}
}
