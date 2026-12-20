package openobserve

import (
	"fmt"
	neturl "net/url"
	"sort"
	"strings"
)

// defaultPorts are the ports a URL without one connects to, so https://h and https://h:443 are one origin.
var defaultPorts = map[string]string{"http": "80", "https": "443", "ws": "80", "wss": "443"}

// urlOrigin is where a URL sends its credentials: scheme, host, port and user name, compared without case except the user.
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
		return strings.EqualFold(f, s)
	}
	return fu.origin().sameAs(su.origin())
}

// endpointChangedError refuses to copy the server's credentials into fields whose endpoint moved; it names fields, never values.
func endpointChangedError(held, changed []string) error {
	sort.Strings(changed)
	verb, point := "holds", "differs"
	if len(held) > 1 {
		verb = "hold"
	}
	if len(changed) > 1 {
		point = "differ"
	}
	return fmt.Errorf("%s %s %s, but %s %s from the server's endpoint (scheme, host, port or user name), so the server's "+
		"credentials are not copied to it; put the real credentials in the file", strings.Join(held, ", "), verb, SecretPlaceholder,
		strings.Join(changed, ", "), point)
}

// splitAuthority cuts host and port off a URL authority; a colon that ends no port, as in ${env:HOST}, stays in the host.
func splitAuthority(authority string) (string, string) {
	if strings.HasPrefix(authority, "[") {
		if end := strings.IndexByte(authority, ']'); end >= 0 {
			return authority[:end+1], strings.TrimPrefix(authority[end+1:], ":")
		}
		return authority, ""
	}
	i := strings.LastIndexByte(authority, ':')
	if i < 0 || strings.Trim(authority[i+1:], "0123456789") != "" {
		return authority, ""
	}
	return authority[:i], authority[i+1:]
}

func pathUnescape(s string) string {
	if v, err := neturl.PathUnescape(s); err == nil {
		return v
	}
	return s
}
