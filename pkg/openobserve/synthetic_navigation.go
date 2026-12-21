package openobserve

import (
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// syntheticStepActions are the browser step actions the server replays; a step with any other may run code the operator cannot read.
var syntheticStepActions = map[string]bool{"navigate": true, "click": true, "hover": true, "fill": true, "press": true,
	"select": true, "check": true, "uncheck": true, "upload": true, "assert": true, "subtest": true}

// syntheticStepKeys are the browser step fields the server knows.
var syntheticStepKeys = map[string]bool{"id": true, "action": true, "name": true, "url": true, "locator": true, "value": true,
	"key": true, "button": true, "click_count": true, "files": true, "settle": true, "assertion": true, "optional": true,
	"always_run": true, "timeout_ms": true, "subtest": true}

// syntheticTransportFlags are the config booleans that loosen TLS verification or redirects, with the strict value and the default when absent.
var syntheticTransportFlags = []struct {
	path        []string
	strict, def interface{}
}{
	// The server defaults follow_redirects to true and the net probe to false, so an absent one matches only absent.
	{[]string{"follow_redirects"}, false, nil},
	{[]string{"tls", "insecure_skip_verify"}, false, false},
	{[]string{"insecure_skip_verify"}, false, false},
	{[]string{"skip_tls_verify"}, false, false},
	{[]string{"ignore_https_errors"}, false, false},
	{[]string{"verify_chain"}, true, true},
	{[]string{"verify_hostname"}, true, true},
}

// syntheticTransportPins are config strings that bind TLS to one identity: a pin may be added, never changed or dropped.
var syntheticTransportPins = [][]string{{"tls", "expected_fingerprint"}}

// syntheticTransportNames are config strings naming the identity TLS verifies, which must stay as stored.
var syntheticTransportNames = [][]string{{"tls", "server_name"}, {"server_name"}}

// syntheticKnownRef is a stored target or step URL that a changed step may still navigate to.
type syntheticKnownRef struct {
	// origin is scheme://authority without userinfo, empty when the stored text has no literal http(s) origin.
	origin string
	// scheme and authority are origin's parts as written.
	scheme, authority string
	// ref and text are the whole reference and its origin-deciding part as written, compared exactly when a {{variable}} decides the origin.
	ref, text string
}

// syntheticStepOrigins names each step URL of want a browser could resolve outside the stored target's and stored steps' origins.
func syntheticStepOrigins(want, stored map[string]interface{}) []string {
	known := syntheticKnownRefs(stored)
	var out []string
	steps, _ := jsonObject(want, "config")["steps"].([]interface{})
	for i, step := range steps {
		m, ok := step.(map[string]interface{})
		if !ok {
			continue
		}
		url, isString := m["url"].(string)
		if m["url"] != nil && (!isString || !syntheticNavigationKept(url, known, want, stored)) {
			out = append(out, "config.steps."+strconv.Itoa(i)+".url")
		}
	}
	return out
}

// syntheticStepCode names each new or changed step of want that runs another check, or an action or field the server does not replay.
func syntheticStepCode(want, stored map[string]interface{}) []string {
	storedSteps, _ := jsonObject(stored, "config")["steps"].([]interface{})
	subtests := map[string]bool{}
	for _, step := range storedSteps {
		if m, ok := step.(map[string]interface{}); ok {
			if id, ok := jsonObject(m, "subtest")["id"].(string); ok {
				subtests[id] = true
			}
		}
	}
	var out []string
	steps, _ := jsonObject(want, "config")["steps"].([]interface{})
	for i, step := range steps {
		m, ok := step.(map[string]interface{})
		if !ok || syntheticStoredStep(m, storedSteps) {
			continue
		}
		at := "config.steps." + strconv.Itoa(i) + "."
		var odd []string
		for key := range m {
			if !syntheticStepKeys[key] {
				odd = append(odd, at+key)
			}
		}
		sort.Strings(odd)
		out = append(out, odd...)
		action, _ := m["action"].(string)
		if !syntheticStepActions[action] {
			out = append(out, at+"action")
			continue
		}
		_, hasSubtest := m["subtest"]
		if action == "subtest" || hasSubtest {
			if id, ok := jsonObject(m, "subtest")["id"].(string); !ok || !subtests[id] {
				out = append(out, at+"subtest")
			}
		}
	}
	return out
}

// syntheticTransportWeakened names each config setting or cookie of want that verifies its peer less strictly than the stored check.
func syntheticTransportWeakened(want, stored map[string]interface{}) []string {
	wc, sc := jsonObject(want, "config"), jsonObject(stored, "config")
	var out []string
	for _, f := range syntheticTransportFlags {
		w, s := jsonAt(wc, f.path), jsonAt(sc, f.path)
		if w == nil {
			w = f.def
		}
		if s == nil {
			s = f.def
		}
		if !reflect.DeepEqual(w, s) && w != f.strict {
			out = append(out, "config."+strings.Join(f.path, "."))
		}
	}
	for _, path := range syntheticTransportPins {
		w, s := jsonAt(wc, path), jsonAt(sc, path)
		if !reflect.DeepEqual(w, s) && s != nil && s != "" {
			out = append(out, "config."+strings.Join(path, "."))
		}
	}
	for _, path := range syntheticTransportNames {
		if !reflect.DeepEqual(jsonAt(wc, path), jsonAt(sc, path)) {
			out = append(out, "config."+strings.Join(path, "."))
		}
	}
	secure := map[string]bool{}
	items, _ := stored["cookies"].([]interface{})
	for _, item := range items {
		if m, ok := item.(map[string]interface{}); ok && m["secure"] == true {
			secure[jsonString(m, "name")] = true
		}
	}
	items, _ = want["cookies"].([]interface{})
	for _, item := range items {
		m, ok := item.(map[string]interface{})
		if ok && IsSecretPlaceholder(jsonString(m, "value")) && secure[jsonString(m, "name")] && m["secure"] != true {
			out = append(out, "cookies."+jsonString(m, "name")+".secure")
		}
	}
	return out
}

// syntheticLocationsAdded names each location of want the stored check does not run from, as the server stores them; that probe would get the credentials.
func syntheticLocationsAdded(want, stored map[string]interface{}) []string {
	have := map[string]bool{}
	for _, loc := range jsonStrings(stored, "locations") {
		have[loc] = true
	}
	var out []string
	items, _ := want["locations"].([]interface{})
	for _, item := range items {
		loc, ok := item.(string)
		if !ok || !have[loc] {
			out = append(out, "locations."+fmt.Sprint(item))
		}
	}
	return out
}

// syntheticTargetKept reports whether want's target reads as the stored one: a {{variable}}, non-ASCII or percent-encoded host only as stored.
func syntheticTargetKept(want, stored map[string]interface{}) bool {
	w, ok := cleanNavReference(jsonString(want, "target"))
	s, _ := cleanNavReference(jsonString(stored, "target"))
	wt, _ := syntheticOriginText(w)
	st, _ := syntheticOriginText(s)
	if strings.Contains(wt, "{{") && (wt != st || !syntheticTemplatesUnchanged(wt, want, stored)) {
		return false
	}
	if ok && w == s {
		return true
	}
	return ok && !strings.ContainsRune(w, '\\') && (!uncertainHost(wt) || wt == st)
}

// syntheticCodeError refuses to copy the server's credentials into a journey that gained a step the operator cannot follow.
func syntheticCodeError(held, fields []string) error {
	return keptCredentialsError(held, fields, "adds or changes a step that runs another check or code the server does not replay",
		"add or change steps that run another check or code the server does not replay")
}

// syntheticLocationError refuses to copy the server's credentials to a probe location the stored check does not use.
func syntheticLocationError(held, fields []string) error {
	return keptCredentialsError(held, fields, "is a probe location the server's check does not run from, which would receive them",
		"are probe locations the server's check does not run from, which would receive them")
}

// syntheticTransportError refuses to copy the server's credentials into a check that verifies its peer less strictly.
func syntheticTransportError(held, fields []string) error {
	return keptCredentialsError(held, fields, "weakens transport security (TLS verification, its pinned identity, redirects or a cookie's secure flag)",
		"weaken transport security (TLS verification, its pinned identity, redirects or a cookie's secure flag)")
}

// keptCredentialsError names the held fields and the fields that keep the server's credentials out of them, never values.
func keptCredentialsError(held, fields []string, one, many string) error {
	sort.Strings(fields)
	verb, why := "holds", one
	if len(held) > 1 {
		verb = "hold"
	}
	if len(fields) > 1 {
		why = many
	}
	return fmt.Errorf("%s %s %s, but %s %s, so the server's credentials are not copied to it; put the real credentials in the file",
		strings.Join(held, ", "), verb, SecretPlaceholder, strings.Join(fields, ", "), why)
}

// syntheticKnownRefs reads the stored target, as the server reads it with https:// when it has no scheme, and the stored step URLs.
func syntheticKnownRefs(stored map[string]interface{}) []syntheticKnownRef {
	refs := []string{jsonString(stored, "target")}
	steps, _ := jsonObject(stored, "config")["steps"].([]interface{})
	for _, step := range steps {
		if m, ok := step.(map[string]interface{}); ok && jsonString(m, "url") != "" {
			refs = append(refs, jsonString(m, "url"))
		}
	}
	var out []syntheticKnownRef
	for i, ref := range refs {
		s, ok := cleanNavReference(ref)
		if !ok || strings.ContainsRune(s, '\\') {
			continue
		}
		text, _ := syntheticOriginText(s)
		k := syntheticKnownRef{ref: s, text: text}
		if i == 0 && !strings.Contains(s, "://") {
			s = "https://" + s
		}
		if scheme, rest, ok := strings.Cut(s, "://"); ok && !strings.Contains(k.text, "{{") {
			authority := rest
			if end := strings.IndexAny(rest, "/?#"); end >= 0 {
				authority = rest[:end]
			}
			if at := strings.LastIndexByte(authority, '@'); at >= 0 {
				authority = authority[at+1:]
			}
			k.scheme, k.authority = strings.ToLower(scheme), authority
			k.origin = k.scheme + "://" + authority
		}
		out = append(out, k)
	}
	return out
}

// syntheticNavigationKept reports whether a step URL, resolved as WHATWG URL parsing does, stays on a known origin; ambiguity is refusal.
func syntheticNavigationKept(ref string, known []syntheticKnownRef, want, stored map[string]interface{}) bool {
	s, ok := cleanNavReference(ref)
	if !ok || strings.ContainsRune(s, '\\') || strings.HasPrefix(s, "//") {
		return false
	}
	// Text after {{ is replaced at run time, so only the text before it may decide the origin.
	fixed := s
	if i := strings.Index(s, "{{"); i >= 0 {
		fixed = s[:i]
	}
	scheme, decided := navScheme(fixed, fixed == s)
	if !decided {
		return syntheticTemplateKept(s, known, want, stored)
	}
	if scheme == "" {
		// Relative: the base is the previous navigation or the target, both already on a known origin; only a template after a lone / could make //.
		return fixed == s || fixed != "/" || syntheticTemplateKept(s, known, want, stored)
	}
	if scheme != "http" && scheme != "https" {
		return false
	}
	after := fixed[len(scheme)+1:]
	if !strings.HasPrefix(after, "//") {
		return len(after) < 2 && fixed != s && syntheticTemplateKept(s, known, want, stored)
	}
	authority := after[2:]
	if end := strings.IndexAny(authority, "/?#"); end >= 0 {
		authority = authority[:end]
	} else if fixed != s {
		return syntheticTemplateKept(s, known, want, stored)
	}
	if authority == "" || strings.ContainsRune(authority, '@') {
		return false
	}
	for _, k := range known {
		if uncertainHost(authority) {
			if k.scheme == scheme && k.authority == authority {
				return true
			}
		} else if k.origin != "" && SameCredentialOrigin(scheme+"://"+authority, k.origin) {
			return true
		}
	}
	return false
}

// syntheticTemplateKept reports whether a reference whose origin a {{variable}} decides is, or starts with, a known one as written, with unchanged values.
func syntheticTemplateKept(s string, known []syntheticKnownRef, want, stored map[string]interface{}) bool {
	text, userinfo := syntheticOriginText(s)
	sameText := text != "" && !userinfo && syntheticTemplatesUnchanged(text, want, stored)
	sameRef := syntheticTemplatesUnchanged(s, want, stored)
	for _, k := range known {
		if (sameText && k.text == text) || (sameRef && k.ref == s) {
			return true
		}
	}
	return false
}

// syntheticTemplatesUnchanged reports whether every {{name}} of text has the stored value; a name neither check defines comes from the server.
func syntheticTemplatesUnchanged(text string, want, stored map[string]interface{}) bool {
	for _, name := range syntheticTemplateNames(text) {
		for _, list := range []string{"variables", "secrets"} {
			w, wok := syntheticNamedValue(want, list, name)
			s, sok := syntheticNamedValue(stored, list, name)
			if wok != sok || (wok && w != s && !IsSecretPlaceholder(w)) {
				return false
			}
		}
	}
	return true
}

// syntheticNamedValue returns the value of the variable, or browser secret, called name.
func syntheticNamedValue(body map[string]interface{}, list, name string) (string, bool) {
	items, _ := body[list].([]interface{})
	if list == "secrets" {
		items, _ = jsonObject(body, "config")[list].([]interface{})
	}
	for _, item := range items {
		if m, ok := item.(map[string]interface{}); ok && jsonString(m, "name") == name {
			return jsonString(m, "value"), true
		}
	}
	return "", false
}

// syntheticTemplateNames lists the names of the {{name}} placeholders of text, trimmed as the server reads them.
func syntheticTemplateNames(text string) []string {
	var out []string
	for {
		_, after, ok := strings.Cut(text, "{{")
		if !ok {
			return out
		}
		name, rest, ok := strings.Cut(after, "}}")
		if !ok {
			return out
		}
		out = append(out, strings.TrimSpace(name))
		text = rest
	}
}

// syntheticStoredStep reports whether the stored check has a step equal to step.
func syntheticStoredStep(step map[string]interface{}, stored []interface{}) bool {
	for _, s := range stored {
		if reflect.DeepEqual(step, s) {
			return true
		}
	}
	return false
}

// syntheticOriginText is scheme://host[:port] of a reference as written, or without a scheme the text the server reads as a host.
func syntheticOriginText(ref string) (string, bool) {
	start := 0
	if i := strings.Index(ref, "://"); i >= 0 {
		start = i + 3
	}
	end := len(ref)
	if j := strings.IndexAny(ref[start:], "/?#"); j >= 0 {
		end = start + j
	}
	authority := ref[start:end]
	at := strings.LastIndexByte(authority, '@')
	if start > 0 && at >= 0 {
		authority = authority[at+1:]
	}
	return ref[:start] + authority, at >= 0
}

// cleanNavReference drops tab, CR and LF anywhere and C0 controls and spaces around, as URL parsers do; ok is false if any remain.
func cleanNavReference(ref string) (string, bool) {
	ref = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, ref)
	ref = strings.TrimFunc(ref, func(r rune) bool { return r <= ' ' })
	for _, r := range ref {
		if r <= ' ' || unicode.IsControl(r) || unicode.IsSpace(r) {
			return ref, false
		}
	}
	return ref, utf8.ValidString(ref)
}

// navScheme reads a URL scheme as WHATWG does; decided is false when the text ends inside what could still be one.
func navScheme(s string, whole bool) (string, bool) {
	if s == "" {
		return "", whole
	}
	if c := s[0] | 0x20; c < 'a' || c > 'z' {
		return "", true
	}
	for i := 1; i < len(s); i++ {
		switch c := s[i]; {
		case c == ':':
			return strings.ToLower(s[:i]), true
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '+', c == '-', c == '.':
		default:
			return "", true
		}
	}
	return "", whole
}

// uncertainHost reports a percent escape or non-ASCII character, whose decoding or IDNA mapping can join or split hosts.
func uncertainHost(text string) bool {
	if strings.ContainsRune(text, '%') {
		return true
	}
	for i := 0; i < len(text); i++ {
		if text[i] >= utf8.RuneSelf {
			return true
		}
	}
	return false
}

// jsonAt returns the value at path inside m, or nil.
func jsonAt(m map[string]interface{}, path []string) interface{} {
	var v interface{} = m
	for _, key := range path {
		o, ok := v.(map[string]interface{})
		if !ok {
			return nil
		}
		v = o[key]
	}
	return v
}
