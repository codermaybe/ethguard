// Package adjudicationfixture builds synthetic checked engines for test suites.
package adjudicationfixture

import (
	"bytes"
	"encoding/json"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

type normalizer func(json.RawMessage) (string, error)
type encoder func(json.RawMessage) (json.RawMessage, error)

// Strict compares and returns the owned bytes produced by encode.
func Strict(encode encoder) adjudication.ReadEngine {
	return adjudication.NewCheckedStrictEngine(func(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
		canonical, err := encode(view.Raw())
		return adjudication.ProcessedValue{Canonical: canonical}, err
	}, "")
}

func Median(key normalizer) adjudication.ReadEngine {
	return adjudication.NewCheckedMedianEngine(checked(key))
}

func Local(key normalizer) adjudication.ReadEngine {
	return adjudication.NewCheckedLocalEngine(checked(key), "")
}

func checked(key normalizer) adjudication.CheckedProcessor {
	return func(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
		comparison, err := key(view.Raw())
		return adjudication.ProcessedValue{Key: comparison, Canonical: bytes.Clone(view.Raw())}, err
	}
}
