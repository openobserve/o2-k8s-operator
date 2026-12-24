package v1

import (
	"os"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestDestinationCRDHeadersFrom(t *testing.T) {
	field := loadCRDSchemas(t)["01-o2destinations.crd.yaml"].Properties["spec"].Properties["headersFrom"]
	if field.MaxItems == nil || *field.MaxItems != 64 || field.Items == nil {
		t.Fatalf("headersFrom is a list of at most 64: %+v", field)
	}
	item := *field.Items
	if !strings.Contains(strings.Join(item.Required, ","), "name") || !strings.Contains(strings.Join(item.Required, ","), "valueFrom") {
		t.Fatalf("name and valueFrom are required: %v", item.Required)
	}
	name, ref := item.Properties["name"], item.Properties["valueFrom"]
	for _, v := range []string{"Authorization", "X-Api-Key", "DD-API-KEY", "a!#$%&'*+-.^_`|~9"} {
		if !name.admits(t, v) {
			t.Errorf("header name %q is refused", v)
		}
	}
	for _, v := range []string{"", "X Key", "X:Key", "X\r\nY", "Ä", "a/b"} {
		if name.admits(t, v) {
			t.Errorf("header name %q is admitted", v)
		}
	}
	for _, v := range []string{"", "Upper", "a_b", "a."} {
		if ref.Properties["name"].admits(t, v) {
			t.Errorf("Secret name %q is admitted", v)
		}
	}
	for _, v := range []string{"", ".", "..", "a b", "a/b"} {
		if ref.Properties["key"].admits(t, v) {
			t.Errorf("Secret key %q is admitted", v)
		}
	}
	for _, v := range []string{"token", ".token", "a.b-c_D"} {
		if !ref.Properties["key"].admits(t, v) {
			t.Errorf("Secret key %q is refused", v)
		}
	}

	raw, err := os.ReadFile("../../manifests/01-o2destinations.crd.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var crd struct {
		Spec struct {
			Versions []struct {
				Schema struct {
					OpenAPIV3Schema struct {
						Properties struct {
							Spec struct {
								Properties struct {
									HeadersFrom struct {
										ListType string   `json:"x-kubernetes-list-type"`
										MapKeys  []string `json:"x-kubernetes-list-map-keys"`
									} `json:"headersFrom"`
								} `json:"properties"`
							} `json:"spec"`
						} `json:"properties"`
					} `json:"openAPIV3Schema"`
				} `json:"schema"`
			} `json:"versions"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(raw, &crd); err != nil {
		t.Fatal(err)
	}
	hf := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties.Spec.Properties.HeadersFrom
	if hf.ListType != "map" || strings.Join(hf.MapKeys, ",") != "name" {
		t.Fatalf("headersFrom is a map list keyed by name: %+v", hf)
	}
}
