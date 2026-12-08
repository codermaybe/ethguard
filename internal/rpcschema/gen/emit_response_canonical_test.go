package main

import "testing"

func TestEmittedCanonicalMethodRoots(t *testing.T) {
	reg := testRegistry()
	reg.manifest.Aliases = nil
	reg.manifest.ValueValidationResults = nil
	reg.manifest.FieldOrder = nil
	const row = `{"title":"Receipt","type":"object","additionalProperties":false,"required":["ratio","data"],"properties":{"ratio":{"type":"number","minimum":0,"maximum":1},"data":{"type":"string","pattern":"^0x([0-9a-f]{2})*$"},"optional":{"type":"array","items":{"type":"string"}}}}`
	roots := map[string]*ref{}
	for _, fixture := range []struct{ method, schema string }{
		{"eth_receipts", `{"anyOf":[{"type":"null"},{"type":"array","items":` + row + `}]}`},
		{"eth_logs", `{"type":"array","items":` + row + `}`},
		{"eth_flag", `{"type":"boolean"}`},
	} {
		root, err := reg.walk(testSchema(t, fixture.schema), fixture.method+".result")
		if err != nil {
			t.Fatal(err)
		}
		roots[fixture.method] = root
	}
	runValueGeneratedTests(t, reg, roots, emittedCanonicalRootsTest, false)
}

const emittedCanonicalRootsTest = `package ethapi_test
import (
 "bytes"
 "encoding/json"
 "testing"
 "github.com/codermaybe/ethguard/ethapi"
 "github.com/codermaybe/ethguard/internal/jsonsafe"
 "github.com/codermaybe/ethguard/internal/rpcschema/codec"
 "github.com/codermaybe/ethguard/internal/rpcschema/response"
)
func constructor[T any](parse func(json.RawMessage)(T,error)) func(json.RawMessage)(any,error) {
 return func(raw json.RawMessage)(any,error){ return parse(raw) }
}
func TestCanonicalMethodRootDomains(t *testing.T) {
 for _,tc:=range []struct{method string;parse func(json.RawMessage)(any,error);valid,invalid []string}{
  {"eth_receipts",constructor(ethapi.NewReceiptsResult),[]string{"null","[]","[{\"ratio\":0.30000000000000001,\"data\":\"\\u0030x0001\",\"optional\":[]}]"},[]string{"[null]","{}","[{\"ratio\":1.00000000000000001,\"data\":\"0x\"}]"}},
  {"eth_logs",constructor(ethapi.NewLogsResult),[]string{"[]","[{\"ratio\":1e-7,\"data\":\"0x\"}]"},[]string{"null","[null]","[{}]"}},
  {"eth_flag",constructor(ethapi.NewFlagResult),[]string{"true","false"},[]string{"null","0"}},
 } {
  t.Run(tc.method,func(t *testing.T){
   for _,raw:=range tc.valid {
    source:=[]byte(raw);input,err:=jsonsafe.Parse(source);if err!=nil{t.Fatal(err)}
    typed,err:=tc.parse(source);if err!=nil{t.Fatal(err)}
    want,err:=codec.MarshalNoEscape(typed);if err!=nil{t.Fatal(err)}
    got,err:=response.CanonicalResult(tc.method,input);if err!=nil{t.Fatal(err)}
    if !bytes.Equal(got,want)||len(got)!=cap(got){t.Fatalf("%s: got %s want %s",raw,got,want)}
    for i:=range source{source[i]=' '};if !bytes.Equal(got,want){t.Fatal("canonical output borrows its input")}
   }
   for _,raw:=range tc.invalid {
    input,err:=jsonsafe.Parse([]byte(raw));if err!=nil{t.Fatal(err)}
    if _,err:=tc.parse([]byte(raw));err==nil{t.Fatalf("typed oracle accepted %s",raw)}
    if got,err:=response.CanonicalResult(tc.method,input);err==nil||got!=nil{t.Fatalf("canonical accepted %s: %s %v",raw,got,err)}
   }
  })
 }
 input,err:=jsonsafe.Parse([]byte("[]"));if err!=nil{t.Fatal(err)}
 if got,err:=response.CanonicalResult("eth_unknown",input);err==nil||got!=nil{t.Fatalf("unknown method: %s %v",got,err)}
}
func TestCanonicalMethodRootUnknownFields(t *testing.T) {
 raw:=[]byte("[{\"ratio\":0.5,\"data\":\"0x\",\"vendor\":{\"opaque\":1e100000}}]")
 input,err:=jsonsafe.Parse(raw);if err!=nil{t.Fatal(err)}
 projected,err:=response.ProjectResult("eth_receipts",input);if err!=nil{t.Fatal(err)}
 typed,err:=ethapi.NewReceiptsResult(projected);if err!=nil{t.Fatal(err)}
 want,err:=codec.MarshalNoEscape(typed);if err!=nil{t.Fatal(err)}
 got,err:=response.CanonicalResult("eth_receipts",input);if err!=nil||!bytes.Equal(got,want){t.Fatalf("%s %v want %s",got,err,want)}
}
`

