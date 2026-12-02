package methods

import (
	"testing"
)

func TestCatalogHasUniqueNamesAndStableRegistrationSet(t *testing.T) {
	seen := make(map[string]struct{})
	registered := 0
	for _, method := range Catalog() {
		if method.Name == "" {
			t.Fatal("catalog contains an empty method name")
		}
		if _, exists := seen[method.Name]; exists {
			t.Fatalf("catalog contains duplicate method %q", method.Name)
		}
		seen[method.Name] = struct{}{}
		if method.Kind == RegisteredMethod {
			registered++
		}
	}
	if registered != len(RegisteredNames()) {
		t.Fatalf("registered name count = %d, catalog count = %d", len(RegisteredNames()), registered)
	}
	if len(RegisteredNames()) != 27 {
		t.Fatalf("registered method count = %d, want 27", len(RegisteredNames()))
	}
}
