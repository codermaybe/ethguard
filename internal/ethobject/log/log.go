package log

import (
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
)

// Validate checks the official shape and mined-log completeness.
func Validate(raw json.RawMessage) error {
	_, err := EncodeOne(raw)
	return err
}

// ValidateValue applies mined-log completeness to an already schema-checked
// value. Receipts reuse their typed logs without encoding or decoding them.
func ValidateValue(value ethapi.Log) error {
	return validatePresence([8]bool{
		value.Address != nil, value.Topics != nil, value.Data != nil,
		value.BlockNumber != nil, value.TransactionIndex != nil,
		value.BlockHash != nil, value.LogIndex != nil, value.Removed != nil,
	})
}

// ValidateFields applies mined-log completeness to borrowed, schema-checked
// fields. It neither retains the input nor decodes log payload bytes.
func ValidateFields(fields response.LogFields) error {
	present := func(value jsonsafe.Value) bool { return value.Kind() != 0 && value.Kind() != 'n' }
	return validatePresence([8]bool{
		present(fields.Address), present(fields.Topics), present(fields.Data),
		present(fields.BlockNumber), present(fields.TransactionIndex),
		present(fields.BlockHash), present(fields.LogIndex), present(fields.Removed),
	})
}

func validatePresence(present [8]bool) error {
	for i, name := range [...]string{
		"address", "topics", "data", "blockNumber",
		"transactionIndex", "blockHash", "logIndex", "removed",
	} {
		if !present[i] {
			return fmt.Errorf("missing %s", name)
		}
	}
	return nil
}

// Encode returns canonical official logs in their original array order.
func Encode(raw json.RawMessage) (json.RawMessage, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("log JSON: %w", err)
	}
	if err := validateLogsChecked(view); err != nil {
		return nil, err
	}
	return response.CanonicalResult("eth_getLogs", view)
}

// validateLogsChecked preserves whole-list shape validation before mined
// completeness without constructing a typed log list or copying its data.
func validateLogsChecked(view jsonsafe.Value) error {
	if err := response.ValidateResult("eth_getLogs", view); err != nil {
		return fmt.Errorf("logs: %w", err)
	}
	return view.Elements(func(i int, item jsonsafe.Value) error {
		if item.Kind() != '{' {
			return fmt.Errorf("logs: expected an array of log objects")
		}
		fields, err := response.ReadLog(item, true)
		if err != nil {
			return err
		}
		if err := ValidateFields(fields); err != nil {
			return fmt.Errorf("logs[%d]: %w", i, err)
		}
		return nil
	})
}

// Decode validates the complete original input, projects its concrete schema
// shape and constructs typed logs once. The method requires log objects even
// though the shared upstream filter-result schema also allows hash arrays.
func Decode(raw json.RawMessage) ([]ethapi.Log, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("log JSON: %w", err)
	}
	return DecodeChecked(view)
}

// DecodeChecked consumes an immutable view whose complete document has passed
// JSON safety. Projection and mined-log checks reuse that input boundary.
func DecodeChecked(view jsonsafe.Value) ([]ethapi.Log, error) {
	projected, err := response.ProjectResult("eth_getLogs", view)
	if err != nil {
		return nil, fmt.Errorf("logs: %w", err)
	}
	value, err := ethapi.NewGetLogsResult(projected)
	if err != nil {
		return nil, fmt.Errorf("logs: %w", err)
	}
	if value.NewLogs == nil {
		if value.NewBlockOrTransactionHashes != nil && len(*value.NewBlockOrTransactionHashes) == 0 {
			return []ethapi.Log{}, nil
		}
		return nil, fmt.Errorf("logs: expected an array of log objects")
	}
	logs := *value.NewLogs
	for i, item := range logs {
		if err := ValidateValue(item); err != nil {
			return nil, fmt.Errorf("logs[%d]: %w", i, err)
		}
	}
	return logs, nil
}

// EncodeOne returns the checked official value of one mined log.
func EncodeOne(raw json.RawMessage) (ethapi.Log, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return ethapi.Log{}, fmt.Errorf("log JSON: %w", err)
	}
	return EncodeOneChecked(view)
}

// EncodeOneChecked checks one mined log from an already JSON-safe document.
func EncodeOneChecked(view jsonsafe.Value) (ethapi.Log, error) {
	projected, err := response.ProjectLog(view)
	if err != nil {
		return ethapi.Log{}, err
	}
	value, err := ethapi.NewLog(projected)
	if err != nil {
		return ethapi.Log{}, err
	}
	if err := ValidateValue(value); err != nil {
		return ethapi.Log{}, err
	}
	return value, nil
}
