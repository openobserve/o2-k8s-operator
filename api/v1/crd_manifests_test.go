package v1

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"sigs.k8s.io/yaml"
)

// crdSchema is the part of an OpenAPI schema in manifests/01-*.crd.yaml the tests read
type crdSchema struct {
	Required    []string             `json:"required"`
	Properties  map[string]crdSchema `json:"properties"`
	Default     any                  `json:"default"`
	Validations []crdRule            `json:"x-kubernetes-validations"`
}

// crdRule is one CEL rule of a schema
type crdRule struct {
	Rule string `json:"rule"`
}

func (s crdSchema) hasRule(rule string) bool {
	return slices.ContainsFunc(s.Validations, func(r crdRule) bool { return r.Rule == rule })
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
