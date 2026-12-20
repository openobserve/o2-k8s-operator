package openobserve

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// SyntheticSecretFunc returns the value of key in the Secret name, and false when the caller does not have it.
type SyntheticSecretFunc func(name, key string) (string, bool)

// syntheticConfigSecretPaths are the config fields the server encrypts per check type; * is every list item.
var syntheticConfigSecretPaths = map[string][][]string{
	"http":    {{"headers", "*", "value"}},
	"browser": {{"secrets", "*", "value"}, {"headers", "*", "value"}},
	"ssh":     {{"auth", "secret"}},
}

// SyntheticFromSpec builds the API body of a Synthetic spec like the operator does. A credential whose Secret
// secret does not have, or whose Secret name is SecretPlaceholder, is set to SecretPlaceholder.
func SyntheticFromSpec(spec *o2operator.OpenObserveSyntheticSpec, secret SyntheticSecretFunc) *Synthetic {
	value := func(name, key string) string {
		if name == "" || IsSecretPlaceholder(name) {
			return SecretPlaceholder
		}
		if v, ok := secret(name, key); ok {
			return v
		}
		return SecretPlaceholder
	}
	keyOr := func(key, def string) string {
		if key == "" {
			return def
		}
		return key
	}
	out := &Synthetic{
		TzOffset: spec.TzOffset, Name: spec.Name, Description: spec.Description, Tags: nonNil(spec.Tags), Type: spec.Type,
		Target: spec.Target, Config: SyntheticConfigFromSpec(spec.Config), Locations: nonNil(spec.Locations), Enabled: spec.Enabled,
		Destinations: nonNil(spec.Destinations), Template: spec.Template, Retries: spec.Retries,
		WaitBeforeRetrySecs: defaultSyntheticWaitBeforeSecs, AlertIfFails: defaultSyntheticAlertIfFails, CooldownMins: spec.CooldownMins,
		CollectRUMData: spec.CollectRUMData, SessionReplay: spec.SessionReplay, Variables: []SyntheticVariable{},
		Frequency: SyntheticFrequency{Type: spec.Frequency.Type, Interval: spec.Frequency.Interval, Cron: spec.Frequency.Cron, Timezone: spec.Frequency.Timezone},
	}
	if out.Frequency.Type == "" {
		out.Frequency.Type = "minutes"
	}
	if out.Frequency.Interval == 0 && out.Frequency.Type != "cron" {
		out.Frequency.Interval = 5
	}
	if spec.WaitBeforeRetrySecs != nil {
		out.WaitBeforeRetrySecs = *spec.WaitBeforeRetrySecs
	}
	if spec.AlertIfFails != nil {
		out.AlertIfFails = *spec.AlertIfFails
	}
	if a := spec.Auth; a != nil {
		out.Auth = &SyntheticAuth{Type: a.Type, SecretName: a.SecretName}
		ref := a.SecretRef
		if ref == nil {
			ref = &o2operator.SyntheticAuthSecretRef{}
		}
		switch a.Type {
		case "basic":
			out.Auth.Username = value(ref.Name, keyOr(ref.UsernameKey, "username"))
			out.Auth.Password = value(ref.Name, keyOr(ref.PasswordKey, "password"))
		case "bearer":
			out.Auth.Token = value(ref.Name, keyOr(ref.TokenKey, "token"))
		}
	}
	for _, c := range spec.Cookies {
		out.Cookies = append(out.Cookies, SyntheticCookie{Name: c.Name, Value: value(c.ValueFrom.Name, c.ValueFrom.Key), Domain: c.Domain,
			Path: keyOr(c.Path, "/"), HTTPOnly: c.HTTPOnly, Secure: c.Secure})
	}
	for _, v := range spec.Variables {
		val := v.Value
		if v.ValueFrom != nil {
			val = value(v.ValueFrom.Name, v.ValueFrom.Key)
		}
		out.Variables = append(out.Variables, SyntheticVariable{Name: v.Name, Value: val, Secure: v.Secure, Example: v.Example})
	}
	return out
}

// SyntheticCredential is one credential field of a raw check body.
type SyntheticCredential struct {
	// Path is the field's location in the body, such as auth.password or cookies.session.
	Path string
	// Value is the field's value.
	Value string
	set   func(string)
}

