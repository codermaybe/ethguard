package log

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"reflect"
	"strings"
	"testing"
)

func TestLogOfficialKeysAreExact(t *testing.T) {
	raw := json.RawMessage(logBase() + `}`)
	want, err := EncodeOne(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range []string{`"Address":"bad"`, `"Data":null`, `"Topics":{}`, `"BlockTimestamp":"oops"`} {
		input := json.RawMessage(logBase() + `,` + extra + `}`)
		before := bytes.Clone(input)
		got, err := EncodeOne(input)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("alias influenced official result: %+v %v", got, err)
		}
		if !bytes.Equal(before, input) {
			t.Fatal("input mutated")
		}
	}
	aliasOnly := json.RawMessage(strings.Replace(string(raw), `"address":`, `"Address":`, 1))
	if _, err := EncodeOne(aliasOnly); err == nil {
		t.Fatal("alias supplied required official key")
	}
}
func TestLogArraySafetyStillPrecedesItemSemantics(t *testing.T) {
	// The first row is semantically incomplete. A later duplicate must still
	// be rejected by the whole-array gate before any row is interpreted.
	raw := json.RawMessage(`[{},` + logBase() + `,"data":"0x"}]`)
	if _, err := Encode(raw); !errors.Is(err, jsonsafe.ErrDuplicateKey) || !strings.HasPrefix(err.Error(), "log JSON:") {
		t.Fatalf("whole-array duplicate gate = %v", err)
	}
	for _, depth := range []int{jsonsafe.MaxNestingDepth - 2, jsonsafe.MaxNestingDepth - 1} {
		row := json.RawMessage(logBase() + `,"vendor":` + strings.Repeat("[", depth) + `0` + strings.Repeat("]", depth) + `}`)
		if _, err := EncodeOne(row); err != nil {
			t.Fatalf("standalone row at depth %d: %v", depth, err)
		}
		array := append(append([]byte{'['}, row...), ']')
		_, err := Encode(array)
		if depth == jsonsafe.MaxNestingDepth-2 && err != nil {
			t.Fatalf("array exactly at depth budget: %v", err)
		}
		if depth == jsonsafe.MaxNestingDepth-1 && !errors.Is(err, jsonsafe.ErrTooDeep) {
			t.Fatalf("array lost enclosing depth: %v", err)
		}
	}
}
