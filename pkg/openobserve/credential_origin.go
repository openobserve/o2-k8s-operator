package openobserve

import (
	"fmt"
	"net"
	neturl "net/url"
	"sort"
	"strings"
)

// defaultPorts are the ports a URL without one connects to, so https://h and https://h:443 are one origin.
var defaultPorts = map[string]string{"http": "80", "https": "443", "ws": "80", "wss": "443"}

// urlOrigin is where a URL sends its credentials: scheme, host, port and user name; only literal scheme and host text ignores case.
type urlOrigin struct {
	scheme, user, host, port string
	hasUser                  bool
}

// sameAs reports whether o reaches the server's origin s; a user name that is the placeholder stands for the server's.
func (o urlOrigin) sameAs(s urlOrigin) bool {
	if o.scheme != s.scheme || o.host != s.host || o.port != s.port {
		return false
	}
	if o.hasUser && o.user == SecretPlaceholder {
		return s.hasUser
	}
	return o.user == s.user
}

// SameCredentialOrigin reports whether the server's credentials may fill file's placeholders: same scheme, host, port and user, or equal non-URLs.
func SameCredentialOrigin(file, server string) bool {
	f, s := strings.TrimSpace(file), strings.TrimSpace(server)
	if f == s {
		return true
	}
	fu, fok := parseFleetURL(f)
	su, sok := parseFleetURL(s)
	if fok != sok {
		return false
	}
	if !fok {
		return foldLiterals(f) == foldLiterals(s)
	}
	return fu.origin().sameAs(su.origin())
}

// CanonicalEndpoint is the one key for a server endpoint: lowercase scheme and host, no default port, no trailing slash,
// and no user name or password, so it can be stored and shown.
func CanonicalEndpoint(raw string) string {
	u, err := neturl.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return strings.TrimRight(strings.ToLower(withoutUserinfo(strings.TrimSpace(raw))), "/")
	}
	u.User = nil
	u.Scheme = strings.ToLower(u.Scheme)
	host, port := strings.ToLower(u.Hostname()), u.Port()
	switch {
	case port != "" && port != defaultPorts[u.Scheme]:
		u.Host = net.JoinHostPort(host, port)
	case strings.Contains(host, ":"):
		u.Host = "[" + host + "]"
	default:
		u.Host = host
	}
	return strings.TrimRight(u.String(), "/")
}

// endpointChangedError refuses to copy the server's credentials where the endpoint moved or TLS weakened; it names fields, never values.
func endpointChangedError(held, changed []string) error {
	sort.Strings(changed)
	verb, point, weaken := "holds", "differs", "weakens"
	if len(held) > 1 {
		verb = "hold"
	}
	if len(changed) > 1 {
		point, weaken = "differ", "weaken"
	}
	return fmt.Errorf("%s %s %s, but %s %s from the server's endpoint (scheme, host, port or user name) or %s its TLS "+
		"(verification or encryption turned off or lowered, or another CA or server name), so the server's credentials are not "+
		"copied to it; put the real credentials in the file", strings.Join(held, ", "), verb, SecretPlaceholder,
		strings.Join(changed, ", "), point, weaken)
}

// splitAuthority cuts host and port off a URL authority; the port is digits, references or both, and a colon inside a reference is no cut.
func splitAuthority(authority string) (string, string) {
	if strings.HasPrefix(authority, "[") {
		if end := strings.IndexByte(authority, ']'); end >= 0 {
			return authority[:end+1], strings.TrimPrefix(authority[end+1:], ":")
		}
		return authority, ""
	}
	i := lastIndexOutsideRefs(authority, ':')
	if i < 0 || strings.Trim(stripRefs(authority[i+1:]), "0123456789") != "" {
		return authority, ""
	}
	return authority[:i], authority[i+1:]
}

// cutSpaceAround splits v into its leading whitespace, the text inside, and its trailing whitespace.
func cutSpaceAround(v string) (string, string, string) {
	core := strings.TrimLeft(v, fleetWhitespace)
	lead := v[:len(v)-len(core)]
	core = strings.TrimRight(core, fleetWhitespace)
	return lead, core, v[len(lead)+len(core):]
}

// foldLiterals lowercases s outside config references, since ${env:HOST} and ${env:host} name different variables.
func foldLiterals(s string) string {
	var b strings.Builder
	lit := 0
	for i := 0; i < len(s); {
		end := refEnd(s, i)
		if end < 0 {
			i++
			continue
		}
		b.WriteString(strings.ToLower(s[lit:i]))
		b.WriteString(s[i:end])
		i, lit = end, end
	}
	b.WriteString(strings.ToLower(s[lit:]))
	return b.String()
}

// stripRefs drops every config reference from s, leaving its literal text.
func stripRefs(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if end := refEnd(s, i); end >= 0 {
			i = end
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// refEnd returns the end of the collector config reference at s[i] (${...} with nesting, or $NAME), or -1 when none starts there.
func refEnd(s string, i int) int {
	if s[i] != '$' || i+1 >= len(s) {
		return -1
	}
	switch c := s[i+1]; {
	case c == '$':
		return i + 2
	case c == '{':
		depth := 0
		for j := i + 1; j < len(s); j++ {
			switch s[j] {
			case '{':
				depth++
			case '}':
				if depth--; depth == 0 {
					return j + 1
				}
			}
		}
		// An unclosed ${ is literal text, so a password holding one is still found and withheld.
		return -1
	case c == '_' || ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z'):
		j := i + 2
		for j < len(s) && (s[j] == '_' || ('A' <= s[j] && s[j] <= 'Z') || ('a' <= s[j] && s[j] <= 'z') || ('0' <= s[j] && s[j] <= '9')) {
			j++
		}
		return j
	}
	return -1
}

// indexOutsideRefs returns the first index of any byte of chars in s that is not inside a config reference, or -1.
func indexOutsideRefs(s, chars string) int {
	for i := 0; i < len(s); {
		if end := refEnd(s, i); end >= 0 {
			i = end
			continue
		}
		if strings.IndexByte(chars, s[i]) >= 0 {
			return i
		}
		i++
	}
	return -1
}

// lastIndexOutsideRefs returns the last index of c in s that is not inside a config reference, or -1.
func lastIndexOutsideRefs(s string, c byte) int {
	last := -1
	for i := 0; i < len(s); {
		if end := refEnd(s, i); end >= 0 {
			i = end
			continue
		}
		if s[i] == c {
			last = i
		}
		i++
	}
	return last
}

// cutOutsideRefs is strings.Cut at the first sep byte outside a config reference.
func cutOutsideRefs(s string, sep byte) (string, string, bool) {
	if i := indexOutsideRefs(s, string(sep)); i >= 0 {
		return s[:i], s[i+1:], true
	}
	return s, "", false
}

func pathUnescape(s string) string {
	if v, err := neturl.PathUnescape(s); err == nil {
		return v
	}
	return s
}

// withoutUserinfo drops a user name and password from an endpoint that does not parse as a URL with a host.
func withoutUserinfo(raw string) string {
	rest, scheme := raw, ""
	if i := strings.Index(raw, "://"); i >= 0 {
		scheme, rest = raw[:i+3], raw[i+3:]
	}
	authority := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority = rest[:i]
	}
	if i := strings.LastIndex(authority, "@"); i >= 0 {
		rest = rest[i+1:]
	}
	return scheme + rest
}