// SyntheticCredentials lists the credential fields of a raw check body; cookies and variables are named by name.
func SyntheticCredentials(body map[string]interface{}) []SyntheticCredential {
	var out []SyntheticCredential
	if auth := jsonObject(body, "auth"); auth != nil {
		for _, key := range []string{"password", "token"} {
			if v, ok := auth[key].(string); ok {
				out = append(out, SyntheticCredential{Path: "auth." + key, Value: v, set: setter(auth, key)})
			}
		}
		if jsonString(auth, "type") == "basic" {
			if v, ok := auth["username"].(string); ok && IsSecretPlaceholder(v) {
				out = append(out, SyntheticCredential{Path: "auth.username", Value: v, set: setter(auth, "username")})
			}
		}
	}
	for _, list := range []string{"cookies", "variables"} {
		items, _ := body[list].([]interface{})
		for _, item := range items {
			m, ok := item.(map[string]interface{})
			if !ok {
				continue
			}
			if v, ok := m["value"].(string); ok {
				out = append(out, SyntheticCredential{Path: list + "." + jsonString(m, "name"), Value: v, set: setter(m, "value")})
			}
		}
	}
	if config, ok := body["config"]; ok {
		forEachSyntheticConfigSecret(jsonString(body, "type"), config, func(path []string, value string, set func(string)) {
			out = append(out, SyntheticCredential{Path: "config." + strings.Join(path, "."), Value: value, set: set})
		})
	}
	return out
}

// RedactSyntheticCredentials replaces every non-empty credential of a raw check body, and the target URL's credential parts, with SecretPlaceholder.
func RedactSyntheticCredentials(body map[string]interface{}) {
	for _, c := range SyntheticCredentials(body) {
		if c.Value != "" {
			c.set(SecretPlaceholder)
		}
	}
	if target, ok := body["target"].(string); ok {
		body["target"], _ = redactSyntheticTarget(target)
	}
}

// KeepSyntheticCredentials fills every SecretPlaceholder of want from stored, the check as GET returns it; stored may
// be nil. It fails naming a field the server did not return a value for, since an update would clear it.
func KeepSyntheticCredentials(want, stored map[string]interface{}) error {
	if stored != nil {
		if err := syntheticEndpointKept(want, stored); err != nil {
			return err
		}
	}
	have := map[string]string{}
	if stored != nil {
		// Auth values are only kept for the same kind of auth: a bearer token is no basic password.
		sameAuth := jsonString(jsonObject(stored, "auth"), "type") == jsonString(jsonObject(want, "auth"), "type")
		if v := jsonString(jsonObject(stored, "auth"), "username"); sameAuth && v != "" {
			have["auth.username"] = v
		}
		for _, c := range SyntheticCredentials(stored) {
			if c.Value != "" && !IsSecretPlaceholder(c.Value) && (sameAuth || !strings.HasPrefix(c.Path, "auth.")) {
				have[c.Path] = c.Value
			}
		}
	}
	var missing []string
	if target := jsonString(want, "target"); IsSecretPlaceholder(target) {
		u, ok := parseFleetURL(target)
		su, sok := parseFleetURL(jsonString(stored, "target"))
		if ok && sok && u.restore(su) {
			want["target"] = u.String()
		} else {
			missing = append(missing, "target")
		}
	}
	for _, c := range SyntheticCredentials(want) {
		if !IsSecretPlaceholder(c.Value) {
			continue
		}
		if v, ok := have[c.Path]; ok {
			c.set(v)
			continue
		}
		missing = append(missing, c.Path)
	}
	if len(missing) > 0 {
		verb := "still holds"
		if len(missing) > 1 {
			verb = "still hold"
		}
		return fmt.Errorf("%s %s %s and the server returns no value to keep; give the real value in the file",
			strings.Join(missing, ", "), verb, SecretPlaceholder)
	}
	return nil
}

// syntheticEndpointKept refuses to keep want's placeholders when the check would send the server's credentials somewhere else.
func syntheticEndpointKept(want, stored map[string]interface{}) error {
	var held []string
	if IsSecretPlaceholder(jsonString(want, "target")) {
		held = append(held, "target")
	}
	for _, c := range SyntheticCredentials(want) {
		if IsSecretPlaceholder(c.Value) {
			held = append(held, c.Path)
		}
	}
	if len(held) == 0 {
		return nil
	}
	var changed []string
	if !SameCredentialOrigin(jsonString(want, "target"), jsonString(stored, "target")) {
		changed = append(changed, "target")
	}
	wc, sc := jsonObject(want, "config"), jsonObject(stored, "config")
	// A TCP, TLS or SSH check connects to the target at config.port, as config.username for SSH.
	for _, key := range []string{"port", "username"} {
		if fmt.Sprint(wc[key]) != fmt.Sprint(sc[key]) {
			changed = append(changed, "config."+key)
		}
	}
	if wa, sa := jsonObject(want, "auth"), jsonObject(stored, "auth"); jsonString(wa, "type") == "basic" {
		if u := jsonString(wa, "username"); !IsSecretPlaceholder(u) && u != jsonString(sa, "username") {
			changed = append(changed, "auth.username")
		}
	}
	changed = append(changed, syntheticStepOrigins(want, stored)...)
	changed = append(changed, syntheticCookieDomains(want, stored)...)
	if len(changed) > 0 {
		return endpointChangedError(held, changed)
	}
	return nil
}

