// Package plan compares a desired spec with the object OpenObserve holds, the diff `o2 diff` prints and a DryRun reconcile records.
package plan

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// MaxShownValue is how much of a differing value a diff line shows
const MaxShownValue = 120

// CRDIgnored are spec fields that say where an object goes or how it is managed, not what it is, so they are never compared
var CRDIgnored = map[string]bool{"configRef": true, "org": true, "folderId": true, "deduplication": true, "test": true, "adopt": true,
	"managementPolicy": true}

// Diff is one field whose value in the file differs from the server's; Compare stores only redacted values
type Diff struct {
	Path   []string
	Server interface{}
	File   interface{}
	// Secret hides both values, which may be credentials
	Secret bool
}

// Rules say which fields of a kind are compared and how
type Rules struct {
	// Partial is true for paths whose fields the file leaves out are not compared, such as a dashboard's server-filled settings
	Partial func(path []string) bool
	// KeepUnset lists dotted paths an update leaves as stored when the file does not set them
	KeepUnset map[string]bool
	// Ignore lists dotted paths never compared, such as server-maintained IDs
	Ignore map[string]bool
	// Secret is true for paths whose values must not be printed, along with everything below them
	Secret func(path []string) bool
	// Redacted, when set, supplies the values a difference shows, so value-based export redaction applies too
	Redacted *RedactedPair
	// NullSet compares a null the file sets with the whole server value, as the update sends it, instead of as a left-out field
	NullSet bool
	// Exact is true for paths whose strings are compared byte for byte, without the trim of a final newline
	Exact func(path []string) bool
}

// forSet returns the rules for a value the file sets: under NullSet, a null drops the rules that skip left-out fields below it
func (r Rules) forSet(v interface{}) Rules {
	if r.NullSet && v == nil {
		r.Partial, r.KeepUnset = nil, nil
	}
	return r
}

// Compare lists the fields where file differs from server; a field one side leaves out equals a zero value of any type
func Compare(file, server interface{}, rules Rules) []Diff {
	var out []Diff
	compareAt(nil, file, server, rules, &out)
	SortDiffs(out)
	return out
}

// CompareSpecs compares a file's spec with the server's, both as plain JSON, never comparing CRDIgnored fields
func CompareSpecs(file, server interface{}, rules Rules) ([]Diff, error) {
	f, err := ToGeneric(file)
	if err != nil {
		return nil, err
	}
	s, err := ToGeneric(server)
	if err != nil {
		return nil, err
	}
	ignore := map[string]bool{}
	for k := range CRDIgnored {
		ignore[k] = true
	}
	for k := range rules.Ignore {
		ignore[k] = true
	}
	rules.Ignore = ignore
	return Compare(f, s, rules), nil
}

// SortDiffs orders diffs by dotted path, keeping the order of equal paths
func SortDiffs(diffs []Diff) {
	sort.SliceStable(diffs, func(i, j int) bool { return strings.Join(diffs[i].Path, ".") < strings.Join(diffs[j].Path, ".") })
}

// EveryField makes every field the file leaves out uncompared, for raw API files
func EveryField([]string) bool { return true }

func compareAt(path []string, file, server interface{}, rules Rules, out *[]Diff) {
	if s, ok := file.(string); ok && openobserve.IsSecretPlaceholder(s) {
		// A placeholder stands for the server's secret, which an apply keeps; a URL around one is still compared, as its endpoint may have moved.
		if sv, _ := server.(string); !strings.Contains(s, "://") || s == RedactURLs(sv) {
			return
		}
	}
	fm, fIsMap := file.(map[string]interface{})
	sm, sIsMap := server.(map[string]interface{})
	if fIsMap && (sIsMap || server == nil) {
		compareMaps(path, fm, sm, rules, out)
		return
	}
	if sIsMap && file == nil {
		compareMaps(path, map[string]interface{}{}, sm, rules, out)
		return
	}
	fl, fIsList := file.([]interface{})
	sl, sIsList := server.([]interface{})
	if fIsList && sIsList && len(fl) == len(sl) {
		for i := range fl {
			compareAt(append(clonePath(path), strconv.Itoa(i)), fl[i], sl[i], rules.forSet(fl[i]), out)
		}
		return
	}
	if rules.Exact != nil && rules.Exact(path) {
		if reflect.DeepEqual(file, server) {
			return
		}
	} else if sameValue(file, server) {
		return
	}
	*out = append(*out, shownDiff(path, file, server, rules))
}

