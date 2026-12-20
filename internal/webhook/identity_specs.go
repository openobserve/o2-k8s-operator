package webhook

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
)

// identityConsentAnnotation on a Config lists the org-wide kind groups its credential owner allows; identity kinds need "identity".
const identityConsentAnnotation = "openobserve.ai/org-wide-kinds"

var (
	identityNamePattern  = regexp.MustCompile(`^[a-zA-Z0-9_]+$`)
	identityTokenPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	identityPermissions  = map[string]bool{"AllowAll": true, "AllowGet": true, "AllowList": true, "AllowPost": true, "AllowPut": true, "AllowDelete": true}
	// identityStandardRoles are OpenObserve's built-in roles, which a custom role may not be named after (any case).
	identityStandardRoles = map[string]bool{"root": true, "admin": true, "editor": true, "viewer": true, "user": true, "service_account": true, "sre_agent": true}
)

// IdentityValidator gates an org-wide identity kind: off unless enabled, and only for Configs whose owner consented.
type IdentityValidator struct {
	*SpecValidator
	kind    string
	enabled bool
	// email returns the service account email a spec names, checked against the Config's own account; nil for other kinds.
	email func(client.Object) string
}

// Handle refuses CREATE and spec-changing UPDATE of a disabled kind or without consent; metadata-only updates and DELETE pass.
func (v *IdentityValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	if v.decoder == nil {
		return admission.Errored(http.StatusInternalServerError, fmt.Errorf("decoder not initialized"))
	}
	if req.Operation != "CREATE" && req.Operation != "UPDATE" {
		return admission.Allowed("")
	}
	obj := v.newObject()
	if err := v.decoder.Decode(req, obj); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if !obj.GetDeletionTimestamp().IsZero() {
		return admission.Allowed("")
	}
	spec, ref := v.parts(obj)
	if req.Operation == "UPDATE" {
		old := v.newObject()
		if err := v.decoder.DecodeRaw(req.OldObject, old); err == nil {
			if oldSpec, _ := v.parts(old); equality.Semantic.DeepEqual(oldSpec, spec) {
				return admission.Allowed("")
			}
		}
	}
	if !v.enabled {
		return admission.Denied(identityKindDisabledMessage(v.kind))
	}
	config, err := configref.Get(ctx, v.Client, ref, obj.GetNamespace())
	if err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	if !identityConsentGiven(config.Annotations[identityConsentAnnotation]) {
		return admission.Denied(fmt.Sprintf("%s is an org-wide kind: Config %s/%s does not allow it; its owner adds \"identity\" to the annotation %s",
			v.kind, config.Namespace, config.Name, identityConsentAnnotation))
	}
	if v.email != nil {
		creds, err := configref.ReadCredentials(ctx, v.Client, config)
		if err != nil {
			return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
		}
		if strings.EqualFold(strings.TrimSpace(creds.Username), strings.TrimSpace(v.email(obj))) {
			return admission.Denied(fmt.Sprintf("SelfReference: %s is the account of Config %s; the operator never manages the account it signs in with",
				v.email(obj), config.Name))
		}
	}
	return v.SpecValidator.Handle(ctx, req)
}

// InjectDecoder injects the decoder
func (v *IdentityValidator) InjectDecoder(d admission.Decoder) error {
	return v.SpecValidator.InjectDecoder(d)
}

