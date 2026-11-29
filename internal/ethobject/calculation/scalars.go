// Package calculation translates audited ethapi values into private Ethereum
// algorithm inputs. It never decodes JSON: ethapi owns the accepted wire model.
// Numeric width checks here are explicit execution-protocol constraints, not
// side effects of a third-party JSON decoder.
package calculation

import (
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/codermaybe/ethguard/ethapi"
)

type conversion struct{ err error }

func (c *conversion) fail(field, reason string) {
	if c.err == nil {
		c.err = fmt.Errorf("%s: %s", field, reason)
	}
}

func (c *conversion) big(field, value string) *big.Int {
	if !strings.HasPrefix(value, "0x") {
		c.fail(field, "expected audited hexadecimal quantity")
		return new(big.Int)
	}
	n, ok := new(big.Int).SetString(value[2:], 16)
	if !ok || n.Sign() < 0 {
		c.fail(field, "invalid quantity")
		return new(big.Int)
	}
	return n
}

func (c *conversion) uint64(field, value string) uint64 {
	n := c.big(field, value)
	if !n.IsUint64() {
		c.fail(field, "exceeds protocol uint64 width")
		return 0
	}
	return n.Uint64()
}

func (c *conversion) uint256(field, value string) *uint256.Int {
	n, overflow := uint256.FromBig(c.big(field, value))
	if overflow {
		c.fail(field, "exceeds protocol uint256 width")
		return new(uint256.Int)
	}
	return n
}

func (c *conversion) bytes(field, value string) []byte {
	if !strings.HasPrefix(value, "0x") {
		c.fail(field, "expected audited hexadecimal bytes")
		return nil
	}
	b, err := hex.DecodeString(value[2:])
	if err != nil {
		c.fail(field, "invalid hexadecimal bytes")
	}
	return b
}

func nullableAddress(value **ethapi.Address) *common.Address {
	if value == nil || *value == nil {
		return nil
	}
	v := common.HexToAddress(string(**value))
	return &v
}

func optionalHash(value *ethapi.Hash) *common.Hash {
	if value == nil {
		return nil
	}
	v := common.HexToHash(string(*value))
	return &v
}

func (c *conversion) optionalUint64(field string, value *ethapi.Quantity) *uint64 {
	if value == nil {
		return nil
	}
	v := c.uint64(field, string(*value))
	return &v
}

func (c *conversion) optionalBig(field string, value *ethapi.Quantity) *big.Int {
	if value == nil {
		return nil
	}
	return c.big(field, string(*value))
}
