package transaction

import (
	"fmt"
	"strings"

	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

// SignedHash checks and hashes the signed binary transaction before broadcast.
func SignedHash(rawTx []byte) (string, error) {
	if len(rawTx) == 0 {
		return "", fmt.Errorf("%w: empty raw transaction", rpc.ErrInvalidRequest)
	}
	// Verify the signed payload locally before any wire contact: the hash the
	// fleet must agree on is derived here, so a fabricated hash answer can
	// never win the cluster.
	tx := new(types.Transaction)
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

// validateWriteSignature checks recoverability without introducing a configured
// chain or execution policy. The pinned geth modern-signer constructor requires
// a positive chain ID, so typed chain ID zero uses the same signature hash and
// crypto primitives directly rather than adding a new chain-ID restriction.
func validateWriteSignature(tx *types.Transaction) error {
	chainID := tx.ChainId()
	if tx.Type() == types.LegacyTxType {
		_, err := types.Sender(types.NewEIP155Signer(chainID), tx)
		return err
	}
	if chainID.Sign() > 0 {
		_, err := types.Sender(types.LatestSignerForChainID(chainID), tx)
		return err
	}
	v, r, s := tx.RawSignatureValues()
	if v.BitLen() > 1 || !crypto.ValidateSignatureValues(byte(v.Uint64()), r, s, true) {
		return types.ErrInvalidSig
	}
	signature := make([]byte, crypto.SignatureLength)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:64])
	signature[64] = byte(v.Uint64())
	// EIP155Signer's Hash delegates to the transaction's native signing hash;
	// it does not restrict the payload to legacy transactions.
	signingHash := types.NewEIP155Signer(chainID).Hash(tx)
	_, err := crypto.SigToPub(signingHash[:], signature)
	return err
}
