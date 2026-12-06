package accesslist

import (
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
)

// Encode checks the concrete official result, then applies the method's
// completeness requirement. Unknown members are excluded by the generated
// projection; absent, null and malformed official members remain distinct.
func Encode(raw json.RawMessage) (json.RawMessage, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, err
	}
	projected, err := response.ProjectResult("eth_createAccessList", view)
	if err != nil {
		return nil, fmt.Errorf("accessList: %w", err)
	}
	value, err := ethapi.NewCreateAccessListResult(projected)
	if err != nil {
		return nil, fmt.Errorf("accessList: %w", err)
	}
	if value.AccessList == nil {
		return nil, fmt.Errorf("accessList: missing accessList")
	}
	return value.MarshalJSON()
}
