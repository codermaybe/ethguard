package feehistory

import (
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/fieldprojection"
	"github.com/codermaybe/ethguard/internal/verification/testkit/coverage"
)

func TestCanonicalFeeHistoryEncoderCoversOfficialPaths(t *testing.T) {
	paths := coverage.JSONPaths(ethapi.FeeHistoryResult{})
	declared := make([]fieldprojection.StandardField, len(paths))
	for i, path := range paths {
		declared[i] = fieldprojection.StandardField{Path: path}
	}
	gaps, err := fieldprojection.StandardFieldCoverageGaps("eth_feeHistory", declared)
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) != 0 {
		t.Fatalf("fee history encoder gaps: %s", strings.Join(gaps, ", "))
	}
}
