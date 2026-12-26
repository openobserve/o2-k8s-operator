package main

import (
	"os"
	"strings"
	"testing"
)

// readRepoFile returns a file of the repository, relative to its root.
func readRepoFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile("../../../" + path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// paragraph returns the blank-line separated paragraph of doc that holds marker, joined into one line.
func paragraph(t *testing.T, doc, marker string) string {
	t.Helper()
	for _, p := range strings.Split(doc, "\n\n") {
		if strings.Contains(p, marker) {
			return strings.Join(strings.Fields(p), " ")
		}
	}
	t.Fatalf("no paragraph holds %q", marker)
	return ""
}

func TestDriftGuideDoesNotPromiseToKeepUnsetStatusPageFields(t *testing.T) {
	for _, path := range []string{"templates/guides/configuration.md.tmpl", "docs/guides/configuration.md"} {
		p := paragraph(t, readRepoFile(t, path), "Fields the spec leaves unset are read back and kept")
		keep := p[:strings.Index(p, "Fields the spec leaves unset are read back and kept")]
		if strings.Contains(keep, "status page") {
			t.Errorf("%s: status pages are listed among the kinds whose unset fields are kept: %s", path, p)
		}
		for _, want := range []string{"`StatusPage`", "default", "deleted", "`confirmAfterSecs`"} {
			if !strings.Contains(p, want) {
				t.Errorf("%s: the drift paragraph does not say how a StatusPage is written (%s): %s", path, want, p)
			}
		}
	}
}

func TestDomainExistsGuidanceSeparatesAnotherPagesClaim(t *testing.T) {
	for _, path := range []string{"skills/openobserve-k8s-operator/references/errors.md", "templates/resources/status_page_domain.md.tmpl",
		"docs/resources/status_page_domain.md"} {
		if item := listItem(readRepoFile(t, path), "`DomainExists`"); !strings.Contains(item, "another page") || !strings.Contains(item, "cannot move") {
			t.Errorf("%s: DomainExists must say adoption cannot move another page's claim: %s", path, item)
		}
	}
}

// listItem returns the table row or list item of doc that mentions marker, joined into one line.
func listItem(doc, marker string) string {
	lines := strings.Split(doc, "\n")
	for i, l := range lines {
		if !strings.Contains(l, marker) {
			continue
		}
		start, end := i, i+1
		for start > 0 && !strings.HasPrefix(lines[start], "- ") && !strings.HasPrefix(lines[start], "|") && strings.TrimSpace(lines[start-1]) != "" {
			start--
		}
		for end < len(lines) && strings.HasPrefix(lines[end], "  ") {
			end++
		}
		return strings.Join(strings.Fields(strings.Join(lines[start:end], " ")), " ")
	}
	return ""
}

func TestPasswordSecretCheckIsDocumented(t *testing.T) {
	for _, tc := range []struct{ path, marker string }{
		{"templates/guides/configuration.md.tmpl", "passwordSecretRef"},
		{"docs/guides/configuration.md", "passwordSecretRef"},
		{"templates/resources/status_page.md.tmpl", "every 2 minutes"},
		{"manifests/01-o2statuspages.crd.yaml", "every 2 minutes"},
	} {
		doc := readRepoFile(t, tc.path)
		if !strings.Contains(doc, tc.marker) || !strings.Contains(doc, "2 minutes") || !strings.Contains(doc, "RESYNC_INTERVAL_SECONDS") && !strings.HasSuffix(tc.path, ".yaml") {
			t.Errorf("%s does not say a password Secret is reread every 2 minutes whatever RESYNC_INTERVAL_SECONDS is", tc.path)
		}
	}
	for _, path := range []string{"skills/openobserve-k8s-operator/references/errors.md", "templates/resources/status_page.md.tmpl"} {
		if item := listItem(readRepoFile(t, path), "`StatusPageExists`"); !strings.Contains(item, "could not record") {
			t.Errorf("%s: StatusPageExists does not say the page may be this resource's own unrecorded create: %s", path, item)
		}
	}
	if item := listItem(readRepoFile(t, "skills/openobserve-k8s-operator/references/errors.md"), "`DomainExists`"); !strings.Contains(item, "could not record") {
		t.Errorf("errors.md: DomainExists does not say the claim may be this resource's own: %s", item)
	}
}

func TestPasswordCheckDocsQualifyFailingPages(t *testing.T) {
	for _, path := range []string{"templates/resources/status_page.md.tmpl", "docs/resources/status_page.md", "templates/guides/configuration.md.tmpl",
		"manifests/01-o2statuspages.crd.yaml"} {
		doc := readRepoFile(t, path)
		if !strings.Contains(doc, "backoff") || !strings.Contains(doc, "synced or blocked") {
			t.Errorf("%s: the 2-minute check is stated for synced or blocked pages, with a failed sync retried with backoff", path)
		}
	}
}

func TestQuietRetryIsDocumentedWithItsBound(t *testing.T) {
	// #39: the bound is a time window from 2.2.0, so the docs and this release's CHANGELOG entry must say 90 seconds.
	for _, path := range []string{"templates/resources/status_page.md.tmpl", "docs/resources/status_page.md"} {
		doc := strings.Join(strings.Fields(readRepoFile(t, path)), " ")
		for _, want := range []string{"CheckRetrying", "90 seconds after the first failure in a row", "rejected credentials"} {
			if !strings.Contains(doc, want) {
				t.Errorf("%s: the quiet retry of a synced page is not documented with %q", path, want)
			}
		}
	}
	changelog := readRepoFile(t, "CHANGELOG.md")
	start := strings.Index(changelog, "## [2.2.0]")
	end := strings.Index(changelog[start+1:], "\n## [")
	if start < 0 || end < 0 {
		t.Fatal("CHANGELOG.md has no 2.2.0 section")
	}
	if entry := strings.Join(strings.Fields(changelog[start:start+1+end]), " "); !strings.Contains(entry, "90 seconds after the first failure in a row") {
		t.Error("the 2.2.0 CHANGELOG entry does not give the quiet retry's 90-second bound")
	}
}

func TestQueryValidationDocsSayAnAlertIsRefusedDuringAnOutage(t *testing.T) {
	for _, path := range []string{"templates/resources/alert.md.tmpl", "docs/resources/alert.md", "templates/guides/live-status.md.tmpl",
		"docs/guides/live-status.md", "skills/openobserve-k8s-operator/SKILL.md", "skills/openobserve-k8s-operator/references/alerts.md",
		"manifests/02-configmap.yaml", "manifests/install.yaml"} {
		doc := strings.Join(strings.Fields(readRepoFile(t, path)), " ")
		if !strings.Contains(doc, "while OpenObserve is down an Alert is refused before its query is checked") {
			t.Errorf("%s does not say that the alert webhook's earlier checks refuse an Alert while OpenObserve is down", path)
		}
		for _, wrong := range []string{"an unreachable server only warns", "An unreachable server,", "A server it cannot ask", "an unreachable server or"} {
			if strings.Contains(doc, wrong) {
				t.Errorf("%s still says %q, which holds only for the query check itself", path, wrong)
			}
		}
	}
}
