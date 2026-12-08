package protocol

import (
	"errors"
	"math/big"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"golang.org/x/crypto/sha3"
)

// Keccak implements pre-NIST Keccak-256, as required by Ethereum, not SHA3-256.
// Primitive implementation: golang.org/x/crypto/sha3 (BSD-3-Clause); version pinned in go.mod.
func Keccak(parts ...[]byte) Hash {
	hasher := sha3.NewLegacyKeccak256()
	for _, part := range parts {
		_, _ = hasher.Write(part)
	}
	var out Hash
	hasher.Sum(out[:0])
	return out
}

var (
	signatureOrder      = new(big.Int).Set(secp256k1.Params().N)
	signatureHalfOrder  = new(big.Int).Rsh(new(big.Int).Set(signatureOrder), 1)
	ErrInvalidSignature = errors.New("invalid secp256k1 signature")
)

// ValidateSignatureValues checks the Ethereum numeric signature domain.
// EIP-2 restricts s to N/2 for Homestead transactions; earlier transactions and
// ecrecover retain 1 <= s < N. Callers choose the policy for their object/path.
// No modular reduction or S normalization is performed. Nil r/s are invalid.
func ValidateSignatureValues(v byte, r, s *big.Int, homestead bool) bool {
	return v <= 1 && r != nil && s != nil && r.Sign() > 0 && s.Sign() > 0 &&
		r.Cmp(signatureOrder) < 0 && s.Cmp(signatureOrder) < 0 && (!homestead || s.Cmp(signatureHalfOrder) <= 0)
}

// RecoverSender recovers a sender from an already selected signing digest.
// EELS reference: ethereum/crypto/elliptic_curve.py at
// b4520550591e1fdac0d18424f10c7d34e9cb3887. Primitive: Decred v4.0.1 (ISC).
// Ethereum [R||S||parity] is mapped to the compact header [27+parity||R||S].
// The wider primitive accepts recovery IDs 2/3; this interface rejects them.
func RecoverSender(hash Hash, v byte, r, s *big.Int, homestead bool) (Address, error) {
	if !ValidateSignatureValues(v, r, s, homestead) {
		return Address{}, ErrInvalidSignature
	}
	signature := make([]byte, 65)
	signature[0] = 27 + v
	r.FillBytes(signature[1:33])
	s.FillBytes(signature[33:])
	publicKey, _, err := ecdsa.RecoverCompact(signature, hash[:])
	if err != nil {
		return Address{}, ErrInvalidSignature
	}
	publicBytes := publicKey.SerializeUncompressed()
	digest := Keccak(publicBytes[1:])
	var sender Address
	copy(sender[:], digest[12:])
	return sender, nil
}
