package openobserve

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// fleetSecretComment marks a value an export withheld inside collector YAML.
const fleetSecretComment = "# credential not exported; apply keeps the server's value, or put the real one here"

// fleetWhitespace surrounds a URL in a block scalar, which ends with a newline, or in a quoted value.
const fleetWhitespace = " \t\r\n"

// fleetSecretKeyWords are the key name parts that mark a collector setting as a credential, compared without case.
var fleetSecretKeyWords = []string{"password", "passwd", "secret", "token", "apikey", "api_key", "authorization", "bearer",
	"credential", "private_key", "client_secret", "connection_string", "instrumentation_key", "access_key", "accesskey", "account_key",
	"application_key", "license_key", "signing_key", "shared_key", "master_key", "ingest_key", "write_key"}

// fleetSecretSections are the top-level keys whose children are components, named type or type/name.
var fleetSecretSections = map[string]bool{"receivers": true, "processors": true, "exporters": true, "extensions": true, "connectors": true}

// fleetComponentSecrets are, per component type, the settings below the component known to hold a credential, whatever their key words say.
var fleetComponentSecrets = map[string][]string{
	"azuredataexplorer": {"application_key"},
	"azuremonitor":      {"connection_string", "instrumentation_key"},
	"basicauth":         {"client_auth.password", "htpasswd.inline"},
	"bearertokenauth":   {"token", "tokens"},
	"clickhouse":        {"password"},
	"coralogix":         {"private_key"},
	"datadog":           {"api.key"},
	"elasticsearch":     {"password", "api_key"},
	"influxdb":          {"token", "password"},
	"kafka":             {"auth.sasl.password", "auth.plain_text.password", "auth.kerberos.password", "auth.tls.key_pem"},
	"oauth2client":      {"client_secret"},
	"sapm":              {"access_token"},
	"signalfx":          {"access_token"},
	"splunk_hec":        {"token"},
	"sqlquery":          {"datasource"},
	"sqlserver":         {"datasource", "password"},
}

// fleetSecretUnderParent are keys too common to redact anywhere that hold a credential under one parent: Datadog api.key and inline TLS keys.
var fleetSecretUnderParent = map[string][]string{"api": {"key"}, "tls": {"key", "key_pem"}}

// fleetPlainHeaders are the header names whose values are never credentials; every other header value is treated as one.
var fleetPlainHeaders = map[string]bool{"accept": true, "accept-encoding": true, "accept-language": true, "cache-control": true,
	"connection": true, "content-encoding": true, "content-type": true, "user-agent": true, "organization": true, "stream-name": true,
	"x-scope-orgid": true}

// fleetReference is a value that is nothing but one env or file reference, optionally after an auth scheme, so it holds no credential.
var fleetReference = regexp.MustCompile(`^(?i:(?:bearer|basic|token|splunk)\s+)?\$\{(?:env:[A-Za-z_][A-Za-z0-9_]*|file:[^}]+|[A-Za-z_][A-Za-z0-9_]*)\}$`)

// fleetEndpointKeys end the key names whose values say where a collector connects or which authenticator it uses, compared without case.
var fleetEndpointKeys = []string{"endpoint", "endpoints", "url", "urls", "uri", "host", "hosts", "hostname", "address", "addresses", "addr",
	"server", "servers", "broker", "brokers", "target", "targets", "site", "domain", "authenticator", "proxy"}

// fleetURLScheme starts a value that is a URL, whose userinfo and query can carry a credential; the scheme may be one reference.
var fleetURLScheme = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9+.-]*|\$\{[^{}]+\})://`)

// credURL is a URL value cut into the pieces a credential can sit in, each kept as written so the rest round-trips unchanged.
type credURL struct {
	lead, scheme, userinfo, rest, fragment, trail string
	hasUser, hasQuery                             bool
	query                                         []string
}

