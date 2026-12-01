package ethprotocol

import (
	"fmt"
	"github.com/codermaybe/ethguard/internal/ethprotocol/rlp"
)

const (
	ReceiptStatusFailed     = uint64(0)
	ReceiptStatusSuccessful = uint64(1)
)

func (r *Receipt) ConsensusBytes() []byte {
	payload := encodeReceipt(r)
	if r.Type == LegacyTxType {
		return payload
	}
	return append([]byte{r.Type}, payload...)
}
func (r *Receipt) UnmarshalBinary(raw []byte) error {
	if len(raw) == 0 {
		return fmt.Errorf("empty receipt")
	}
	kind := LegacyTxType
	payload := raw
	if raw[0] < 0x80 {
		kind = raw[0]
		if kind == LegacyTxType || kind > SetCodeTxType {
			return fmt.Errorf("unsupported receipt type %d", kind)
		}
		payload = raw[1:]
	}
	v, e := rlp.Parse(payload)
	if e != nil {
		return e
	}
	x, e := decodeReceipt(v)
	if e != nil {
		return e
	}
	x.Type = kind
	*r = *x
	return nil
}
