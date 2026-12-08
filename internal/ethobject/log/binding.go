// Package log contains the shared Ethereum log object validation rules.
package log

import (
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// ValidateResponse validates a getLogs response and binds it to its request.
func ValidateResponse(req rpc.Request, value json.RawMessage) error {
	view, err := jsonsafe.Parse(value)
	if err != nil {
		return fmt.Errorf("log JSON: %w", err)
	}
	return ValidateResponseChecked(req, view)
}

// ValidateResponseChecked binds one already JSON-safe response to its request.
func ValidateResponseChecked(req rpc.Request, view jsonsafe.Value) error {
	if err := validateLogsChecked(view); err != nil {
		return err
	}
	binding, err := responseBinding(req)
	if err != nil {
		return err
	}
	if binding.hash == nil && binding.from == nil && binding.to == nil {
		return nil
	}
	return view.Elements(func(i int, item jsonsafe.Value) error {
		fields, err := response.ReadLog(item, true)
		if err != nil {
			return err
		}
		return binding.checkFields(i, fields)
	})
}

func (b logBinding) checkFields(i int, fields response.LogFields) error {
	if b.hash != nil {
		hash, err := codec.DecodeJSONString(fields.BlockHash.Raw())
		if err != nil || protocol.HexToHash(hash) != *b.hash {
			return fmt.Errorf("log %d blockHash does not match requested blockHash", i)
		}
		return nil
	}
	if b.from == nil && b.to == nil {
		return nil
	}
	if fields.BlockNumber.Kind() == 0 || fields.BlockNumber.Kind() == 'n' {
		return fmt.Errorf("log %d missing blockNumber", i)
	}
	number, err := codec.DecodeJSONString(fields.BlockNumber.Raw())
	if err != nil {
		return fmt.Errorf("log %d blockNumber is out of range", i)
	}
	height, err := strconv.ParseUint(number[2:], 16, 64)
	if err != nil {
		return fmt.Errorf("log %d blockNumber is out of range", i)
	}
	if b.from != nil && height < *b.from || b.to != nil && height > *b.to {
		return fmt.Errorf("log %d blockNumber is outside requested range", i)
	}
	return nil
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
		value, err := EncodeOne(row)
		if err != nil {
			return fmt.Errorf("log %d: %w", i, err)
		}
		if err := binding.checkValue(i, value); err != nil {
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

func (b logBinding) checkValue(i int, value ethapi.Log) error {
	if b.hash != nil {
		if value.BlockHash == nil || protocol.HexToHash(string(*value.BlockHash)) != *b.hash {
			return fmt.Errorf("log %d blockHash does not match requested blockHash", i)
		}
		return nil
	}
	if b.from == nil && b.to == nil {
		return nil
	}
	if value.BlockNumber == nil {
		return fmt.Errorf("log %d missing blockNumber", i)
	}
	number, ok := new(big.Int).SetString(string(*value.BlockNumber)[2:], 16)
	if !ok || !number.IsUint64() {
		return fmt.Errorf("log %d blockNumber is out of range", i)
	}
	height := number.Uint64()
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
