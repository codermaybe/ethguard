package config

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

func memoryYAMLError() error {
	return fmt.Errorf("config: max_memory_bytes must be a nonnegative uint64 integer")
}

// Validate the effective node before typed decoding: yaml.v3 otherwise accepts
// floats by truncating them. Alias and merge precedence follows mapping decode.
func validateMemoryYAML(data []byte) error {
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return fmt.Errorf("config: parse yaml: %w", err)
	}
	node, found, ok := memoryYAMLNode(&document, 0)
	if !ok {
		return memoryYAMLError()
	}
	if !found {
		return nil
	}
	for depth := 0; node != nil && node.Kind == yaml.AliasNode; depth++ {
		if depth > 100 {
			return memoryYAMLError()
		}
		node = node.Alias
	}
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag != "!!int" || strings.HasPrefix(node.Value, "-") {
		return memoryYAMLError()
	}
	var value uint64
	if err := node.Decode(&value); err != nil {
		return memoryYAMLError()
	}
	return nil
}

func memoryYAMLNode(node *yaml.Node, depth int) (*yaml.Node, bool, bool) {
	if node == nil || depth > 100 {
		return nil, false, false
	}
	switch node.Kind {
	case yaml.DocumentNode:
		if len(node.Content) == 0 {
			return nil, false, true
		}
		return memoryYAMLNode(node.Content[0], depth+1)
	case yaml.AliasNode:
		return memoryYAMLNode(node.Alias, depth+1)
	case yaml.MappingNode:
		var merge *yaml.Node
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i]
			for hops := 0; key != nil && key.Kind == yaml.AliasNode; hops++ {
				if hops > 100 {
					return nil, false, false
				}
				key = key.Alias
			}
			if key == nil {
				return nil, false, false
			}
			if key.Value == "max_memory_bytes" {
				return node.Content[i+1], true, true
			}
			if key.Tag == "!!merge" {
				merge = node.Content[i+1]
			}
		}
		if merge != nil {
			return memoryYAMLNode(merge, depth+1)
		}
	case yaml.SequenceNode:
		for _, child := range node.Content {
			value, found, ok := memoryYAMLNode(child, depth+1)
			if found || !ok {
				return value, found, ok
			}
		}
	}
	return nil, false, true
}
