package fieldinventory

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/codermaybe/ethguard/internal/rpcschema"
)

// DeclaredPaths is an offline catalog of all schema-declared paths, including
// mutually exclusive branches. It is only for coverage reports; it cannot
// classify a response member, determine requiredness or define a Core shape.
func DeclaredPaths(method string) ([]string, error) {
	bundle, err := rpcschema.Read()
	if err != nil {
		return nil, err
	}
	raw, ok := bundle.Results[method]
	if !ok {
		return nil, fmt.Errorf("no result schema for %q", method)
	}
	var root any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	paths := make(map[string]bool)
	var visit func(any, string)
	visit = func(node any, path string) {
		schema, ok := node.(map[string]any)
		if !ok || schema["type"] == "null" {
			return
		}
		composed := false
		for _, key := range []string{"oneOf", "anyOf", "allOf"} {
			if _, ok := schema[key]; ok {
				composed = true
			}
		}
		if path != "" && (schema["properties"] != nil || schema["items"] != nil) {
			paths[path] = true
		}
		if properties, ok := schema["properties"].(map[string]any); ok {
			for name, child := range properties {
				visit(child, pointer(path, name))
			}
		} else if items, ok := schema["items"]; ok {
			visit(items, path+"/*")
		} else if !composed {
			paths[path] = true
		}
		for _, key := range []string{"oneOf", "anyOf", "allOf"} {
			if branches, ok := schema[key].([]any); ok {
				for _, branch := range branches {
					visit(branch, path)
				}
			}
		}
	}
	visit(root, "")
	out := make([]string, 0, len(paths))
	for path := range paths {
		out = append(out, path)
	}
	sort.Strings(out)
	return out, nil
}
