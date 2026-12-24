package v1

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"sigs.k8s.io/yaml"
)

// crdSchema is the part of an OpenAPI schema in manifests/01-*.crd.yaml the tests read
type crdSchema struct {
	Required    []string             `json:"required"`
	Properties  map[string]crdSchema `json:"properties"`
	Items       *crdSchema           `json:"items"`
	Default     any                  `json:"default"`
	Validations []crdRule            `json:"x-kubernetes-validations"`
	Pattern     string               `json:"pattern"`
	MinLength   *int                 `json:"minLength"`
	MaxLength   *int                 `json:"maxLength"`
	MaxItems    *int                 `json:"maxItems"`
}

// crdRule is one CEL rule of a schema
type crdRule struct {
	Rule string `json:"rule"`
}

func (s crdSchema) hasRule(rule string) bool {
	return slices.ContainsFunc(s.Validations, func(r crdRule) bool { return r.Rule == rule })
}

// admits reports whether the string schema's length and pattern accept v, as the API server checks them.
func (s crdSchema) admits(t *testing.T, v string) bool {
	t.Helper()
	n := utf8.RuneCountInString(v)
	if (s.MinLength != nil && n < *s.MinLength) || (s.MaxLength != nil && n > *s.MaxLength) {
		return false
	}
	if s.Pattern == "" {
		return true
	}
	re, err := regexp.Compile(s.Pattern)
	if err != nil {
		t.Fatalf("pattern %q: %v", s.Pattern, err)
	}
	return re.MatchString(v)
}

