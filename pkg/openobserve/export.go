package openobserve

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/runtime"
)

// SecretPlaceholder stands in for a credential in an exported spec; it is never sent to the server as a value.
const SecretPlaceholder = "REDACTED_BY_O2_EXPORT"

// ErrNotExportable marks a server object that no operator CRD can express, such as a composite alert.
var ErrNotExportable = errors.New("cannot be expressed as an operator CRD")

// ExportNote is a remark on one field of an exported spec, rendered as a comment next to that field.
type ExportNote struct {
	// Path is the field's location under spec, for example ["headers", "Authorization"].
	Path []string
	// Comment explains the field to whoever applies the file.
	Comment string
	// Secret is set when the field holds a credential that an export replaces with SecretPlaceholder.
	Secret bool
}

// IsSecretPlaceholder reports whether s is, or contains, the placeholder of an unexported credential.
func IsSecretPlaceholder(s string) bool {
	return strings.Contains(s, SecretPlaceholder)
}

// PlaceholderPaths lists the fields of spec, as paths such as spec.headers.Authorization, whose strings still hold SecretPlaceholder.
func PlaceholderPaths(spec interface{}) []string {
	raw, err := json.Marshal(spec)
	if err != nil {
		return nil
	}
	var v interface{}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	var out []string
	walkPlaceholders(v, "spec", &out)
	return out
}

// jsonObject returns m[key] as an object, or nil.
func jsonObject(m map[string]interface{}, key string) map[string]interface{} {
	v, _ := m[key].(map[string]interface{})
	return v
}

// jsonString returns m[key] as a string; numbers and booleans are formatted, anything else gives "".
func jsonString(m map[string]interface{}, key string) string {
	switch v := m[key].(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

// jsonBool returns m[key] as a bool, false when absent.
func jsonBool(m map[string]interface{}, key string) bool {
	v, _ := m[key].(bool)
	return v
}

// jsonInt returns m[key] as an int64 and whether it was a number.
func jsonInt(m map[string]interface{}, key string) (int64, bool) {
	f, ok := jsonFloat(m, key)
	return int64(f), ok
}

// jsonFloat returns m[key] as a float64 and whether it was a number or a numeric string.
func jsonFloat(m map[string]interface{}, key string) (float64, bool) {
	switch v := m[key].(type) {
	case float64:
		return v, true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(v, 64)
		return f, err == nil
	}
	return 0, false
}

// jsonStrings returns m[key] as a string list, skipping non-string items; nil when absent or empty.
func jsonStrings(m map[string]interface{}, key string) []string {
	items, _ := m[key].([]interface{})
	var out []string
	for _, item := range items {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// rawExtension encodes v as a RawExtension, or nil for null and for an empty object.
func rawExtension(v interface{}) (*runtime.RawExtension, error) {
	if v == nil {
		return nil, nil
	}
	if m, ok := v.(map[string]interface{}); ok && len(m) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("failed to encode %T: %w", v, err)
	}
	return &runtime.RawExtension{Raw: raw}, nil
}

// sortedKeys returns the keys of m in order, so exported lists are stable.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func walkPlaceholders(v interface{}, at string, out *[]string) {
	switch x := v.(type) {
	case string:
		if IsSecretPlaceholder(x) {
			*out = append(*out, at)
		}
	case map[string]interface{}:
		for _, k := range sortedKeys(x) {
			walkPlaceholders(x[k], at+"."+k, out)
		}
	case []interface{}:
		for i, item := range x {
			walkPlaceholders(item, fmt.Sprintf("%s[%d]", at, i), out)
		}
	}
}

// isDefaultFolder reports whether a folder name or ID is the organization's default folder.
func isDefaultFolder(folder string) bool {
	return folder == "" || folder == "default"
}
