package log

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

// Every declared member is validated before request binding, including optional
// members. An invalid timestamp therefore rejects the official result shape
// regardless of whether its block hash matches the request.

func logWithBadTimestamp() json.RawMessage {
	return json.RawMessage(`{"address":"0x` + strings.Repeat("11", 20) + `","topics":[],"data":"0x","blockNumber":"0x1",` +
		`"transactionHash":"0x` + strings.Repeat("22", 32) + `","transactionIndex":"0x0",` +
		`"blockHash":"0x` + strings.Repeat("44", 32) + `","logIndex":"0x0","removed":false,"blockTimestamp":"oops"}`)
}

func TestOfficialTimestampValidationPrecedesRequestBinding(t *testing.T) {
	request := rpc.Request{Params: []any{map[string]any{
		"blockHash": "0x" + strings.Repeat("ff", 32), // does not match the log's blockHash
	}}}
	err := ValidateResponse(request, []byte(`[`+string(logWithBadTimestamp())+`]`))
	if err == nil || !strings.Contains(err.Error(), "expected anyOf branch match") {
		t.Fatalf("official shape error must surface first, got %v", err)
	}
}

func TestAdmissionRejectsLogWhoseOptionalTimestampIsMalformed(t *testing.T) {
	request := rpc.Request{Params: []any{map[string]any{
		"blockHash": "0x" + strings.Repeat("44", 32), // matches
	}}}
	if err := ValidateResponse(request, []byte(`[`+string(logWithBadTimestamp())+`]`)); err == nil || !strings.Contains(err.Error(), "expected anyOf branch match") {
		t.Fatalf("matching the request must not admit a malformed timestamp, got %v", err)
	}
}

func TestBindingErrorsWithoutTimestampsKeepTheirClass(t *testing.T) {
	request := rpc.Request{Params: []any{map[string]any{
		"blockHash": "0x" + strings.Repeat("ff", 32),
	}}}
	cleanLog := strings.Replace(string(logWithBadTimestamp()), `,"blockTimestamp":"oops"`, "", 1)
	err := ValidateResponse(request, []byte(`[`+cleanLog+`]`))
	if err == nil || !strings.Contains(err.Error(), "does not match requested blockHash") {
		t.Fatalf("binding error class must not depend on the optional member, got %v", err)
	}
}
