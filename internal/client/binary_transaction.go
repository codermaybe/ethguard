package client

// BinaryTransaction supplies an encoded transaction for the raw write path.
// Encoding does not establish validity: the private write implementation
// validates the frozen payload and derives the hash before broadcasting.
// Implementations must not mutate the returned bytes concurrently with the call.
type BinaryTransaction interface {
	MarshalBinary() ([]byte, error)
}
