// Package syncing owns the official source progress result.
package syncing

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
)

// Decode accepts false or the complete official progress shape. Unknown
// counters remain outside the official value; no source spelling is repaired.
func Decode(raw json.RawMessage) (ethapi.SyncingStatus, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return ethapi.SyncingStatus{}, err
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("true")) {
		return ethapi.SyncingStatus{}, errors.New("syncing: expected false or progress object")
	}
	projected, err := response.ProjectResult("eth_syncing", view)
	if err != nil {
		return ethapi.SyncingStatus{}, err
	}
	return ethapi.NewSyncingResult(projected)
}
