package client

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
)

func TestValidateFixedHexInputsPreserveCanonicalSpelling(t *testing.T) {
	for _, tc := range []struct {
		name     string
		digits   int
		validate func(string) (string, error)
	}{
		{"address", 40, func(v string) (string, error) {
			out, err := validateAddress(ethapi.Address(v))
			return string(out), err
		}},
		{"hash", 64, func(v string) (string, error) {
			out, err := validateHash(ethapi.Hash(v))
			return string(out), err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, input := range []string{
				"0x" + strings.Repeat("0", tc.digits),
				"0x" + strings.Repeat("aF", tc.digits/2),
				"0X" + strings.Repeat("Fa", tc.digits/2),
			} {
				got, err := tc.validate(input)
				if err != nil || got != strings.ToLower(input) {
					t.Fatalf("input %q = %q, %v", input, got, err)
				}
			}
			for _, input := range []string{
				"",
				"0x1",
				"0x" + strings.Repeat("a", tc.digits-1),
				"0x" + strings.Repeat("a", tc.digits+1),
				"1x" + strings.Repeat("a", tc.digits),
				"0x" + strings.Repeat("a", tc.digits-1) + "g",
				"0x" + strings.Repeat("a", tc.digits-1) + "\"",
				"0x" + strings.Repeat("a", tc.digits-1) + "\\",
				"0x" + strings.Repeat("a", tc.digits-1) + "\x00",
				"0x" + strings.Repeat("a", tc.digits-1) + "\xff",
				"0x" + strings.Repeat("a", tc.digits-2) + "é",
				"0x\\u0030" + strings.Repeat("a", tc.digits-1),
				strings.Repeat("\x00", 128),
			} {
				got, err := tc.validate(input)
				want := fmt.Sprintf("ethguard: invalid %s %q: %v", tc.name, input, ErrInvalidRequest)
				if got != "" || !errors.Is(err, ErrInvalidRequest) || err.Error() != want {
					t.Fatalf("input %q = %q, %v; want %s", input, got, err, want)
				}
			}
		})
	}
}

func TestValidateFixedHexInputsBoundLongDiagnostics(t *testing.T) {
	for _, input := range []string{
		strings.Repeat("A", 129),
		strings.Repeat("A", 1<<20),
		strings.Repeat("\x00", 1<<20),
	} {
		address, addressErr := validateAddress(ethapi.Address(input))
		hash, hashErr := validateHash(ethapi.Hash(input))
		if address != "" || hash != "" {
			t.Fatal("long input produced a valid address or hash")
		}
		for _, tc := range []struct {
			kind string
			want int
			err  error
		}{{"address", 42, addressErr}, {"hash", 66, hashErr}} {
			want := fmt.Sprintf("ethguard: invalid %s length %d, want %d bytes: %v", tc.kind, len(input), tc.want, ErrInvalidRequest)
			if !errors.Is(tc.err, ErrInvalidRequest) || tc.err.Error() != want {
				t.Fatalf("%s rejection = %v; want %s", tc.kind, tc.err, want)
			}
		}
	}
}

func TestFixedHexInputValidationKeepsStorageErrorOrder(t *testing.T) {
	validAddress := ethapi.Address("0x" + strings.Repeat("a", 40))
	validHash := ethapi.Hash("0x" + strings.Repeat("b", 64))
	long := strings.Repeat("z", 1<<20)
	for _, tc := range []struct {
		name    string
		address ethapi.Address
		hash    ethapi.Hash
		want    string
	}{
		{"address-before-hash", ethapi.Address(long), ethapi.Hash(long), "invalid address length"},
		{"short-address-before-hash", "0x1", ethapi.Hash(long), "invalid address \"0x1\""},
		{"hash-before-number", validAddress, ethapi.Hash(long), "invalid hash length"},
		{"number-after-fixed-inputs", validAddress, validHash, "unsupported block number -6"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// All cases must reject during input preparation. A client without a
			// runtime makes any accidental continuation into reference/network
			// execution fail.
			c := &Client{lifeCtx: context.Background()}
			value, result, err := c.StorageAt(context.Background(), tc.address, tc.hash, big.NewInt(-6))
			if value != nil || result.Decision != nil || !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("rejection = %v, %+v, %v; want %s", value, result, err, tc.want)
			}
		})
	}
}
