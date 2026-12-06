// Package fieldinventory owns offline, per-source field inspection. It has no
// voting threshold and does not qualify sources for production delivery.
package fieldinventory

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
)

// Inventory separates official leaf spellings and complete unknown values.
// Both maps own their bytes. Classification uses the successful concrete shape.
type Inventory struct {
	Official map[string]json.RawMessage
	Unknown  map[string]json.RawMessage
}

func pointer(path, part string) string {
	return path + "/" + strings.ReplaceAll(strings.ReplaceAll(part, "~", "~0"), "/", "~1")
}

// Inspect validates the shape before classifying. An invalid shape is reported
// as such; a union of other branches is never used as an approximate boundary.
func Inspect(method string, raw json.RawMessage) (Inventory, error) {
	value, err := jsonsafe.Parse(raw)
	if err != nil {
		return Inventory{}, err
	}
	official, err := response.ProjectResult(method, value)
	if err != nil {
		return Inventory{}, err
	}
	result := Inventory{Official: make(map[string]json.RawMessage), Unknown: make(map[string]json.RawMessage)}
	projected, err := jsonsafe.Parse(official)
	if err != nil {
		return Inventory{}, err
	}
	if err := leaves(projected, "", result.Official); err != nil {
		return Inventory{}, err
	}
	err = response.WalkUnknown(method, value, func(parts []string, child jsonsafe.Value) error {
		path := ""
		for _, part := range parts {
			path = pointer(path, part)
		}
		result.Unknown[path] = append(json.RawMessage(nil), child.Raw()...)
		return nil
	})
	if err != nil {
		return Inventory{}, err
	}
	return result, nil
}

func leaves(value jsonsafe.Value, path string, out map[string]json.RawMessage) error {
	children := 0
	var err error
	switch value.Kind() {
	case '{':
		err = value.Members(func(name string, child jsonsafe.Value) error {
			children++
			return leaves(child, pointer(path, name), out)
		})
	case '[':
		err = value.Elements(func(index int, child jsonsafe.Value) error {
			children++
			return leaves(child, pointer(path, strconv.Itoa(index)), out)
		})
	}
	if err != nil {
		return err
	}
	if children == 0 {
		out[path] = append(json.RawMessage(nil), value.Raw()...)
	}
	return nil
}
