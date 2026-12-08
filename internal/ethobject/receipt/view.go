package receipt

import (
	"encoding/hex"
	"fmt"

	"github.com/codermaybe/ethguard/internal/ethobject/log"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
)

// validateView owns receipt semantics for both byte admission and consumers
// that actually need a typed model. The borrowed fields never escape admission.
func validateView(view jsonsafe.Value) (response.ReceiptFields, error) {
	var fields response.ReceiptFields
	if view.Kind() == 'n' {
		return fields, fmt.Errorf("receipt: invalid payload")
	}
	if err := response.ValidateResult("eth_getTransactionReceipt", view); err != nil {
		return fields, fmt.Errorf("receipt: %w", err)
	}
	fields, err := response.ReadReceipt(view, true)
	if err != nil {
		return fields, fmt.Errorf("receipt: %w", err)
	}
	if err := fields.Logs.Elements(func(i int, row jsonsafe.Value) error {
		item, err := response.ReadLog(row, true)
		if err != nil {
			return err
		}
		if err := log.ValidateFields(item); err != nil {
			return fmt.Errorf("receipt logs[%d]: %w", i, err)
		}
		return nil
	}); err != nil {
		return fields, err
	}
	if fields.Status.Kind() == 0 && fields.Root.Kind() == 0 {
		return fields, fmt.Errorf("receipt: missing status or root")
	}
	if fields.Status.Kind() != 0 {
		status, err := checkedUint64(fields.Status)
		if err != nil || status > 1 {
			return fields, fmt.Errorf("receipt: status must be failure (0) or success (1)")
		}
	}
	txHash, blockHash := checkedString(fields.TransactionHash), checkedString(fields.BlockHash)
	if err := fields.Logs.Elements(func(i int, row jsonsafe.Value) error {
		item, err := response.ReadLog(row, true)
		if err != nil {
			return err
		}
		if hash := checkedString(item.TransactionHash); hash != zeroHash && hash != txHash {
			return fmt.Errorf("receipt logs[%d]: transactionHash %s does not match receipt transactionHash %s", i, hash, txHash)
		}
		if hash := checkedString(item.BlockHash); hash != zeroHash && hash != blockHash {
			return fmt.Errorf("receipt logs[%d]: blockHash %s does not match receipt blockHash %s", i, hash, blockHash)
		}
		return nil
	}); err != nil {
		return fields, err
	}
	bloom, err := bloomFromLogs(fields.Logs)
	if err != nil {
		return fields, err
	}
	var supplied protocol.Bloom
	decodeCheckedHex(supplied[:], fields.LogsBloom)
	if supplied != bloom {
		return fields, fmt.Errorf("receipt: logsBloom disagrees with logs")
	}
	if err := validateReceiptNumbers(view); err != nil {
		return fields, err
	}
	return fields, nil
}

// These helpers only consume fields after the complete generated schema gate.
// JSON escape decoding is shared with typed construction; ordinary hex borrows
// its source bytes. No helper reads or decodes log.data.
func checkedString(value jsonsafe.Value) string {
	text, _ := codec.DecodeJSONString(value.Raw())
	return text
}

func decodeCheckedHex(dst []byte, value jsonsafe.Value) {
	raw := value.Raw()
	if codec.IsPlainJSONString(raw) {
		_, _ = hex.Decode(dst, raw[3:len(raw)-1])
		return
	}
	text := checkedString(value)
	_, _ = hex.Decode(dst, []byte(text[2:]))
}

func checkMinedIdentity(fields response.ReceiptFields) error {
	if checkedString(fields.TransactionHash) == zeroHash || checkedString(fields.BlockHash) == zeroHash {
		return fmt.Errorf("receipt: missing transaction or block hash")
	}
	return nil
}

// bloomFromLogs reads schema-checked addresses and topics, never log data.
func bloomFromLogs(logs jsonsafe.Value) (protocol.Bloom, error) {
	var bloom protocol.Bloom
	if err := logs.Elements(func(_ int, row jsonsafe.Value) error {
		item, err := response.ReadLog(row, true)
		if err != nil {
			return err
		}
		var address [protocol.AddressLength]byte
		decodeCheckedHex(address[:], item.Address)
		bloom.Add(address[:])
		return item.Topics.Elements(func(_ int, topic jsonsafe.Value) error {
			var hash [protocol.HashLength]byte
			decodeCheckedHex(hash[:], topic)
			bloom.Add(hash[:])
			return nil
		})
	}); err != nil {
		return bloom, err
	}
	return bloom, nil
}
