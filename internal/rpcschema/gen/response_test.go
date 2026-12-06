package main

import (
	"strings"
	"testing"
)

func TestResponseAnyOfBoundaryProofUsesOverlappingInputs(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		valid     bool
	}{
		{"different fields overlap", `{"anyOf":[{"type":"object","properties":{"a":{"type":"string"}}},{"type":"object","properties":{"b":{"type":"string"}}}]}`, false},
		{"same boundary different constraints", `{"anyOf":[{"type":"object","properties":{"a":{"type":"string","pattern":"^a"}}},{"type":"object","properties":{"a":{"type":"string","pattern":"z$"}}}]}`, true},
		{"required discriminators", `{"anyOf":[{"type":"object","properties":{"type":{"const":"a"},"a":{"type":"string"}},"required":["type"]},{"type":"object","properties":{"type":{"const":"b"},"b":{"type":"string"}},"required":["type"]}]}`, true},
		{"empty array intersection", `{"anyOf":[{"type":"array","items":{"type":"string"}},{"type":"array","items":{"type":"object","properties":{"a":{"type":"string"}}}}]}`, true},
		{"overlapping array objects", `{"anyOf":[{"type":"array","items":{"type":"object","properties":{"a":{"type":"string"}}}},{"type":"array","items":{"type":"object","properties":{"b":{"type":"string"}}}}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateResponseBoundary(testSchema(t, tc.raw), "fixture.result")
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v error=%v", tc.valid, err)
			}
		})
	}
}

func TestResponseRepresentationProofKeepsSensitiveUnions(t *testing.T) {
	for _, tc := range []struct {
		raw    string
		stable bool
	}{
		{`{"oneOf":[{"type":"string","pattern":"^0x[0-9a-fA-F]{40}$"},{"type":"string","const":"0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}`, false},
		{`{"oneOf":[{"type":"string","pattern":"^0x[0-9a-f]{1,2}$"},{"type":"string","const":"0x4"}]}`, false},
		{`{"oneOf":[{"type":"object","properties":{"type":{"type":"string","pattern":"^0x1$"}},"required":["type"]},{"type":"object","properties":{"type":{"type":"string","pattern":"^0x2$"}},"required":["type"]}]}`, true},
	} {
		if got := stableBranchRepresentation(testSchema(t, tc.raw)); got != tc.stable {
			t.Fatalf("stable=%v want=%v for %s", got, tc.stable, tc.raw)
		}
	}
}

func TestResponseUnknownNotConstraintIsNotARepair(t *testing.T) {
	n := testSchema(t, `{"anyOf":[{"type":"object","properties":{"a":{"type":"string"}},"not":{"required":["vendor"]}},{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"string"}}}]}`)
	_, err := testRegistry().walk(n, "fixture.result")
	if err == nil || !strings.Contains(err.Error(), "unsupported result projection") {
		t.Fatalf("unstable not.required projection accepted: %v", err)
	}
}

func TestGeneratedResponseValidationChecksCompleteObject(t *testing.T) {
	reg := testRegistry()
	reg.manifest.Aliases = nil
	reg.manifest.ValueValidationResults = nil
	root, err := reg.walk(testSchema(t, `{
		"type":"object","title":"Response fixture","additionalProperties":false,
		"required":["value"],"properties":{"value":{"type":"string","const":"ok"}},
		"not":{"required":["vendor","deny"]}
	}`), "eth_fixture.result")
	if err != nil {
		t.Fatal(err)
	}
	runValueGeneratedTests(t, reg, map[string]*ref{"eth_fixture": root}, responseValidationTest, false)
}

const responseValidationTest = `package ethapi_test
import (
 "testing"
 "github.com/codermaybe/ethguard/ethapi"
 "github.com/codermaybe/ethguard/internal/jsonsafe"
 "github.com/codermaybe/ethguard/internal/rpcschema/response"
)
func TestCompleteObject(t *testing.T) {
 for _,tc:=range []struct{raw string; valid bool}{
  {"{\"value\":\"ok\",\"vendor\":1}",true},
  {"{\"value\":\"ok\",\"VENDOR\":1,\"deny\":null}",true},
  {"{\"value\":\"ok\",\"vendor\":1,\"deny\":null}",false},
  {"{\"value\":\"ok\",\"v\\u0065ndor\":1,\"deny\":null}",false},
  {"{\"VALUE\":\"ok\"}",false},
  {"{\"value\":null}",false},
  {"{\"value\":\"wrong\"}",false},
 } {
  value,err:=jsonsafe.Parse([]byte(tc.raw));if err!=nil{t.Fatal(err)}
  validationErr:=response.ValidateResult("eth_fixture",value)
  official,projectionErr:=response.ProjectResult("eth_fixture",value)
  if (validationErr==nil)!=tc.valid || (projectionErr==nil)!=tc.valid {
   t.Fatalf("raw=%s validation=%v projection=%v want-valid=%v",tc.raw,validationErr,projectionErr,tc.valid)
  }
  if tc.valid {
   if string(official)!="{\"value\":\"ok\"}"{t.Fatalf("unexpected projection: %s",official)}
   if _,err:=ethapi.NewResponseFixture(official);err!=nil{t.Fatal(err)}
   if _,err:=ethapi.NewResponseFixture([]byte(tc.raw));err==nil{t.Fatal("strict constructor accepted undeclared members")}
  }
 }
}
`
