package transaction

import (
	"fmt"
	"math/big"
	"strings"

	"github.com/codermaybe/ethguard/internal/ethprotocol"
	"github.com/codermaybe/ethguard/rpc"
)

// SignedHash checks and hashes the signed binary transaction before broadcast.
func SignedHash(rawTx []byte) (string, error) {
	if len(rawTx) == 0 {
		return "", fmt.Errorf("%w: empty raw transaction", rpc.ErrInvalidRequest)
	}
	// Verify the signed payload locally before any wire contact: the hash the
	// fleet must agree on is derived here, so a fabricated hash answer can
	// never win the cluster.
	tx := new(ethprotocol.Transaction)
	if err := tx.UnmarshalBinary(rawTx); err != nil {
		return "", fmt.Errorf("%w: decode signed transaction: %v", rpc.ErrInvalidRequest, err)
	}
	// Binary decoding checks representation, not signature validity. Recover
	// with the transaction's own chain ID before contacting any pool member;
	// this does not enforce provider chain ID or transaction executability.
	if err := validateWriteSignature(tx); err != nil {
		return "", fmt.Errorf("%w: invalid transaction signature: %v", rpc.ErrInvalidRequest, err)
	}
	return strings.ToLower(tx.Hash().Hex()), nil
}

// validateWriteSignature preserves the existing broadcast contract: recover
// using the payload's own chain ID, enforce low-S, and make no execution or
// configured-network claim. Query signature-number checks remain separate.
func validateWriteSignature(tx *ethprotocol.Transaction) error {
	v, r, s := tx.RawSignatureValues()
	parity := new(big.Int).Set(v)
	if tx.Type() == ethprotocol.LegacyTxType {
		if tx.Protected() {
			parity.Sub(parity, new(big.Int).Mul(tx.ChainId(), big.NewInt(2)))
			parity.Sub(parity, big.NewInt(35))
		} else {
			parity.Sub(parity, big.NewInt(27))
		}
	}
	if !parity.IsUint64() || parity.Uint64() > 1 {
		return fmt.Errorf("invalid signature parity")
	}
	_, err := ethprotocol.RecoverSender(tx.SigningHash(), byte(parity.Uint64()), r, s, true)
	return err
}