// NewIngestionTokenValidator validates IngestionToken resources; enabled is whether O2_ENABLE_IDENTITY_KINDS turns the kind on.
func NewIngestionTokenValidator(c client.Client, enabled bool) *IdentityValidator {
	return &IdentityValidator{kind: "IngestionToken", enabled: enabled, SpecValidator: &SpecValidator{Client: c,
		newObject: func() client.Object { return &o2operator.OpenObserveIngestionToken{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference) {
			t := o.(*o2operator.OpenObserveIngestionToken)
			return t.Spec, t.Spec.ConfigRef
		},
		specErrors: func(o client.Object) []string {
			return ingestionTokenSpecErrors(&o.(*o2operator.OpenObserveIngestionToken).Spec)
		},
		changeErrors: func(old, o client.Object) []string {
			a, b := old.(*o2operator.OpenObserveIngestionToken).Spec, o.(*o2operator.OpenObserveIngestionToken).Spec
			var errs []string
			if a.Name != b.Name {
				errs = append(errs, "spec.name: cannot be changed; OpenObserve cannot rename or delete a token, so create a new IngestionToken")
			}
			if a.Description != b.Description {
				errs = append(errs, "spec.description: OpenObserve cannot change a token's description")
			}
			return errs
		},
	}}
}

// NewServiceAccountValidator validates OpenObserveServiceAccount resources.
func NewServiceAccountValidator(c client.Client, enabled bool) *IdentityValidator {
	return &IdentityValidator{kind: "OpenObserveServiceAccount", enabled: enabled,
		email: func(o client.Object) string { return o.(*o2operator.OpenObserveServiceAccount).Spec.Email },
		SpecValidator: &SpecValidator{Client: c,
			newObject: func() client.Object { return &o2operator.OpenObserveServiceAccount{} },
			parts: func(o client.Object) (interface{}, o2operator.ConfigReference) {
				a := o.(*o2operator.OpenObserveServiceAccount)
				return a.Spec, a.Spec.ConfigRef
			},
			specErrors: func(o client.Object) []string {
				return serviceAccountSpecErrors(&o.(*o2operator.OpenObserveServiceAccount).Spec)
			},
			changeErrors: func(old, o client.Object) []string {
				if !strings.EqualFold(old.(*o2operator.OpenObserveServiceAccount).Spec.Email, o.(*o2operator.OpenObserveServiceAccount).Spec.Email) {
					return []string{"spec.email: cannot be changed; create a new OpenObserveServiceAccount"}
				}
				return nil
			},
		}}
}

// NewRoleValidator validates OpenObserveRole resources.
func NewRoleValidator(c client.Client, enabled bool) *IdentityValidator {
	return &IdentityValidator{kind: "OpenObserveRole", enabled: enabled, SpecValidator: &SpecValidator{Client: c,
		newObject: func() client.Object { return &o2operator.OpenObserveRole{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference) {
			r := o.(*o2operator.OpenObserveRole)
			return r.Spec, r.Spec.ConfigRef
		},
		specErrors: func(o client.Object) []string { return roleSpecErrors(&o.(*o2operator.OpenObserveRole).Spec) },
		changeErrors: func(old, o client.Object) []string {
			if old.(*o2operator.OpenObserveRole).Spec.Name != o.(*o2operator.OpenObserveRole).Spec.Name {
				return []string{"spec.name: cannot be changed; OpenObserve cannot rename a role, so create a new OpenObserveRole"}
			}
			return nil
		},
	}}
}

// NewGroupValidator validates OpenObserveGroup resources.
func NewGroupValidator(c client.Client, enabled bool) *IdentityValidator {
	return &IdentityValidator{kind: "OpenObserveGroup", enabled: enabled, SpecValidator: &SpecValidator{Client: c,
		newObject: func() client.Object { return &o2operator.OpenObserveGroup{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference) {
			g := o.(*o2operator.OpenObserveGroup)
			return g.Spec, g.Spec.ConfigRef
		},
		specErrors: func(o client.Object) []string { return groupSpecErrors(&o.(*o2operator.OpenObserveGroup).Spec) },
		changeErrors: func(old, o client.Object) []string {
			if old.(*o2operator.OpenObserveGroup).Spec.Name != o.(*o2operator.OpenObserveGroup).Spec.Name {
				return []string{"spec.name: cannot be changed; OpenObserve cannot rename a group, so create a new OpenObserveGroup"}
			}
			return nil
		},
	}}
}

// identityKindDisabledMessage matches the controller's IdentityKindDisabledMessage.
func identityKindDisabledMessage(kind string) string {
	return kind + " is an org-wide kind and is off in this operator; a cluster admin enables it with O2_ENABLE_IDENTITY_KINDS (Helm: config.identityKinds)"
}

// identityConsentGiven reports whether an annotation value lists the identity token.
func identityConsentGiven(value string) bool {
	for _, part := range strings.Split(value, ",") {
		if strings.EqualFold(strings.TrimSpace(part), "identity") {
			return true
		}
	}
	return false
}

func ingestionTokenSpecErrors(s *o2operator.OpenObserveIngestionTokenSpec) []string {
	var errs []string
	if !identityTokenPattern.MatchString(s.Name) || len(s.Name) > 256 {
		errs = append(errs, fmt.Sprintf("spec.name: %q must be 1-256 letters, digits, hyphens or underscores", s.Name))
	}
	if strings.HasPrefix(s.Name, "_o2_") {
		errs = append(errs, fmt.Sprintf("spec.name: %q is reserved for OpenObserve's own writers", s.Name))
	}
	return errs
}

func serviceAccountSpecErrors(s *o2operator.OpenObserveServiceAccountSpec) []string {
	var errs []string
	if !oncallEmail.MatchString(s.Email) || s.Email != strings.TrimSpace(s.Email) {
		errs = append(errs, fmt.Sprintf("spec.email: %q is not an email address", s.Email))
	}
	for _, f := range []struct{ name, v string }{{"firstName", s.FirstName}, {"lastName", s.LastName}} {
		if f.v != strings.TrimSpace(f.v) {
			errs = append(errs, fmt.Sprintf("spec.%s: OpenObserve stores %q trimmed; write %q", f.name, f.v, strings.TrimSpace(f.v)))
		}
	}
	errs = append(errs, roleNameErrors("spec.customRoles", s.CustomRoles)...)
	if r := s.TokenSecretRef; r != nil && orDefault(r.TokenKey, "token") == orDefault(r.UsernameKey, "username") {
		errs = append(errs, "spec.tokenSecretRef: tokenKey and usernameKey must differ")
	}
	return errs
}

func roleSpecErrors(s *o2operator.OpenObserveRoleSpec) []string {
	errs := identityGroupNameErrors(s.Name)
	if identityStandardRoles[strings.ToLower(s.Name)] {
		errs = append(errs, fmt.Sprintf("spec.name: %q is a built-in OpenObserve role", s.Name))
	}
	seen := map[string]bool{}
	for i, p := range s.Permissions {
		at := fmt.Sprintf("spec.permissions[%d]", i)
		switch {
		case strings.TrimSpace(p.Object) == "" || strings.ContainsAny(p.Object, " \t") || strings.HasPrefix(p.Object, ":") || strings.HasSuffix(p.Object, ":"):
			errs = append(errs, fmt.Sprintf("%s.object: %q must be a resource type such as stream, or type:name such as stream:app_logs", at, p.Object))
		case !identityPermissions[p.Permission]:
			errs = append(errs, fmt.Sprintf("%s.permission: %q is not AllowAll, AllowGet, AllowList, AllowPost, AllowPut or AllowDelete", at, p.Permission))
		case seen[p.Object+"\x00"+p.Permission]:
			errs = append(errs, fmt.Sprintf("%s: %s on %s is listed twice", at, p.Permission, p.Object))
		}
		seen[p.Object+"\x00"+p.Permission] = true
	}
	if s.Users != nil {
		errs = append(errs, identityEmailErrors("spec.users", *s.Users)...)
	}
	return errs
}

func groupSpecErrors(s *o2operator.OpenObserveGroupSpec) []string {
	errs := identityGroupNameErrors(s.Name)
	if s.Users != nil {
		errs = append(errs, identityEmailErrors("spec.users", *s.Users)...)
	}
	errs = append(errs, roleNameErrors("spec.roles", s.Roles)...)
	seen := map[string]bool{}
	for _, r := range s.RoleRefs {
		if r == "" || seen[r] {
			errs = append(errs, fmt.Sprintf("spec.roleRefs: %q is empty or listed twice", r))
		}
		seen[r] = true
	}
	return errs
}

func identityGroupNameErrors(name string) []string {
	if !identityNamePattern.MatchString(name) {
		return []string{fmt.Sprintf("spec.name: %q may hold only letters, digits and underscores; OpenObserve rewrites any other character", name)}
	}
	return nil
}

func roleNameErrors(field string, names []string) []string {
	var errs []string
	seen := map[string]bool{}
	for _, r := range names {
		switch {
		case !identityNamePattern.MatchString(r):
			errs = append(errs, fmt.Sprintf("%s: %q is not a custom role name (letters, digits and underscores)", field, r))
		case seen[r]:
			errs = append(errs, fmt.Sprintf("%s: %q is listed twice", field, r))
		}
		seen[r] = true
	}
	return errs
}

// identityEmailErrors refuses malformed emails and two spellings of one account, which OpenObserve keeps as one.
func identityEmailErrors(field string, emails []string) []string {
	var errs []string
	seen := map[string]string{}
	for _, e := range emails {
		if !oncallEmail.MatchString(e) {
			errs = append(errs, fmt.Sprintf("%s: %q is not an email address", field, e))
			continue
		}
		if prev, dup := seen[strings.ToLower(e)]; dup {
			errs = append(errs, fmt.Sprintf("%s: %q and %q are the same account; OpenObserve ignores case in emails", field, prev, e))
		}
		seen[strings.ToLower(e)] = e
	}
	return errs
}
