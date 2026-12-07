package main

import "testing"

func TestEmittedTypedBridgePreservesRecursiveContracts(t *testing.T) {
	reg := testRegistry()
	reg.manifest.Aliases = nil
	reg.manifest.ValueValidationResults = nil
	root, err := reg.walk(testSchema(t, `{
		"title":"Block transaction","oneOf":[
			{"title":"First checked transaction","type":"object","additionalProperties":false,
			 "required":["type","data","address","byte","unique","choice","nullable","amount","code","bounded","flag"],
			 "not":{"required":["vendor","deny"]},
			 "properties":{
				"type":{"type":"string","const":"first"},
				"data":{"type":"string","pattern":"^0x([0-9a-f]{2})*$"},
				"address":{"type":"string","pattern":"^0x[0-9a-fA-F]{40}$"},
				"byte":{"type":"string","pattern":"^0x[0-9a-f]{1,2}$"},
				"unique":{"type":"array","minItems":1,"maxItems":2,"uniqueItems":true,"items":{"type":"string","pattern":"^0x[0-9a-fA-F]{40}$"}},
				"choice":{"title":"Checked sensitive choice","oneOf":[{"type":"string","pattern":"^0x[0-9a-f]{1,2}$"},{"type":"string","const":"0x4"}]},
				"nullable":{"oneOf":[{"type":"null"},{"type":"string","pattern":"^0x[0-9a-f]{1,2}$"}]},
				"optional":{"oneOf":[{"type":"null"},{"type":"string","pattern":"^0x[0-9a-f]{1,2}$"}]},
				"amount":{"type":"number"},"code":{"const":3},
				"bounded":{"type":"number","minimum":0.30000000000000001,"maximum":0.30000000000000002},
				"flag":{"type":"boolean","enum":[true]}
			 }},
			{"title":"Second checked transaction","type":"object","additionalProperties":false,
			 "required":["type","rows"],"properties":{
				"type":{"type":"string","const":"second"},
				"rows":{"title":"Checked nested rows","anyOf":[
					{"type":"array","maxItems":2,"items":{"type":"boolean"}},
					{"type":"array","maxItems":2,"items":{"title":"Checked nested payload","type":"object","additionalProperties":false,"required":["data"],"not":{"required":["vendor","deny"]},"properties":{"data":{"type":"string","pattern":"^0x([0-9a-f]{2})*$"}}}}
				]}
			 }}
		]
	}`), "eth_bridgeFixture.result")
	if err != nil {
		t.Fatal(err)
	}
	runValueGeneratedTests(t, reg, map[string]*ref{"eth_bridgeFixture": root}, emittedTypedBridgeTest, false)
}

