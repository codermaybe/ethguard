package adjudication

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func freezeBoundaryParams(params []any, bounded bool, limits RequestLimits) ([]any, json.RawMessage, error) {
	if bounded {
		return FreezeParamsBounded(params, limits)
	}
	return FreezeParams(params)
}

func TestFreezeParamsLargeRawAndNativeStringsShareByteDomain(t *testing.T) {
	text := strings.Repeat("x", 6<<20)
	raw := json.RawMessage(`"` + text + `"`)
	limits := RequestLimits{MaxBytes: 8 << 20, MaxItems: 64, MaxDepth: jsonsafe.MaxNestingDepth}
	for _, bounded := range []bool{false, true} {
		for _, input := range []any{text, raw} {
			_, snapshot, err := freezeBoundaryParams([]any{input}, bounded, limits)
			if err != nil {
				t.Fatalf("bounded=%v input=%T rejected safe ASCII JSON: %v", bounded, input, err)
			}
			if len(snapshot) != len(raw)+2 || !bytes.Equal(snapshot[1:len(snapshot)-1], raw) {
				t.Fatalf("bounded=%v input=%T changed wire bytes", bounded, input)
			}
		}
	}
}

func TestFreezeParamsRawExpansionRespectsActualByteLimit(t *testing.T) {
	for _, text := range []string{"<>&", "\u2028\u2029", "plain ASCII"} {
		raw := json.RawMessage(`"` + text + `"`)
		encoded, err := json.Marshal(text)
		if err != nil {
			t.Fatal(err)
		}
		// Input preflight reserves the params delimiters and one separator slot.
		limits := RequestLimits{MaxBytes: int64(len(encoded) + 3), MaxItems: 64, MaxDepth: 32}
		for _, input := range []any{text, raw} {
			_, snapshot, err := FreezeParamsBounded([]any{input}, limits)
			if err != nil || !bytes.Equal(snapshot, append(append([]byte{'['}, encoded...), ']')) {
				t.Fatalf("input=%T expansion boundary: %s %v", input, snapshot, err)
			}
		}
		limits.MaxBytes = int64(len(encoded) + 1)
		for _, input := range []any{text, raw} {
			_, snapshot, err := FreezeParamsBounded([]any{input}, limits)
			if !errors.Is(err, rpc.ErrMemoryBudget) || snapshot != nil {
				t.Fatalf("input=%T escaped bytes exceeded limit: %s %v", input, snapshot, err)
			}
		}
	}
}

func TestFreezeParamsSemanticContainersKeepApplicationDepth(t *testing.T) {
	limits := RequestLimits{MaxBytes: 16 << 10, MaxItems: 1024, MaxDepth: jsonsafe.MaxNestingDepth}
	for _, bounded := range []bool{false, true} {
		for _, object := range []bool{false, true} {
			var native any = "leaf"
			raw := `"leaf"`
			for range jsonsafe.MaxNestingDepth {
				if object {
					native = map[string]any{"x": native}
					raw = `{"x":` + raw + `}`
				} else {
					native = []any{native}
					raw = `[` + raw + `]`
				}
			}
			for _, input := range []any{native, json.RawMessage(raw)} {
				_, snapshot, err := freezeBoundaryParams([]any{input}, bounded, limits)
				if err != nil {
					t.Fatalf("bounded=%v object=%v input=%T lost legal depth: %v", bounded, object, input, err)
				}
				var semantic []any
				decoder := json.NewDecoder(bytes.NewReader(snapshot))
				decoder.UseNumber()
				if err := decoder.Decode(&semantic); err != nil {
					t.Fatal(err)
				}
				if _, err := CheckRequestInput(semantic, limits); err != nil {
					t.Fatalf("post-freeze interface slots consumed application depth: %v", err)
				}
			}
			for _, input := range []any{[]any{native}, json.RawMessage(`[` + raw + `]`)} {
				_, snapshot, err := freezeBoundaryParams([]any{input}, bounded, limits)
				if err == nil || snapshot != nil {
					t.Fatalf("bounded=%v input=%T accepted application depth over limit", bounded, input)
				}
			}
		}
	}
}
