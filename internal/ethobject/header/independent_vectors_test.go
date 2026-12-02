package header

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Named JSON members reproduce sample(Header) in internal/protocol/gen/oracle_vectors.py.
// The expected RLP and hash come from its pinned EELS/Python execution. Neither
// a Go header decoder nor geth is used to construct the input or expectation.
func officialHeaderInput(fork string) map[string]string {
	input := map[string]string{
		"parentHash":       "0x" + strings.Repeat("02", 32),
		"sha3Uncles":       "0x" + strings.Repeat("03", 32),
		"miner":            "0x" + strings.Repeat("04", 20),
		"stateRoot":        "0x" + strings.Repeat("05", 32),
		"transactionsRoot": "0x" + strings.Repeat("06", 32),
		"receiptsRoot":     "0x" + strings.Repeat("07", 32),
		"logsBloom":        "0x" + strings.Repeat("08", 256),
		"difficulty":       "0x9",
		"number":           "0xa",
		"gasLimit":         "0xb",
		"gasUsed":          "0xc",
		"timestamp":        "0xd",
		"extraData":        "0x" + strings.Repeat("0e", 57),
		"mixHash":          "0x" + strings.Repeat("0f", 32),
		"nonce":            "0x" + strings.Repeat("10", 8),
	}
	if fork == "frontier" || fork == "byzantium" {
		return input
	}
	input["baseFeePerGas"] = "0x11"
	if fork == "london" || fork == "paris" {
		return input
	}
	input["withdrawalsRoot"] = "0x" + strings.Repeat("12", 32)
	if fork == "shanghai" {
		return input
	}
	input["blobGasUsed"] = "0x13"
	input["excessBlobGas"] = "0x14"
	input["parentBeaconBlockRoot"] = "0x" + strings.Repeat("15", 32)
	if fork == "cancun" {
		return input
	}
	input["requestsHash"] = "0x" + strings.Repeat("16", 32)
	if fork == "amsterdam" {
		input["blockAccessListHash"] = "0x" + strings.Repeat("17", 32)
		input["slotNumber"] = "0x18"
	}
	return input
}

func TestNamedHeaderInputsAgainstIndependentEELSVectors(t *testing.T) {
	raw, err := os.ReadFile("../../protocol/spec/vectors/official-python.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Headers []struct{ Name, Bytes, Hash string }
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Headers) != 9 {
		t.Fatal("independent header fork coverage changed")
	}
	for _, vector := range vectors.Headers {
		t.Run(vector.Name, func(t *testing.T) {
			input := officialHeaderInput(vector.Name)
			input["hash"] = "0x" + vector.Hash
			wire, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			canonical, head, err := DecodeWithCanonical(wire)
			if err != nil {
				t.Fatal(err)
			}
			want, err := hex.DecodeString(vector.Bytes)
			if err != nil {
				t.Fatal(err)
			}
			if head.Hash().Hex() != input["hash"] || !bytes.Equal(head.MarshalRLP(), want) {
				t.Fatalf("named header changed: hash %s, RLP %x", head.Hash(), head.MarshalRLP())
			}
			normalized, err := Normalize(canonical)
			if err != nil || !bytes.Equal(normalized, canonical) {
				t.Fatalf("canonical header changed: %v", err)
			}
			input["hash"] = "0x" + strings.Repeat("aa", 32)
			forged, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Decode(forged); err == nil || !strings.Contains(err.Error(), "wire hash disagrees") {
				t.Fatalf("false original hash was not rejected at commitment check: %v", err)
			}
			if _, err := Normalize(forged); err == nil || !strings.Contains(err.Error(), "wire hash disagrees") {
				t.Fatalf("normalization hid false original hash: %v", err)
			}
		})
	}
}
