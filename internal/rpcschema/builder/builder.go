// Package builder turns an official, dereferenced execution-apis openrpc.json
// into the small methods.json bundle embedded by ethguard.
package builder

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

var errVersionRequired = errors.New("version is required")

// The standalone builders decode only their own fields. BuildSelected feeds
// these same indexes from the complete document needed for the inventory.
type resultSchemas map[string]json.RawMessage
type requestDescriptors map[string]json.RawMessage

// Build selects result schemas from a dereferenced OpenRPC document. Methods
// is an explicit policy boundary: provider observations never influence it.
func Build(openRPC []byte, version string, methods []string) ([]byte, error) {
	if version == "" {
		return nil, errVersionRequired
	}
	if len(methods) == 0 {
		return nil, errors.New("method set is empty")
	}
	var document struct {
		Methods []struct {
			Name   string `json:"name"`
			Result *struct {
				Schema json.RawMessage `json:"schema"`
			} `json:"result"`
		} `json:"methods"`
	}
	if err := json.Unmarshal(openRPC, &document); err != nil {
		return nil, fmt.Errorf("openrpc: %w", err)
	}
	available := make(resultSchemas, len(document.Methods))
	for _, method := range document.Methods {
		if method.Result == nil {
			continue
		}
		if err := available.add(method.Name, method.Result.Schema); err != nil {
			return nil, err
		}
	}
	return available.build(version, methods)
}

func (available resultSchemas) add(name string, schema json.RawMessage) error {
	if name == "" || len(schema) == 0 {
		return nil
	}
	if _, duplicate := available[name]; duplicate {
		return fmt.Errorf("duplicate method %q", name)
	}
	available[name] = schema
	return nil
}

func (available resultSchemas) build(version string, methods []string) ([]byte, error) {
	ordered := append([]string(nil), methods...)
	sort.Strings(ordered)
	results := make(map[string]json.RawMessage, len(ordered))
	for _, name := range ordered {
		if _, duplicate := results[name]; name == "" || duplicate {
			return nil, fmt.Errorf("invalid or duplicate method %q", name)
		}
		schema, ok := available[name]
		if !ok {
			return nil, fmt.Errorf("method %q has no result.schema in openrpc", name)
		}
		results[name] = schema
	}
	return encode(struct {
		Version string                     `json:"version"`
		Results map[string]json.RawMessage `json:"results"`
	}{version, results})
}

// BuildRequests preserves the parameter descriptors of official eth_ and net_
// RPC methods. This is reference inventory, not an executable-method list:
// catalog/ReadPlan continues to decide which methods callers can execute.
func BuildRequests(openRPC []byte, version string, prefixes ...string) ([]byte, error) {
	if version == "" {
		return nil, errVersionRequired
	}
	var document struct {
		Methods []struct {
			Name   string          `json:"name"`
			Params json.RawMessage `json:"params"`
		} `json:"methods"`
	}
	if err := json.Unmarshal(openRPC, &document); err != nil {
		return nil, fmt.Errorf("openrpc: %w", err)
	}
	if len(prefixes) == 0 {
		return nil, errors.New("request inventory prefixes are required")
	}
	requests := requestDescriptors{}
	for _, method := range document.Methods {
		if err := requests.add(method.Name, method.Params, prefixes); err != nil {
			return nil, err
		}
	}
	return requests.build(version)
}

func (requests requestDescriptors) add(name string, params json.RawMessage, prefixes []string) error {
	for _, prefix := range prefixes {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if _, duplicate := requests[name]; duplicate {
			return fmt.Errorf("duplicate method %q", name)
		}
		if len(params) == 0 || bytes.Equal(params, []byte("null")) {
			return fmt.Errorf("method %q has no params descriptor", name)
		}
		// Unmarshal already isolated one valid JSON value. Only ask it for
		// a type error on non-arrays; the inventory decodes the elements.
		if params[0] != '[' {
			var array []json.RawMessage
			return fmt.Errorf("method %q params must be an array: %w", name, json.Unmarshal(params, &array))
		}
		requests[name] = params
		break
	}
	return nil
}

func (requests requestDescriptors) build(version string) ([]byte, error) {
	if len(requests) == 0 {
		return nil, errors.New("no selected request schemas")
	}
	return encode(struct {
		Version  string             `json:"version"`
		Requests requestDescriptors `json:"requests"`
	}{version, requests})
}

func encode(output any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetIndent("", " ")
	if err := encoder.Encode(output); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
