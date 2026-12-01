package ethprotocol

import "github.com/codermaybe/ethguard/internal/ethprotocol/rlp"

func (h *Header) MarshalRLP() []byte { return encodeHeader(h) }
func (h *Header) Hash() Hash         { return Keccak(h.MarshalRLP()) }

// UnmarshalRLP accepts the historical header prefix and supported optional tail.
// Decoding is atomic: malformed input does not change the receiver.
func (h *Header) UnmarshalRLP(raw []byte) error {
	v, err := rlp.Parse(raw)
	if err != nil {
		return err
	}
	decoded, err := decodeHeader(v)
	if err != nil {
		return err
	}
	*h = *decoded
	return nil
}
func (w *Withdrawal) MarshalRLP() []byte { return encodeWithdrawal(w) }
func (w *Withdrawal) UnmarshalRLP(raw []byte) error {
	v, e := rlp.Parse(raw)
	if e != nil {
		return e
	}
	x, e := decodeWithdrawal(v)
	if e != nil {
		return e
	}
	*w = *x
	return nil
}
