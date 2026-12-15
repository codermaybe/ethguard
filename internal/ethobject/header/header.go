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

// Prepared holds the products of one header admission. Hash is the computed
// hash that matched the wire declaration. Callers can retain Value alone.
type Prepared struct {
	Value    *ethapi.Header
	Protocol *protocol.Header
	Hash     protocol.Hash
}

// Prepare validates the original official spelling before protocol conversion
// and checks the declared wire hash against the computed header hash.
func Prepare(raw json.RawMessage) (Prepared, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return Prepared{}, fmt.Errorf("header JSON: %w", err)
	}
	return prepareChecked(view)
}

// Decode returns the verified protocol header. A Header has no uncle payload,
// so a historical nonempty uncle root is valid.
func Decode(raw json.RawMessage) (*protocol.Header, error) {
	p, err := Prepare(raw)
	return p.Protocol, err
}

// DecodeWithCanonical returns canonical bytes and the protocol Header from
// the same original-header check. Callers needing both products share the
// checked generated value rather than independently preparing it twice.
func DecodeWithCanonical(raw json.RawMessage) (json.RawMessage, *protocol.Header, error) {
	p, err := Prepare(raw)
	if err != nil {
		return nil, nil, err
	}
	canonical, err := codec.MarshalNoEscape(p.Value)
	if err != nil {
		return nil, nil, err
	}
	return canonical, p.Protocol, nil
}

// Normalize checks the original commitment and returns the independent
// canonical official Header. It never manufactures a header from a
// number/hash reference or re-encodes geth's self-computed hash as evidence.
func Normalize(raw json.RawMessage) (json.RawMessage, error) {
	canonical, _, err := DecodeWithCanonical(raw)
	return canonical, err
}

// DecodeValueChecked consumes one complete safety-checked header view.
func DecodeValueChecked(view jsonsafe.Value) (*ethapi.Header, error) {
	p, err := prepareChecked(view)
	return p.Value, err
}

// DecodeChecked shares the checked source view with enclosing object owners.
func DecodeChecked(view jsonsafe.Value) (*protocol.Header, error) {
	p, err := prepareChecked(view)
	return p.Protocol, err
}

func prepareChecked(view jsonsafe.Value) (Prepared, error) {
	projected, err := response.ProjectHeader(view)
	if err != nil {
		return Prepared{}, err
	}
	value, err := ethapi.NewHeader(projected)
	if err != nil {
		return Prepared{}, fmt.Errorf("header: %w", err)
	}
	head, hash, err := verify(&value)
	if err != nil {
		return Prepared{}, err
	}
	return Prepared{Value: &value, Protocol: head, Hash: hash}, nil
}

// FromAdmitted builds a private protocol header from an immutable Header
// already checked by the generated schema. Raw responses must go through
// prepareChecked first, before protocol conversion can pad fixed-width fields.
func FromAdmitted(value ethapi.Header) (*protocol.Header, error) {
	head, _, err := verify(&value)
	return head, err
}

func verify(value *ethapi.Header) (*protocol.Header, protocol.Hash, error) {
	head, err := fromrpc.Header(*value)
	if err != nil {
		return nil, protocol.Hash{}, fmt.Errorf("header: invalid payload: %w", err)
	}
	hash := head.Hash()
	if protocol.HexToHash(string(value.Hash)) != hash {
		return nil, protocol.Hash{}, fmt.Errorf("header: wire hash disagrees with computed header hash")
	}
	return head, hash, nil
}
