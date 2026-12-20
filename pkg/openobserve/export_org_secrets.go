package openobserve

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// fleetSecretComment marks a value an export withheld inside collector YAML.
const fleetSecretComment = "# credential not exported; apply keeps the server's value, or put the real one here"

// fleetSecretKeyWords are the key name parts that mark a collector setting as a credential, compared without case.
var fleetSecretKeyWords = []string{"password", "passwd", "secret", "token", "apikey", "api_key", "authorization", "bearer",
	"credential", "private_key", "client_secret", "connection_string", "instrumentation_key"}

// fleetSecretUnderParent are keys too common to redact anywhere that hold a credential under one parent: Datadog api.key and inline TLS keys.
var fleetSecretUnderParent = map[string][]string{"api": {"key"}, "tls": {"key", "key_pem"}}

// fleetPlainHeaders are the header names whose values are never credentials; every other header value is treated as one.
var fleetPlainHeaders = map[string]bool{"accept": true, "accept-encoding": true, "accept-language": true, "cache-control": true,
	"connection": true, "content-encoding": true, "content-type": true, "user-agent": true, "organization": true, "stream-name": true,
	"x-scope-orgid": true}

// fleetReference is a value that is nothing but one env or file reference, optionally after an auth scheme, so it holds no credential.
var fleetReference = regexp.MustCompile(`^(?i:(?:bearer|basic|token|splunk)\s+)?\$\{(?:env:[A-Za-z_][A-Za-z0-9_]*|file:[^}]+|[A-Za-z_][A-Za-z0-9_]*)\}$`)

// fleetURLScheme starts a value that is a URL, whose userinfo and query can carry a credential.
var fleetURLScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)

// credURL is a URL value cut into the pieces a credential can sit in, each kept as written so the rest round-trips unchanged.
type credURL struct {
	scheme, userinfo, rest, fragment string
	hasUser, hasQuery                bool
	query                            []string
}

// redact replaces the password, or a lone user name, and every credential query value with SecretPlaceholder.
func (u *credURL) redact() bool {
	changed := false
	if u.hasUser {
		user, pass, hasPass := strings.Cut(u.userinfo, ":")
		switch {
		case hasPass && fleetSecretValue(pass):
			u.userinfo, changed = user+":"+SecretPlaceholder, true
		case !hasPass && fleetSecretValue(user):
			// A user name alone can be a token, as in https://TOKEN@host.
			u.userinfo, changed = SecretPlaceholder, true
		}
	}
	for i, part := range u.query {
		k, v, ok := strings.Cut(part, "=")
		if ok && fleetSecretValue(v) && isSecretQueryKey(fleetUnescape(k)) {
			u.query[i], changed = k+"="+SecretPlaceholder, true
		}
	}
	return changed
}

// restore fills each SecretPlaceholder piece from the same piece of server and reports whether none is left.
func (u *credURL) restore(server *credURL) bool {
	if u.hasUser {
		user, pass, hasPass := strings.Cut(u.userinfo, ":")
		suser, spass, sHasPass := strings.Cut(server.userinfo, ":")
		switch {
		case hasPass && pass == SecretPlaceholder && server.hasUser && sHasPass:
			u.userinfo = user + ":" + spass
		case !hasPass && user == SecretPlaceholder && server.hasUser && !sHasPass:
			u.userinfo = suser
		}
	}
	seen := map[string]int{}
	for i, part := range u.query {
		k, v, _ := strings.Cut(part, "=")
		nth := seen[k]
		seen[k]++
		if v != SecretPlaceholder {
			continue
		}
		if sv, ok := server.queryValue(k, nth); ok {
			u.query[i] = k + "=" + sv
		}
	}
	return !IsSecretPlaceholder(u.String())
}

// queryValue returns the raw value of the nth parameter named key.
func (u *credURL) queryValue(key string, nth int) (string, bool) {
	for _, part := range u.query {
		k, v, _ := strings.Cut(part, "=")
		if k != key {
			continue
		}
		if nth == 0 {
			return v, true
		}
		nth--
	}
	return "", false
}

