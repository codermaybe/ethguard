package main

import (
	"os"
	"testing"
)

func TestEmittedCanonicalOutputBounds(t *testing.T) {
	reg := testRegistry()
	reg.manifest.Aliases = nil
	reg.manifest.ValueValidationResults = nil
	reg.manifest.FieldOrder = nil
	root, err := reg.walk(testSchema(t, `{"title":"Block","type":"object","additionalProperties":false,"required":["text"],"properties":{"text":{"type":"string"}}}`), "eth_boundFixture.result")
	if err != nil {
		t.Fatal(err)
	}
	strategy, err := os.ReadFile("../response/canonical_buffer_strategy_test.go")
	if err != nil {
		t.Fatal(err)
	}
	runValueGeneratedTests(t, reg, map[string]*ref{"eth_boundFixture": root}, "package ethapi_test\n", false, map[string]string{
		"internal/rpcschema/response/buffer_strategy_test.go": string(strategy),
		"internal/rpcschema/response/output_bounds_test.go":   emittedCanonicalBoundsTest,
	})
}

const emittedCanonicalBoundsTest = `package response

import (
 "bytes"
 "encoding/json"
 "errors"
 "testing"

 "github.com/codermaybe/ethguard/internal/jsonsafe"
 "github.com/codermaybe/ethguard/internal/rpcschema/codec"
)

func TestGrowingOutputMatchesEncoder(t *testing.T) {
 for _,text:=range [][]byte{{0xff},[]byte("\u2028\u2029"),[]byte("<>&")}{
  raw:=append([]byte("{\"text\":\""),text...);raw=append(raw,[]byte("\"}")...)
  input,err:=jsonsafe.Parse(raw);if err!=nil{t.Fatal(err)}
  var model map[string]string
  if err:=json.Unmarshal(raw,&model);err!=nil{t.Fatal(err)}
  want,err:=codec.MarshalNoEscape(model);if err!=nil{t.Fatal(err)}
  for _,writer:=range []func(jsonsafe.Value)(json.RawMessage,error){CanonicalBlock,estimatedCanonicalBlock}{
   got,err:=writer(input);if err!=nil{t.Fatal(err)}
   if !bytes.Equal(got,want){t.Fatalf("growing output differs: got=%q want=%q",got,want)}
  }
 }
}

func TestFinalOutputByteLimitIsIndependentOfSafeInput(t *testing.T) {
 for _,growth:=range []struct{name string;source []byte;encodedWidth int}{
  {"invalid UTF-8 replacement",[]byte{0xff},3},
  {"Javascript separator escape",[]byte("\u2028"),6},
 }{
  t.Run(growth.name,func(t *testing.T){
   for _,excess:=range []int{0,1}{
    prefix,suffix:=[]byte("{\"text\":\""),[]byte("\"}")
    outputBytes:=int(jsonsafe.MaxBodyBytes)+excess
    budget:=outputBytes-len(prefix)-len(suffix)
    raw:=append(prefix,bytes.Repeat(growth.source,budget/growth.encodedWidth)...)
    raw=append(raw,bytes.Repeat([]byte{'a'},budget%growth.encodedWidth)...)
    raw=append(raw,suffix...)
    if int64(len(raw))>=jsonsafe.MaxBodyBytes{t.Fatal("fixture did not separate source and output limits")}
    input,err:=jsonsafe.Parse(raw);if err!=nil{t.Fatal("independent source gate",err)}
    for _,strategy:=range []struct{name string;write func(jsonsafe.Value)(json.RawMessage,error)}{
     {"exact",CanonicalBlock},{"bounded-estimate-tighten",estimatedCanonicalBlock},
    }{
     got,err:=strategy.write(input)
     if excess!=0{
      if !errors.Is(err,jsonsafe.ErrTooLarge)||got!=nil{t.Fatalf("%s: oversized output escaped limit: bytes=%d err=%v",strategy.name,len(got),err)}
      continue
     }
     if err!=nil{t.Fatalf("%s: exact boundary rejected: %v",strategy.name,err)}
     if len(got)!=outputBytes{t.Fatalf("%s: output bytes=%d want=%d",strategy.name,len(got),outputBytes)}
     if err:=jsonsafe.Validate(got);err!=nil{t.Fatalf("%s: final document is not safe: %v",strategy.name,err)}
    }
   }
  })
 }
}
`
