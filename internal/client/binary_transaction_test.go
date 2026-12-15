package client

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/rpc"
)

type countingBinaryTransaction struct {
	calls int
	raw   []byte
	err   error
}

func (tx *countingBinaryTransaction) MarshalBinary() ([]byte, error) {
	tx.calls++
	return tx.raw, tx.err
}

func TestBinaryTransactionBorrowsOneEncoding(t *testing.T) {
	tx := &countingBinaryTransaction{raw: []byte{1, 2, 3}}
	raw, err := marshalBinaryTransaction(tx)
	if err != nil || tx.calls != 1 || len(raw) != len(tx.raw) {
		t.Fatalf("encoding = %x, %v; calls = %d", raw, err, tx.calls)
	}
	if &raw[0] != &tx.raw[0] {
		t.Fatal("encoding copied before size check")
	}
}

func TestBinaryTransactionRejectsNilAndEncodingFailures(t *testing.T) {
	var typedNil *countingBinaryTransaction
	for _, tx := range []BinaryTransaction{nil, typedNil, &countingBinaryTransaction{}, &countingBinaryTransaction{err: errors.New("cannot encode")}} {
		if raw, err := marshalBinaryTransaction(tx); !errors.Is(err, rpc.ErrInvalidRequest) || raw != nil {
			t.Fatalf("encoding = %x, %v; want local invalid request", raw, err)
		}
	}
}

func BenchmarkOversizedTransactionRejection(b *testing.B) {
	c, err := Open(Config{Endpoints: []string{"http://127.0.0.1:1"}})
	if err != nil {
		b.Fatal(err)
	}
	defer c.Close()
	tx := &countingBinaryTransaction{raw: make([]byte, runtime.MaxRequestBytes+1)}
	for _, entry := range transactionEntries(c, tx) {
		b.Run(entry.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := entry.send(b.Context(), nil); !errors.Is(err, rpc.ErrMemoryBudget) {
					b.Fatal(err)
				}
			}
		})
	}
}

type transactionEntry struct {
	name      string
	encodings int
	send      func(context.Context, *time.Duration) (CallResult, error)
}

func transactionEntries(c *Client, tx *countingBinaryTransaction) []transactionEntry {
	return []transactionEntry{
		{"raw", 0, func(ctx context.Context, _ *time.Duration) (CallResult, error) {
			return c.SendRawTransaction(ctx, tx.raw)
		}},
		{"typed", 1, func(ctx context.Context, _ *time.Duration) (CallResult, error) {
			return c.SendTransaction(ctx, tx)
		}},
		{"raw-sync", 0, func(ctx context.Context, timeout *time.Duration) (CallResult, error) {
			_, result, err := c.SendRawTransactionSync(ctx, tx.raw, timeout)
			return result, err
		}},
		{"typed-sync", 1, func(ctx context.Context, timeout *time.Duration) (CallResult, error) {
			_, result, err := c.SendTransactionSync(ctx, tx, timeout)
			return result, err
		}},
	}
}
