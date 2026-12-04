package client

import (
	"bytes"
	"fmt"
	"reflect"

	"github.com/codermaybe/ethguard/rpc"
)

// BinaryTransaction supplies an encoded transaction for the raw write path.
// Encoding does not establish validity: the private write implementation
// validates the frozen payload and derives the hash before broadcasting.
// Implementations must not mutate the returned bytes concurrently with the call.
type BinaryTransaction interface {
	MarshalBinary() ([]byte, error)
}

// snapshotBinaryTransaction invokes caller code once and takes ownership of
// its output. Validation, hashing and broadcast must all consume this snapshot.
func snapshotBinaryTransaction(tx BinaryTransaction) ([]byte, error) {
	raw, err := encodeBinaryTransaction(tx, false)
	if err != nil {
		return nil, err
	}
	return bytes.Clone(raw), nil
}

// encodeBinaryTransaction borrows the user's one marshaler product. The
// bounded single-broadcast path hands it directly to runtime's length check
// and first snapshot; the ordinary synchronous path keeps its old snapshot.
// Callers execute this outside D, including ordinary error rendering.
func encodeBinaryTransaction(tx BinaryTransaction, controlled bool) ([]byte, error) {
	if tx == nil {
		return nil, fmt.Errorf("%w: nil transaction", rpc.ErrInvalidRequest)
	}
	v := reflect.ValueOf(tx)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		if v.IsNil() {
			return nil, fmt.Errorf("%w: nil transaction", rpc.ErrInvalidRequest)
		}
	}
	raw, err := tx.MarshalBinary()
	if err != nil {
		if controlled {
			return nil, fmt.Errorf("%w: encode transaction", rpc.ErrInvalidRequest)
		}
		return nil, fmt.Errorf("%w: encode transaction: %v", rpc.ErrInvalidRequest, err)
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: empty raw transaction", rpc.ErrInvalidRequest)
	}
	return raw, nil
}
