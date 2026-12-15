package subscription

import (
	"bytes"
	"errors"
	"math/big"
	"testing"
	"unsafe"

	"github.com/ethereum/go-ethereum/core/types"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func TestHeadDecodeIdentityAndOwnership(t *testing.T) {
	const height = ^uint64(0)
	parent := &types.Header{Number: new(big.Int).SetUint64(height - 1), Difficulty: big.NewInt(1)}
	head := &types.Header{
		Number: new(big.Int).SetUint64(height), Difficulty: big.NewInt(1),
		ParentHash: parent.Hash(), Extra: []byte{0xab},
	}
	raw := testHeader(head)
	working := uint64(len(raw))*subscriptionWorkMultiplier + subscriptionWorkFixedBytes
	retained := uint64(len(raw))*2 + uint64(unsafe.Sizeof(ethapi.Header{}))
	budget := NewMemoryBudget(working + retained)
	s := HeadSubscription{budget: budget, arena: NewPayloadArena(budget), policy: testHeadPolicy()}
	node, lease, err := s.decodeWithContext(t.Context(), raw)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	clear(raw) // The source releases its wire buffer immediately after decoding.
	want := AnchorNode{Number: height, Hash: head.Hash(), ParentHash: parent.Hash()}
	if node != want || budget.Used() != retained {
		t.Fatalf("node=%+v retained=%d, want %+v and %d", node, budget.Used(), want, retained)
	}
	value, ok := lease.Take().(*ethapi.Header)
	if !ok || value == nil || string(value.Hash) != head.Hash().Hex() || value.ExtraData != "0xab" {
		t.Fatalf("lost official header on transfer: %+v", value)
	}
	if lease.Take() != nil || budget.Used() != 0 {
		t.Fatalf("lease still owns payload after transfer, retained=%d", budget.Used())
	}
}

func TestHeadDecodeRejectsInvalidIdentityBeforeStorage(t *testing.T) {
	head := &types.Header{Number: big.NewInt(100), Difficulty: big.NewInt(1)}
	raw := testHeader(head)
	forged := bytes.Replace(raw, []byte(head.Hash().Hex()), []byte(head.ParentHash.Hex()), 1)
	// Padding this short parent to 32 bytes would reproduce the valid hash.
	shortParent := bytes.Replace(raw, []byte(`"parentHash":"`+head.ParentHash.Hex()+`"`), []byte(`"parentHash":"0x00"`), 1)
	head.Number = new(big.Int).Lsh(big.NewInt(1), 64)
	for _, tc := range []struct {
		name string
		raw  []byte
		want error
	}{
		{"null", []byte(" \tnull\n"), rpc.ErrMalformedResponse},
		{"duplicate hash", []byte(`{"hash":"a","hash":"b"}`), jsonsafe.ErrDuplicateKey},
		{"forged hash", forged, rpc.ErrMalformedResponse},
		{"short parent hash", shortParent, rpc.ErrMalformedResponse},
		{"valid hash but height overflows", testHeader(head), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			budget := NewMemoryBudget(8 << 20)
			s := HeadSubscription{budget: budget, arena: NewPayloadArena(budget), policy: testHeadPolicy()}
			node, lease, err := s.decodeWithContext(t.Context(), tc.raw)
			if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) || node != (AnchorNode{}) || lease.ID != 0 || budget.Used() != 0 {
				t.Fatalf("node=%+v lease=%d retained=%d err=%v", node, lease.ID, budget.Used(), err)
			}
		})
	}
}
