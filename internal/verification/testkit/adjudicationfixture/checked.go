// Package adjudicationfixture builds synthetic checked engines for test suites.
package adjudicationfixture

import (
	"bytes"
	"encoding/json"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

type normalizer func(json.RawMessage) (string, error)
type encoder func(json.RawMessage) (json.RawMessage, error)

type strictFixture struct {
	encode        encoder
	floor         int
	allowProtocol bool
}

type StrictOption func(*strictFixture)

func WithCanonicalValue(encode encoder) StrictOption {
	return func(f *strictFixture) { f.encode = encode }
}

func WithRPCErrorBodies() StrictOption {
	return func(f *strictFixture) { f.allowProtocol = true }
}

func WithQuorum(floor int) StrictOption {
	return func(f *strictFixture) { f.floor = floor }
}

func Strict(key normalizer, opts ...StrictOption) adjudication.ReadEngine {
	var fixture strictFixture
	for _, opt := range opts {
		opt(&fixture)
	}
	var engineOpts []adjudication.CheckedStrictOption
	if fixture.encode == nil {
		engineOpts = append(engineOpts, adjudication.WithRepresentativeResult())
	}
	if fixture.allowProtocol {
		engineOpts = append(engineOpts, adjudication.WithProtocolCandidates())
	}
	engine := adjudication.NewCheckedStrictEngine(checked(key, fixture.encode), "", engineOpts...)
	if fixture.floor > 0 {
		return defaultRule{ReadEngine: engine, snapshot: adjudication.Corroboration{Floor: fixture.floor}}
	}
	return engine
}

func Median(key normalizer) adjudication.ReadEngine {
	return adjudication.NewCheckedMedianEngine(checked(key, copyValue))
}

func Local(key normalizer) adjudication.ReadEngine {
	return adjudication.NewCheckedLocalEngine(checked(key, copyValue), "")
}

func copyValue(raw json.RawMessage) (json.RawMessage, error) { return bytes.Clone(raw), nil }

func checked(key normalizer, encode encoder) adjudication.CheckedProcessor {
	return func(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
		var canonical json.RawMessage
		if encode != nil {
			var err error
			canonical, err = encode(view.Raw())
			if err != nil {
				return adjudication.ProcessedValue{}, err
			}
		}
		comparison, err := key(view.Raw())
		return adjudication.ProcessedValue{Key: comparison, Canonical: canonical}, err
	}
}

type defaultRule struct {
	adjudication.ReadEngine
	snapshot adjudication.Corroboration
}

func (r defaultRule) Evaluate(snapshot *adjudication.Corroboration, items []adjudication.SlotObservation) (rpc.Decision, error) {
	if snapshot == nil {
		snapshot = &r.snapshot
	}
	return r.ReadEngine.Evaluate(snapshot, items)
}

func (r defaultRule) Resolve(snapshot *adjudication.Corroboration, pendingLocal bool, items []adjudication.SlotObservation) (adjudication.Outcome, error) {
	if snapshot == nil {
		snapshot = &r.snapshot
	}
	return r.ReadEngine.Resolve(snapshot, pendingLocal, items)
}
