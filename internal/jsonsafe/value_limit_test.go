package jsonsafe

import (
	"bytes"
	"errors"
	"testing"
)

func TestDocumentValueLimit(t *testing.T) {
	// One root array and MaxValues-1 scalars exactly fill the allowance.
	raw := append([]byte{'['}, bytes.Repeat([]byte("0,"), MaxValues-2)...)
	raw = append(raw, '0', ']')
	if err := Validate(raw); err != nil {
		t.Fatalf("exact limit: %v", err)
	}
	raw[len(raw)-1] = ','
	raw = append(raw, '0', ']')
	if err := Validate(raw); !errors.Is(err, ErrTooManyValues) {
		t.Fatalf("over limit: %v", err)
	}
	// A malformed suffix must still be checked before structure limits.
	if err := Validate(append(raw, '!')); !errors.Is(err, ErrTrailingData) {
		t.Fatalf("malformed suffix precedence: %v", err)
	}
}

func TestValueLimitCountsContainersAndUnknownSubtrees(t *testing.T) {
	raw := []byte(`{"vendor":[{},[],null,true,false,0,"x"]}`)
	view := valueView(raw)
	remaining := 9 // object + array + seven children
	if err := validateValueLimits(view, 0, &remaining); err != nil || remaining != 0 {
		t.Fatalf("all values counted: remaining=%d, err=%v", remaining, err)
	}
	remaining = 8
	if err := validateValueLimits(view, 0, &remaining); !errors.Is(err, ErrTooManyValues) {
		t.Fatalf("nested overflow: %v", err)
	}
}
