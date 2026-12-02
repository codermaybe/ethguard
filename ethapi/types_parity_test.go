package ethapi_test

// These tests protect project comparison bytes, not the complete official wire
// contract. types_official_test.go separately checks schema shape, preservation,
// and canonical idempotence without applying a protected-field projection.

import (
	"bytes"
	"encoding/json"
	"sync"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/ethobject/accesslist"
	"github.com/codermaybe/ethguard/internal/ethobject/feehistory"
	"github.com/codermaybe/ethguard/internal/ethobject/log"
	receiptobjects "github.com/codermaybe/ethguard/internal/ethobject/receipt"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/conformance"
	"github.com/codermaybe/ethguard/internal/rpcschema/spec"
)

// Parse the immutable embedded corpus once. In particular, selecting a receipt
// fixture must not repeatedly decode the unrelated 21 MB logs vector. Helpers
// below give each caller its own mutable bytes so fixture edits stay isolated.
var parsedOfficialVectors = sync.OnceValues(func() ([]conformance.Vector, error) {
	return conformance.ReadVectors(spec.VectorsFS())
})

func readOfficialVectors(t *testing.T) []conformance.Vector {
	t.Helper()
	vectors, err := parsedOfficialVectors()
	if err != nil {
		t.Fatal(err)
	}
	if len(vectors) == 0 {
		t.Fatal("no official vectors")
	}
	return vectors
}

func cloneOfficialVector(vector conformance.Vector) conformance.Vector {
	vector.Request = bytes.Clone(vector.Request)
	vector.Result = bytes.Clone(vector.Result)
	vector.Error = bytes.Clone(vector.Error)
	return vector
}

func officialVectors(t *testing.T) []conformance.Vector {
	t.Helper()
	vectors := readOfficialVectors(t)
	results := make([]conformance.Vector, len(vectors))
	for i, vector := range vectors {
		results[i] = cloneOfficialVector(vector)
	}
	return results
}

// resultVectors selects exact methods and keeps null results distinct from
// error responses. Full path plus pair index is retained in every test name.
func resultVectors(t *testing.T, method string) []conformance.Vector {
	t.Helper()
	var results []conformance.Vector
	for _, vector := range readOfficialVectors(t) {
		if vector.Method == method && vector.Error == nil {
			results = append(results, cloneOfficialVector(vector))
		}
	}
	if len(results) == 0 {
		t.Fatalf("no successful official vectors for %s", method)
	}
	return results
}

func TestResultVectorsOwnFixtureBytes(t *testing.T) {
	const method = "eth_getTransactionReceipt"
	first := resultVectors(t, method)
	second := resultVectors(t, method)
	if len(first) != len(second) {
		t.Fatal("cached fixture selection changed")
	}
	for i := range first {
		request, result := bytes.Clone(second[i].Request), bytes.Clone(second[i].Result)
		if len(request) == 0 || len(result) == 0 {
			t.Fatalf("%s: missing request or result", first[i].Identity())
		}
		first[i].Request[0] ^= 1
		first[i].Result[0] ^= 1
		if !bytes.Equal(second[i].Request, request) || !bytes.Equal(second[i].Result, result) {
			t.Fatalf("%s: fixture selections share mutable bytes", first[i].Identity())
		}
	}
	for i, vector := range resultVectors(t, method) {
		if !bytes.Equal(vector.Request, second[i].Request) || !bytes.Equal(vector.Result, second[i].Result) {
			t.Fatalf("%s: caller mutation changed the cached corpus", vector.Identity())
		}
	}
}

// An official success must independently succeed on each side. Two errors do
// not establish parity: they can hide a shared admission regression.
func compareBytes(t *testing.T, got json.RawMessage, gotErr error, want json.RawMessage, wantErr error) {
	t.Helper()
	if gotErr != nil {
		t.Errorf("generated layer rejects official success: %v", gotErr)
	}
	if wantErr != nil {
		t.Errorf("protected encoder rejects official success: %v", wantErr)
	}
	if gotErr != nil || wantErr != nil {
		return
	}
	if !bytes.Equal(got, want) {
		t.Errorf("canonical bytes diverge:\n generated: %s\n protected: %s", got, want)
	}
}

func TestGeneratedLogsMatchProtectedLogEncoder(t *testing.T) {
	for _, vector := range resultVectors(t, "eth_getLogs") {
		t.Run(vector.Identity(), func(t *testing.T) {
			value, err := ethapi.NewGetLogsResult(vector.Result)
			var out json.RawMessage
			if err == nil {
				out, err = codec.MarshalNoEscape(value)
			}
			protected, protectedErr := log.Encode(vector.Result)
			compareBytes(t, out, err, protected, protectedErr)
		})
	}
}

func TestGeneratedReceiptMatchesProtectedReceiptEncoder(t *testing.T) {
	nulls, receipts := 0, 0
	for _, vector := range resultVectors(t, "eth_getTransactionReceipt") {
		t.Run(vector.Identity(), func(t *testing.T) {
			value, err := ethapi.NewGetTransactionReceiptResult(vector.Result)
			if codec.IsJSONNull(vector.Result) {
				nulls++
				if err != nil || value != nil {
					t.Fatalf("null receipt must parse as nil: %v, %v", value, err)
				}
			} else {
				receipts++
				if err == nil && value == nil {
					t.Fatal("non-null receipt became nil")
				}
			}
			var out json.RawMessage
			if err == nil {
				out, err = codec.MarshalNoEscape(value)
			}
			protected, protectedErr := receiptobjects.Encode(vector.Result)
			compareBytes(t, out, err, protected, protectedErr)
		})
	}
	if nulls == 0 || receipts == 0 {
		t.Fatalf("need both nullable and object receipt vectors: null=%d, object=%d", nulls, receipts)
	}
}

func TestGeneratedAccessListMatchesProtectedAccessListEncoder(t *testing.T) {
	for _, vector := range resultVectors(t, "eth_createAccessList") {
		t.Run(vector.Identity(), func(t *testing.T) {
			value, err := ethapi.NewCreateAccessListResult(vector.Result)
			var out json.RawMessage
			if err == nil {
				out, err = codec.MarshalNoEscape(value)
			}
			protected, protectedErr := accesslist.Encode(vector.Result)
			compareBytes(t, out, err, protected, protectedErr)
		})
	}
}

func TestGeneratedFeeHistoryMatchesProtectedFeeHistoryEncoder(t *testing.T) {
	for _, vector := range resultVectors(t, "eth_feeHistory") {
		t.Run(vector.Identity(), func(t *testing.T) {
			value, err := ethapi.NewFeeHistoryResult(vector.Result)
			var out json.RawMessage
			if err == nil {
				out, err = codec.MarshalNoEscape(value)
			}
			protected, protectedErr := feehistory.Encode(vector.Result)
			compareBytes(t, out, err, protected, protectedErr)
		})
	}
}
