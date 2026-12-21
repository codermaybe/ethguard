package builder

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema"
)

type Artifacts struct{ Methods, Requests, Inventory []byte }

// BuildSelected is the only production extraction policy entry. Both the raw
// bundle selector and compiler consume this same explicitly loaded manifest.
func BuildSelected(openRPC []byte, version string, manifest rpcschema.Manifest) (Artifacts, error) {
	if err := manifest.Validate(); err != nil {
		return Artifacts{}, err
	}
	if err := jsonsafe.Validate(openRPC); err != nil {
		return Artifacts{}, err
	}
	if version == "" {
		return Artifacts{}, errVersionRequired
	}
	var document openRPCDocument
	if err := json.Unmarshal(openRPC, &document); err != nil {
		return Artifacts{}, fmt.Errorf("openrpc: %w", err)
	}
	// Preserve result, request, then full inventory error precedence.
	available := make(resultSchemas, len(document.Methods))
	for _, method := range document.Methods {
		if err := available.add(method.Name, method.Result.Schema); err != nil {
			return Artifacts{}, err
		}
	}
	methods, err := available.build(version, manifest.ResultMethods)
	if err != nil {
		return Artifacts{}, err
	}
	selected := requestDescriptors{}
	for _, method := range document.Methods {
		if err := selected.add(method.Name, method.Params, manifest.RequestInventoryPrefixes); err != nil {
			return Artifacts{}, err
		}
	}
	requests, err := selected.build(version)
	if err != nil {
		return Artifacts{}, err
	}
	inventory, err := document.inventory(version)
	if err != nil {
		return Artifacts{}, err
	}
	return Artifacts{methods, requests, inventory}, nil
}

type openRPCDocument struct {
	Methods []struct {
		Name   string
		Result struct{ Schema json.RawMessage }
		Params json.RawMessage
	}
}

func BuildInventory(openRPC []byte, version string) ([]byte, error) {
	var document openRPCDocument
	if err := json.Unmarshal(openRPC, &document); err != nil {
		return nil, err
	}
	return document.inventory(version)
}

func (document openRPCDocument) inventory(version string) ([]byte, error) {
	inventory := rpcschema.SourceInventory{Version: version, Methods: make([]rpcschema.InventoryMethod, 0, len(document.Methods))}
	seen := make(map[string]bool, len(document.Methods))
	for index, method := range document.Methods {
		if method.Name == "" || seen[method.Name] {
			return nil, fmt.Errorf("duplicate or unnamed upstream method %q", method.Name)
		}
		seen[method.Name] = true
		sum, err := rpcschema.CompactSHA256(method.Result.Schema)
		if err != nil {
			return nil, fmt.Errorf("%s result: %w", method.Name, err)
		}
		var params []struct{ Schema json.RawMessage }
		if err := json.Unmarshal(method.Params, &params); err != nil {
			return nil, err
		}
		descriptorSum, err := rpcschema.CompactSHA256(method.Params)
		if err != nil {
			return nil, err
		}
		item := rpcschema.InventoryMethod{
			Name:                       method.Name,
			OpenRPCPointer:             "/methods/" + strconv.Itoa(index),
			ParameterDescriptorsSHA256: descriptorSum,
			ResultSchemaSHA256:         sum,
			ParameterCount:             len(params),
			ParameterSchemaSHA256:      make([]string, 0, len(params)),
		}
		for _, param := range params {
			sum, err := rpcschema.CompactSHA256(param.Schema)
			if err != nil {
				return nil, fmt.Errorf("%s param: %w", method.Name, err)
			}
			item.ParameterSchemaSHA256 = append(item.ParameterSchemaSHA256, sum)
		}
		inventory.Methods = append(inventory.Methods, item)
	}
	if version == "" || len(inventory.Methods) == 0 {
		return nil, fmt.Errorf("missing source inventory identity or methods")
	}
	sort.Slice(inventory.Methods, func(i, j int) bool { return inventory.Methods[i].Name < inventory.Methods[j].Name })
	return encode(inventory)
}
