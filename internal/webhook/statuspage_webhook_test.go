package webhook

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

func validStatusPage() v1.OpenObserveStatusPageSpec {
	after := int64(60)
	return v1.OpenObserveStatusPageSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "Acme status", Visibility: "draft",
		Branding:        &v1.StatusPageBranding{AccentColor: "#1a2B3c", LogoImage: base64.StdEncoding.EncodeToString([]byte("png"))},
		ConfirmFailures: 2, ConfirmRecovery: 10, ConfirmAfterSecs: &after,
		Components: []v1.StatusPageComponent{{Name: "API", SyntheticRefs: []string{"api-health"}}, {Name: "Web", SyntheticIDs: []string{"2zK1"}}}}
}

func TestStatusPageSpecRules(t *testing.T) {
	if errs := statusPageSpecErrors(ptr(validStatusPage())); len(errs) > 0 {
		t.Fatalf("a valid spec is refused: %v", errs)
	}
	big := base64.StdEncoding.EncodeToString(make([]byte, statusPageImageLimit+1))
	for _, tc := range []struct {
		name   string
		mutate func(*v1.OpenObserveStatusPageSpec)
		want   string
	}{
		{"blank name", func(s *v1.OpenObserveStatusPageSpec) { s.Name = "  " }, "spec.name"},
		{"long name", func(s *v1.OpenObserveStatusPageSpec) { s.Name = strings.Repeat("x", 257) }, "spec.name"},
		{"blank component", func(s *v1.OpenObserveStatusPageSpec) { s.Components[0].Name = " " }, "spec.components[0].name"},
		{"name with a trailing space", func(s *v1.OpenObserveStatusPageSpec) { s.Name = "Status " }, "spec.name: must not start or end with whitespace"},
		{"name with a leading tab", func(s *v1.OpenObserveStatusPageSpec) { s.Name = "\tStatus" }, "spec.name: must not start or end with whitespace"},
		{"component with surrounding space", func(s *v1.OpenObserveStatusPageSpec) { s.Components[1].Name = " Web" },
			"spec.components[1].name: must not start or end with whitespace"},
		{"long component", func(s *v1.OpenObserveStatusPageSpec) { s.Components[1].Name = strings.Repeat("x", 257) }, "spec.components[1].name"},
		{"duplicate component", func(s *v1.OpenObserveStatusPageSpec) { s.Components[1].Name = "API" }, "used by another component"},
		{"accent color", func(s *v1.OpenObserveStatusPageSpec) { s.Branding.AccentColor = "red" }, "spec.branding.accentColor"},
		{"confirm failures", func(s *v1.OpenObserveStatusPageSpec) { s.ConfirmFailures = 11 }, "spec.confirmFailures"},
		{"confirm recovery", func(s *v1.OpenObserveStatusPageSpec) { s.ConfirmRecovery = -1 }, "spec.confirmRecovery"},
		{"negative delay", func(s *v1.OpenObserveStatusPageSpec) { n := int64(-1); s.ConfirmAfterSecs = &n }, "spec.confirmAfterSecs"},
		{"password without Secret", func(s *v1.OpenObserveStatusPageSpec) { s.Visibility = "password" }, "required when visibility is password"},
		{"Secret without password", func(s *v1.OpenObserveStatusPageSpec) {
			s.PasswordSecretRef = &v1.StatusPageSecretKeyRef{Name: "pw"}
		}, "only applies when visibility is password"},
		{"logo not base64", func(s *v1.OpenObserveStatusPageSpec) { s.Branding.LogoImage = "data:image/png;base64,AAAA" }, "spec.branding.logoImage"},
		{"favicon too big", func(s *v1.OpenObserveStatusPageSpec) { s.Branding.FaviconImage = big }, "at most 256 KiB"},
		{"export placeholder", func(s *v1.OpenObserveStatusPageSpec) { s.Description = openobserve.SecretPlaceholder }, openobserve.SecretPlaceholder},
		{"bad synthetic ref", func(s *v1.OpenObserveStatusPageSpec) { s.Components[0].SyntheticRefs = []string{"Not_A_Name"} }, "syntheticRefs"},
		// S4: a repeated reference only multiplies the reads a reconcile makes.
		{"synthetic ref listed twice", func(s *v1.OpenObserveStatusPageSpec) {
			s.Components[0].SyntheticRefs = []string{"api-health", "api-health"}
		}, `"api-health" is listed twice`},
		{"empty synthetic id", func(s *v1.OpenObserveStatusPageSpec) { s.Components[1].SyntheticIDs = []string{""} }, "syntheticIds"},
		{"synthetic id with a space", func(s *v1.OpenObserveStatusPageSpec) { s.Components[1].SyntheticIDs = []string{" K1"} }, "syntheticIds"},
		{"synthetic id with a Unicode space", func(s *v1.OpenObserveStatusPageSpec) { s.Components[1].SyntheticIDs = []string{"K\u00a01"} }, "syntheticIds"},
		// DP-33: a dot segment would address another route once a path is normalized.
		{"synthetic id ..", func(s *v1.OpenObserveStatusPageSpec) { s.Components[1].SyntheticIDs = []string{".."} }, "syntheticIds"},
		// DP-34: the decoder skips line breaks, so a padded string must not stand for a small image.
		{"logo padded with newlines", func(s *v1.OpenObserveStatusPageSpec) { s.Branding.LogoImage = strings.Repeat("\n", 400000) + "AA==" }, "spec.branding.logoImage"},
		{"logo with a line break", func(s *v1.OpenObserveStatusPageSpec) { s.Branding.LogoImage = "cG5n\ncG5n" }, "one line"},
		{"logo over the encoded limit", func(s *v1.OpenObserveStatusPageSpec) {
			s.Branding.LogoImage = strings.Repeat("A", statusPageImageEncodedLimit+4)
		}, "base64 characters"},
		// DP-35: each check array is bounded, as the CRD's maxItems is.
		{"too many synthetic ids", func(s *v1.OpenObserveStatusPageSpec) {
			ids := make([]string, statusPageCheckLimit+1)
			for i := range ids {
				ids[i] = "K" + strings.Repeat("1", i+1)
			}
			s.Components[1].SyntheticIDs = ids
		}, "at most 100"},
	} {
		s := validStatusPage()
		s.Components = append([]v1.StatusPageComponent(nil), s.Components...)
		b := *s.Branding
		s.Branding = &b
		tc.mutate(&s)
		if errs := statusPageSpecErrors(&s); !strings.Contains(strings.Join(errs, "\n"), tc.want) {
			t.Fatalf("%s: errors %v do not mention %q", tc.name, errs, tc.want)
		}
	}
	s := validStatusPage()
	s.Visibility, s.PasswordSecretRef = "password", &v1.StatusPageSecretKeyRef{Name: "pw", Key: "password"}
	if errs := statusPageSpecErrors(&s); len(errs) > 0 {
		t.Fatalf("a password page with its Secret is valid: %v", errs)
	}
}

