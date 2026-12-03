package log

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/rpc"
)

// PrepareResponse admits and binds one source's complete log list, then encodes
// its canonical value. The array and exact-key maps are decoded once. All row
// admission errors precede binding errors, which precede alias/timestamp
// encoding errors; the latter now reject the same canonical processing run.
func PrepareResponse(req rpc.Request, value json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("logs: expected an array")
	}
	if err := jsonsafe.Validate(value); err != nil {
		return nil, fmt.Errorf("log JSON: %w", err)
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(trimmed, &rows); err != nil || rows == nil {
		return nil, fmt.Errorf("logs: expected an array")
	}
	binding, bindingErr := responseBinding(req)
	for i, row := range rows {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(row, &fields); err != nil || fields == nil {
			return nil, fmt.Errorf("logs[%d]: expected an object", i)
		}
		if err := validateFields(fields); err != nil {
			return nil, fmt.Errorf("logs[%d]: %w", i, err)
		}
		// Save the first binding failure until every row's exact-key admission
		// has passed. This reuses the map without changing error precedence.
		if bindingErr == nil {
			bindingErr = binding.check(i, fields)
		}
	}
	if bindingErr != nil {
		return nil, bindingErr
	}
	logs := make([]ethapi.Log, len(rows))
	for i, row := range rows {
		value, err := encodeAdmittedJSONChecked(row)
		if err != nil {
			return nil, fmt.Errorf("logs[%d]: %w", i, err)
		}
		logs[i] = value
	}
	canonical, err := codec.MarshalNoEscape(logs)
	if err != nil {
		return nil, err
	}
	// Re-encoded bytes do not inherit the input's JSON safety proof.
	if err := jsonsafe.Validate(canonical); err != nil {
		return nil, fmt.Errorf("canonical log JSON: %w", err)
	}
	return canonical, nil
}
