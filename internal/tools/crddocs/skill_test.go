package main

import (
	"archive/zip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// skillGroups are the kind groups the skill description must name; every CRD kind belongs to exactly one.
var skillGroups = map[string][]string{
	"config":     {"Config"},
	"alerting":   {"Alert", "AlertTemplate", "Destination", "CompositeAlert", "AnomalyAlert", "SLO", "Downtime", "PrometheusRuleBinding"},
	"data":       {"Stream", "Function", "Pipeline", "RegexPattern", "StreamPatternAssociation"},
	"dashboards": {"Dashboard", "Folder", "SavedView"},
	"synthetics": {"Synthetic", "StatusPage", "StatusPageDomain"},
	"on-call":    {"OncallTeam", "OncallOwnershipRule", "OncallRoutingConfig", "IncidentIntegration"},
	"org":        {"OrgSettings", "AlertCalibrationConfig"},
	"identity":   {"IngestionToken", "OpenObserveServiceAccount", "OpenObserveRole", "OpenObserveGroup"},
	"fleet":      {"FleetSettings", "FleetConfig", "Fleet", "FleetToken"},
}

// crdKinds returns the kind of every CRD in manifests/.
func crdKinds(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("../../../manifests/01-*.crd.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no CRDs: %v", err)
	}
	var out []string
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		crd := &CRD{}
		if err := yaml.Unmarshal(raw, crd); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		out = append(out, crd.Spec.Names.Kind)
	}
	return out
}

// skillDescription is the frontmatter description of SKILL.md.
func skillDescription(t *testing.T, skill string) string {
	t.Helper()
	if !strings.HasPrefix(skill, "---\n") {
		t.Fatal("SKILL.md has no frontmatter")
	}
	end := strings.Index(skill[4:], "\n---\n")
	var front struct {
		Description string `json:"description"`
	}
	if end < 0 || yaml.Unmarshal([]byte(skill[4:4+end]), &front) != nil || front.Description == "" {
		t.Fatal("SKILL.md frontmatter has no description")
	}
	return front.Description
}

func TestSkillNamesEveryKind(t *testing.T) {
	skill := readRepoFile(t, "skills/openobserve-k8s-operator/SKILL.md")
	desc := skillDescription(t, skill)
	if len(desc) > 1024 {
		t.Errorf("the skill description has %d characters; agents read at most 1024", len(desc))
	}
	grouped := map[string]string{}
	for group, kinds := range skillGroups {
		for _, k := range kinds {
			grouped[k] = group
		}
	}
	for _, kind := range crdKinds(t) {
		if _, ok := grouped[kind]; !ok {
			t.Errorf("kind %s is in no skill group; add it to skillGroups and to the SKILL.md description", kind)
		}
		if !strings.Contains(skill, "| `"+kind+"` |") {
			t.Errorf("kind %s is missing from the SKILL.md inventory table", kind)
		}
	}
	for group, kinds := range skillGroups {
		for _, k := range kinds {
			if !containsWord(desc, k) {
				t.Errorf("the skill description does not name %s of the %s group", k, group)
			}
		}
	}
}

// containsWord reports whether s holds word not as part of a longer identifier.
func containsWord(s, word string) bool {
	for i := strings.Index(s, word); i >= 0; {
		end := i + len(word)
		before := i == 0 || !isIdentChar(s[i-1])
		after := end == len(s) || !isIdentChar(s[end])
		if before && after {
			return true
		}
		next := strings.Index(s[i+1:], word)
		if next < 0 {
			return false
		}
		i += next + 1
	}
	return false
}

func isIdentChar(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func TestSkillZipHasSkillMDAtItsRoot(t *testing.T) {
	if _, err := exec.LookPath("zip"); err != nil {
		t.Skip("zip is not installed")
	}
	out := filepath.Join(t.TempDir(), "skill.zip")
	if msg, err := exec.Command("../../../scripts/skill-zip.sh", out).CombinedOutput(); err != nil {
		t.Fatalf("skill-zip.sh: %v: %s", err, msg)
	}
	r, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	names := map[string]bool{}
	for _, f := range r.File {
		names[f.Name] = true
	}
	for _, want := range []string{"SKILL.md", "README.md", "references/condition-reasons.md", "examples/org-kinds/01-org-settings.yaml"} {
		if !names[want] {
			t.Errorf("the skill zip has no %s at its root", want)
		}
	}
	for name := range names {
		if strings.HasPrefix(name, "openobserve-k8s-operator/") || strings.HasPrefix(name, "skills/") {
			t.Errorf("the skill zip nests %s under a directory; SKILL.md must be at the root", name)
		}
	}
}
