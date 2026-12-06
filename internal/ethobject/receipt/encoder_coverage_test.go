package receipt

import (
	"slices"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/diagnostics/fieldinventory"
	"github.com/codermaybe/ethguard/internal/verification/testkit/coverage"
)

func TestCanonicalReceiptEncoderCoversOfficialPaths(t *testing.T) {
	root := coverage.JSONPaths(ethapi.Receipt{})
	for _, method := range []string{"eth_getTransactionReceipt", "eth_getBlockReceipts"} {
		paths := slices.Clone(root)
		if method == "eth_getBlockReceipts" {
			for i := range paths {
				paths[i] = "/*" + paths[i]
			}
		}
		declared, err := fieldinventory.DeclaredPaths(method)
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
			t.Fatalf("%s encoder gaps: %s", method, strings.Join(gaps, ", "))
		}
	}
}
