package log

import (
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/rpc"
)

// PrepareResponse retains one checked typed list through request binding and
// encoding. Source aliases never replace members of that official value.
func PrepareResponse(req rpc.Request, raw json.RawMessage) (json.RawMessage, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("log JSON: %w", err)
	}
	return PrepareResponseChecked(req, view)
}

// PrepareResponseChecked binds and encodes one complete safety-checked view.
func PrepareResponseChecked(req rpc.Request, view jsonsafe.Value) (json.RawMessage, error) {
	logs, err := DecodeChecked(view)
	if err != nil {
		return nil, err
	}
	if err := bindValues(req, logs); err != nil {
		return nil, err
	}
	canonical, err := codec.MarshalNoEscape(logs)
	if err != nil {
		return nil, err
	}
	if err := jsonsafe.Validate(canonical); err != nil {
		return nil, fmt.Errorf("canonical log JSON: %w", err)
	}
	return canonical, nil
}

func bindValues(req rpc.Request, logs []ethapi.Log) error {
	binding, err := responseBinding(req)
	if err != nil {
		return err
	}
	for i, item := range logs {
		if err := binding.checkValue(i, item); err != nil {
			return err
		}
	}
	return nil
}
