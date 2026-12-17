package client

import (
	"context"
	"errors"
	"fmt"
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

func TestBinaryTransactionEncodesOnce(t *testing.T) {
	c := lifecycleFleet(t)
	tx := &countingBinaryTransaction{raw: []byte{1, 2, 3}}
	for _, entry := range transactionEntries(c, tx) {
		t.Run(entry.name, func(t *testing.T) {
			tx.calls = 0
			result, err := entry.send(t.Context(), nil)
			if !errors.Is(err, rpc.ErrInvalidRequest) || result.WriteDecision != nil || tx.calls != entry.encodings {
				t.Fatalf("invalid signed payload: result=%+v err=%v encodings=%d", result, err, tx.calls)
			}
		})
	}
}

func TestBinaryTransactionRejectsNilAndEncodingFailures(t *testing.T) {
	c := lifecycleFleet(t)
	var typedNil *countingBinaryTransaction
	for _, tx := range []BinaryTransaction{nil, typedNil, &countingBinaryTransaction{}, &countingBinaryTransaction{err: errors.New("cannot encode")}} {
		if result, err := c.SendTransaction(t.Context(), tx); !errors.Is(err, rpc.ErrInvalidRequest) || result.WriteDecision != nil {
			t.Fatalf("encoding = %+v, %v; want local invalid request", result, err)
		}
		if _, result, err := c.SendTransactionSync(t.Context(), tx, nil); !errors.Is(err, rpc.ErrInvalidRequest) || result.WriteDecision != nil {
			t.Fatalf("sync encoding = %+v, %v; want local invalid request", result, err)
		}
	}
}

type callbackBinaryTransaction func() ([]byte, error)

func (tx callbackBinaryTransaction) MarshalBinary() ([]byte, error) { return tx() }

func TestBinaryTransactionAdmissionPanicAndClose(t *testing.T) {
	for _, syncWrite := range []bool{false, true} {
		for _, panics := range []bool{false, true} {
			t.Run(fmt.Sprintf("sync=%v/panic=%v", syncWrite, panics), func(t *testing.T) {
				c := lifecycleFleet(t)
				ctx, capture := WithResult(t.Context())
				calls := 0
				tx := callbackBinaryTransaction(func() ([]byte, error) {
					calls++
					memory := c.Status().Memory
					wantSync := 0
					if syncWrite {
						wantSync = 1
					}
					if memory.InFlightLight != 1 || memory.ActiveSyncWrites != wantSync {
						t.Fatalf("encoding ran outside its admission: %+v", memory)
					}
					if panics {
						panic("binary encoding panic")
					}
					// Close must not wait on the unary call's own lane permits.
					c.Close()
					return nil, errors.New("encoding rejected after close")
				})
				func() {
					defer func() {
						if got := recover(); got != nil {
							if !panics || got != "binary encoding panic" {
								t.Fatalf("panic = %v", got)
							}
						} else if panics {
							t.Fatal("encoding panic did not propagate")
						}
					}()
					var result CallResult
					var err error
					if syncWrite {
						_, result, err = c.SendTransactionSync(ctx, tx, nil)
					} else {
						result, err = c.SendTransaction(ctx, tx)
					}
					if !errors.Is(err, rpc.ErrInvalidRequest) || errors.Is(err, ErrPoolClosed) || result.WriteDecision != nil {
						t.Fatalf("encoding failure was rewritten by Close: %+v / %v", result, err)
					}
				}()
				if calls != 1 {
					t.Fatalf("encoding calls=%d", calls)
				}
				if memory := c.Status().Memory; memory.InFlightLight != 0 || memory.ActiveSyncWrites != 0 {
					t.Fatalf("encoding leaked admission: %+v", memory)
				}
				_, published, err := capture.Result()
				if panics {
					if published || !errors.Is(err, ErrCaptureAborted) {
						t.Fatalf("panic capture=%v/%v", published, err)
					}
				} else if !published || err != nil {
					t.Fatalf("failure capture=%v/%v", published, err)
				}
			})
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
