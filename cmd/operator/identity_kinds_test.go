package main

import (
	"strings"
	"testing"
)

func TestIdentityKindsAreOffByDefault(t *testing.T) {
	t.Setenv("O2_ENABLE_IDENTITY_KINDS", "")
	got, err := identityKindsFromEnv()
	if err != nil || len(got) != 0 {
		t.Fatalf("unset must enable nothing: %v %v", got, err)
	}
}

func TestIdentityKindsAllAndListsAreRead(t *testing.T) {
	for value, want := range map[string]string{
		"all":            "IngestionToken,OpenObserveGroup,OpenObserveRole,OpenObserveServiceAccount",
		" ALL ":          "IngestionToken,OpenObserveGroup,OpenObserveRole,OpenObserveServiceAccount",
		"IngestionToken": "IngestionToken",
		"IngestionToken, OpenObserveServiceAccount": "IngestionToken,OpenObserveServiceAccount",
		"OpenObserveRole,OpenObserveGroup,":         "",
	} {
		t.Setenv("O2_ENABLE_IDENTITY_KINDS", value)
		got, err := identityKindsFromEnv()
		if want == "" {
			if err == nil {
				t.Errorf("%q: a trailing comma names an empty kind and must be refused", value)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", value, err)
			continue
		}
		var names []string
		for _, k := range []string{"IngestionToken", "OpenObserveGroup", "OpenObserveRole", "OpenObserveServiceAccount"} {
			if got[k] {
				names = append(names, k)
			}
		}
		if strings.Join(names, ",") != want {
			t.Errorf("%q enabled %v, want %s", value, names, want)
		}
	}
}

func TestIdentityKindsRefuseAnUnknownValue(t *testing.T) {
	for _, value := range []string{"true", "yes", "ingestiontoken", "Role", "IngestionToken,Users"} {
		t.Setenv("O2_ENABLE_IDENTITY_KINDS", value)
		if _, err := identityKindsFromEnv(); err == nil || !strings.Contains(err.Error(), "O2_ENABLE_IDENTITY_KINDS") {
			t.Errorf("%q must be refused with a message naming the setting, got %v", value, err)
		}
	}
}
