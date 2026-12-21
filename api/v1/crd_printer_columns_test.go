package v1

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// columnSchema is the part of an OpenAPI schema a printer column's JSONPath resolves through
type columnSchema struct {
	Type       string                  `json:"type"`
	Properties map[string]columnSchema `json:"properties"`
	Items      *columnSchema           `json:"items"`
}

// columnStep is one ".field" of a JSONPath, with an optional "[...]" subscript
var columnStep = regexp.MustCompile(`^\.([A-Za-z0-9_-]+)(\[[^\]]*\])?`)

// columnTypes maps a printer column type to the schema types it may display
var columnTypes = map[string][]string{
	"string":  {"string"},
	"date":    {"string"},
	"boolean": {"boolean"},
	"integer": {"integer"},
	"number":  {"number", "integer"},
}

// resolveColumn returns the schema type path selects, or why it does not select one scalar
func resolveColumn(root columnSchema, path string) (string, string) {
	s := root
	for rest := path; rest != ""; {
		m := columnStep.FindStringSubmatch(rest)
		if m == nil {
			return "", "unsupported JSONPath " + path
		}
		rest = rest[len(m[0]):]
		next, ok := s.Properties[m[1]]
		if !ok {
			return "", "no field " + m[1] + " in the schema"
		}
		s = next
		switch sub := m[2]; {
		case sub == "":
		case sub == "[*]":
			// The API server prints only the first match, so a wildcard can never show a count or a list.
			return "", "selects every element of " + m[1] + ", not one value"
		case s.Items == nil:
			return "", m[1] + " is not an array"
		default:
			s = *s.Items
		}
	}
	return s.Type, ""
}

// The API server renders a printer column only from one scalar of the declared type; anything else prints <none>.
func TestCRDPrinterColumnsSelectOneValueOfTheirType(t *testing.T) {
	files, err := filepath.Glob("../../manifests/01-*.crd.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no CRDs in manifests/: %v", err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var crd struct {
			Spec struct {
				Versions []struct {
					Name   string `json:"name"`
					Schema struct {
						OpenAPIV3Schema columnSchema `json:"openAPIV3Schema"`
					} `json:"schema"`
					Columns []struct {
						Name     string `json:"name"`
						Type     string `json:"type"`
						JSONPath string `json:"jsonPath"`
					} `json:"additionalPrinterColumns"`
				} `json:"versions"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal(raw, &crd); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for _, v := range crd.Spec.Versions {
			for _, c := range v.Columns {
				if strings.HasPrefix(c.JSONPath, ".metadata.") {
					continue
				}
				got, why := resolveColumn(v.Schema.OpenAPIV3Schema, c.JSONPath)
				if why != "" {
					t.Errorf("%s %s: column %s (%s): %s", filepath.Base(f), v.Name, c.Name, c.JSONPath, why)
					continue
				}
				if want := columnTypes[c.Type]; !slices.Contains(want, got) {
					t.Errorf("%s %s: column %s is %s but %s is %s", filepath.Base(f), v.Name, c.Name, c.Type, c.JSONPath, got)
				}
			}
		}
	}
}