func TestStatusPageDomainSpecRules(t *testing.T) {
	valid := v1.OpenObserveStatusPageDomainSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, StatusPageRef: "public-status", Domain: "status.acme.com"}
	if errs := statusPageDomainSpecErrors(&valid); len(errs) > 0 {
		t.Fatalf("a valid spec is refused: %v", errs)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*v1.OpenObserveStatusPageDomainSpec)
		want   string
	}{
		{"both page fields", func(s *v1.OpenObserveStatusPageDomainSpec) { s.StatusPageID = "2zL9" }, "exactly one"},
		{"no page", func(s *v1.OpenObserveStatusPageDomainSpec) { s.StatusPageRef = "" }, "exactly one"},
		{"bad ref", func(s *v1.OpenObserveStatusPageDomainSpec) { s.StatusPageRef = "Public_Status" }, "spec.statusPageRef"},
		{"page id ..", func(s *v1.OpenObserveStatusPageDomainSpec) { s.StatusPageRef, s.StatusPageID = "", ".." }, "spec.statusPageId"},
		{"page id .", func(s *v1.OpenObserveStatusPageDomainSpec) { s.StatusPageRef, s.StatusPageID = "", "." }, "spec.statusPageId"},
		{"uppercase", func(s *v1.OpenObserveStatusPageDomainSpec) { s.Domain = "Status.acme.com" }, "lowercase"},
		{"spaces", func(s *v1.OpenObserveStatusPageDomainSpec) { s.Domain = " status.acme.com" }, "spaces"},
		{"trailing dot", func(s *v1.OpenObserveStatusPageDomainSpec) { s.Domain = "status.acme.com." }, "dot"},
		{"no dot", func(s *v1.OpenObserveStatusPageDomainSpec) { s.Domain = "localhost" }, "at least one dot"},
		{"too long", func(s *v1.OpenObserveStatusPageDomainSpec) { s.Domain = strings.Repeat("a.", 127) + "com" }, "253"},
		{"underscore", func(s *v1.OpenObserveStatusPageDomainSpec) { s.Domain = "o2e2e_1.acme.com" }, "label"},
		{"leading hyphen", func(s *v1.OpenObserveStatusPageDomainSpec) { s.Domain = "-x.acme.com" }, "label"},
		{"long label", func(s *v1.OpenObserveStatusPageDomainSpec) { s.Domain = strings.Repeat("a", 64) + ".com" }, "label"},
		{"empty label", func(s *v1.OpenObserveStatusPageDomainSpec) { s.Domain = "a..com" }, "label"},
	} {
		s := valid
		tc.mutate(&s)
		if errs := statusPageDomainSpecErrors(&s); !strings.Contains(strings.Join(errs, "\n"), tc.want) {
			t.Fatalf("%s: errors %v do not mention %q", tc.name, errs, tc.want)
		}
	}
	for _, ok := range []string{"o2e2e-1766400000-ab12.o2e2e.invalid", "x.y", "a-b.example.co.uk"} {
		s := valid
		s.Domain = ok
		if errs := statusPageDomainSpecErrors(&s); len(errs) > 0 {
			t.Fatalf("%s is a valid hostname: %v", ok, errs)
		}
	}
}