func TestEmittedCanonicalRepresentation(t *testing.T) {
	reg := testRegistry()
	reg.manifest.Aliases = nil
	reg.manifest.ValueValidationResults = nil
	reg.manifest.FieldOrder = map[string][]string{"Block": {"text", "number", "data"}}
	root, err := reg.walk(testSchema(t, `{
		"title":"Block","type":"object","additionalProperties":false,
		"required":["data","number","text","flag","nullable","choice","byte","address","bounded","code","dataConst","dataEnum","nearPattern","unique"],
		"not":{"required":["vendor","deny"]},
		"properties":{
			"data":{"type":"string","pattern":"^0x([0-9a-f]{2})*$"},
			"dataConst":{"type":"string","pattern":"^0x([0-9a-f]{2})*$","const":"0x00"},
			"dataEnum":{"type":"string","pattern":"^0x([0-9a-f]{2})*$","enum":["0x00","0x01"]},
			"nearPattern":{"type":"string","pattern":"^0x([0-9a-f]{2})+$"},
			"number":{"type":"number"},
			"bounded":{"type":"number","minimum":0.30000000000000001,"maximum":0.30000000000000002},
			"code":{"const":3},
			"text":{"type":"string"},
			"flag":{"type":"boolean","enum":[true]},
			"nullable":{"oneOf":[{"type":"null"},{"type":"string"}]},
			"optional":{"oneOf":[{"type":"null"},{"type":"string","pattern":"^0x[0-9a-f]{1,2}$"}]},
			"choice":{"title":"Canonical sensitive choice","oneOf":[{"type":"string","pattern":"^0x[0-9a-f]{1,2}$"},{"type":"string","const":"0x4"}]},
			"alternative":{"title":"Canonical sensitive alternative","anyOf":[{"type":"string","pattern":"^0x[0-9a-f]{1,2}$"},{"type":"string","const":"0x4"}]},
			"addressChoice":{"title":"Canonical sensitive address","oneOf":[{"type":"string","pattern":"^0x[0-9a-fA-F]{40}$"},{"type":"string","const":"0xabcdef0000000000000000000000000000000000"}]},
			"byte":{"type":"string","pattern":"^0x[0-9a-f]{1,2}$"},
			"address":{"type":"string","pattern":"^0x[0-9a-fA-F]{40}$"},
			"unique":{"type":"array","minItems":1,"maxItems":2,"uniqueItems":true,"items":{"type":"string","pattern":"^0x[0-9a-fA-F]{40}$"}}
		}
	}`), "eth_canonicalFixture.result")
	if err != nil {
		t.Fatal(err)
	}
	runValueGeneratedTests(t, reg, map[string]*ref{"eth_canonicalFixture": root}, emittedCanonicalTest, false)
}

