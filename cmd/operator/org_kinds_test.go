package main

import (
	"os"
	"strings"
	"testing"

	o2controller "github.com/openobserve/o2-k8s-operator/v2/internal/controller"
)

func TestOrgKindSettings(t *testing.T) {
	cases := []struct {
		kinds, observe string
		want           []string
		observeOnly    bool
		bad            bool
	}{
		{"", "", nil, false, false},
		{"all", "true", o2controller.OrgKindNames, true, false},
		{"OrgSettings,FleetToken", "false", []string{"OrgSettings", "FleetToken"}, false, false},
		{"orgsettings", "", nil, false, true},
		{"OrgSettings", "yes", nil, false, true},
		{"Organization", "", nil, false, true},
	}
	for _, tc := range cases {
		got, observe, err := orgKindSettings(tc.kinds, tc.observe)
		if tc.bad {
			if err == nil {
				t.Errorf("%q/%q: want an error that stops the operator", tc.kinds, tc.observe)
			}
			continue
		}
		if err != nil || observe != tc.observeOnly || len(got) != len(tc.want) {
			t.Errorf("%q/%q = %v, %v, %v", tc.kinds, tc.observe, got, observe, err)
			continue
		}
		for _, k := range tc.want {
			if !got[k] {
				t.Errorf("%q: %s not enabled", tc.kinds, k)
			}
		}
	}
}

func TestOrgKindsMatchTheSettingAndTheWebhookManifest(t *testing.T) {
	if len(orgKinds) != len(o2controller.OrgKindNames) {
		t.Fatalf("%d org kinds set up, %d named by O2_ENABLE_ORG_KINDS", len(orgKinds), len(o2controller.OrgKindNames))
	}
	raw, err := os.ReadFile("../../manifests/04-webhook.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for i, k := range orgKinds {
		if k.name != o2controller.OrgKindNames[i] {
			t.Errorf("kind %d is %s, want %s", i, k.name, o2controller.OrgKindNames[i])
		}
		if !strings.Contains(string(raw), "path: "+k.path+"\n") {
			t.Errorf("%s: %s is not in manifests/04-webhook.yaml", k.name, k.path)
		}
		if k.newObject().GetObjectKind() == nil {
			t.Errorf("%s: no object", k.name)
		}
	}
}
