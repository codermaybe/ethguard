package values

// The call result's typed projection separates return data from an accepted
// eth_call revert envelope. The decision retains its guarantee. The adapter
// maps the neutral Revert onto its own error type, keeping this package free
// of adapter error semantics.

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

// Revert is one accepted execution revert's typed carrier: the selected
// provider's message and the data field in both its raw JSON form and, when
// the provider spelled it as hex, its decoded bytes.
type Revert struct {
	Message string
	// Data is set only when the provider data is a hex string. Missing and
	// JSON null leave it nil; empty bytes ("0x" or "0X") are a non-nil empty
	// slice. Revert data keeps the method's case-insensitive hex convention.
	Data []byte
	// DataRaw is the original JSON data value. Structured data stays here
	// and is not forced into hex. Missing data leaves DataRaw empty; JSON
	// null is retained as the bytes `null`.
	DataRaw json.RawMessage
}

// DecodeCallResult separates an accepted revert envelope from return
// data. A revert envelope (a JSON object carrying code or message) returns
// a *Revert with nil bytes; a hex data payload returns the decoded bytes;
// anything else is a malformed-response failure.
func DecodeCallResult(raw json.RawMessage) ([]byte, *Revert, error) {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && trimmed[0] == '{' {
		fields, err := callRevertMembers(raw)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: decode call result: %v", rpc.ErrMalformedResponse, err)
		}
		var code int
		var message string
		if len(fields.code) > 0 {
			if err := json.Unmarshal(fields.code, &code); err != nil {
				return nil, nil, fmt.Errorf("%w: decode call code: %v", rpc.ErrMalformedResponse, err)
			}
		}
		if len(fields.message) > 0 {
			if err := json.Unmarshal(fields.message, &message); err != nil {
				return nil, nil, fmt.Errorf("%w: decode call message: %v", rpc.ErrMalformedResponse, err)
			}
		}
		if code != 0 || message != "" {
			return nil, projectCallRevert(message, fields.data), nil
		}
	}
	if string(raw) == "null" {
		return nil, nil, fmt.Errorf("%w: null call result", rpc.ErrMalformedResponse)
	}
	out, err := decodeCallData(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: decode call result: %w", rpc.ErrMalformedResponse, err)
	}
	return out, nil, nil
}

// DecodeCallDecision projects one accepted call decision: a decision
// carrying revert context projects the envelope from the revert's own value;
// a plain decision projects its value through DecodeCallResult.
func DecodeCallDecision(decision rpc.Decision) ([]byte, *Revert, error) {
	if decision.Revert == nil {
		return DecodeCallResult(decision.Value)
	}
	fields, err := callRevertMembers(decision.Value)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: decode call revert: %v", rpc.ErrMalformedResponse, err)
	}
	return nil, projectCallRevert(decision.Revert.Message, fields.data), nil
}

// Keep exact decoded member names and borrowed value spans. In particular, an
// extension named Data must never restore an official data field withheld by
// adjudication. Only the retained public DataRaw needs its own allocation.
type callRevertFields struct {
	code, message, data json.RawMessage
}

func callRevertMembers(raw json.RawMessage) (callRevertFields, error) {
	var fields callRevertFields
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return fields, err
	}
	if view.Kind() != '{' {
		return fields, nil
	}
	err = view.Members(func(name string, value jsonsafe.Value) error {
		switch name {
		case "code":
			fields.code = value.Raw()
		case "message":
			fields.message = value.Raw()
		case "data":
			fields.data = value.Raw()
		}
		return nil
	})
	return fields, err
}

func projectCallRevert(message string, raw json.RawMessage) *Revert {
	revert := &Revert{Message: message, DataRaw: append(json.RawMessage(nil), raw...)}
	if len(raw) > 0 {
		if data, err := decodeRevertData(raw); err == nil {
			revert.Data = data
		}
	}
	return revert
}

func decodeCallData(raw json.RawMessage) ([]byte, error) {
	value, err := ethapi.NewCallResult(raw)
	if err != nil {
		return nil, err
	}
	return hex.DecodeString(string(value)[2:])
}

// Revert data belongs to the method's error-envelope contract. Its hex
// convention allows either case; successful DATA still uses the official
// generated validator above. Neither path rewrites the retained raw value.
func decodeRevertData(raw json.RawMessage) ([]byte, error) {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return nil, err
	}
	if len(text) < 2 || text[0] != '0' || (text[1] != 'x' && text[1] != 'X') {
		return nil, fmt.Errorf("revert data: expected a hex string")
	}
	return hex.DecodeString(text[2:])
}
