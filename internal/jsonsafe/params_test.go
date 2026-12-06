package jsonsafe

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateParamsExcludesOnlyMetadataDepth(t *testing.T) {
	parameter := strings.Repeat("[", MaxNestingDepth) + "0" + strings.Repeat("]", MaxNestingDepth)
	metadata := []byte("[" + parameter + "]")
	if err := ValidateParams(metadata); err != nil {
		t.Fatalf("parameter at the application depth limit rejected: %v", err)
	}
	if err := Validate(metadata); !errors.Is(err, ErrTooDeep) {
		t.Fatalf("ordinary response array gained a metadata exemption: %v", err)
	}
	if err := ValidateParams([]byte("[[" + parameter + "]]")); !errors.Is(err, ErrTooDeep) {
		t.Fatalf("nested application array gained another exemption: %v", err)
	}
}

func TestValidateParamsSharesWholeParameterValueBudget(t *testing.T) {
	// Each application array contributes half of the complete value budget,
	// including its own container. The metadata array contributes no value.
	half := "[" + strings.Repeat("0,", MaxValues/2-2) + "0]"
	if err := ValidateParams([]byte("[" + half + "," + half + "]")); err != nil {
		t.Fatalf("exact shared budget rejected: %v", err)
	}
	if err := ValidateParams([]byte("[" + half + "," + half + ",0]")); !errors.Is(err, ErrTooManyValues) {
		t.Fatalf("separate parameters reset the value budget: %v", err)
	}
}

func TestValidateParamsChecksCompleteSyntaxBeforeStructure(t *testing.T) {
	for _, raw := range []string{
		`[{"k":1,"\u006b":2}] true`,
		"\v[{}]",
		`[{"k":1},`,
	} {
		if err := ValidateParams([]byte(raw)); err == nil || errors.Is(err, ErrDuplicateKey) {
			t.Fatalf("syntax must precede structural semantics for %q: %v", raw, err)
		}
	}
	if err := ValidateParams([]byte(`[{"vendor":true},{"k":1,"\u006b":2}]`)); !errors.Is(err, ErrDuplicateKey) {
		t.Fatalf("later parameter bypassed decoded key validation: %v", err)
	}
	if err := ValidateParams([]byte(`{}`)); err == nil {
		t.Fatal("non-array metadata accepted")
	}
}