// redact replaces the password, or a lone user name, and every credential query value with SecretPlaceholder.
func (u *credURL) redact() bool {
	changed := false
	if u.hasUser {
		user, pass, hasPass := cutOutsideRefs(u.userinfo, ':')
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
	if !u.origin().sameAs(server.origin()) {
		return false
	}
	if u.hasUser {
		user, pass, hasPass := cutOutsideRefs(u.userinfo, ':')
		suser, spass, sHasPass := cutOutsideRefs(server.userinfo, ':')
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

// origin is where the URL connects and as whom, from the authority as written; references are kept exactly as written.
func (u *credURL) origin() urlOrigin {
	scheme := foldLiterals(strings.TrimSuffix(u.scheme, "://"))
	authority, _, _ := cutOutsideRefs(u.rest, '/')
	host, port := splitAuthority(authority)
	if port == defaultPorts[scheme] {
		port = ""
	}
	o := urlOrigin{scheme: scheme, host: foldLiterals(host), port: port, hasUser: u.hasUser}
	if u.hasUser {
		user, _, _ := cutOutsideRefs(u.userinfo, ':')
		o.user = pathUnescape(user)
	}
	return o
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
	b.WriteString(u.lead)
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
	b.WriteString(u.trail)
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
	if fleetComponentSecret(path) {
		return true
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
	docs, err := parseFleetYAML(spec.YAML)
	if err != nil {
		return append(out, "spec.yaml")
	}
	found := false
	for i, doc := range docs {
		walkFleetYAML(doc, nil, func(path []string, val *yaml.Node) {
			if val.Kind == yaml.ScalarNode && IsSecretPlaceholder(val.Value) {
				out, found = append(out, "spec.yaml:"+fleetDocPath(i, len(docs), path)), true
			}
		})
	}
	if !found {
		// The placeholder sits in a key or a comment, which no walk of values reaches but the server would still get.
		out = append(out, "spec.yaml")
	}
	return out
}

// FleetConfigYAMLRedact replaces each credential of collector YAML, in every document, with SecretPlaceholder and a comment; a URL loses only its credential parts.
func FleetConfigYAMLRedact(text string) (string, int, error) {
	docs, err := parseFleetYAML(text)
	if err != nil {
		return "", 0, err
	}
	n := 0
	for _, doc := range docs {
		walkFleetYAML(doc, nil, func(path []string, val *yaml.Node) {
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
	}
	if n == 0 {
		return text, 0, nil
	}
	out, err := encodeFleetYAML(docs)
	return out, n, err
}

// FleetConfigYAMLHasPlaceholder reports whether collector YAML still holds a withheld credential.
func FleetConfigYAMLHasPlaceholder(text string) bool {
	return IsSecretPlaceholder(text)
}

// FleetConfigYAMLRestore puts the server's values back where file holds SecretPlaceholder, document by document; a file without one is returned as it is.
func FleetConfigYAMLRestore(file, server string) (string, error) {
	if !FleetConfigYAMLHasPlaceholder(file) {
		return file, nil
	}
	docs, err := parseFleetYAML(file)
	if err != nil {
		return "", err
	}
	current, err := parseFleetYAML(server)
	if err != nil {
		return "", fmt.Errorf("the server's collector YAML does not parse, so %s cannot be filled in: %w", SecretPlaceholder, err)
	}
	var problems []string
	for i, doc := range docs {
		var have *yaml.Node
		if i < len(current) {
			have = current[i]
		}
		if err := restoreFleetDoc(doc, have, i, len(docs)); err != nil {
			problems = append(problems, err.Error())
		}
	}
	if len(problems) > 0 {
		return "", errors.New(strings.Join(problems, "; "))
	}
	out, err := encodeFleetYAML(docs)
	if err == nil && IsSecretPlaceholder(out) {
		return "", fmt.Errorf("the collector YAML holds %s outside any value, such as in a key, which cannot be filled in; remove it", SecretPlaceholder)
	}
	return out, err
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

// fleetComponentSecret reports whether path is, or is under, a setting fleetComponentSecrets names for its component's type.
func fleetComponentSecret(path []string) bool {
	if len(path) < 3 || !fleetSecretSections[strings.ToLower(path[0])] {
		return false
	}
	kind, _, _ := strings.Cut(strings.ToLower(path[1]), "/")
	var keys []string
	for _, p := range path[2:] {
		if !fleetIndex(p) {
			keys = append(keys, strings.ToLower(p))
		}
	}
	rel := strings.Join(keys, ".")
	for _, s := range fleetComponentSecrets[kind] {
		if rel == s || strings.HasPrefix(rel, s+".") {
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

// parseFleetURL cuts a URL value, inside any surrounding whitespace, at its userinfo, query and fragment; ok is false for a value that is not one URL.
func parseFleetURL(v string) (*credURL, bool) {
	lead, core, trail := cutSpaceAround(v)
	u := &credURL{lead: lead, trail: trail, scheme: fleetURLScheme.FindString(core)}
	if u.scheme == "" || strings.ContainsAny(core, fleetWhitespace) {
		return nil, false
	}
	s := core[len(u.scheme):]
	if i := indexOutsideRefs(s, "#"); i >= 0 {
		u.fragment, s = s[i:], s[:i]
	}
	if i := indexOutsideRefs(s, "?"); i >= 0 {
		u.hasQuery, u.query, s = true, strings.Split(s[i+1:], "&"), s[:i]
	}
	authority, _, _ := cutOutsideRefs(s, '/')
	if at := lastIndexOutsideRefs(authority, '@'); at >= 0 {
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

// parseFleetYAML reads every document of a YAML stream, since a later document is sent to the server just as the first.
func parseFleetYAML(text string) ([]*yaml.Node, error) {
	dec := yaml.NewDecoder(strings.NewReader(text))
	var docs []*yaml.Node
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the collector YAML does not parse: %w", err)
		}
		docs = append(docs, &doc)
	}
	if len(docs) == 0 {
		return nil, errors.New("the collector YAML is empty")
	}
	return docs, nil
}

func encodeFleetYAML(docs []*yaml.Node) (string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	for _, doc := range docs {
		if err := enc.Encode(doc); err != nil {
			return "", err
		}
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// restoreFleetDoc fills the placeholders of document i of n from have, the server's document at that position, which may be nil.
func restoreFleetDoc(doc, have *yaml.Node, i, n int) error {
	var held []string
	walkFleetYAML(doc, nil, func(path []string, val *yaml.Node) {
		if val.Kind == yaml.ScalarNode && IsSecretPlaceholder(val.Value) {
			held = append(held, fleetDocPath(i, n, path))
		}
	})
	if len(held) == 0 {
		return nil
	}
	if have == nil {
		return fmt.Errorf("the server has no value for %s at %s; put the real credential in the file", SecretPlaceholder, strings.Join(held, ", "))
	}
	if changed := append(fleetEndpointChanges(doc, have), fleetTransportChanges(doc, have)...); len(changed) > 0 {
		for k, p := range changed {
			changed[k] = fleetDocPath(i, n, strings.Split(p, "\x00"))
		}
		return endpointChangedError(held, changed)
	}
	var missing []string
	walkFleetYAML(doc, nil, func(path []string, val *yaml.Node) {
		if val.Kind != yaml.ScalarNode || !IsSecretPlaceholder(val.Value) {
			return
		}
		at := fleetYAMLAt(have, path)
		switch {
		case at == nil || at.Kind != yaml.ScalarNode:
			missing = append(missing, fleetDocPath(i, n, path))
			return
		case val.Value == SecretPlaceholder:
			val.Value, val.Tag, val.Style = at.Value, at.Tag, at.Style
		default:
			u, ok := parseFleetURL(val.Value)
			su, sok := parseFleetURL(at.Value)
			if !ok || !sok || !u.restore(su) {
				missing = append(missing, fleetDocPath(i, n, path))
				return
			}
			val.Value = u.String()
		}
		if val.LineComment == fleetSecretComment {
			val.LineComment = ""
		}
	})
	if len(missing) > 0 {
		return fmt.Errorf("the server has no value for %s at %s; put the real credential in the file", SecretPlaceholder, strings.Join(missing, ", "))
	}
	return nil
}

// fleetDocPath names path in document i of n; a single document needs no number.
func fleetDocPath(i, n int, path []string) string {
	p := strings.Join(path, ".")
	if n > 1 {
		p += fmt.Sprintf(" (document %d)", i+1)
	}
	return p
}

// fleetEndpointChanges lists, \x00-joined, the endpoint paths of file whose origin is not the server's, or that only one side has.
func fleetEndpointChanges(file, server *yaml.Node) []string {
	f, s := fleetScalars(file), fleetScalars(server)
	seen := map[string]bool{}
	var out []string
	for _, side := range []map[string]string{f, s} {
		for k, v := range side {
			path := strings.Split(k, "\x00")
			if seen[k] || !fleetEndpoint(path, v) {
				continue
			}
			seen[k] = true
			fv, fok := f[k]
			sv, sok := s[k]
			// A whole placeholder is filled from this very path of the server, so it cannot move.
			if (fok && fv == SecretPlaceholder) || (fok && sok && SameCredentialOrigin(fv, sv)) {
				continue
			}
			// An endpoint removed with the component that held it sends nothing anywhere.
			if !fok && fleetYAMLAt(file, path[:len(path)-1]) == nil {
				continue
			}
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// fleetScalars maps every scalar of a document, aliases resolved, by its \x00-joined path.
func fleetScalars(doc *yaml.Node) map[string]string {
	out := map[string]string{}
	walkFleetYAML(doc, nil, func(path []string, val *yaml.Node) {
		for val.Kind == yaml.AliasNode && val.Alias != nil {
			val = val.Alias
		}
		if val.Kind == yaml.ScalarNode {
			out[strings.Join(path, "\x00")] = val.Value
		}
	})
	return out
}

// fleetEndpoint reports whether the value at path decides where the collector connects: any URL, or a value under an endpoint key.
func fleetEndpoint(path []string, value string) bool {
	if _, ok := parseFleetURL(strings.TrimSpace(value)); ok {
		return true
	}
	key := strings.ToLower(fleetParentKey(path, len(path)))
	for _, w := range fleetEndpointKeys {
		if strings.HasSuffix(key, w) {
			return true
		}
	}
	return false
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