func compareMaps(path []string, file, server map[string]interface{}, rules Rules, out *[]Diff) {
	keys := map[string]bool{}
	for k := range file {
		keys[k] = true
	}
	for k := range server {
		keys[k] = true
	}
	for k := range keys {
		p := append(clonePath(path), k)
		dotted := strings.Join(p, ".")
		if rules.Ignore[dotted] {
			continue
		}
		fv, inFile := file[k]
		if !inFile && (rules.KeepUnset[dotted] || (rules.Partial != nil && rules.Partial(p))) {
			continue
		}
		r := rules
		if inFile {
			r = rules.forSet(fv)
		}
		compareAt(p, fv, server[k], r, out)
	}
}

func clonePath(path []string) []string {
	return append([]string(nil), path...)
}

// sameValue compares scalars, taking a missing value as equal to a zero one and numbers by value
func sameValue(a, b interface{}) bool {
	// Two values that are both present must agree in type too, so 0 and false still differ.
	if a == nil || b == nil {
		return isZeroValue(a) && isZeroValue(b)
	}
	if af, ok := number(a); ok {
		bf, ok := number(b)
		return ok && af == bf
	}
	// The server drops the final newline a YAML block adds to code and templates.
	if as, ok := a.(string); ok {
		bs, ok := b.(string)
		return ok && strings.TrimRight(as, "\n") == strings.TrimRight(bs, "\n")
	}
	return reflect.DeepEqual(a, b)
}

// isZeroValue is true for null, false, 0, "" and empty lists and maps
func isZeroValue(v interface{}) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case string:
		return x == ""
	case []interface{}:
		return len(x) == 0
	case map[string]interface{}:
		return len(x) == 0
	}
	f, ok := number(v)
	return ok && f == 0
}

func number(v interface{}) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	}
	return 0, false
}

// ToGeneric turns v into plain JSON values (maps, lists, float64), the form Compare reads
func ToGeneric(v interface{}) (map[string]interface{}, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	out := map[string]interface{}{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// FormatDiff renders one field difference for a person, hiding secret values
func FormatDiff(prefix string, d Diff) string {
	path, server, file, secret, _ := shownValues(prefix, d, MaxShownValue)
	if secret {
		return fmt.Sprintf("%s: differs (secret, not shown)", path)
	}
	return fmt.Sprintf("%s: server %s, file %s", path, server, file)
}

// shownValues is the dotted path and both values of d as FormatDiff shows them, each cut to limit characters, and whether one was cut
func shownValues(prefix string, d Diff, limit int) (path, server, file string, secret, cut bool) {
	path = strings.Join(d.Path, ".")
	if prefix != "" {
		path = prefix + "." + path
	}
	// Differences built outside Compare reach here unredacted, so the export classifiers run again.
	sv, fv := sanitizeValue(d.Path, d.Server, nil), sanitizeValue(d.Path, d.File, nil)
	if d.Secret || reflect.DeepEqual(sv, fv) {
		return path, "", "", true, false
	}
	ss, sok := sv.(string)
	fs, fok := fv.(string)
	if sok && fok {
		cut = len(ss) > limit || len(fs) > limit
		sv, fv = differingPart(ss, fs, limit)
	}
	server, sCut := showValue(sv, limit)
	file, fCut := showValue(fv, limit)
	return path, server, file, false, cut || sCut || fCut
}

// differingPart cuts two long strings to the stretch around where they first differ
func differingPart(a, b string, limit int) (string, string) {
	if len(a) <= limit && len(b) <= limit {
		return a, b
	}
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	start := max(i-limit/4, 0)
	cut := func(s string) string {
		if start >= len(s) {
			return "..."
		}
		return "..." + s[start:]
	}
	return cut(a), cut(b)
}

// showValue is a value as compact JSON, shortened to limit characters, and whether it was shortened
func showValue(v interface{}, limit int) (string, bool) {
	if v == nil {
		return "(unset)", false
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	// Expressions such as a && b read better unescaped.
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprintf("%v", v), false
	}
	s := strings.TrimSuffix(buf.String(), "\n")
	if len(s) > limit {
		return s[:limit] + "...", true
	}
	return s, false
}
