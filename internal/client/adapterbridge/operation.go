// Package adapterbridge defines the closed protocol between the built-in
// adapter and its shared client owner. It contains no execution implementation.
package adapterbridge

type Kind uint8

const (
	NativeRead Kind = iota + 1
	Broadcast
	TransactionSync
)

// OutputKind describes the actual native business result consumed by the
// adapter. The owner checks it against both the method and the native type.
type OutputKind uint8

const (
	Identity OutputKind = iota + 1
	Header
	FullBlock
	Transaction
	Receipt
	BlockReceipts
	Logs
	FeeHistory
	Simulate
	SyncProgress
)

type Declaration struct {
	Kind          Kind
	Method        string
	Output        OutputKind
	LibraryBinary bool
}

type InputLimits struct {
	MaxBytes        int64
	MaxItems        uint64
	MaxDepth        int
	MaxDependencies uint64
}

type BinaryTransaction interface {
	MarshalBinary() ([]byte, error)
}

// Scope callbacks are synchronous library processing only. Prepare checks the
// borrowed original before conversion; Finish prepares conversion and immutable
// observation after the native call. Neither callback may run network or users.
type Scope interface {
	Prepare(check func(InputLimits) error, convert func() error) error
	Finish(convertAndPrepareObservation func() error) error
	LibraryBinary(encode func() ([]byte, error)) (BinaryTransaction, error)
}

type Outcome struct {
	Handled       bool
	NativeStarted bool
	CoreErr       error
	AdapterErr    error
}
