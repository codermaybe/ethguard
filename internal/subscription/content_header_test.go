package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"unsafe"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/ethobject/header"
)

func contentHeaderFixture(t testing.TB) *ethapi.Header {
	t.Helper()
	raw := testHeader(makeLogsBlock(t, nil, 100, 1, 1).head)
	prepared, err := header.Prepare(raw)
	if err != nil {
		t.Fatal(err)
	}
	return prepared.Value
}

func TestContentHeaderRequiresAdmissionBeforeStorage(t *testing.T) {
	raw := testHeader(makeLogsBlock(t, nil, 100, 1, 1).head)
	budget := NewMemoryBudget(8 << 20)
	s := HeadSubscription{budget: budget, arena: NewPayloadArena(budget), policy: testHeadPolicy()}
	for _, field := range []string{"parentHash", "miner", "nonce", "logsBloom", "difficulty", "hash", "number"} {
		t.Run(field, func(t *testing.T) {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			// Several omitted fields would otherwise decode to the fixture's zero values.
			delete(fields, field)
			_, lease, err := s.decodeWithContext(t.Context(), logsJSON(t, fields))
			if err == nil || lease.ID != 0 || budget.Used() != 0 {
				t.Fatalf("missing %s: lease=%d retained=%d err=%v", field, lease.ID, budget.Used(), err)
			}
		})
	}
}

func TestContentHeaderOwnership(t *testing.T) {
	original := contentHeaderFixture(t)
	retained := uint64(unsafe.Sizeof(*original)) + 8192 + uint64(len(original.ExtraData))
	working := retained * 256
	for _, tc := range []struct {
		name               string
		limit              uint64
		gateErr, errorWant error
		corrupt            bool
	}{
		{name: "valid", limit: working + retained},
		{name: "working denied", limit: working - 1, errorWant: ErrMemoryBudget},
		{name: "decode gate canceled", limit: working, gateErr: context.Canceled, errorWant: context.Canceled},
		{name: "hash mismatch", limit: working + retained, corrupt: true},
		{name: "retained denied", limit: working, errorWant: ErrMemoryBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := *original
			if tc.corrupt {
				value.Number = "0x65"
			}
			budget := NewMemoryBudget(tc.limit)
			s := contentSubscription[LogsEvent]{life: t.Context(), budget: budget}
			acquired, released := 0, 0
			s.hooks.DecodeGate = func(context.Context) (func(), error) {
				if budget.Used() != working {
					t.Fatal("decode started without workspace")
				}
				if tc.gateErr != nil {
					return nil, tc.gateErr
				}
				acquired++
				return func() { released++ }, nil
			}
			head, hold, err := s.decodeHeader(&value)
			if acquired != released || (tc.limit >= working && tc.gateErr == nil && acquired != 1) {
				t.Fatalf("gate acquired %d released %d", acquired, released)
			}
			if tc.errorWant != nil || tc.corrupt {
				if err == nil || head != nil || hold != nil || (tc.errorWant != nil && !errors.Is(err, tc.errorWant)) {
					t.Fatalf("unexpected failed conversion: %v %v %v", head, hold, err)
				}
			} else {
				if err != nil || head.Hash().Hex() != string(value.Hash) || budget.Used() != retained {
					t.Fatalf("header conversion: %v, retained=%d", err, budget.Used())
				}
				hold.drop()
			}
			if budget.Used() != 0 {
				t.Fatalf("leaked %d bytes", budget.Used())
			}
		})
	}
}

func BenchmarkContentHeader(b *testing.B) {
	value := contentHeaderFixture(b)
	s := contentSubscription[LogsEvent]{life: b.Context(), budget: NewMemoryBudget(8 << 20)}
	b.ReportAllocs()
	for b.Loop() {
		_, hold, err := s.decodeHeader(value)
		if err != nil {
			b.Fatal(err)
		}
		hold.drop()
	}
}
