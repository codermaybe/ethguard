package ethguard_test

import (
	"errors"
	"github.com/codermaybe/ethguard"
	"testing"
)

func TestAnchorMismatchClassificationRemainsMalformedCompatible(t *testing.T) {
	err := errors.Join(ethguard.ErrMalformedResponse, ethguard.ErrAnchorMismatch)
	if !errors.Is(err, ethguard.ErrMalformedResponse) || !errors.Is(err, ethguard.ErrAnchorMismatch) {
		t.Fatal("joined anchor mismatch lost one of its classifications")
	}
}
