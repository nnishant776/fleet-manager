// Package yamlx reads the parts of a YAML document the tool needs, as they
// are written: a value as its text, and a mapping's keys in the order the
// document gives them, as yq prints them.
package yamlx

import (
	"errors"
	"fmt"

	"go.yaml.in/yaml/v3"
)

// Root is a document's top mapping, or nil for an empty or null document.
func Root(doc string) (*yaml.Node, error) {
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(doc), &n); err != nil {
		return nil, err
	}
	if len(n.Content) == 0 {
		return nil, nil
	}
	top := Deref(n.Content[0])
	if IsNull(top) {
		return nil, nil
	}
	if top.Kind != yaml.MappingNode {
		return nil, errors.New("not a mapping of keys to values")
	}
	return top, nil
}

// Deref follows an alias to what it names.
func Deref(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

// IsNull says whether a value is missing or null.
func IsNull(n *yaml.Node) bool {
	return n == nil || n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null"
}

// Get is the value of key in the mapping m; nil when m does not have the key
// or is not a mapping.
func Get(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return Deref(m.Content[i+1])
		}
	}
	return nil
}

// Text is a single value as it is written; present is false when it is
// missing or null. what names the value for the error when it is not a
// single one.
func Text(n *yaml.Node, what string) (value string, present bool, err error) {
	switch {
	case IsNull(n):
		return "", false, nil
	case n.Kind != yaml.ScalarNode:
		return "", false, fmt.Errorf("%s is not a single value", what)
	}
	return n.Value, true, nil
}
