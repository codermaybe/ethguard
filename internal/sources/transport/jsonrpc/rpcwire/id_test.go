package rpcwire

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestIDScalarGrammarAndOwnership(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		want  any
		valid bool
	}{
		{`1`, json.Number("1"), true},
		{" \t-0\r\n", json.Number("-0"), true},
		{`18446744073709551616`, json.Number("18446744073709551616"), true},
		{`1.0`, json.Number("1.0"), true}, {`1e10`, json.Number("1e10"), true},
		{`"abc"`, "abc", true}, {`"a\u0062c"`, "abc", true}, {`""`, "", true},
		{`null`, nil, false}, {`true`, nil, false}, {`[]`, nil, false}, {`{}`, nil, false},
		{`01`, json.Number("0"), true}, {`+1`, nil, false}, {`1 2`, json.Number("1"), true},
		{`"a" "b"`, "a", true}, {"\u00a01", nil, false}, {``, nil, false},
	} {
		raw := json.RawMessage(tc.raw)
		got, ok := parseID(raw)
		if ok != tc.valid || got != tc.want {
			t.Fatalf("parseID(%q) = %#v/%t, want %#v/%t", tc.raw, got, ok, tc.want, tc.valid)
		}
		for i := range raw {
			raw[i] = 'x'
		}
		if ok && got != tc.want {
			t.Fatalf("ID borrows mutable input: %#v", got)
		}
	}
}

func TestComplexIDRefusalDoesNotDecodeTrees(t *testing.T) {
	for _, raw := range []json.RawMessage{
		json.RawMessage(`[` + strings.Repeat(`{"large":[1,2,3]},`, 8192) + `null]`),
		json.RawMessage(`{"nested":` + strings.Repeat(`[`, 8192) + `0` + strings.Repeat(`]`, 8192) + `}`),
	} {
		allocations := testing.AllocsPerRun(5, func() {
			if _, ok := parseID(raw); ok {
				panic("complex ID accepted")
			}
		})
		if allocations != 0 {
			t.Fatalf("invalid ID built decode state: %g allocations", allocations)
		}
	}
}

func TestIntegerIDComparisonPreservesExactSemantics(t *testing.T) {
	huge := strings.Repeat("9", 64<<10)
	for _, tc := range []struct {
		a, b  string
		equal bool
	}{
		{"0", "-0", true}, {"+00012", "12", true}, {"-00012", "-12", true},
		{"-1", "1", false}, {huge, huge, true}, {huge, huge[:len(huge)-1] + "8", false},
		{"1.0", "1.0", true}, {"1.0", "1", false}, {"1e1", "10", false}, {"1e1", "1e1", true},
	} {
		if got := numberEqual(json.Number(tc.a), json.Number(tc.b)); got != tc.equal {
			t.Fatalf("number equality differs for lengths %d/%d: %t", len(tc.a), len(tc.b), got)
		}
	}
	if !idMatches(json.RawMessage(`"a\u0062c"`), json.RawMessage(`"abc"`)) || idMatches(json.RawMessage(`1`), json.RawMessage(`"1"`)) {
		t.Fatal("string or cross-type ID matching changed")
	}
}

func TestErrorCodeIntegerRangeWithoutLargeIntegerWorkspace(t *testing.T) {
	for _, tc := range []struct {
		literal string
		value   int64
		valid   bool
	}{
		{"9223372036854775807", math.MaxInt64, true}, {"-9223372036854775808", math.MinInt64, true},
		{"9223372036854775808", 0, false}, {"-9223372036854775809", 0, false},
		{strings.Repeat("9", 64<<10), 0, false}, {strings.Repeat("0", 64<<10) + "3", 3, true},
		{"-0", 0, true}, {"1.0", 0, false}, {"1e0", 0, false}, {"", 0, false},
	} {
		got, ok := integralNumber(json.Number(tc.literal))
		if got != tc.value || ok != tc.valid {
			t.Fatalf("code of length %d = %d/%t, want %d/%t", len(tc.literal), got, ok, tc.value, tc.valid)
		}
	}
}
