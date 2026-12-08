package receipt

import (
	"fmt"
	"strconv"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
)

// validateReceiptNumbers applies the mined-receipt domain after full schema
// validation. Metadata limits are project admission rules, not QUANTITY's wire
// definition or a side effect of constructing an RLP input. Optional absence is
// preserved; schema validation has already rejected illegal nulls.
func validateReceiptNumbers(view jsonsafe.Value) error {
	fields, err := response.ReadReceipt(view, true)
	if err != nil {
		return err
	}
	for _, value := range []jsonsafe.Value{fields.CumulativeGasUsed, fields.TransactionIndex, fields.GasUsed, fields.BlobGasUsed} {
		if value.Kind() != 0 {
			if _, err := checkedUint64(value); err != nil {
				return fmt.Errorf("receipt: invalid payload")
			}
		}
	}
	if fields.Type.Kind() != 0 {
		kind, err := checkedUint64(fields.Type)
		if err != nil || kind > protocol.MaxEnvelopeType {
			return fmt.Errorf("receipt: type exceeds EIP-2718 envelope range")
		}
	}
	return fields.Logs.Elements(func(_ int, row jsonsafe.Value) error {
		log, err := response.ReadLog(row, true)
		if err != nil {
			return err
		}
		for _, value := range []jsonsafe.Value{log.BlockNumber, log.TransactionIndex, log.LogIndex, log.BlockTimestamp} {
			if value.Kind() != 0 {
				if _, err := checkedUint64(value); err != nil {
					return fmt.Errorf("receipt: invalid payload")
				}
			}
		}
		return nil
	})
}

// checkedUint64 consumes a schema-checked QUANTITY or HexByte. Plain JSON can
// borrow its digits; escaped strings take the shared JSON decoding path.
func checkedUint64(value jsonsafe.Value) (uint64, error) {
	raw := value.Raw()
	if codec.IsPlainJSONString(raw) {
		return strconv.ParseUint(string(raw[3:len(raw)-1]), 16, 64)
	}
	text, err := codec.DecodeJSONString(raw)
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(text[2:], 16, 64)
}