func TestStatusPageNamesAreCountedInCharacters(t *testing.T) {
	s := validStatusPage()
	s.Name = strings.Repeat("状", 90)
	s.Components = []v1.StatusPageComponent{{Name: strings.Repeat("态", 256)}}
	if errs := statusPageSpecErrors(&s); len(errs) > 0 {
		t.Fatalf("names within 256 characters are admitted whatever their bytes: %v", errs)
	}
	s.Name = strings.Repeat("状", 257)
	if errs := statusPageSpecErrors(&s); !strings.Contains(strings.Join(errs, "\n"), "spec.name") {
		t.Fatalf("257 characters are refused: %v", errs)
	}
}

func TestStatusPageDomainRefusesABlankPageID(t *testing.T) {
	for _, id := range []string{"   ", " P1", "P1 ", "P 1", "\u00a0", "P\u00a01", "\u2003", "\v", "P\x851", "Pé"} {
		s := v1.OpenObserveStatusPageDomainSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, StatusPageID: id, Domain: "status.acme.com"}
		if errs := statusPageDomainSpecErrors(&s); !strings.Contains(strings.Join(errs, "\n"), "spec.statusPageId") {
			t.Fatalf("%q: an unusable page ID must be refused before it becomes immutable, got %v", id, errs)
		}
	}
}

func TestStatusPageDomainCannotMove(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	v := NewStatusPageDomainValidator(inUseFixture(t))
	_ = v.InjectDecoder(admission.NewDecoder(scheme))
	domain := func(host, ref string) *v1.OpenObserveStatusPageDomain {
		return &v1.OpenObserveStatusPageDomain{ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "ns"},
			Spec: v1.OpenObserveStatusPageDomainSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, StatusPageRef: ref, Domain: host}}
	}
	old := domain("status.acme.com", "page")
	if resp := v.Handle(context.Background(), identityRequest(t, admissionv1.Create, old, nil)); !resp.Allowed {
		t.Fatalf("a valid domain is admitted, got %v", resp.Result)
	}
	for _, now := range []*v1.OpenObserveStatusPageDomain{domain("www.acme.com", "page"), domain("status.acme.com", "other")} {
		resp := v.Handle(context.Background(), identityRequest(t, admissionv1.Update, now, old))
		if resp.Allowed || !strings.Contains(resp.Result.Message, "cannot change") {
			t.Fatalf("a claim cannot move, got %v", resp.Result)
		}
	}
	adopt := domain("status.acme.com", "page")
	adopt.Spec.Adopt = true
	if resp := v.Handle(context.Background(), identityRequest(t, admissionv1.Update, adopt, old)); !resp.Allowed {
		t.Fatalf("adopt may change, got %v", resp.Result)
	}
}

func TestStatusPageValidatorAdmits(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	v := NewStatusPageValidator(inUseFixture(t))
	_ = v.InjectDecoder(admission.NewDecoder(scheme))
	page := &v1.OpenObserveStatusPage{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"}, Spec: validStatusPage()}
	if resp := v.Handle(context.Background(), identityRequest(t, admissionv1.Create, page, nil)); !resp.Allowed {
		t.Fatalf("a valid page is admitted, got %v", resp.Result)
	}
	page.Spec.Branding.AccentColor = "blue"
	if resp := v.Handle(context.Background(), identityRequest(t, admissionv1.Create, page, nil)); resp.Allowed {
		t.Fatal("an invalid page is refused")
	}
}
