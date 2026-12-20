package openobserve

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// fleetSecretComment marks a value an export withheld inside collector YAML.
const fleetSecretComment = "# credential not exported; apply keeps the server's value, or put the real one here"

// fleetSecretKeyWords are the key name parts that mark a collector setting as a credential, compared without case.
var fleetSecretKeyWords = []string{"password", "passwd", "secret", "token", "apikey", "api_key", "authorization", "bearer",
	"credential", "private_key", "client_secret", "connection_string", "instrumentation_key"}

// fleetSecretUnderParent are keys too common to redact anywhere that hold a credential under one parent: Datadog api.key and inline TLS keys.
var fleetSecretUnderParent = map[string][]string{"api": {"key"}, "tls": {"key", "key_pem"}}

// FleetConfigSecretPath reports whether the last key of path names a credential, by its own name or by its parent's.
func FleetConfigSecretPath(path []string) bool {
	if len(path) == 0 {
		return false
	}
	parent := ""
	if len(path) > 1 {
		parent = strings.ToLower(path[len(path)-2])
	}
	key := strings.ToLower(path[len(path)-1])
	for _, k := range fleetSecretUnderParent[parent] {
		if key == k {
			return true
		}
	}
	return fleetSecretKey(key, parent == "headers")
}

// FleetConfigYAMLRedact replaces every credential value of collector YAML with SecretPlaceholder and a comment; env and file references stay.
func FleetConfigYAMLRedact(text string) (string, int, error) {
	root, err := parseFleetYAML(text)
	if err != nil {
		return "", 0, err
	}
	n := 0
	walkFleetYAML(root, nil, func(path []string, val *yaml.Node) {
		if val.Kind != yaml.ScalarNode || !FleetConfigSecretPath(path) || !fleetSecretValue(val.Value) {
			return
		}
		val.Value, val.Tag, val.Style, val.LineComment = SecretPlaceholder, "!!str", 0, fleetSecretComment
		n++
	})
	if n == 0 {
		return text, 0, nil
	}
	out, err := encodeFleetYAML(root)
	return out, n, err
}

// FleetConfigYAMLHasPlaceholder reports whether collector YAML still holds a withheld credential.
func FleetConfigYAMLHasPlaceholder(text string) bool {
	return IsSecretPlaceholder(text)
}

// FleetConfigYAMLRestore puts the server's values back where file holds SecretPlaceholder; a file without one is returned as it is.
func FleetConfigYAMLRestore(file, server string) (string, error) {
	if !FleetConfigYAMLHasPlaceholder(file) {
		return file, nil
	}
	root, err := parseFleetYAML(file)
	if err != nil {
		return "", err
	}
	current, err := parseFleetYAML(server)
	if err != nil {
		return "", fmt.Errorf("the server's collector YAML does not parse, so %s cannot be filled in: %w", SecretPlaceholder, err)
	}
	var missing []string
	walkFleetYAML(root, nil, func(path []string, val *yaml.Node) {
		if val.Kind != yaml.ScalarNode || !IsSecretPlaceholder(val.Value) {
			return
		}
		have := fleetYAMLAt(current, path)
		if val.Value != SecretPlaceholder || have == nil || have.Kind != yaml.ScalarNode {
			missing = append(missing, strings.Join(path, "."))
			return
		}
		val.Value, val.Tag, val.Style = have.Value, have.Tag, have.Style
		if val.LineComment == fleetSecretComment {
			val.LineComment = ""
		}
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("the server has no value for %s at %s; put the real credential in the file", SecretPlaceholder, strings.Join(missing, ", "))
	}
	return encodeFleetYAML(root)
}

func fleetSecretKey(key string, underHeaders bool) bool {
	k := strings.ToLower(key)
	for _, w := range fleetSecretKeyWords {
		if strings.Contains(k, w) {
			return true
		}
	}
	return underHeaders && (strings.HasSuffix(k, "-key") || strings.HasSuffix(k, "-token"))
}

// fleetSecretValue is false for empty values and for ${env:...} and ${file:...} references, which name a credential without holding it.
func fleetSecretValue(v string) bool {
	return strings.TrimSpace(v) != "" && !strings.Contains(v, "${env:") && !strings.Contains(v, "${file:") && !IsSecretPlaceholder(v)
}

func parseFleetYAML(text string) (*yaml.Node, error) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(text), &root); err != nil {
		return nil, fmt.Errorf("the collector YAML does not parse: %w", err)
	}
	if len(root.Content) == 0 {
		return nil, errors.New("the collector YAML is empty")
	}
	return &root, nil
}

func encodeFleetYAML(root *yaml.Node) (string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(root); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// walkFleetYAML calls visit with every mapping value and sequence item under n and its path of keys and indexes.
func walkFleetYAML(n *yaml.Node, path []string, visit func(path []string, val *yaml.Node)) {
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			walkFleetYAML(c, path, visit)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			p := append(append([]string(nil), path...), n.Content[i].Value)
			visit(p, n.Content[i+1])
			walkFleetYAML(n.Content[i+1], p, visit)
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			p := append(append([]string(nil), path...), strconv.Itoa(i))
			visit(p, c)
			walkFleetYAML(c, p, visit)
		}
	}
}

// fleetYAMLAt returns the node at path, or nil.
func fleetYAMLAt(n *yaml.Node, path []string) *yaml.Node {
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	for _, p := range path {
		switch n.Kind {
		case yaml.MappingNode:
			var next *yaml.Node
			for i := 0; i+1 < len(n.Content); i += 2 {
				if n.Content[i].Value == p {
					next = n.Content[i+1]
				}
			}
			if next == nil {
				return nil
			}
			n = next
		case yaml.SequenceNode:
			i, err := strconv.Atoi(p)
			if err != nil || i < 0 || i >= len(n.Content) {
				return nil
			}
			n = n.Content[i]
		default:
			return nil
		}
	}
	return n
}
