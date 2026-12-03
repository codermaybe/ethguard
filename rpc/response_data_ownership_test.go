package rpc

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func TestProtocolAnswerDataExactCapacityAndIsolation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		raw      json.RawMessage
		present  bool
		presence ErrorDataPresenceState
	}{
		{name: "missing-nil", presence: ErrorDataPresenceMissing},
		{name: "missing-empty", raw: json.RawMessage{}, presence: ErrorDataPresenceMissing},
		{name: "present-nil", present: true, presence: ErrorDataPresenceValue},
		{name: "present-empty", raw: json.RawMessage{}, present: true, presence: ErrorDataPresenceValue},
		{name: "null", raw: json.RawMessage(" null "), present: true, presence: ErrorDataPresenceNull},
		{name: "value", raw: json.RawMessage(`{"reason":1}`), present: true, presence: ErrorDataPresenceValue},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.raw
			if len(want) == 0 {
				want = nil // Keep the former append(nil, empty...) behavior.
			}
			var borrowed json.RawMessage
			if tc.raw != nil {
				borrowed = make(json.RawMessage, len(tc.raw), len(tc.raw)+64)
				copy(borrowed, tc.raw)
			}
			cause := &responseDataError{data: borrowed, present: tc.present}
			response := Response{Exchange: Exchange{Progress: ExchangeCompleted}, Answer: ProtocolAnswer(cause)}
			var retained *responseDataError
			if !errors.Is(response.Err(), cause) || !errors.As(response.Err(), &retained) || retained != cause {
				t.Fatal("protocol snapshot replaced the original Cause")
			}
			data := response.Answer.RPCError.Data
			if !reflect.DeepEqual(data, want) || cap(data) != len(data) || response.Answer.RPCError.DataPresence != tc.presence {
				t.Fatalf("snapshot=%q nil=%v len/cap=%d/%d presence=%v, want %q nil=%v presence=%v", data, data == nil, len(data), cap(data), response.Answer.RPCError.DataPresence, want, want == nil, tc.presence)
			}
			if len(data) == 0 {
				return
			}
			borrowed[0] = '!'
			if !reflect.DeepEqual(data, tc.raw) {
				t.Fatal("protocol snapshot retained borrowed provider bytes")
			}
			data[0] = '?'
			if borrowed[0] != '!' {
				t.Fatal("snapshot mutation changed the provider's data")
			}
		})
	}
}

type responsePresenceAndDecodedError struct {
	*responseDataError
	decodedReads int
}

func (e *responsePresenceAndDecodedError) ErrorData() any {
	e.decodedReads++
	return map[string]any{"reason": "decoded fallback"}
}

func TestProtocolAnswerPresenceDoesNotReadDecodedView(t *testing.T) {
	cause := &responsePresenceAndDecodedError{
		responseDataError: &responseDataError{data: json.RawMessage(`{"reason":1}`), present: true},
	}
	answer := ProtocolAnswer(cause)
	if cause.decodedReads != 0 || answer.RPCError == nil || string(answer.RPCError.Data) != `{"reason":1}` || answer.RPCError.DataPresence != ErrorDataPresenceValue {
		t.Fatalf("presence snapshot used the decoded fallback: reads=%d answer=%+v", cause.decodedReads, answer)
	}
	if !errors.Is(answer.Cause, cause) {
		t.Fatal("presence snapshot replaced the original Cause")
	}
}
