package log

import (
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/fieldprojection"
	"github.com/codermaybe/ethguard/internal/verification/testkit/coverage"
)

func TestCanonicalLogEncoderCoversOfficialPaths(t *testing.T) {
	paths := coverage.JSONPaths(ethapi.Log{})
	declared := []fieldprojection.StandardField{{Path: "/*"}}
	for _, path := range paths {
		declared = append(declared, fieldprojection.StandardField{Path: "/*" + path})
	}
	gaps, err := fieldprojection.StandardFieldCoverageGaps("eth_getLogs", declared)
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) != 0 {
		t.Fatalf("logs encoder gaps: %s", strings.Join(gaps, ", "))
	}
}