const emittedCanonicalTest = `package ethapi_test
import (
 "bytes"
 "encoding/json"
 "strings"
 "testing"
 "github.com/codermaybe/ethguard/ethapi"
 "github.com/codermaybe/ethguard/internal/jsonsafe"
 "github.com/codermaybe/ethguard/internal/rpcschema/codec"
 "github.com/codermaybe/ethguard/internal/rpcschema/response"
)
const canonicalBaseline = "{\"data\":\"\\u0030x0001\",\"dataConst\":\"0x00\",\"dataEnum\":\"0x01\",\"nearPattern\":\"0x00\",\"number\":1e100000,\"bounded\":0.30000000000000001,\"code\":3e0,\"text\":\"<&>\\n\\\"\\\\\",\"flag\":true,\"nullable\":null,\"choice\":\"0x04\",\"alternative\":\"0x04\",\"addressChoice\":\"0xABCDEF0000000000000000000000000000000000\",\"byte\":\"0x04\",\"address\":\"0xABCDEF0000000000000000000000000000000000\",\"unique\":[\"0xABCDEF0000000000000000000000000000000000\",\"0xabcdef0000000000000000000000000000000000\"]}"
func fields(t *testing.T) map[string]json.RawMessage {t.Helper();var v map[string]json.RawMessage;if err:=json.Unmarshal([]byte(canonicalBaseline),&v);err!=nil{t.Fatal(err)};return v}
func encode(t *testing.T,v any) []byte {t.Helper();raw,err:=codec.MarshalNoEscape(v);if err!=nil{t.Fatal(err)};return raw}
func oracle(t *testing.T,raw []byte) []byte {
 t.Helper();input,err:=jsonsafe.Parse(raw);if err!=nil{t.Fatal(err)}
 projected,err:=response.ProjectBlock(input);if err!=nil{t.Fatal("old projection",err)}
 typed,err:=ethapi.NewBlock(projected);if err!=nil{t.Fatal("old typed",err)}
 want:=encode(t,typed)
 got,err:=response.CanonicalBlock(input);if err!=nil{t.Fatal("canonical",err)}
 if !bytes.Equal(got,want){t.Fatalf("canonical mismatch\n got %s\nwant %s",got,want)}
 if len(got)!=cap(got){t.Fatal("nonexact capacity")}
 if !bytes.HasPrefix(got,[]byte("{\"text\":")){t.Fatal("manifest field order lost")}
 return got
}
func TestCanonicalSyntheticIR(t *testing.T) {
 got:=oracle(t,[]byte(canonicalBaseline))
 for _,part:=range []string{"\"choice\":\"0x04\"","\"alternative\":\"0x04\"","\"byte\":\"0x4\"","\"address\":\"0xabcdef0000000000000000000000000000000000\"","\"addressChoice\":\"0xABCDEF0000000000000000000000000000000000\"","\"number\":1e100000","\"code\":3","\"nullable\":null"} {
  if !bytes.Contains(got,[]byte(part)){t.Fatalf("missing %s: %s",part,got)}
 }
 for _,number:=range []string{"-0","-0e100000","0.30000000000000001","1e-100000","123456789012345678901234567890.123456789"}{v:=fields(t);v["number"]=json.RawMessage(number);oracle(t,encode(t,v))}
 for _,optional:=range []json.RawMessage{nil,json.RawMessage("null"),json.RawMessage("\"0x04\"")} {
  v:=fields(t);if optional!=nil{v["optional"]=optional};oracle(t,encode(t,v))
 }
 // Valid source JSON containing invalid UTF-8 expands under the standard
 // decoder/encoder. No raw-length upper bound is assumed by the writer.
 raw:=bytes.Replace([]byte(canonicalBaseline),[]byte("<&>\\n\\\"\\\\"),[]byte{0xff},1)
 grown:=oracle(t,raw)
 if !bytes.Contains(grown,[]byte{0xef,0xbf,0xbd}){t.Fatal("invalid UTF-8 replacement changed")}
 v:=fields(t);v["text"]=json.RawMessage("\"\u2028\u2029\"");escaped:=oracle(t,encode(t,v))
 if !bytes.Contains(escaped,[]byte("\\u2028\\u2029")){t.Fatal("Javascript separators not escaped")}
 v=fields(t);v["vendor"]=json.RawMessage("{ \"n\":1e0,\"s\":\"\\u0061\" }");raw=encode(t,v)
 // RawMessage encoders compact container whitespace. Compare the walker to
 // the actual wire token, not the pre-encoding map value; also retain a
 // genuinely spaced wire variant to check opaque-token preservation.
 spaced:=[]byte(strings.TrimSuffix(canonicalBaseline,"}")+",\"vendor\":{ \"n\":1e0,\"s\":\"\\u0061\" }}")
 for _,wire:=range [][]byte{raw,spaced}{
  input,err:=jsonsafe.Parse(wire);if err!=nil{t.Fatal(err)}
  projected,err:=response.ProjectBlock(input);if err!=nil{t.Fatal(err)}
  if !bytes.Contains(projected,[]byte("\\u0030x0001")){t.Fatal("Project normalized leaf spelling")}
  var wireFields map[string]json.RawMessage
  if err:=json.Unmarshal(wire,&wireFields);err!=nil{t.Fatal(err)}
  type unknownSample struct{path []string;value []byte}
  unknown:=[]unknownSample{}
  if err:=response.WalkUnknown("eth_canonicalFixture",input,func(path []string,value jsonsafe.Value)error{
   unknown=append(unknown,unknownSample{append([]string(nil),path...),bytes.Clone(value.Raw())});return nil
  });err!=nil{t.Fatal(err)}
  if len(unknown)!=1{t.Fatalf("unknown boundary count=%d, want one opaque value",len(unknown))}
  // WalkUnknown supplies decoded path segments, not a JSON Pointer string.
  if len(unknown[0].path)!=1||unknown[0].path[0]!="vendor"{t.Fatalf("unknown path segments=%q",unknown[0].path)}
  if !bytes.Equal(unknown[0].value,wireFields["vendor"]){t.Fatalf("unknown token=%q, actual wire token=%q",unknown[0].value,wireFields["vendor"])}
 }
 before:=bytes.Clone(raw);out:=oracle(t,raw);if !bytes.Equal(raw,before){t.Fatal("input mutated")};saved:=bytes.Clone(out);for i:=range raw{raw[i]=' '};if !bytes.Equal(out,saved){t.Fatal("output borrows input")}
}
func TestCanonicalSyntheticConstraintBoundaries(t *testing.T) {
 for _,tc:=range []struct{field,value string;remove bool}{
  {"data","",true},{"data","null",false},{"data","\"0xa\"",false},{"data","\"0xAA\"",false},
  {"dataConst","\"0x01\"",false},{"dataEnum","\"0x02\"",false},{"nearPattern","\"0x\"",false},
  {"bounded","0.3",false},{"bounded","0.300000000000000021",false},{"code","3.00000000000000001",false},
  {"flag","false",false},{"choice","\"0x4\"",false},{"unique","[]",false},
  {"unique","[\"0xABCDEF0000000000000000000000000000000000\",\"0xABCDEF0000000000000000000000000000000000\"]",false},
 } {
  v:=fields(t);if tc.remove{delete(v,tc.field)}else{v[tc.field]=json.RawMessage(tc.value)}
  raw:=encode(t,v);input,err:=jsonsafe.Parse(raw);if err!=nil{t.Fatal(err)}
  _,want:=response.ProjectBlock(input);_,got:=response.CanonicalBlock(input)
  if want==nil||got==nil||got.Error()!=want.Error(){t.Fatalf("%s=%s: got=%v old=%v",tc.field,tc.value,got,want)}
 }
 v:=fields(t);v["vendor"]=json.RawMessage("true");v["deny"]=json.RawMessage("null")
 input,err:=jsonsafe.Parse(encode(t,v));if err!=nil{t.Fatal(err)}
 if _,err:=response.CanonicalBlock(input);err==nil||!strings.Contains(err.Error(),"forbidden required-field combination"){t.Fatalf("not.required was checked after dropping unknown: %v",err)}
}
`
