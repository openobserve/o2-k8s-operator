package webhook

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// identityConfig is a Config for the fake cluster; consent puts "identity" in its org-wide annotation.
func identityConfig(consent bool) []client.Object {
	cfg := &v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"},
		Spec: v1.OpenObserveConfigSpec{Endpoint: "http://127.0.0.1:1", Organization: "default", CredentialsSecretRef: v1.SecretReference{Name: "creds"}}}
	if consent {
		cfg.Annotations = map[string]string{identityConsentAnnotation: "identity"}
	}
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
		Data: map[string][]byte{"username": []byte("Operator@Example.com"), "password": []byte("p")}}
	return []client.Object{cfg, sec}
}

func identityRequest(t *testing.T, op admissionv1.Operation, obj, old client.Object) admission.Request {
	t.Helper()
	raw := func(o client.Object) runtime.RawExtension {
		if o == nil {
			return runtime.RawExtension{}
		}
		b, err := json.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		return runtime.RawExtension{Raw: b}
	}
	return admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{Operation: op, Namespace: "ns", Name: "x", Object: raw(obj), OldObject: raw(old)}}
}

func handleIdentity(t *testing.T, v *IdentityValidator, req admission.Request) admission.Response {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	_ = v.InjectDecoder(admission.NewDecoder(scheme))
	return v.Handle(context.Background(), req)
}

func identityToken(name string) *v1.OpenObserveIngestionToken {
	return &v1.OpenObserveIngestionToken{TypeMeta: metav1.TypeMeta{APIVersion: "openobserve.ai/v1alpha1", Kind: "IngestionToken"},
		ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "ns"},
		Spec:       v1.OpenObserveIngestionTokenSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: name}}
}

func TestDisabledIdentityKindIsRefusedButMetadataAndDeletePass(t *testing.T) {
	c := newFakeClient(identityConfig(true)...)
	v := NewIngestionTokenValidator(c, false)
	resp := handleIdentity(t, v, identityRequest(t, admissionv1.Create, identityToken("ship"), nil))
	if resp.Allowed || !strings.Contains(resp.Result.Message, "IngestionToken is an org-wide kind and is off in this operator") ||
		!strings.Contains(resp.Result.Message, "config.identityKinds") {
		t.Fatalf("create of a disabled kind: %+v", resp.Result)
	}
	edited := identityToken("ship")
	edited.Spec.Description = "new"
	if resp := handleIdentity(t, v, identityRequest(t, admissionv1.Update, edited, identityToken("ship"))); resp.Allowed {
		t.Fatal("a spec change of a disabled kind must be refused")
	}
	withoutFinalizer, old := identityToken("ship"), identityToken("ship")
	old.Finalizers = []string{"openobserve.ai/ingestiontoken-finalizer"}
	if resp := handleIdentity(t, v, identityRequest(t, admissionv1.Update, withoutFinalizer, old)); !resp.Allowed {
		t.Fatalf("removing a finalizer of a disabled kind must pass: %+v", resp.Result)
	}
	if resp := handleIdentity(t, v, identityRequest(t, admissionv1.Delete, nil, old)); !resp.Allowed {
		t.Fatal("delete must pass")
	}
}

func TestIdentityKindNeedsTheConfigOwnersConsent(t *testing.T) {
	resp := handleIdentity(t, NewIngestionTokenValidator(newFakeClient(identityConfig(false)...), true),
		identityRequest(t, admissionv1.Create, identityToken("ship"), nil))
	if resp.Allowed || !strings.Contains(resp.Result.Message, "ns/o2") || !strings.Contains(resp.Result.Message, identityConsentAnnotation) {
		t.Fatalf("without consent: %+v", resp.Result)
	}
	resp = handleIdentity(t, NewIngestionTokenValidator(newFakeClient(identityConfig(true)...), true),
		identityRequest(t, admissionv1.Create, identityToken("ship"), nil))
	if !resp.Allowed {
		t.Fatalf("with consent: %+v", resp.Result)
	}
}

func TestIdentityImmutableFieldsAreRefused(t *testing.T) {
	c := newFakeClient(identityConfig(true)...)
	if resp := handleIdentity(t, NewIngestionTokenValidator(c, true), identityRequest(t, admissionv1.Update, identityToken("other"), identityToken("ship"))); resp.Allowed ||
		!strings.Contains(resp.Result.Message, "spec.name") {
		t.Fatalf("token rename: %+v", resp.Result)
	}
	sa := func(email string) *v1.OpenObserveServiceAccount {
		return &v1.OpenObserveServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "ns"},
			Spec: v1.OpenObserveServiceAccountSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Email: email}}
	}
	if resp := handleIdentity(t, NewServiceAccountValidator(c, true), identityRequest(t, admissionv1.Update, sa("b@example.com"), sa("a@example.com"))); resp.Allowed ||
		!strings.Contains(resp.Result.Message, "spec.email") {
		t.Fatalf("email change: %+v", resp.Result)
	}
	role := func(name string) *v1.OpenObserveRole {
		return &v1.OpenObserveRole{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "ns"}, Spec: v1.OpenObserveRoleSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: name}}
	}
	if resp := handleIdentity(t, NewRoleValidator(c, true), identityRequest(t, admissionv1.Update, role("b"), role("a"))); resp.Allowed {
		t.Fatal("a role rename must be refused")
	}
	group := func(name string) *v1.OpenObserveGroup {
		return &v1.OpenObserveGroup{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "ns"}, Spec: v1.OpenObserveGroupSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: name}}
	}
	if resp := handleIdentity(t, NewGroupValidator(c, true), identityRequest(t, admissionv1.Update, group("b"), group("a"))); resp.Allowed {
		t.Fatal("a group rename must be refused")
	}
}

