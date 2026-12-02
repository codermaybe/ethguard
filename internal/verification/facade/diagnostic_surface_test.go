package ethguard_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/observe"
)

func TestClientDiagnosticsExposeValuesWithoutPoolCapabilities(t *testing.T) {
	client := reflect.TypeFor[*ethguard.Client]()
	if _, ok := client.MethodByName("Pool"); ok {
		t.Fatal("Client still exposes the pool")
	}
	if reflect.TypeFor[observe.HealthSnapshot]().PkgPath() != "github.com/codermaybe/ethguard/observe" {
		t.Fatal("health snapshot is an alias to its former owner")
	}
	seen := map[reflect.Type]bool{}
	var inspect func(reflect.Type)
	inspect = func(typ reflect.Type) {
		if seen[typ] {
			return
		}
		seen[typ] = true
		if strings.HasPrefix(typ.PkgPath(), "github.com/codermaybe/ethguard/internal/sources/pool") {
			t.Errorf("public signature exposes %v", typ)
		}
		switch typ.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array:
			inspect(typ.Elem())
		case reflect.Map:
			inspect(typ.Key())
			inspect(typ.Elem())
		case reflect.Struct:
			for i := 0; i < typ.NumField(); i++ {
				field := typ.Field(i)
				if field.IsExported() {
					inspect(field.Type)
				}
			}
		case reflect.Func:
			for i := 0; i < typ.NumIn(); i++ {
				inspect(typ.In(i))
			}
			for i := 0; i < typ.NumOut(); i++ {
				inspect(typ.Out(i))
			}
		}
	}
	for i := 0; i < client.NumMethod(); i++ {
		inspect(client.Method(i).Type)
	}
	inspect(reflect.TypeFor[ethguard.SourceSnapshot]())
}