// loadCRDSchemas returns the root schema of every CRD in manifests/, by file name
func loadCRDSchemas(t *testing.T) map[string]crdSchema {
	t.Helper()
	files, err := filepath.Glob("../../manifests/01-*.crd.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no CRDs in manifests/: %v", err)
	}
	schemas := map[string]crdSchema{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var crd struct {
			Spec struct {
				Versions []struct {
					Schema struct {
						OpenAPIV3Schema crdSchema `json:"openAPIV3Schema"`
					} `json:"schema"`
				} `json:"versions"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal(raw, &crd); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for _, v := range crd.Spec.Versions {
			schemas[filepath.Base(f)] = v.Schema.OpenAPIV3Schema
		}
	}
	return schemas
}

func TestCRDsRequireSpec(t *testing.T) {
	for file, root := range loadCRDSchemas(t) {
		if !slices.Contains(root.Required, "spec") {
			t.Errorf("%s: spec is not required, so removing it skips every spec rule", file)
		}
	}
}

func TestCRDsKeepOptionalImmutableFieldsPresent(t *testing.T) {
	for file, root := range loadCRDSchemas(t) {
		spec := root.Properties["spec"]
		for name, field := range spec.Properties {
			if !field.hasRule("self == oldSelf") || slices.Contains(spec.Required, name) || field.Default != nil {
				continue
			}
			// A transition rule on a field runs only while both versions set it, so clearing it would skip the check.
			if want := "has(self." + name + ") == has(oldSelf." + name + ")"; !spec.hasRule(want) {
				t.Errorf("%s: spec.%s is immutable but optional; spec needs the rule %q", file, name, want)
			}
		}
	}
}

func TestStatusPageDomainCRDRefusesWhatCannotBeCorrected(t *testing.T) {
	spec := loadCRDSchemas(t)["01-o2statuspagedomains.crd.yaml"].Properties["spec"]
	for _, tc := range []struct {
		field    string
		refused  []string
		admitted []string
	}{
		{"statusPageRef", []string{"", " ", "Public_Status", "page."}, []string{"public-status", "p1"}},
		{"statusPageId", []string{"", "   ", " P1", "P1 ", "P 1", "\u00a0", "P\u00a01", "\u2003", "P\u20031", "\v", "P\x851", "P\u200b1", "Pé", ".", ".."},
			[]string{"2zL9abc", "P1", "7123456789012345678", "a_b-c", "a.b", "...", ".x"}},
		{"domain", []string{"BAD.", "status.example.com.", "Status.example.com", "localhost", "a..com", "-x.example.com",
			"x-.example.com", "o2e2e_1.example.com", strings.Repeat("a", 64) + ".com", strings.Repeat("a.", 127) + "com", " status.example.com"},
			[]string{"status.example.com", "x.y", "o2e2e-20261222-ab12.o2e2e.invalid", "a-b.example.co.uk"}},
	} {
		field := spec.Properties[tc.field]
		for _, v := range tc.refused {
			if field.admits(t, v) {
				t.Errorf("spec.%s %q is admitted; with the webhook off it would be stored and could never be corrected", tc.field, v)
			}
		}
		for _, v := range tc.admitted {
			if !field.admits(t, v) {
				t.Errorf("spec.%s %q is refused", tc.field, v)
			}
		}
	}
}

func TestStatusPageCRDRefusesCheckIDsTheServerNeverGives(t *testing.T) {
	comps := loadCRDSchemas(t)["01-o2statuspages.crd.yaml"].Properties["spec"].Properties["components"]
	ids := comps.Items.Properties["syntheticIds"].Items
	for _, v := range []string{"", " ", "K 1", "\u00a0", "K\u20031", "\v", ".", ".."} {
		if ids.admits(t, v) {
			t.Errorf("spec.components[].syntheticIds %q is admitted, but no check has that ID", v)
		}
	}
	for _, v := range []string{"K1", "2zL9abc", "7123456789012345678"} {
		if !ids.admits(t, v) {
			t.Errorf("spec.components[].syntheticIds %q is refused", v)
		}
	}
}

func TestStatusPageCRDRefusesComponentsThatCannotResolve(t *testing.T) {
	comps := loadCRDSchemas(t)["01-o2statuspages.crd.yaml"].Properties["spec"].Properties["components"]
	// Names are how a component keeps its server ID, so two rows with one name are ambiguous.
	if !comps.hasRule("self.all(c, self.exists_one(d, d.name == c.name))") {
		t.Errorf("spec.components has no uniqueness rule for names, so duplicates are stored with the webhook off")
	}
	refs := comps.Items.Properties["syntheticRefs"].Items
	for _, v := range []string{"", " ", "Invalid_Ref", "api.", "-api", strings.Repeat("a", 254)} {
		if refs.admits(t, v) {
			t.Errorf("spec.components[].syntheticRefs %q is admitted, but no Synthetic can have that name", v)
		}
	}
	for _, v := range []string{"api-health", "a", "api.v1", strings.Repeat("a", 253)} {
		if !refs.admits(t, v) {
			t.Errorf("spec.components[].syntheticRefs %q is refused", v)
		}
	}
}

func TestStatusPageCRDBoundsImagesAndCheckLists(t *testing.T) {
	spec := loadCRDSchemas(t)["01-o2statuspages.crd.yaml"].Properties["spec"]
	// DP-34: with the webhook off, the CRD alone keeps an image within 256 KiB of canonical, one-line base64.
	for _, field := range []string{"logoImage", "faviconImage"} {
		img := spec.Properties["branding"].Properties[field]
		if !img.admits(t, strings.Repeat("A", 349528)) || img.admits(t, strings.Repeat("A", 349532)) {
			t.Errorf("branding.%s must admit exactly 256 KiB of base64", field)
		}
		for _, v := range []string{"cG5n\ncG5n", "data:image/png;base64,AAAA", "AA=A"} {
			if img.admits(t, v) {
				t.Errorf("branding.%s admits %q", field, v)
			}
		}
	}
	// DP-35: each component's check lists are bounded.
	items := spec.Properties["components"].Items.Properties
	for _, field := range []string{"syntheticRefs", "syntheticIds"} {
		if m := items[field].MaxItems; m == nil || *m != 100 {
			t.Errorf("components[].%s has no maxItems of 100: %v", field, m)
		}
	}
}

func TestConfigCRDRefusesCredentialsInTheEndpoint(t *testing.T) {
	// With the webhook off, the CRD alone keeps a user name or password out of the endpoint, which status and logs show.
	endpoint := loadCRDSchemas(t)["01-o2configs.crd.yaml"].Properties["spec"].Properties["endpoint"]
	for _, v := range []string{"https://o2.example.com", "http://o2.example.com:5080/base", "https://[::1]:5080/api?x=a@b", "https://o2.example.com/a@b"} {
		if !endpoint.admits(t, v) {
			t.Errorf("endpoint refuses %q", v)
		}
	}
	for _, v := range []string{"https://user:pass@o2.example.com", "https://user@o2.example.com/", "http://:pass@o2.example.com", "https://"} {
		if endpoint.admits(t, v) {
			t.Errorf("endpoint admits %q", v)
		}
	}
}

func TestReferenceNamesAndKeysArePatterned(t *testing.T) {
	schemas := loadCRDSchemas(t)
	spec := func(file string) crdSchema { return schemas[file].Properties["spec"] }
	pages, domains, dests := spec("01-o2statuspages.crd.yaml"), spec("01-o2statuspagedomains.crd.yaml"), spec("01-o2destinations.crd.yaml")
	names := map[string]crdSchema{
		"statuspage configRef.name": pages.Properties["configRef"].Properties["name"], "statuspage passwordSecretRef.name": pages.Properties["passwordSecretRef"].Properties["name"],
		"domain configRef.name": domains.Properties["configRef"].Properties["name"], "destination configRef.name": dests.Properties["configRef"].Properties["name"],
	}
	keys := map[string]crdSchema{"statuspage passwordSecretRef.key": pages.Properties["passwordSecretRef"].Properties["key"]}
	for field, s := range names {
		for _, v := range []string{"BAD_NAME", "a/b", "Upper", "-a", "a.", strings.Repeat("a", 254)} {
			if s.admits(t, v) {
				t.Errorf("%s admits %q", field, v)
			}
		}
		for _, v := range []string{"openobserve-account", "a.b-c", "x", strings.Repeat("a", 253)} {
			if !s.admits(t, v) {
				t.Errorf("%s refuses %q", field, v)
			}
		}
	}
	for field, s := range keys {
		for _, v := range []string{"foo/bar", ".", "..", "a b", strings.Repeat("k", 254)} {
			if s.admits(t, v) {
				t.Errorf("%s admits %q", field, v)
			}
		}
		for _, v := range []string{"password", "api-key", "ca.crt", "_x", ".hidden", "Authorization_1"} {
			if !s.admits(t, v) {
				t.Errorf("%s refuses %q", field, v)
			}
		}
	}
}

func TestStatusPagePasswordKeyMayBeEmpty(t *testing.T) {
	// CHART-F2: an explicit empty key has meant the default "password" since 2.1, so the pattern must admit it.
	key := loadCRDSchemas(t)["01-o2statuspages.crd.yaml"].Properties["spec"].Properties["passwordSecretRef"].Properties["key"]
	if !key.admits(t, "") || !key.admits(t, "password") {
		t.Fatal("passwordSecretRef.key admits an empty key and a normal one")
	}
	for _, v := range []string{"foo/bar", ".", ".."} {
		if key.admits(t, v) {
			t.Errorf("passwordSecretRef.key admits %q", v)
		}
	}
}