func TestServiceAccountForTheConfigsOwnAccountIsRefusedAsSelfReference(t *testing.T) {
	sa := &v1.OpenObserveServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "ns"},
		Spec: v1.OpenObserveServiceAccountSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Email: "operator@example.com"}}
	resp := handleIdentity(t, NewServiceAccountValidator(newFakeClient(identityConfig(true)...), true), identityRequest(t, admissionv1.Create, sa, nil))
	if resp.Allowed || !strings.Contains(resp.Result.Message, "SelfReference") {
		t.Fatalf("self reference: %+v", resp.Result)
	}
}

func TestIdentitySpecErrors(t *testing.T) {
	users := func(u ...string) *[]string { return &u }
	cases := []struct {
		name string
		errs []string
		want string
	}{
		{"token ok", ingestionTokenSpecErrors(&v1.OpenObserveIngestionTokenSpec{Name: "otel-collector_1"}), ""},
		{"token bad chars", ingestionTokenSpecErrors(&v1.OpenObserveIngestionTokenSpec{Name: "a b"}), "letters, digits, hyphens"},
		{"token writer name", ingestionTokenSpecErrors(&v1.OpenObserveIngestionTokenSpec{Name: "_o2_x"}), "reserved"},
		{"sa ok", serviceAccountSpecErrors(&v1.OpenObserveServiceAccountSpec{Email: "ci@example.com", CustomRoles: []string{"r1"}}), ""},
		{"sa bad email", serviceAccountSpecErrors(&v1.OpenObserveServiceAccountSpec{Email: "ci"}), "not an email"},
		{"sa padded name", serviceAccountSpecErrors(&v1.OpenObserveServiceAccountSpec{Email: "ci@example.com", FirstName: " a"}), "trimmed"},
		{"sa bad role", serviceAccountSpecErrors(&v1.OpenObserveServiceAccountSpec{Email: "ci@example.com", CustomRoles: []string{"a-b"}}), "custom role name"},
		{"sa same keys", serviceAccountSpecErrors(&v1.OpenObserveServiceAccountSpec{Email: "ci@example.com",
			TokenSecretRef: &v1.ServiceAccountTokenSecretRef{Name: "s", TokenKey: "username"}}), "must differ"},
		{"role ok", roleSpecErrors(&v1.OpenObserveRoleSpec{Name: "readers", Permissions: []v1.RolePermission{{Object: "stream", Permission: "AllowList"},
			{Object: "stream:app", Permission: "AllowGet"}}, Users: users("a@example.com")}), ""},
		{"role name rewritten", roleSpecErrors(&v1.OpenObserveRoleSpec{Name: "read-ers"}), "letters, digits and underscores"},
		{"role standard name", roleSpecErrors(&v1.OpenObserveRoleSpec{Name: "Admin"}), "built-in"},
		{"role bad permission", roleSpecErrors(&v1.OpenObserveRoleSpec{Name: "r", Permissions: []v1.RolePermission{{Object: "stream", Permission: "Read"}}}), "AllowAll"},
		{"role bad object", roleSpecErrors(&v1.OpenObserveRoleSpec{Name: "r", Permissions: []v1.RolePermission{{Object: "stream:", Permission: "AllowGet"}}}), "resource type"},
		{"role duplicate grant", roleSpecErrors(&v1.OpenObserveRoleSpec{Name: "r", Permissions: []v1.RolePermission{{Object: "s", Permission: "AllowGet"},
			{Object: "s", Permission: "AllowGet"}}}), "listed twice"},
		{"role same user twice", roleSpecErrors(&v1.OpenObserveRoleSpec{Name: "r", Users: users("A@example.com", "a@example.com")}), "same account"},
		{"group ok", groupSpecErrors(&v1.OpenObserveGroupSpec{Name: "sre", Roles: []string{"r"}, RoleRefs: []string{"readers"}, Users: users()}), ""},
		{"group name", groupSpecErrors(&v1.OpenObserveGroupSpec{Name: "s r e"}), "letters, digits and underscores"},
		{"group roleRef twice", groupSpecErrors(&v1.OpenObserveGroupSpec{Name: "sre", RoleRefs: []string{"a", "a"}}), "listed twice"},
	}
	for _, tc := range cases {
		checkErrors(t, tc.name, tc.errs, tc.want)
	}
}
