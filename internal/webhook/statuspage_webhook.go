package webhook

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// statusPageImageLimit keeps a page's images, which live in the custom resource, well under etcd's object size limit.
const statusPageImageLimit = 256 * 1024

// statusPageImageEncodedLimit is the base64 length of statusPageImageLimit bytes, the CRD's maxLength for an image.
const statusPageImageEncodedLimit = (statusPageImageLimit + 2) / 3 * 4

// statusPageCheckLimit bounds each component's syntheticRefs and syntheticIds, as the CRD's maxItems does.
const statusPageCheckLimit = 100

// accentColorPattern is the server's rule for an accent color.
var accentColorPattern = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// hostnameLabel is one label of a hostname the server accepts.
var hostnameLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// base64Pattern is canonical standard base64 with no whitespace, the CRD's pattern for an image.
var base64Pattern = regexp.MustCompile(`^[A-Za-z0-9+/]*={0,2}$`)

// NewStatusPageValidator validates OpenObserveStatusPage resources.
func NewStatusPageValidator(c client.Client) *SpecValidator {
	return &SpecValidator{Client: c,
		newObject: func() client.Object { return &o2operator.OpenObserveStatusPage{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference) {
			p := o.(*o2operator.OpenObserveStatusPage)
			return p.Spec, p.Spec.ConfigRef
		},
		specErrors: func(o client.Object) []string {
			return statusPageSpecErrors(&o.(*o2operator.OpenObserveStatusPage).Spec)
		},
	}
}

// NewStatusPageDomainValidator validates OpenObserveStatusPageDomain resources.
func NewStatusPageDomainValidator(c client.Client) *SpecValidator {
	return &SpecValidator{Client: c,
		newObject: func() client.Object { return &o2operator.OpenObserveStatusPageDomain{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference) {
			d := o.(*o2operator.OpenObserveStatusPageDomain)
			return d.Spec, d.Spec.ConfigRef
		},
		specErrors: func(o client.Object) []string {
			return statusPageDomainSpecErrors(&o.(*o2operator.OpenObserveStatusPageDomain).Spec)
		},
		changeErrors: func(old, o client.Object) []string {
			was, now := old.(*o2operator.OpenObserveStatusPageDomain).Spec, o.(*o2operator.OpenObserveStatusPageDomain).Spec
			if was.Domain != now.Domain || was.StatusPageRef != now.StatusPageRef || was.StatusPageID != now.StatusPageID {
				return []string{"spec.domain, spec.statusPageRef and spec.statusPageId cannot change: a claim cannot move; create a new StatusPageDomain"}
			}
			return nil
		},
	}
}

// statusPageSpecErrors returns what OpenObserve or the operator refuses in a status page spec.
func statusPageSpecErrors(s *o2operator.OpenObserveStatusPageSpec) []string {
	var errs []string
	errs = append(errs, statusPageNameErrors("spec.name", s.Name)...)
	switch password := s.Visibility == "password"; {
	case password && (s.PasswordSecretRef == nil || s.PasswordSecretRef.Name == ""):
		errs = append(errs, "spec.passwordSecretRef: required when visibility is password")
	case !password && s.PasswordSecretRef != nil:
		errs = append(errs, "spec.passwordSecretRef: only applies when visibility is password")
	}
	if b := s.Branding; b != nil {
		if b.AccentColor != "" && !accentColorPattern.MatchString(b.AccentColor) {
			errs = append(errs, "spec.branding.accentColor: must be #RRGGBB")
		}
		errs = append(errs, statusPageImageErrors("spec.branding.logoImage", b.LogoImage)...)
		errs = append(errs, statusPageImageErrors("spec.branding.faviconImage", b.FaviconImage)...)
	}
	if s.ConfirmFailures < 0 || s.ConfirmFailures > 10 {
		errs = append(errs, "spec.confirmFailures: must be 1 to 10")
	}
	if s.ConfirmRecovery < 0 || s.ConfirmRecovery > 10 {
		errs = append(errs, "spec.confirmRecovery: must be 1 to 10")
	}
	if s.ConfirmAfterSecs != nil && *s.ConfirmAfterSecs < 0 {
		errs = append(errs, "spec.confirmAfterSecs: must not be negative")
	}
	errs = append(errs, statusPageComponentErrors(s.Components)...)
	return append(errs, placeholderErrors(openobserve.PlaceholderPaths(s))...)
}

// statusPageComponentErrors checks component names, which identify components across syncs, and their references.
func statusPageComponentErrors(comps []o2operator.StatusPageComponent) []string {
	var errs []string
	seen := map[string]bool{}
	for i, c := range comps {
		at := fmt.Sprintf("spec.components[%d]", i)
		errs = append(errs, statusPageNameErrors(at+".name", c.Name)...)
		if seen[c.Name] {
			errs = append(errs, fmt.Sprintf("%s.name: %q is used by another component; names keep each component's history, so they must be unique", at, c.Name))
		}
		seen[c.Name] = true
		if len(c.SyntheticRefs) > statusPageCheckLimit || len(c.SyntheticIDs) > statusPageCheckLimit {
			errs = append(errs, fmt.Sprintf("%s: at most %d syntheticRefs and %d syntheticIds", at, statusPageCheckLimit, statusPageCheckLimit))
			continue
		}
		refs := map[string]bool{}
		for _, ref := range c.SyntheticRefs {
			if msgs := validation.IsDNS1123Subdomain(ref); len(msgs) > 0 {
				errs = append(errs, fmt.Sprintf("%s.syntheticRefs: %q is not a Synthetic resource name: %s", at, ref, strings.Join(msgs, "; ")))
			}
			if refs[ref] {
				errs = append(errs, fmt.Sprintf("%s.syntheticRefs: %q is listed twice", at, ref))
			}
			refs[ref] = true
		}
		for _, id := range c.SyntheticIDs {
			if !openobserve.IsValidServerID(id) {
				errs = append(errs, fmt.Sprintf("%s.syntheticIds: %q is not a check ID: it must be printable ASCII with no spaces, and not . or ..", at, id))
			}
		}
	}
	return errs
}

// statusPageNameErrors refuses a blank or overlong name, and one with surrounding whitespace, which a server that trims
// names would store differently, so a lookup by the spec's name would miss the page and create another.
func statusPageNameErrors(field, name string) []string {
	switch {
	case strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 256:
		return []string{field + ": must be 1 to 256 characters and not blank"}
	case strings.TrimSpace(name) != name:
		return []string{field + ": must not start or end with whitespace"}
	}
	return nil
}

// statusPageImageErrors checks that an image is base64 and within the operator's size limit.
func statusPageImageErrors(field, v string) []string {
	if v == "" {
		return nil
	}
	if openobserve.IsSecretPlaceholder(v) {
		return nil
	}
	if len(v) > statusPageImageEncodedLimit {
		return []string{fmt.Sprintf("%s: at most %d KiB of image, %d base64 characters, is allowed", field, statusPageImageLimit/1024, statusPageImageEncodedLimit)}
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(v)
	// The decoder skips line breaks, so only a string that re-encodes to itself is the canonical form the CRD admits.
	if err != nil || !base64Pattern.MatchString(v) || base64.StdEncoding.EncodeToString(raw) != v {
		return []string{field + ": must be standard base64 on one line (the image file's bytes, without a data: prefix)"}
	}
	if len(raw) > statusPageImageLimit {
		return []string{fmt.Sprintf("%s: the image is %d KiB; at most %d KiB is allowed", field, (len(raw)+1023)/1024, statusPageImageLimit/1024)}
	}
	return nil
}

// statusPageDomainSpecErrors returns what OpenObserve or the operator refuses in a status page domain spec.
func statusPageDomainSpecErrors(s *o2operator.OpenObserveStatusPageDomainSpec) []string {
	var errs []string
	switch {
	case (s.StatusPageRef == "") == (s.StatusPageID == ""):
		errs = append(errs, "spec: set exactly one of statusPageRef and statusPageId")
	case s.StatusPageRef != "":
		if msgs := validation.IsDNS1123Subdomain(s.StatusPageRef); len(msgs) > 0 {
			errs = append(errs, fmt.Sprintf("spec.statusPageRef: %q is not a StatusPage resource name: %s", s.StatusPageRef, strings.Join(msgs, "; ")))
		}
	case !openobserve.IsValidServerID(s.StatusPageID):
		errs = append(errs, fmt.Sprintf("spec.statusPageId: %q is not a page ID: it must be printable ASCII with no spaces, and not . or ..", s.StatusPageID))
	}
	if msg := hostnameError(s.Domain); msg != "" {
		errs = append(errs, "spec.domain: "+msg)
	}
	return append(errs, placeholderErrors(openobserve.PlaceholderPaths(s))...)
}

// hostnameError says why OpenObserve would refuse a custom domain, or "" when it is acceptable.
func hostnameError(h string) string {
	switch {
	case h != strings.TrimSpace(h):
		return "must not have leading or trailing spaces"
	case h != strings.ToLower(h):
		return "must be lowercase"
	case strings.HasSuffix(h, "."):
		return "must not end with a dot"
	case !strings.Contains(h, "."):
		return "must have at least one dot, such as status.example.com"
	case len(h) > 253:
		return "must be at most 253 characters"
	}
	for _, label := range strings.Split(h, ".") {
		if !hostnameLabel.MatchString(label) {
			return fmt.Sprintf("label %q must be 1 to 63 letters, digits or inner hyphens", label)
		}
	}
	return ""
}
