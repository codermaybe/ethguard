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
// its canonical value. Rows and exact-key fields borrow their input. All row
// admission errors precede binding errors, which precede alias/timestamp
// encoding errors; the latter now reject the same canonical processing run.
func PrepareResponse(req rpc.Request, value json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("logs: expected an array")
	}
	rows, err := jsonsafe.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("log JSON: %w", err)
	}
	if rows.Kind() != '[' {
		return nil, fmt.Errorf("logs: expected an array")
	}
	binding, bindingErr := responseBinding(req)
	if err := rows.Elements(func(i int, row jsonsafe.Value) error {
		fields, err := jsonsafe.ObjectFields(row.Raw())
		if err != nil {
			return fmt.Errorf("logs[%d]: expected an object", i)
		}
		if err := validateFields(fields); err != nil {
			return fmt.Errorf("logs[%d]: %w", i, err)
		}
		// Save the first binding failure until every row's exact-key admission
		// has passed. This reuses the map without changing error precedence.
		if bindingErr == nil {
			bindingErr = binding.check(i, fields)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if bindingErr != nil {
		return nil, bindingErr
	}
	logs := make([]ethapi.Log, 0)
	if err := rows.Elements(func(i int, row jsonsafe.Value) error {
		value, err := encodeAdmittedJSONChecked(row.Raw())
		if err != nil {
			return fmt.Errorf("logs[%d]: %w", i, err)
		}
		logs = append(logs, value)
		return nil
	}); err != nil {
		return nil, err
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
