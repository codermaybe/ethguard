package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Execute newly emitted parsers so a routing optimization must preserve the
// public boundary, not merely produce a particular generated code spelling.
func TestEmittedTypedResponseRoutesValidateOnce(t *testing.T) {
	reg := testRegistry()
	reg.manifest.Aliases = nil
	reg.manifest.ValueValidationResults = nil
	root, err := reg.walk(testSchema(t, `{
		"type":"object","title":"Routing fixture","properties":{
			"rows":{"title":"Routed rows","anyOf":[
				{"type":"array","maxItems":2,"items":{"type":"string","pattern":"^0x[0-9a-f]{64}$"}},
				{"type":"array","maxItems":2,"items":{"title":"Routed payload","oneOf":[
					{"type":"object","title":"Left payload","additionalProperties":false,"required":["type","data"],"not":{"required":["left","right"]},"properties":{"type":{"type":"string","const":"left"},"data":{"type":"string","pattern":"^0x([0-9a-f]{2})*$"},"left":{"type":"string"},"right":{"type":"string"}}},
					{"type":"object","title":"Right payload","additionalProperties":false,"required":["type","data"],"properties":{"type":{"type":"string","const":"right"},"data":{"type":"string","pattern":"^0x([0-9a-f]{2})*$"}}}
				]}}
			]},
			"emptyOne":{"title":"Empty one","oneOf":[{"type":"array","items":{"type":"boolean"}},{"type":"array","items":{"type":"string"}}]},
			"emptyAny":{"title":"Empty any","anyOf":[{"type":"array","minItems":1,"items":{"type":"string"}},{"type":"array","items":{"type":"string"}}]},
			"overlapping":{"title":"Overlapping rows","oneOf":[{"type":"array","items":{"anyOf":[{"type":"string","const":"first"},{"type":"boolean"}]}},{"type":"array","items":{"type":"string","const":"second"}}]},
			"unique":{"title":"Unique rows","anyOf":[{"type":"array","uniqueItems":true,"items":{"type":"string"}},{"type":"array","items":{"type":"boolean"}}]}
		}
	}`), "eth_routeFixture.result")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	copyModelDependencies(t, dir)
	roots := map[string]*ref{"eth_routeFixture": root}
	if err := emit(reg, "routing-test", roots, filepath.Join(dir, "types.gen.go")); err != nil {
		t.Fatal(err)
	}
	emitResponseFixture(t, reg, roots, "routing-test", dir)
	specDir := filepath.Join(dir, "internal", "rpcschema", "spec")
	if err := os.MkdirAll(specDir, 0700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"go.mod":                          "module github.com/codermaybe/ethguard\n\ngo 1.26.10\n",
		"internal/rpcschema/spec/spec.go": "package spec\nfunc Version() string { return \"routing-test\" }\n",
		"routing_test.go":                 emittedTypedRouteTest,
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("freshly generated routed parser behavior: %v\n%s", err, output)
	}
}