func (u *credURL) String() string {
	var b strings.Builder
	b.WriteString(u.scheme)
	if u.hasUser {
		b.WriteString(u.userinfo)
		b.WriteByte('@')
	}
	b.WriteString(u.rest)
	if u.hasQuery {
		b.WriteByte('?')
		b.WriteString(strings.Join(u.query, "&"))
	}
	b.WriteString(u.fragment)
	return b.String()
}

// FleetConfigSecretPath reports whether path names a credential: by its key, its parent's, a header name, or a credential list it is in.
func FleetConfigSecretPath(path []string) bool {
	last := -1
	for i, p := range path {
		if !fleetIndex(p) {
			last = i
		}
	}
	if last < 0 {
		return false
	}
	if last > 0 && strings.EqualFold(path[last-1], "headers") {
		return !fleetPlainHeaders[strings.ToLower(path[last])]
	}
	if fleetSecretKey(path[last], fleetParentKey(path, last)) {
		return true
	}
	// Every item of a list under a credential key is a credential, and so is a header list's value.
	for i := 0; i+1 < len(path); i++ {
		if fleetIndex(path[i]) || !fleetIndex(path[i+1]) {
			continue
		}
		if fleetSecretKey(path[i], fleetParentKey(path, i)) {
			return true
		}
		if strings.EqualFold(path[i], "headers") && (last == i || strings.Contains(strings.ToLower(path[last]), "value")) {
			return true
		}
	}
	return false
}

// FleetConfigSecretValue reports whether an export withholds all or part of the scalar value at path, as FleetConfigYAMLRedact does.
func FleetConfigSecretValue(path []string, value string) bool {
	if FleetConfigSecretPath(path) {
		return fleetSecretValue(value)
	}
	u, ok := parseFleetURL(value)
	return ok && u.redact()
}

// FleetConfigPlaceholderPaths lists the fields of a FleetConfig spec that still hold SecretPlaceholder; yaml paths read spec.yaml:<path>.
func FleetConfigPlaceholderPaths(spec o2operator.OpenObserveFleetConfigSpec) []string {
	var out []string
	for _, p := range PlaceholderPaths(spec) {
		if p != "spec.yaml" {
			out = append(out, p)
		}
	}
	if !FleetConfigYAMLHasPlaceholder(spec.YAML) {
		return out
	}
	root, err := parseFleetYAML(spec.YAML)
	if err != nil {
		return append(out, "spec.yaml")
	}
	walkFleetYAML(root, nil, func(path []string, val *yaml.Node) {
		if val.Kind == yaml.ScalarNode && IsSecretPlaceholder(val.Value) {
			out = append(out, "spec.yaml:"+strings.Join(path, "."))
		}
	})
	return out
}

