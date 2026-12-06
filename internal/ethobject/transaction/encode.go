package transaction

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// prepareValue validates the complete concrete official shape before typed
// construction. Fields declared only by another transaction branch never
// enter this projection or its canonical encoding.
func prepareValue(raw json.RawMessage) (*ethapi.Transaction, json.RawMessage, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: transaction JSON: %w", rpc.ErrMalformedResponse, err)
	}
	projected, err := response.ProjectResult("eth_getTransactionByHash", view)
	if err != nil {
		return nil, nil, transactionShapeError(view, err)
	}
	value, err := ethapi.NewGetTransactionByHashResult(projected)
	if err != nil {
		return nil, nil, transactionShapeError(view, err)
	}
	if value != nil {
		wire := contextOf(value)
		pending := wire.blockHash == nil
		if (wire.blockNumber == nil) != pending || (wire.timestamp == nil) != pending || (wire.index == nil) != pending {
			return nil, nil, fmt.Errorf("%w: inconsistent pending/mined transaction context", rpc.ErrMalformedResponse)
		}
	}
	encoded, err := codec.MarshalNoEscape(value)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: transaction encoding: %w", rpc.ErrMalformedResponse, err)
	}
	return value, encoded, nil
}

func transactionShapeError(view jsonsafe.Value, cause error) error {
	var kind string
	if view.Kind() == '{' {
		_ = view.Members(func(name string, child jsonsafe.Value) error {
			if name == "type" {
				value, err := ethapi.NewQuantity(child.Raw())
				if err == nil {
					kind = string(value)
				}
			}
			return nil
		})
	}
	if n, err := rpc.ParseHexQuantity(kind); err == nil && n > 4 {
		return errors.Join(rpc.ErrMalformedResponse, rpc.ErrUnsupportedTypedObject, fmt.Errorf("unsupported transaction type %s", kind))
	}
	return fmt.Errorf("%w: transaction information: %w", rpc.ErrMalformedResponse, cause)
}
