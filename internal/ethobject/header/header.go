// Package header owns the shared mined-header integrity checks. Method
// request binding and null/query policy remain with the caller.
package header

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/protocol/fromrpc"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
)

// Reference-only detection follows the generated Header model's JSON tags.
// Complete Header projection and validation use the generated response reader.
var fields = func() []string {
	t := reflect.TypeOf(ethapi.Header{})
	names := make([]string, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		name := strings.Split(t.Field(i).Tag.Get("json"), ",")[0]
		if name != "" && name != "-" {
			names = append(names, name)
		}
	}
	return names
}()

// ReferenceOnly reports whether an already decoded source declares no
// official Header members besides number/hash. Even an explicit null optional
// member counts as a Header declaration before projection.
func ReferenceOnly(source map[string]json.RawMessage) bool {
	for _, name := range fields {
		if name == "number" || name == "hash" {
			continue
		}
		if _, present := source[name]; present {
			return false
		}
	}
	return true
}

// Projection validates and selects the complete official Header shape.
// Unknown members are excluded; invalid official values remain errors.
func Projection(raw json.RawMessage) (json.RawMessage, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("header JSON: %w", err)
	}
	return response.ProjectHeader(view)
}

// Decode checks the original declared wire hash against the header's own
// hash. Generated validation runs on the original official spelling before
// the native protocol projection.
// A Header has no uncle payload; a historical nonempty uncle root is valid.
func Decode(raw json.RawMessage) (*protocol.Header, error) {
	_, head, err := prepare(raw)
	return head, err
}

// DecodeWithCanonical returns canonical bytes and the protocol Header from
// the same original-header check. Callers needing both products share the
// checked generated value rather than independently preparing it twice.
func DecodeWithCanonical(raw json.RawMessage) (json.RawMessage, *protocol.Header, error) {
	value, head, err := prepare(raw)
	if err != nil {
		return nil, nil, err
	}
	canonical, err := codec.MarshalNoEscape(value)
	if err != nil {
		return nil, nil, err
	}
	return canonical, head, nil
}

// Normalize checks the original commitment and returns the independent
// canonical official Header. It never manufactures a header from a
// number/hash reference or re-encodes geth's self-computed hash as evidence.
func Normalize(raw json.RawMessage) (json.RawMessage, error) {
	canonical, _, err := DecodeWithCanonical(raw)
	return canonical, err
}

// DecodeValue returns the checked official Header with independent ownership,
// without encoding bytes that a typed consumer does not need.
func DecodeValue(raw json.RawMessage) (*ethapi.Header, error) {
	value, _, err := prepare(raw)
	return value, err
}

func prepare(raw json.RawMessage) (*ethapi.Header, *protocol.Header, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("header JSON: %w", err)
	}
	return prepareChecked(view)
}

// DecodeValueChecked consumes one complete safety-checked header view.
func DecodeValueChecked(view jsonsafe.Value) (*ethapi.Header, error) {
	value, _, err := prepareChecked(view)
	return value, err
}

// DecodeChecked shares the checked source view with enclosing object owners.
func DecodeChecked(view jsonsafe.Value) (*protocol.Header, error) {
	_, head, err := prepareChecked(view)
	return head, err
}

func prepareChecked(view jsonsafe.Value) (*ethapi.Header, *protocol.Header, error) {
	projected, err := response.ProjectHeader(view)
	if err != nil {
		return nil, nil, err
	}
	value, err := ethapi.NewHeader(projected)
	if err != nil {
		return nil, nil, fmt.Errorf("header: %w", err)
	}
	head, err := fromrpc.Header(value)
	if err != nil {
		return nil, nil, fmt.Errorf("header: invalid payload: %w", err)
	}
	if protocol.HexToHash(string(value.Hash)) != head.Hash() {
		return nil, nil, fmt.Errorf("header: wire hash disagrees with computed header hash")
	}
	return &value, head, nil
}
