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
	rule            *Corroboration
	includeRPCError bool
	compareKind     string
	encode          testEncoder
	checked         CheckedProcessor
}

type StrictOption func(*testEngineConfig)
type MedianOption = StrictOption
type LocalOption = StrictOption

func (c *testEngineConfig) ensureRule() *Corroboration {
	if c.rule == nil {
		c.rule = &Corroboration{}
	}
	return c.rule
}

func WithQuorum(n int) StrictOption {
	return func(c *testEngineConfig) {
		if n <= 0 {
			panic("test quorum must be positive")
		}
		c.ensureRule().Floor = n
	}
}

func WithUnanimity() StrictOption {
	return func(c *testEngineConfig) { c.ensureRule().Mode = rpc.CorroborationUnanimity }
}

func WithRPCErrorBodies() StrictOption {
	return func(c *testEngineConfig) { c.includeRPCError = true }
}

func WithRuleCompareKind(kind string) StrictOption {
	return func(c *testEngineConfig) { c.compareKind = kind }
}

func WithCanonicalValue(encode testEncoder) StrictOption {
	return func(c *testEngineConfig) { c.encode = encode }
}

func WithCheckedProcessing(process CheckedProcessor) StrictOption {
	return func(c *testEngineConfig) { c.checked = process }
}

func WithMedianCanonical(encode testEncoder) MedianOption { return WithCanonicalValue(encode) }
func WithLocalCanonical(encode testEncoder) LocalOption   { return WithCanonicalValue(encode) }

func WithMedianCheckedProcessing(process CheckedProcessor) MedianOption {
	return WithCheckedProcessing(process)
}

func WithLocalCheckedProcessing(process CheckedProcessor) LocalOption {
	return WithCheckedProcessing(process)
}

func testConfig(opts []StrictOption) testEngineConfig {
	var c testEngineConfig
	for _, opt := range opts {
		opt(&c)
	}
	return c
}

func testCheckedProcessor(normalize func(json.RawMessage) (string, error), c testEngineConfig, local, call bool) CheckedProcessor {
	if c.checked != nil || normalize == nil {
		return c.checked
	}
	return func(view jsonsafe.Value) (ProcessedValue, error) {
		raw := view.Raw()
		var key string
		if local {
			var err error
			key, err = normalize(raw)
			if err != nil {
				return ProcessedValue{}, err
			}
		}
		var canonical json.RawMessage
		if c.encode != nil {
			encoded, err := c.encode(raw)
			if err != nil {
				switch {
				case local:
					return ProcessedValue{}, localEncodingFailure{err}
				case call && errors.Is(err, rpc.ErrNotCanonicalScalar) && view.Kind() != '"':
				case call && errors.Is(err, rpc.ErrNotCanonicalScalar):
					return ProcessedValue{}, fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)
				default:
					return ProcessedValue{}, err
				}
			}
			canonical = bytes.Clone(encoded)
		}
		if !local {
			var err error
			key, err = normalize(raw)
			if err != nil {
				return ProcessedValue{}, err
			}
		}
		return ProcessedValue{Key: key, Canonical: canonical}, nil
	}
}

func NewStrictEngine(normalize func(json.RawMessage) (string, error), opts ...StrictOption) ReadEngine {
	c := testConfig(opts)
	return strictFunc{checked: testCheckedProcessor(normalize, c, false, false), canonical: c.encode != nil, canonicalKey: c.encode != nil,
		corroboration: c.rule, includeRPCError: c.includeRPCError, compareKind: c.compareKind}
}

func NewMedianEngine(normalize func(json.RawMessage) (string, error), opts ...MedianOption) ReadEngine {
	c := testConfig(opts)
	return medianFunc{checked: testCheckedProcessor(normalize, c, false, false), canonical: c.encode != nil}
}

func NewLocalEngine(normalize func(json.RawMessage) (string, error), opts ...LocalOption) ReadEngine {
	c := testConfig(opts)
	return localFunc{checked: testCheckedProcessor(normalize, c, true, false), canonical: c.encode != nil}
}

func NewCallRevertEngine(normalize func(json.RawMessage) (string, error), opts ...StrictOption) ReadEngine {
	c := testConfig(opts)
	return callRevertFunc{checked: testCheckedProcessor(normalize, c, false, true), canonical: c.encode != nil,
		fallback: c.rule, includeRPCError: c.includeRPCError}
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
