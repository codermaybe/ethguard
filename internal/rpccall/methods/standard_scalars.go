package methods

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// Raw offline capabilities enter through the same checked interpretation as
// collected responses. Neither adapter calls the other raw-input capability.
func checkedResult(process adjudication.CheckedProcessor) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		view, err := jsonsafe.Parse(raw)
		if err != nil {
			return "", err
		}
		value, err := process(view)
		return value.Key, err
	}
}

// Each binding validates the original view through its generated method root.
// The method wrapper retains the stable scalar diagnostic class, and the
// generated schema path stays in the wrapped cause.
func readQuantity(method string, view jsonsafe.Value, allowNull bool) (string, error) {
	if err := response.ValidateResult(method, view); err != nil {
		return "", fmt.Errorf("%w: hex quantity: %w", rpc.ErrMalformedResponse, err)
	}
	if view.Kind() == 'n' {
		if !allowNull {
			return "", fmt.Errorf("%w: hex quantity: null is not admitted by this method", rpc.ErrMalformedResponse)
		}
		return "", nil
	}
	text, err := codec.DecodeJSONString(view.Raw())
	if err != nil {
		return "", fmt.Errorf("%w: hex quantity: %w", rpc.ErrMalformedResponse, err)
	}
	return text, nil
}

func standardQuantityProcessing(method string) adjudication.CheckedProcessor {
	return standardNullableQuantityProcessing(method, false)
}

func standardNullableQuantityProcessing(method string, allowNull bool) adjudication.CheckedProcessor {
	return func(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
		text, err := readQuantity(method, view, allowNull)
		if err != nil {
			return adjudication.ProcessedValue{}, err
		}
		if view.Kind() == 'n' {
			return adjudication.ProcessedValue{Canonical: json.RawMessage("null")}, nil
		}
		if !codec.IsCanonicalQuantity(text) {
			return adjudication.ProcessedValue{}, fmt.Errorf("%w: hex quantity: invalid canonical quantity %q", rpc.ErrMalformedResponse, text)
		}
		canonical, err := json.Marshal(text)
		return adjudication.ProcessedValue{Canonical: canonical}, err
	}
}

func readDecimalQuantity(method string, view jsonsafe.Value, allowNull bool) (text, key string, err error) {
	text, err = readQuantity(method, view, allowNull)
	if err != nil {
		return "", "", err
	}
	if view.Kind() == 'n' {
		return "", "null", nil
	}
	key, err = codec.QuantityDecimal(text)
	if err != nil {
		return "", "", fmt.Errorf("%w: hex quantity: %w", rpc.ErrMalformedResponse, err)
	}
	return text, key, nil
}

func medianQuantityProcessing(method string) adjudication.CheckedProcessor {
	return func(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
		text, key, err := readDecimalQuantity(method, view, false)
		if err != nil {
			return adjudication.ProcessedValue{}, err
		}
		canonical, err := json.Marshal(text)
		return adjudication.ProcessedValue{Key: key, Canonical: canonical}, err
	}
}

func standardQuantityResult(method string) func(json.RawMessage) (string, error) {
	return standardNullableQuantityResult(method, false)
}

func standardNullableQuantityResult(method string, allowNull bool) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		view, err := jsonsafe.Parse(raw)
		if err != nil {
			return "", err
		}
		_, key, err := readDecimalQuantity(method, view, allowNull)
		return key, err
	}
}

func standardDataProcessing(method string, size int) adjudication.CheckedProcessor {
	return func(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
		kind := "hex data"
		if size > 0 {
			kind = "storage word"
		}
		if err := response.ValidateResult(method, view); err != nil {
			return adjudication.ProcessedValue{}, fmt.Errorf("%w: %s: %w", rpc.ErrMalformedResponse, kind, err)
		}
		text, err := codec.DecodeJSONString(view.Raw())
		if err != nil {
			return adjudication.ProcessedValue{}, fmt.Errorf("%w: %s: %w", rpc.ErrMalformedResponse, kind, err)
		}
		if size > 0 && len(text) != 2+2*size {
			return adjudication.ProcessedValue{}, fmt.Errorf("%w: storage word: expected %d-byte data", rpc.ErrMalformedResponse, size)
		}
		canonical, err := json.Marshal(text)
		return adjudication.ProcessedValue{Key: text, Canonical: canonical}, err
	}
}

func standardDataResult(method string, size int) func(json.RawMessage) (string, error) {
	return checkedResult(standardDataProcessing(method, size))
}

func processNetworkVersion(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
	if err := response.ValidateResult(MethodNetVersion, view); err != nil {
		return adjudication.ProcessedValue{}, fmt.Errorf("%w: decimal string: %w", rpc.ErrMalformedResponse, err)
	}
	text, err := codec.DecodeJSONString(view.Raw())
	if err != nil {
		return adjudication.ProcessedValue{}, fmt.Errorf("%w: decimal string: %w", rpc.ErrMalformedResponse, err)
	}
	canonical, err := json.Marshal(text)
	return adjudication.ProcessedValue{Key: text, Canonical: canonical}, err
}

func normalizeNetworkVersion(raw json.RawMessage) (string, error) {
	return checkedResult(processNetworkVersion)(raw)
}

func processListening(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
	if err := response.ValidateResult(MethodListening, view); err != nil {
		return adjudication.ProcessedValue{}, fmt.Errorf("%w: listening: %w", rpc.ErrMalformedResponse, err)
	}
	value := view.Kind() == 't'
	text := strconv.FormatBool(value)
	return adjudication.ProcessedValue{Key: text, Canonical: json.RawMessage(text)}, nil
}
