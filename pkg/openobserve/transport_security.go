package openobserve

import (
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// transportKind is how a setting bears on transport security, which decides whether a change to it weakens the connection.
type transportKind int

const (
	transportNone transportKind = iota
	transportDisables
	transportEnables
	transportMode
	transportMinVersion
	transportMaxVersion
	transportTrust
)

// transportRule ranks a setting's values from weakest (0) up; absent is the rank of a missing setting, -1 when unknown.
type transportRule struct {
	rank                func(v string) (int, bool)
	absent, floor, peak int
}

// transportRules: disables (insecure) are safe when false or absent, enables (tls_enabled) only when true, modes and versions by level.
var transportRules = map[transportKind]transportRule{
	transportDisables:   {rank: func(v string) (int, bool) { b, ok := transportBool(v); return boolRank(!b), ok }, absent: 1, floor: 1, peak: 1},
	transportEnables:    {rank: func(v string) (int, bool) { b, ok := transportBool(v); return boolRank(b), ok }, absent: -1, floor: 1, peak: 1},
	transportMode:       {rank: transportModeRank, absent: -1, floor: 2, peak: 4},
	transportMinVersion: {rank: transportVersionRank, absent: -1, floor: 12, peak: 13},
	transportMaxVersion: {rank: transportVersionRank, absent: 13, floor: 12, peak: 13},
}

// transportSections are mappings that hold a client's TLS settings; removing or emptying one that had settings drops them all.
var transportSections = map[string]bool{"tls": true, "ssl": true, "tlssettings": true, "tlsconfig": true, "tlsclientconfig": true,
	"tlsclient": true, "sslconfig": true, "sslsettings": true}

// transportTrustNames and transportTrustPrefixes name trust anchors and the expected peer name: any change, addition or removal is refused.
var transportTrustNames = map[string]bool{"ca": true, "cas": true, "sni": true, "certificateauthority": true}

var transportTrustPrefixes = []string{"cafile", "capem", "cacert", "capath", "cadir", "cabundle", "rootca", "rootcert", "sslrootcert",
	"sslca", "tlsca", "trustedca", "truststore", "servername", "tlsservername", "sslservername", "insecureservername", "includesystemca",
	"systemca", "catrusted"}

// transportDisableWords are contained in the names of booleans whose true turns verification or encryption off.
var transportDisableWords = []string{"insecure", "skipverify", "skiptlsverify", "skipsslverify", "noverify", "disabletls", "disablessl",
	"tlsdisable", "ssldisable", "ignorecert", "skipcert", "skiphostnameverif", "allowinvalid", "acceptinvalid", "trustservercert",
	"allowselfsigned"}

// transportEnableNames are booleans whose true turns encryption or verification on, so false or removal can weaken it.
var transportEnableNames = map[string]bool{"tlsenabled": true, "tlsenable": true, "enabletls": true, "usetls": true, "sslenabled": true,
	"sslenable": true, "enablessl": true, "usessl": true, "verify": true, "verifyssl": true, "sslverify": true, "tlsverify": true,
	"verifytls": true, "verifycert": true, "verifycerts": true, "verifycertificate": true, "verifycertificates": true, "verifypeer": true,
	"verifyhost": true, "verifyhostname": true, "requiretls": true, "requiressl": true, "secure": true, "starttls": true,
	"requirestarttls": true}

// transportModeNames are settings with a level, such as sslmode=verify-full or tls=skip-verify, ranked by transportModeRanks.
var transportModeNames = map[string]bool{"tls": true, "ssl": true, "sslmode": true, "tlsmode": true, "encrypt": true, "encryption": true}

// transportModeRanks: off, opportunistic, encrypted without verification, verified, verified with host name; other values are unknown.
var transportModeRanks = map[string]int{"disable": 0, "disabled": 0, "false": 0, "off": 0, "no": 0, "0": 0, "none": 0, "plaintext": 0,
	"plain": 0, "insecure": 0, "allow": 1, "prefer": 1, "preferred": 1, "optional": 1, "opportunistic": 1, "require": 2, "required": 2,
	"skipverify": 2, "true": 3, "on": 3, "yes": 3, "1": 3, "enable": 3, "enabled": 3, "verifyca": 3, "mandatory": 3, "ssl": 3, "tls": 3,
	"starttls": 3, "verifyfull": 4, "verifyidentity": 4, "strict": 4}

// transportWeakened reports whether changing the setting key (under parent) from the server's value to file's weakens transport security.
func transportWeakened(key, parent, file string, fok bool, server string, sok bool) bool {
	kind := transportClass(key, parent)
	return kind != transportNone && kind.weaker(file, fok, server, sok)
}

// weaker reports whether file's value, or its absence, is less safe than the server's; an unknown value counts as weaker.
func (k transportKind) weaker(file string, fok bool, server string, sok bool) bool {
	fok, sok = fok && !transportNull(file), sok && !transportNull(server)
	if fok == sok && (!fok || transportKey(file) == transportKey(server)) {
		return false
	}
	if k == transportTrust {
		return true
	}
	r := transportRules[k]
	sr, sknown := r.rankOf(server, sok)
	if sknown && sr == 0 {
		return false
	}
	fr, fknown := r.rankOf(file, fok)
	switch {
	case !fknown:
		return true
	case sknown:
		return fr < sr
	case !sok:
		return fr < r.floor
	}
	return fr < r.peak
}

func (r transportRule) rankOf(v string, ok bool) (int, bool) {
	if !ok {
		return r.absent, r.absent >= 0
	}
	return r.rank(v)
}

// transportClass classifies a setting by its normalised name; parent gives meaning to tls.enabled and tls.mode.
func transportClass(key, parent string) transportKind {
	k, p := transportKey(key), transportKey(parent)
	switch {
	case transportTrustKey(k):
		return transportTrust
	case strings.HasSuffix(k, "minversion") || strings.HasSuffix(k, "minprotocolversion"):
		return transportMinVersion
	case strings.HasSuffix(k, "maxversion") || strings.HasSuffix(k, "maxprotocolversion"):
		return transportMaxVersion
	case transportSections[p] && (k == "enabled" || k == "enable"):
		return transportEnables
	case transportSections[p] && k == "mode", transportModeNames[k]:
		return transportMode
	case transportEnableNames[k]:
		return transportEnables
	}
	for _, w := range transportDisableWords {
		if strings.Contains(k, w) {
			return transportDisables
		}
	}
	// A value under a trust key, as in ca: {file: ...}, is a trust anchor too.
	if transportTrustKey(p) {
		return transportTrust
	}
	return transportNone
}

func transportTrustKey(k string) bool {
	if transportTrustNames[k] || strings.Contains(k, "fingerprint") {
		return true
	}
	for _, w := range transportTrustPrefixes {
		if strings.HasPrefix(k, w) {
			return true
		}
	}
	return false
}

// transportKey lowercases a name or value and drops - and _, so insecure_skip_verify matches insecureSkipVerify and verify-full verify_full.
func transportKey(k string) string {
	return strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(strings.TrimSpace(k)))
}

