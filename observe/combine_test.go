package observe

import "testing"

type recorderFunc func(DecisionEvent)

func (f recorderFunc) RecordDecision(e DecisionEvent) { f(e) }

func TestCombineIsolatesObserverMutationAndPanic(t *testing.T) {
	original := DecisionEvent{Method: "eth_chainId", Attempts: []SourceEvent{{Source: "original"}}}
	var received []DecisionEvent
	first := recorderFunc(func(e DecisionEvent) { e.Attempts[0].Source = "mutated"; panic("sink failed") })
	second := recorderFunc(func(e DecisionEvent) { received = append(received, e) })
	Combine(nil, first, second).RecordDecision(original)
	if len(received) != 1 || received[0].Attempts[0].Source != "original" || original.Attempts[0].Source != "original" {
		t.Fatalf("observer isolation: received=%+v original=%+v", received, original)
	}
	received[0].Attempts[0].Source = "retained"
	if original.Attempts[0].Source != "original" {
		t.Fatal("retained event aliases original")
	}
	Combine().RecordDecision(original)
}
