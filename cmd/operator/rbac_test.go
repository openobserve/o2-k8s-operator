package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/yaml"
)

// rbacDoc is the part of an RBAC object the tests read
type rbacDoc struct {
	Kind     string                `json:"kind"`
	Metadata struct{ Name string } `json:"metadata"`
	Rules    []rbacv1.PolicyRule   `json:"rules"`
	RoleRef  rbacv1.RoleRef        `json:"roleRef"`
}

// loadDoc returns the object of kind and name in manifests/02-rbac.yaml
func loadDoc(t *testing.T, kind, name string) rbacDoc {
	t.Helper()
	raw, err := os.ReadFile("../../manifests/02-rbac.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range strings.Split(string(raw), "\n---\n") {
		var obj rbacDoc
		if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
			t.Fatal(err)
		}
		if obj.Kind == kind && obj.Metadata.Name == name {
			return obj
		}
	}
	t.Fatalf("no %s %s in 02-rbac.yaml", kind, name)
	return rbacDoc{}
}

// loadRules returns the rules of the named role in manifests/02-rbac.yaml
func loadRules(t *testing.T, kind, name string) []rbacv1.PolicyRule {
	t.Helper()
	return loadDoc(t, kind, name).Rules
}

func TestClusterRoleIsLeastPrivilege(t *testing.T) {
	allowed := map[string]string{
		"openobserve.ai/*":                      "get,list,watch,update",
		"openobserve.ai/*/status":               "update",
		"openobserve.ai/*/finalizers":           "update",
		"/secrets":                              "get",
		"/namespaces":                           "get|list",
		"monitoring.coreos.com/prometheusrules": "get,list,watch",
		"/events":                               "create,patch",
	}
	for _, rule := range loadRules(t, "ClusterRole", "openobserve-operator") {
		verbs := strings.Join(rule.Verbs, ",")
		for _, group := range rule.APIGroups {
			for _, res := range rule.Resources {
				key := group + "/" + res
				if group == "openobserve.ai" {
					key = group + "/*"
					if i := strings.Index(res, "/"); i >= 0 {
						key += res[i:]
					}
				}
				want, ok := allowed[key]
				if !ok {
					t.Errorf("unexpected permission on %s", key)
					continue
				}
				if !strings.Contains("|"+want+"|", "|"+verbs+"|") {
					t.Errorf("%s has verbs %s, want %s", key, verbs, want)
				}
			}
		}
		if len(rule.ResourceNames) == 0 && strings.Contains(verbs, "get") && len(rule.Resources) == 1 && rule.Resources[0] == "namespaces" {
			t.Error("namespace get must be limited to kube-system")
		}
	}
}

func TestLeaderElectionRoleOnlyLeases(t *testing.T) {
	for _, rule := range loadRules(t, "Role", "openobserve-operator-leader-election") {
		if strings.Join(rule.APIGroups, ",") != "coordination.k8s.io" || strings.Join(rule.Resources, ",") != "leases" {
			t.Errorf("unexpected leader-election permission %+v", rule)
		}
	}
}

func TestSecretsReadIsItsOwnClusterRole(t *testing.T) {
	rules := loadRules(t, "ClusterRole", "openobserve-operator-secrets")
	if len(rules) != 1 || strings.Join(rules[0].Resources, ",") != "secrets" || strings.Join(rules[0].Verbs, ",") != "get" {
		t.Fatalf("openobserve-operator-secrets must grant only get on secrets, got %+v", rules)
	}
	binding := loadDoc(t, "ClusterRoleBinding", "openobserve-operator-secrets")
	if binding.RoleRef.Name != "openobserve-operator-secrets" {
		t.Fatalf("the default binding must use openobserve-operator-secrets, got %+v", binding.RoleRef)
	}
}

func TestSecretsWriteIsUnboundUnlessOptedIn(t *testing.T) {
	rules := loadRules(t, "ClusterRole", "openobserve-operator-secrets-write")
	if len(rules) != 1 || strings.Join(rules[0].Resources, ",") != "secrets" || strings.Join(rules[0].Verbs, ",") != "create,update" {
		t.Fatalf("openobserve-operator-secrets-write must grant only create and update on secrets, got %+v", rules)
	}
	raw, err := os.ReadFile("../../manifests/02-rbac.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range strings.Split(string(raw), "\n---\n") {
		var obj rbacDoc
		if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(obj.Kind, "Binding") && obj.RoleRef.Name == "openobserve-operator-secrets-write" {
			t.Fatalf("02-rbac.yaml must not bind openobserve-operator-secrets-write; it is opt-in (06-secrets-write.yaml)")
		}
	}
	raw, err = os.ReadFile("../../manifests/06-secrets-write.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var binding rbacDoc
	if err := yaml.Unmarshal(raw, &binding); err != nil || binding.Kind != "ClusterRoleBinding" || binding.RoleRef.Name != "openobserve-operator-secrets-write" {
		t.Fatalf("06-secrets-write.yaml must bind openobserve-operator-secrets-write, got %+v (%v)", binding, err)
	}
}

func TestEveryKindIsGrantedWithStatusAndFinalizers(t *testing.T) {
	files, err := filepath.Glob("../../manifests/01-*.crd.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no CRDs found: %v", err)
	}
	granted := map[string]string{}
	for _, rule := range loadRules(t, "ClusterRole", "openobserve-operator") {
		for _, res := range rule.Resources {
			if strings.Join(rule.APIGroups, ",") == "openobserve.ai" {
				granted[res] = strings.Join(rule.Verbs, ",")
			}
		}
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var crd struct {
			Spec struct {
				Names struct{ Plural string } `json:"names"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal(raw, &crd); err != nil {
			t.Fatal(err)
		}
		p := crd.Spec.Names.Plural
		want := map[string]string{p: "get,list,watch,update", p + "/status": "update", p + "/finalizers": "update"}
		for res, verbs := range want {
			if granted[res] != verbs {
				t.Errorf("%s: %s is granted %q, want %q", filepath.Base(f), res, granted[res], verbs)
			}
		}
	}
}