const emittedTypedRouteTest = `package ethapi

import (
	"bytes"
	"encoding/json"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
)

func TestRoutedRowsKeepStrictBoundary(t *testing.T) {
	for _, tc := range []struct{name, raw string; valid bool}{
		{"type first", "[{\"type\":\"left\",\"data\":\"0xab\"}]", true},
		{"type last", "[{\"data\":\"0xab\",\"type\":\"left\"}]", true},
		{"escaped discriminator", "[{\"data\":\"0xab\",\"t\\u0079pe\":\"l\\u0065ft\"}]", true},
		{"different valid types", "[{\"type\":\"left\",\"data\":\"0xab\"},{\"type\":\"right\",\"data\":\"0xcd\"}]", true},
		{"hash", "[\"0x"+strings.Repeat("a",64)+"\"]", true},
		{"empty", "[]", true},
		{"missing data", "[{\"type\":\"left\"}]", false},
		{"null data", "[{\"type\":\"left\",\"data\":null}]", false},
		{"odd data", "[{\"type\":\"left\",\"data\":\"0xa\"}]", false},
		{"uppercase data", "[{\"type\":\"left\",\"data\":\"0xAB\"}]", false},
		{"missing type", "[{\"data\":\"0xab\"}]", false},
		{"unknown type", "[{\"type\":\"other\",\"data\":\"0xab\"}]", false},
		{"null type", "[{\"type\":null,\"data\":\"0xab\"}]", false},
		{"wrong case key", "[{\"TYPE\":\"left\",\"data\":\"0xab\"}]", false},
		{"closed object", "[{\"type\":\"left\",\"data\":\"0xab\",\"vendor\":true}]", false},
		{"not required", "[{\"type\":\"left\",\"data\":\"0xab\",\"left\":\"x\",\"right\":\"y\"}]", false},
		{"later invalid payload", "[{\"type\":\"left\",\"data\":\"0xab\"},{\"type\":\"right\",\"data\":\"0xa\"}]", false},
		{"later mixed kind", "[{\"type\":\"left\",\"data\":\"0xab\"},false]", false},
		{"later null", "[{\"type\":\"left\",\"data\":\"0xab\"},null]", false},
		{"max items", "[{\"type\":\"left\",\"data\":\"0xab\"},{\"type\":\"left\",\"data\":\"0xab\"},{\"type\":\"left\",\"data\":\"0xab\"}]", false},
		{"duplicate key", "[{\"type\":\"left\",\"data\":\"0xab\",\"data\":\"0xcd\"}]", false},
		{"invalid suffix", "[{\"type\":\"left\",\"data\":\"0xab\"}] false", false},
	} {
		t.Run(tc.name,func(t *testing.T){
			out,err:=NewRoutedRows([]byte(tc.raw))
			if (err==nil)!=tc.valid {t.Fatalf("valid=%v, error=%v",tc.valid,err)}
			if err!=nil {
				if input,parseErr:=jsonsafe.Parse([]byte(tc.raw));parseErr==nil {
					_,want:=response.SelectRoutedRows(input,false)
					if want==nil||err.Error()!=want.Error(){t.Fatalf("union diagnostic=%v, selector=%v",err,want)}
				}
				return
			}
			encoded,err:=json.Marshal(out);if err!=nil{t.Fatal(err)}
			var before,after any
			if err:=json.Unmarshal([]byte(tc.raw),&before);err!=nil{t.Fatal(err)}
			if err:=json.Unmarshal(encoded,&after);err!=nil{t.Fatal(err)}
			if !reflect.DeepEqual(before,after){t.Fatalf("payload changed: %s -> %s",tc.raw,encoded)}
		})
	}
}

func TestRoutingKeepsOverlapsAndArrayConstraints(t *testing.T) {
	if _,err:=NewEmptyOne([]byte("[]"));err==nil{t.Fatal("oneOf accepted two empty-array matches")}
	one,err:=NewEmptyOne([]byte("[true]"));if err!=nil{t.Fatal(err)}
	if reflect.ValueOf(one).Field(0).IsNil(){t.Fatal("unique bool branch was not selected")}
	for _,tc:=range []struct{raw string;field int}{{"[]",1},{"[\"x\"]",0}} {
		value,err:=NewEmptyAny([]byte(tc.raw));if err!=nil{t.Fatal(err)}
		for i:=0;i<reflect.ValueOf(value).NumField();i++ {
			if reflect.ValueOf(value).Field(i).IsNil()==(i==tc.field){t.Fatalf("%s selected wrong anyOf branch %d",tc.raw,i)}
		}
	}
	// A string belongs to both element-kind domains. The first branch can
	// fail its const while the later one succeeds, so kind cannot choose it.
	overlap,err:=NewOverlappingRows([]byte("[\"second\"]"));if err!=nil{t.Fatal(err)}
	if reflect.ValueOf(overlap).Field(1).IsNil(){t.Fatal("overlapping element kind skipped the later valid branch")}
	first,err:=NewOverlappingRows([]byte("[\"first\"]"));if err!=nil{t.Fatal(err)}
	if reflect.ValueOf(first).Field(0).IsNil(){t.Fatal("overlapping element kind skipped the first valid branch")}
	if _,err:=NewOverlappingRows([]byte("[]"));err==nil{t.Fatal("overlapping oneOf accepted two empty-array matches")}
	if _,err:=NewOverlappingRows([]byte("[true,\"second\"]"));err==nil{t.Fatal("first-element routing ignored a later invalid element")}
	if _,err:=NewUniqueRows([]byte("[\"x\",\"x\"]"));err==nil{t.Fatal("routed branch skipped uniqueItems")}
}

func TestNestedTypedDataHasOneOwnedMaterialization(t *testing.T) {
	data:="0x"+strings.Repeat("ab",1<<19)
	raw:=[]byte("[{\"data\":\""+data+"\",\"type\":\"left\"}]")
	if _,err:=NewRoutedRows(raw);err!=nil{t.Fatal(err)}
	runtime.GC()
	var before,after runtime.MemStats
	runtime.ReadMemStats(&before)
	value,err:=NewRoutedRows(raw)
	runtime.ReadMemStats(&after)
	if err!=nil{t.Fatal(err)}
	// One owned DATA string plus generous allocator/runtime headroom. Two
	// extra full input materializations in nested selectors exceed this cap.
	if allocated:=after.TotalAlloc-before.TotalAlloc;allocated>uint64(len(data)+len(data)/2+(128<<10)){
		t.Fatalf("nested DATA projection allocated %d bytes for %d data bytes",allocated,len(data))
	}
	for i:=range raw{raw[i]=' '}
	encoded,err:=json.Marshal(value);if err!=nil{t.Fatal(err)}
	want:=[]byte("[{\"data\":\""+data+"\",\"type\":\"left\"}]")
	var expected,actual any
	if err:=json.Unmarshal(want,&expected);err!=nil{t.Fatal(err)}
	if err:=json.Unmarshal(encoded,&actual);err!=nil{t.Fatal(err)}
	if !reflect.DeepEqual(actual,expected)||!bytes.Contains(encoded,[]byte(data)){t.Fatal("typed DATA changed or retained caller storage")}
	runtime.KeepAlive(value)
}
`
