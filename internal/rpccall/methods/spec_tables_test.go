package methods

import (
	"testing"

	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/internal/rpcschema/spec"
)

// Every registered read method has a fixed official result definition.
func TestResultShapesCoverCatalog(t *testing.T) {
	for _, name := range RegisteredNames() {
		if response.HasResult(name) {
			continue
		}
		t.Errorf("registered method %q has no generated official result shape", name)
	}
	if spec.Version() == "" {
		t.Error("spec VERSION pin is empty")
	}
}