// syntheticStepOrigins names each browser step URL of want whose origin is neither the stored target's nor a stored step's.
func syntheticStepOrigins(want, stored map[string]interface{}) []string {
	known := []string{jsonString(stored, "target")}
	steps, _ := jsonObject(stored, "config")["steps"].([]interface{})
	for _, step := range steps {
		if m, ok := step.(map[string]interface{}); ok && jsonString(m, "url") != "" {
			known = append(known, jsonString(m, "url"))
		}
	}
	var out []string
	steps, _ = jsonObject(want, "config")["steps"].([]interface{})
	for i, step := range steps {
		m, ok := step.(map[string]interface{})
		// A relative URL stays on the page's origin, which the target and earlier steps already decide.
		if !ok || !fleetURLScheme.MatchString(jsonString(m, "url")) {
			continue
		}
		found := false
		for _, k := range known {
			found = found || SameCredentialOrigin(jsonString(m, "url"), k)
		}
		if !found {
			out = append(out, "config.steps."+strconv.Itoa(i)+".url")
		}
	}
	return out
}

// syntheticCookieDomains names each cookie of want that still holds a placeholder but whose domain differs from the stored cookie's.
func syntheticCookieDomains(want, stored map[string]interface{}) []string {
	domains := map[string]string{}
	items, _ := stored["cookies"].([]interface{})
	for _, item := range items {
		if m, ok := item.(map[string]interface{}); ok {
			domains[jsonString(m, "name")] = cookieDomain(jsonString(m, "domain"))
		}
	}
	var out []string
	items, _ = want["cookies"].([]interface{})
	for _, item := range items {
		m, ok := item.(map[string]interface{})
		if !ok || !IsSecretPlaceholder(jsonString(m, "value")) {
			continue
		}
		if d, ok := domains[jsonString(m, "name")]; ok && d != cookieDomain(jsonString(m, "domain")) {
			out = append(out, "cookies."+jsonString(m, "name")+".domain")
		}
	}
	return out
}

// redactSyntheticTarget withholds the password, a lone user name and credential query values of a check's target URL, keeping the rest as written.
func redactSyntheticTarget(target string) (string, bool) {
	u, ok := parseFleetURL(target)
	if !ok || !u.redact() {
		return target, false
	}
	return u.String(), true
}

// cookieDomain is a cookie domain as browsers match it: without case or a leading dot.
func cookieDomain(d string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(d), "."))
}

func setter(m map[string]interface{}, key string) func(string) {
	return func(v string) { m[key] = v }
}

// forEachSyntheticConfigSecret calls fn for every string at the credential paths of checkType inside config.
func forEachSyntheticConfigSecret(checkType string, config interface{}, fn func(path []string, value string, set func(string))) {
	for _, path := range syntheticConfigSecretPaths[checkType] {
		walkSecretPath(config, path, nil, fn)
	}
}

func walkSecretPath(node interface{}, rest, at []string, fn func([]string, string, func(string))) {
	if len(rest) == 0 {
		return
	}
	key := rest[0]
	if key == "*" {
		items, _ := node.([]interface{})
		for i, item := range items {
			walkSecretPath(item, rest[1:], append(append([]string(nil), at...), strconv.Itoa(i)), fn)
		}
		return
	}
	m, ok := node.(map[string]interface{})
	if !ok {
		return
	}
	here := append(append([]string(nil), at...), key)
	if len(rest) == 1 {
		if v, ok := m[key].(string); ok {
			fn(here, v, setter(m, key))
		}
		return
	}
	walkSecretPath(m[key], rest[1:], here, fn)
}

// SyntheticBody turns a check into the generic JSON form the credential helpers work on.
func SyntheticBody(check *Synthetic) (map[string]interface{}, error) {
	raw, err := json.Marshal(check)
	if err != nil {
		return nil, fmt.Errorf("failed to encode synthetic %s: %w", check.Name, err)
	}
	out := map[string]interface{}{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("failed to encode synthetic %s: %w", check.Name, err)
	}
	return out, nil
}