// transportNull is a YAML null, which a collector reads as the setting left out.
func transportNull(v string) bool {
	switch transportKey(v) {
	case "", "null", "~":
		return true
	}
	return false
}

func transportBool(v string) (bool, bool) {
	switch transportKey(v) {
	case "true", "yes", "on", "1":
		return true, true
	case "false", "no", "off", "0":
		return false, true
	}
	return false, false
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

func transportModeRank(v string) (int, bool) {
	r, ok := transportModeRanks[transportKey(v)]
	return r, ok
}

// transportVersionRank reads 1.2, TLSv1.2 or tls1_2 as 12; a value without digits is unknown.
func transportVersionRank(v string) (int, bool) {
	var digits strings.Builder
	for _, c := range v {
		if '0' <= c && c <= '9' {
			digits.WriteRune(c)
		}
	}
	if digits.Len() == 0 || digits.Len() > 3 {
		return 0, false
	}
	n := 0
	for _, c := range digits.String() {
		n = n*10 + int(c-'0')
	}
	return n, true
}

// transportQueryChanges names the query parameters of file's URL that weaken TLS or change trust against server's URL at the same origin.
func transportQueryChanges(file, server string) []string {
	fu, fok := parseFleetURL(file)
	su, sok := parseFleetURL(server)
	if !fok || !sok || !fu.origin().sameAs(su.origin()) {
		return nil
	}
	f, s := fu.queryParams(), su.queryParams()
	var out []string
	for _, side := range []map[string]string{f, s} {
		for k := range side {
			fv, fhas := f[k]
			sv, shas := s[k]
			if fhas && IsSecretPlaceholder(fv) {
				continue
			}
			if transportWeakened(k, "", fv, fhas, sv, shas) {
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return dedupeSorted(out)
}

// queryParams maps each unescaped query parameter name to its unescaped values, comma-joined in order.
func (u *credURL) queryParams() map[string]string {
	out := map[string]string{}
	for _, part := range u.query {
		k, v, _ := strings.Cut(part, "=")
		k, v = fleetUnescape(k), fleetUnescape(v)
		if prev, ok := out[k]; ok {
			v = prev + "," + v
		}
		out[k] = v
	}
	return out
}

// fleetTransportChanges lists, \x00-joined, the paths of file whose TLS settings are weaker than the server's or whose trust changed.
func fleetTransportChanges(file, server *yaml.Node) []string {
	f, s := fleetScalars(file), fleetScalars(server)
	seen := map[string]bool{}
	var out []string
	for _, side := range []map[string]string{f, s} {
		for k := range side {
			if seen[k] {
				continue
			}
			seen[k] = true
			path := strings.Split(k, "\x00")
			fv, fok := f[k]
			sv, sok := s[k]
			// A whole placeholder is filled from this very path of the server, so it cannot change.
			if (fok && fv == SecretPlaceholder) || (!fok && fleetComponentRemoved(file, path)) {
				continue
			}
			if fok && sok {
				for _, p := range transportQueryChanges(fv, sv) {
					out = append(out, k+"?"+p)
				}
			}
			key, parent := fleetKeyAndParent(path)
			if transportWeakened(key, parent, fv, fok, sv, sok) {
				out = append(out, k)
			}
		}
	}
	walkFleetYAML(server, nil, func(path []string, val *yaml.Node) {
		for val.Kind == yaml.AliasNode && val.Alias != nil {
			val = val.Alias
		}
		if val.Kind != yaml.MappingNode || len(val.Content) == 0 || !transportSections[transportKey(path[len(path)-1])] {
			return
		}
		at := fleetYAMLAt(file, path)
		if (at == nil && !fleetComponentRemoved(file, path)) || (at != nil && (at.Kind != yaml.MappingNode || len(at.Content) == 0)) {
			out = append(out, strings.Join(path, "\x00"))
		}
	})
	sort.Strings(out)
	return dedupeSorted(out)
}

// fleetComponentRemoved reports whether the receiver, exporter or other component holding path is gone from file, so it sends nothing.
func fleetComponentRemoved(file *yaml.Node, path []string) bool {
	return len(path) >= 2 && fleetSecretSections[strings.ToLower(path[0])] && fleetYAMLAt(file, path[:2]) == nil
}

// fleetKeyAndParent returns the nearest key of path that is not a list index and the key above it.
func fleetKeyAndParent(path []string) (string, string) {
	for i := len(path) - 1; i >= 0; i-- {
		if !fleetIndex(path[i]) {
			return path[i], fleetParentKey(path, i)
		}
	}
	return "", ""
}

func dedupeSorted(s []string) []string {
	out := s[:0]
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}
