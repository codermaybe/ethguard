package feehistory

import (
	"slices"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/diagnostics/fieldinventory"
	"github.com/codermaybe/ethguard/internal/verification/testkit/coverage"
)

func TestCanonicalFeeHistoryEncoderCoversOfficialPaths(t *testing.T) {
	paths := coverage.JSONPaths(ethapi.FeeHistoryResult{})
	declared, err := fieldinventory.DeclaredPaths("eth_feeHistory")
	if err != nil {
		t.Fatal(err)
	}
	var gaps []string
	for _, path := range declared {
		if !slices.ContainsFunc(paths, func(encoded string) bool {
			return encoded == path || strings.HasPrefix(encoded, path+"/")
		}) {
			gaps = append(gaps, path)
		}
	}
	if len(gaps) != 0 {
		t.Fatalf("fee history encoder gaps: %s", strings.Join(gaps, ", "))
	}
}