// FleetConfigYAMLRedact replaces each credential of collector YAML with SecretPlaceholder and a comment; a URL loses only its credential parts.
func FleetConfigYAMLRedact(text string) (string, int, error) {
	root, err := parseFleetYAML(text)
	if err != nil {
		return "", 0, err
	}
	n := 0
	walkFleetYAML(root, nil, func(path []string, val *yaml.Node) {
		if val.Kind == yaml.AliasNode && val.Alias != nil {
			// An alias at a credential path prints its anchor's value, so the anchor is what must be withheld.
			val = val.Alias
		}
		if val.Kind != yaml.ScalarNode {
			return
		}
		if FleetConfigSecretPath(path) {
			if fleetSecretValue(val.Value) {
				val.Value, val.Tag, val.Style, val.LineComment = SecretPlaceholder, "!!str", 0, fleetSecretComment
				n++
			}
			return
		}
		if u, ok := parseFleetURL(val.Value); ok && u.redact() {
			val.Value, val.Tag, val.LineComment = u.String(), "!!str", fleetSecretComment
			n++
		}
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
		switch {
		case have == nil || have.Kind != yaml.ScalarNode:
			missing = append(missing, strings.Join(path, "."))
			return
		case val.Value == SecretPlaceholder:
			val.Value, val.Tag, val.Style = have.Value, have.Tag, have.Style
		default:
			u, ok := parseFleetURL(val.Value)
			su, sok := parseFleetURL(have.Value)
			if !ok || !sok || !u.restore(su) {
				missing = append(missing, strings.Join(path, "."))
				return
			}
			val.Value = u.String()
		}
		if val.LineComment == fleetSecretComment {
			val.LineComment = ""
		}
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("the server has no value for %s at %s; put the real credential in the file", SecretPlaceholder, strings.Join(missing, ", "))
	}
	return encodeFleetYAML(root)
}

// fleetSecretKey reports whether key under parent names a credential, compared without case.
func fleetSecretKey(key, parent string) bool {
	k := strings.ToLower(key)
	for _, w := range fleetSecretUnderParent[strings.ToLower(parent)] {
		if k == w {
			return true
		}
	}
	for _, w := range fleetSecretKeyWords {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
}

// fleetParentKey is the nearest key above path[i] that is not a list index.
func fleetParentKey(path []string, i int) string {
	for j := i - 1; j >= 0; j-- {
		if !fleetIndex(path[j]) {
			return path[j]
		}
	}
	return ""
}

// fleetIndex reports whether a path part is a list index, as walkFleetYAML writes them.
func fleetIndex(p string) bool {
	_, err := strconv.Atoi(p)
	return err == nil
}

// fleetSecretValue is false for empty values, placeholders and a lone env or file reference; a literal next to a reference is a credential.
func fleetSecretValue(v string) bool {
	t := strings.TrimSpace(v)
	return t != "" && !fleetReference.MatchString(t) && !IsSecretPlaceholder(v)
}

// parseFleetURL cuts a URL value at its userinfo, query and fragment; ok is false for a value that is not one URL.
func parseFleetURL(v string) (*credURL, bool) {
	scheme := fleetURLScheme.FindString(v)
	if scheme == "" || strings.ContainsAny(v, " \t\r\n") {
		return nil, false
	}
	u := &credURL{scheme: scheme}
	s := v[len(scheme):]
	if i := strings.IndexByte(s, '#'); i >= 0 {
		u.fragment, s = s[i:], s[:i]
	}
	if i := strings.IndexByte(s, '?'); i >= 0 {
		u.hasQuery, u.query, s = true, strings.Split(s[i+1:], "&"), s[:i]
	}
	authority := s
	if i := strings.IndexByte(s, '/'); i >= 0 {
		authority = s[:i]
	}
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		u.hasUser, u.userinfo, s = true, s[:at], s[at+1:]
	}
	u.rest = s
	return u, true
}

func fleetUnescape(s string) string {
	if v, err := url.QueryUnescape(s); err == nil {
		return v
	}
	return s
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

// walkFleetYAML calls visit with every mapping value and sequence item under n and its path of keys and indexes, following aliases.
func walkFleetYAML(n *yaml.Node, path []string, visit func(path []string, val *yaml.Node)) {
	walkFleetYAMLNode(n, path, visit, map[*yaml.Node]bool{})
}

// walkFleetYAMLNode walks n; an alias is walked again under its own path, since a credential key there makes its anchor's items credentials.
func walkFleetYAMLNode(n *yaml.Node, path []string, visit func(path []string, val *yaml.Node), active map[*yaml.Node]bool) {
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			walkFleetYAMLNode(c, path, visit, active)
		}
	case yaml.AliasNode:
		if n.Alias == nil || active[n.Alias] {
			return
		}
		active[n.Alias] = true
		walkFleetYAMLNode(n.Alias, path, visit, active)
		delete(active, n.Alias)
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			p := append(append([]string(nil), path...), n.Content[i].Value)
			visit(p, n.Content[i+1])
			walkFleetYAMLNode(n.Content[i+1], p, visit, active)
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			p := append(append([]string(nil), path...), strconv.Itoa(i))
			visit(p, c)
			walkFleetYAMLNode(c, p, visit, active)
		}
	}
}

// fleetYAMLAt returns the node at path, or nil.
func fleetYAMLAt(n *yaml.Node, path []string) *yaml.Node {
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	for _, p := range path {
		for n.Kind == yaml.AliasNode && n.Alias != nil {
			n = n.Alias
		}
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
	for n.Kind == yaml.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	return n
}
