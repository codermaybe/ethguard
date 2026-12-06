package values

// The call result's typed projection separates return data from an accepted
// eth_call revert envelope. The decision retains its guarantee. The adapter
// maps the neutral Revert onto its own error type, keeping this package free
// of adapter error semantics.

import (
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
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
	var envelope struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && (envelope.Code != 0 || envelope.Message != "") {
		revert := &Revert{Message: envelope.Message, DataRaw: append(json.RawMessage(nil), envelope.Data...)}
		if len(envelope.Data) > 0 {
			if data, err := decodeRevertData(envelope.Data); err == nil {
				revert.Data = data
			}
		}
		return nil, revert, nil
	}
	if string(raw) == "null" {
		return nil, nil, fmt.Errorf("%w: null call result", rpc.ErrMalformedResponse)
	}
	out, err := decodeCallData(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: decode call result: %v", rpc.ErrMalformedResponse, err)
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
	revert := &Revert{Message: decision.Revert.Message}
	var payload struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(decision.Value, &payload); err == nil && len(payload.Data) > 0 {
		revert.DataRaw = append(json.RawMessage(nil), payload.Data...)
		if data, err := decodeRevertData(payload.Data); err == nil {
			revert.Data = data
		}
	}
	return nil, revert, nil
}

func decodeCallData(raw json.RawMessage) ([]byte, error) {
	value, err := ethapi.NewData(raw)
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
