package feehistory

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRequiredArraysAndRewardRowsRetainSchemaPresence(t *testing.T) {
	// These historical inputs were collapsed to empty slices by struct decode.
	// They are an explicit acceptance tightening, not a spelling compatibility.
	for _, raw := range []string{
		`{"oldestBlock":"0x1","baseFeePerGas":["0x1"]}`,
		`{"oldestBlock":"0x1","baseFeePerGas":["0x1"],"gasUsedRatio":null}`,
		`{"oldestBlock":"0x1","baseFeePerGas":["0x1","0x2"],"gasUsedRatio":[0.5],"reward":[null]}`,
	} {
		if _, err := Normalize(json.RawMessage(raw)); err == nil {
			t.Fatalf("normalizer accepted missing/null schema value: %s", raw)
		}
		if _, err := Encode(json.RawMessage(raw)); err == nil {
			t.Fatalf("encoder accepted missing/null schema value: %s", raw)
		}
	}
	for _, raw := range []string{
		`{"oldestBlock":"0x1","baseFeePerGas":["0x1"],"gasUsedRatio":[]}`,
		`{"oldestBlock":"0X1","baseFeePerGas":["0X1","0x2"],"gasUsedRatio":[0.5],"reward":null,"baseFeePerBlobGas":null,"blobGasUsedRatio":null}`,
		`{"oldestBlock":"0x1","baseFeePerGas":["0x1","0x2"],"gasUsedRatio":[0.5],"reward":[[]]}`,
	} {
		if _, err := Encode(json.RawMessage(raw)); err != nil {
			t.Fatalf("valid/finite-compatible value rejected: %s %v", raw, err)
		}
	}
}

func TestStandardValueKeepsHistoricalRatioAndEmptyOptionalSpellings(t *testing.T) {
	for _, tt := range []struct {
		raw, encoded, key string
	}{
		{
			`{"oldestBlock":"0X10","baseFeePerGas":["0X1","0x2"],"gasUsedRatio":[1e-7],"blobGasUsedRatio":[1e-7]}`,
			`{"oldestBlock":"0x10","baseFeePerGas":["0x1","0x2"],"gasUsedRatio":[0.0000001],"blobGasUsedRatio":[0.0000001]}`,
			`{"oldestBlock":"16","baseFeePerGas":["1","2"],"gasUsedRatio":[0.0000001],"blobGasUsedRatio":[0.0000001]}`,
		},
		{
			`{"oldestBlock":"0x1","baseFeePerGas":["0x1"],"gasUsedRatio":[],"reward":[],"blobGasUsedRatio":[]}`,
			`{"oldestBlock":"0x1","baseFeePerGas":["0x1"],"gasUsedRatio":[]}`,
			`{"oldestBlock":"1","baseFeePerGas":["1"],"gasUsedRatio":[]}`,
		},
	} {
		encoded, err := Encode(json.RawMessage(tt.raw))
		if err != nil || string(encoded) != tt.encoded {
			t.Fatalf("Encode = %s, %v; want %s", encoded, err, tt.encoded)
		}
		key, err := Normalize(json.RawMessage(tt.raw))
		if err != nil || key != tt.key {
			t.Fatalf("Normalize = %s, %v; want %s", key, err, tt.key)
		}
	}
	if _, err := Encode([]byte(`{"oldestBlock":"0x1","baseFeePerGas":["0x1","0x2"],"gasUsedRatio":[0.1234567890123456789]}`)); err == nil || !strings.Contains(err.Error(), "gasUsedRatio[0]") {
		t.Fatalf("narrow project ratio gate lost: %v", err)
	}
}