const emittedTypedBridgeTest = `package ethapi_test

import (
 "bytes"
 "encoding/json"
 "reflect"
 "strings"
 "testing"

 "github.com/codermaybe/ethguard/ethapi"
 "github.com/codermaybe/ethguard/internal/jsonsafe"
 "github.com/codermaybe/ethguard/internal/rpcschema/codec"
 "github.com/codermaybe/ethguard/internal/rpcschema/response"
 "github.com/codermaybe/ethguard/internal/rpcschema/typedresponse"
)

const checkedBaseline = "{\"type\":\"first\",\"data\":\"\\u0030x0001\",\"address\":\"0xABCDEF0000000000000000000000000000000000\",\"byte\":\"0x01\",\"unique\":[\"0xABCDEF0000000000000000000000000000000000\",\"0xabcdef0000000000000000000000000000000000\"],\"choice\":\"0x01\",\"nullable\":null,\"amount\":1.234567890123456789e2,\"code\":3e0,\"bounded\":0.300000000000000015,\"flag\":true,\"vendor\":{ \"n\":1e0,\"s\":\"\\u0061\" }}"

func checkedFields(t *testing.T) map[string]json.RawMessage {
 t.Helper();var fields map[string]json.RawMessage
 if err:=json.Unmarshal([]byte(checkedBaseline),&fields);err!=nil{t.Fatal(err)}
 return fields
}
func checkedEncode(t *testing.T,value any) []byte {
 t.Helper();raw,err:=codec.MarshalNoEscape(value);if err!=nil{t.Fatal(err)};return raw
}
func checkedOracle(t *testing.T,raw []byte) []byte {
 t.Helper();input,err:=jsonsafe.Parse(raw);if err!=nil{t.Fatal(err)}
 projected,err:=response.ProjectBlockTransaction(input);if err!=nil{t.Fatal("old projection",err)}
 want,err:=ethapi.NewBlockTransaction(projected);if err!=nil{t.Fatal("old typed",err)}
 got,err:=typedresponse.ReadBlockTransaction(input);if err!=nil{t.Fatal("checked typed",err)}
 if !reflect.DeepEqual(got,want){t.Fatalf("checked value differs: got=%#v want=%#v",got,want)}
 encoded:=checkedEncode(t,got)
 if !bytes.Equal(encoded,checkedEncode(t,want)){t.Fatal("checked representation differs")}
 if bytes.Contains(encoded,[]byte("vendor")){t.Fatal("undeclared member retained")}
 before:=bytes.Clone(encoded)
 for i:=range raw{raw[i]=' '}
 if !bytes.Equal(checkedEncode(t,got),before){t.Fatal("checked model borrowed source bytes")}
 // Public model fields remain independently mutable, including nested arrays.
 rv:=reflect.ValueOf(&got).Elem()
 var mutate func(reflect.Value)
 mutate=func(v reflect.Value){
  switch v.Kind(){
  case reflect.Pointer:if !v.IsNil(){mutate(v.Elem())}
  case reflect.Struct:for i:=0;i<v.NumField();i++{mutate(v.Field(i))}
  case reflect.Slice:for i:=0;i<v.Len();i++{mutate(v.Index(i))}
  case reflect.String:if v.CanSet(){v.SetString("changed")}
  }
 }
 mutate(rv)
 if !bytes.Equal(checkedEncode(t,want),before){t.Fatal("separate typed results share mutable state")}
 return encoded
}
func TestCheckedBridgeOwnsRecursiveValues(t *testing.T) {
 got:=checkedOracle(t,[]byte(checkedBaseline))
 for _,part:=range []string{"\"byte\":\"0x1\"","\"choice\":\"0x01\"","\"address\":\"0xabcdef0000000000000000000000000000000000\"","\"data\":\"0x0001\""}{
  if !bytes.Contains(got,[]byte(part)){t.Fatalf("missing representation %s: %s",part,got)}
 }
 for _,optional:=range []string{"null","\"0x01\""}{fields:=checkedFields(t);fields["optional"]=json.RawMessage(optional);checkedOracle(t,checkedEncode(t,fields))}
 for _,raw:=range []string{
  "{\"rows\":[],\"type\":\"second\"}",
  "{\"rows\":[true,false],\"type\":\"second\"}",
  "{\"rows\":[{\"data\":\"\\u0030x00\",\"vendor\":{\"opaque\":true}}],\"type\":\"second\"}",
 }{checkedOracle(t,[]byte(raw))}
 fields:=checkedFields(t);fields["data"]=checkedEncode(t,"0x"+strings.Repeat("ab",32<<10));checkedOracle(t,checkedEncode(t,fields))
}
func TestCheckedBridgeStillValidatesShapesAndSelection(t *testing.T) {
 for _,tc:=range []struct{field,value string;remove bool}{
  {"data","",true},{"data","null",false},{"data","\"0xa\"",false},{"data","\"0xAA\"",false},
  {"address","\"0Xabcdef0000000000000000000000000000000000\"",false},
  {"byte","\"0x001\"",false},{"choice","\"0x4\"",false},{"nullable","false",false},
  {"bounded","0.3",false},{"code","3.00000000000000001",false},{"flag","false",false},
  {"unique","[]",false},{"unique","[\"0xabcdef0000000000000000000000000000000000\",\"0xabcdef0000000000000000000000000000000000\"]",false},
  {"deny","null",false},
 }{
  fields:=checkedFields(t);if tc.remove{delete(fields,tc.field)}else{fields[tc.field]=json.RawMessage(tc.value)}
  input,err:=jsonsafe.Parse(checkedEncode(t,fields));if err!=nil{t.Fatal(err)}
  _,want:=response.ProjectBlockTransaction(input);_,got:=typedresponse.ReadBlockTransaction(input)
  if want==nil||got==nil||got.Error()!=want.Error(){t.Fatalf("%s=%s: checked=%v projection=%v",tc.field,tc.value,got,want)}
 }
 for _,raw:=range []string{
  "null","{}","{\"type\":\"other\"}",
  "{\"type\":\"second\",\"rows\":[true,true,true]}",
  "{\"type\":\"second\",\"rows\":[{\"data\":\"0x00\"},{\"data\":\"0xa\"}]}",
  "{\"type\":\"second\",\"rows\":[{\"data\":\"0x00\",\"vendor\":true,\"deny\":null}]}",
 }{
  input,err:=jsonsafe.Parse([]byte(raw));if err!=nil{t.Fatal(err)}
  _,want:=response.ProjectBlockTransaction(input);_,got:=typedresponse.ReadBlockTransaction(input)
  if want==nil||got==nil||got.Error()!=want.Error(){t.Fatalf("%s: checked=%v projection=%v",raw,got,want)}
 }
}
`
