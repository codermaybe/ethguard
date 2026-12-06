package values

import (
	"encoding/json"

	"github.com/codermaybe/ethguard/ethapi"
	headerobject "github.com/codermaybe/ethguard/internal/ethobject/header"
	logobject "github.com/codermaybe/ethguard/internal/ethobject/log"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
)

// DecodeHeader shapes one newHeads subscription payload at the shared typed
// boundary. The header kernel verifies the declared wire hash against the
// recomputed hash and returns the checked official Header directly.
// Subscription events are objects; null and malformed payloads are rejected
// instead of being projected as a zero header.
func DecodeHeader(raw json.RawMessage) (*ethapi.Header, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, wrapMalformed("decode subscription header", err)
	}
	if view.Kind() == 'n' {
		return nil, wrapMalformed("decode subscription header: JSON null", nil)
	}
	header, err := headerobject.DecodeValueChecked(view)
	if err != nil {
		return nil, wrapMalformed("decode subscription header", err)
	}
	return header, nil
}

// DecodeLog shapes one logs subscription payload at the shared typed
// boundary.
func DecodeLog(raw json.RawMessage) (ethapi.Log, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return ethapi.Log{}, wrapMalformed("decode subscription log", err)
	}
	if view.Kind() == 'n' {
		return ethapi.Log{}, wrapMalformed("decode subscription log: JSON null", nil)
	}
	canonical, err := logobject.EncodeOneChecked(view)
	if err != nil {
		return ethapi.Log{}, wrapMalformed("decode subscription log", err)
	}
	return canonical, nil
}
