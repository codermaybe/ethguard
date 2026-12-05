// Package log contains the shared Ethereum log object validation rules.
package log

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/rpc"
)

// ValidateResponse validates a getLogs response and binds it to its request.
func ValidateResponse(req rpc.Request, value json.RawMessage) error {
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return fmt.Errorf("logs: expected an array")
	}
	rows, err := jsonsafe.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("log JSON: %w", err)
	}
	if rows.Kind() != '[' {
		return fmt.Errorf("logs: expected an array")
	}
	if err := rows.Elements(func(i int, row jsonsafe.Value) error {
		if err := Validate(row.Raw()); err != nil {
			return fmt.Errorf("logs[%d]: %w", i, err)
		}
		return nil
	}); err != nil {
		return err
	}
	binding, err := responseBinding(req)
	if err != nil {
		return err
	}
	if binding.hash == nil && binding.from == nil && binding.to == nil {
		return nil
	}
	return rows.Elements(func(i int, row jsonsafe.Value) error {
		fields, err := jsonsafe.ObjectFields(row.Raw())
		if err != nil {
			return fmt.Errorf("log %d is malformed: %w", i, err)
		}
		return binding.check(i, fields)
	})
}

// ValidateRequestBinding ensures logs match the requested hash or block range.
func ValidateRequestBinding(req rpc.Request, rows []json.RawMessage) error {
	binding, err := responseBinding(req)
	if err != nil {
		return err
	}
	if binding.hash == nil && binding.from == nil && binding.to == nil {
		return nil
	}
	for i, row := range rows {
		obj, err := jsonsafe.ObjectFields(row)
		if err != nil && binding.hash == nil {
			return fmt.Errorf("log %d is malformed: %w", i, err)
		}
		if err := binding.check(i, obj); err != nil {
			return err
		}
	}
	return nil
}

type logBinding struct {
	hash     *protocol.Hash
	from, to *uint64
}

func responseBinding(req rpc.Request) (logBinding, error) {
	var binding logBinding
	if len(req.Params) != 1 {
		return binding, nil
	}
	filter, ok := req.Params[0].(map[string]any)
	if !ok {
		return binding, nil
	}
	if requested, ok := filter["blockHash"]; ok {
		want, ok := ValueHash(requested)
		if !ok {
			return binding, fmt.Errorf("blockHash filter must be a 32-byte hash")
		}
		binding.hash = &want
		return binding, nil
	}
	if value, ok := filter["fromBlock"]; ok {
		bound, err := requestQuantity(value)
		if err != nil {
			return binding, fmt.Errorf("fromBlock is invalid: %w", err)
		}
		binding.from = &bound
	}
	if value, ok := filter["toBlock"]; ok {
		bound, err := requestQuantity(value)
		if err != nil {
			return binding, fmt.Errorf("toBlock is invalid: %w", err)
		}
		binding.to = &bound
	}
	if binding.from != nil && binding.to != nil && *binding.from > *binding.to {
		return binding, fmt.Errorf("fromBlock is greater than toBlock")
	}
	return binding, nil
}

func (b logBinding) check(i int, obj map[string]json.RawMessage) error {
	if b.hash != nil {
		var got protocol.Hash
		if err := json.Unmarshal(obj["blockHash"], &got); err != nil || got != *b.hash {
			return fmt.Errorf("log %d blockHash does not match requested blockHash", i)
		}
		return nil
	}
	if b.from == nil && b.to == nil {
		return nil
	}
	block, err := codec.NormalizeWireQuantity(obj["blockNumber"])
	if err != nil {
		return fmt.Errorf("log %d blockNumber: %w", i, err)
	}
	value, ok := new(big.Int).SetString(block, 10)
	if !ok || !value.IsUint64() {
		return fmt.Errorf("log %d blockNumber is out of range", i)
	}
	height := value.Uint64()
	if b.from != nil && height < *b.from || b.to != nil && height > *b.to {
		return fmt.Errorf("log %d blockNumber is outside requested range", i)
	}
	return nil
}

// requestQuantity parses one block-range bound at admission time. It must
// mirror the request-side grammar (validateLogBound / logBoundQuantity):
// "earliest" is the genesis bound and compares as height 0, and both hex
// prefixes are accepted, so a bound the plan layer let through can never
// resurface here as a per-source response malformation. Pinned moving tags
// never reach this point — the reference phase rewrites them into heights —
// and an unpinned tag fails closed below.
func requestQuantity(value any) (uint64, error) {
	s, ok := value.(string)
	if !ok {
		return 0, fmt.Errorf("invalid quantity")
	}
	if strings.EqualFold(s, "earliest") {
		return 0, nil
	}
	if len(s) < 3 || (s[:2] != "0x" && s[:2] != "0X") {
		return 0, fmt.Errorf("invalid quantity")
	}
	n, ok := new(big.Int).SetString(s[2:], 16)
	if !ok || n.Sign() < 0 || !n.IsUint64() {
		return 0, fmt.Errorf("invalid quantity")
	}
	return n.Uint64(), nil
}

// ValueHash parses a typed or string hash filter.
func ValueHash(value any) (protocol.Hash, bool) {
	switch v := value.(type) {
	case protocol.Hash:
		return v, true
	case string:
		if len(v) != 66 || !protocol.IsHexHash(v) {
			return protocol.Hash{}, false
		}
		return protocol.HexToHash(v), true
	default:
		return protocol.Hash{}, false
	}
}
