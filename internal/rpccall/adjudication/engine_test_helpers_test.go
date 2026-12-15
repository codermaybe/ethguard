package adjudication

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

type testEncoder func(json.RawMessage) (json.RawMessage, error)

type testEngineConfig struct {
	includeRPCError bool
	encode          testEncoder
}

type StrictOption func(*testEngineConfig)
type MedianOption = StrictOption

func WithRPCErrorBodies() StrictOption {
	return func(c *testEngineConfig) { c.includeRPCError = true }
}

func WithCanonicalValue(encode testEncoder) StrictOption {
	return func(c *testEngineConfig) { c.encode = encode }
}

func WithMedianCanonical(encode testEncoder) MedianOption { return WithCanonicalValue(encode) }

func testConfig(opts []StrictOption) testEngineConfig {
	var c testEngineConfig
	for _, opt := range opts {
		opt(&c)
	}
	return c
}

func testCheckedProcessor(normalize func(json.RawMessage) (string, error), c testEngineConfig, call bool) CheckedProcessor {
	if normalize == nil {
		return nil
	}
	return func(view jsonsafe.Value) (ProcessedValue, error) {
		raw := view.Raw()
		var canonical json.RawMessage
		if c.encode != nil {
			encoded, err := c.encode(raw)
			if err != nil {
				switch {
				case call && errors.Is(err, rpc.ErrNotCanonicalScalar) && view.Kind() != '"':
				case call && errors.Is(err, rpc.ErrNotCanonicalScalar):
					return ProcessedValue{}, fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)
				default:
					return ProcessedValue{}, err
				}
			}
			canonical = bytes.Clone(encoded)
		}
		key, err := normalize(raw)
		return ProcessedValue{Key: key, Canonical: canonical}, err
	}
}

func NewStrictEngine(normalize func(json.RawMessage) (string, error), opts ...StrictOption) ReadEngine {
	c := testConfig(opts)
	return strictFunc{checked: testCheckedProcessor(normalize, c, false), canonical: c.encode != nil, canonicalKey: c.encode != nil,
		includeRPCError: c.includeRPCError}
}

func NewMedianEngine(normalize func(json.RawMessage) (string, error), opts ...MedianOption) ReadEngine {
	c := testConfig(opts)
	return medianFunc{checked: testCheckedProcessor(normalize, c, false), canonical: c.encode != nil}
}

func localTestEngine(normalize func(json.RawMessage) (string, error)) ReadEngine {
	return NewCheckedLocalEngine(func(v jsonsafe.Value) (ProcessedValue, error) {
		key, err := normalize(v.Raw())
		if err != nil {
			return ProcessedValue{}, err
		}
		return ProcessedValue{Key: key, Canonical: bytes.Clone(v.Raw())}, nil
	}, "")
}

func NewCallRevertEngine(normalize func(json.RawMessage) (string, error), opts ...StrictOption) ReadEngine {
	c := testConfig(opts)
	return callRevertFunc{checked: testCheckedProcessor(normalize, c, true), canonical: c.encode != nil,
		includeRPCError: c.includeRPCError}
}

func processSlots(obs []rpc.Observation, engine ReadEngine) []SlotObservation {
	items := make([]SlotObservation, len(obs))
	for i, item := range obs {
		items[i] = processObservation(context.Background(), rpc.Request{}, item, engine)
	}
	return items
}

func parsedView(t *testing.T, item rpc.Observation) jsonsafe.Value {
	t.Helper()
	raw, err := item.Response.Candidate(true)
	if err != nil {
		t.Fatal(err)
	}
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return view
}
func processCall(engine ReadEngine, item rpc.Observation) SlotObservation {
	return engine.Process(context.Background(), rpc.Request{}, item, mustView(item), nil)
}
func mustView(item rpc.Observation) jsonsafe.Value {
	raw, err := item.Response.Candidate(true)
	if err != nil {
		return jsonsafe.Value{}
	}
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return jsonsafe.Value{}
	}
	return view
}
func sourceFactsFromSlots(items []SlotObservation) []rpc.SourceSummary { return slotSources(items) }
