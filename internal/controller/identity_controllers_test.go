package controller

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// identityFixture is driftFixture with the Config's owner consenting to identity kinds unless consent is false.
func identityFixture(t *testing.T, consent bool, handlers map[string]http.HandlerFunc, objs ...client.Object) (client.Client, *driftO2) {
	t.Helper()
	k8s, o2 := driftFixture(t, handlers, objs...)
	if consent {
		cfg := &o2operator.OpenObserveConfig{}
		if err := k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "o2"}, cfg); err != nil {
			t.Fatal(err)
		}
		cfg.Annotations = map[string]string{identityConsentAnnotation: "org, identity"}
		if err := k8s.Update(context.Background(), cfg); err != nil {
			t.Fatal(err)
		}
	}
	return k8s, o2
}

// identityReconcile runs r once for entKey and returns the Ready condition of obj read back, or nil when it is gone.
func identityReconcile(t *testing.T, k8s client.Client, r reconcile.Reconciler, obj client.Object) *metav1.Condition {
	t.Helper()
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	if err := k8s.Get(context.Background(), entKey, obj); err != nil {
		return nil
	}
	return meta.FindStatusCondition(*identityConditions(obj), "Ready")
}

func (f *driftO2) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func secretData(t *testing.T, k8s client.Client, name string) map[string][]byte {
	t.Helper()
	sec := &corev1.Secret{}
	if err := k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: name}, sec); err != nil {
		t.Fatalf("Secret %s: %v", name, err)
	}
	return sec.Data
}

// denySecretWrites makes every Secret create and update forbidden, as without rbac.secretsWrite.
func denySecretWrites(k8s client.Client) client.Client {
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "s", fmt.Errorf("RBAC"))
	return interceptor.NewClient(k8s.(client.WithWatch), interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*corev1.Secret); ok {
				return forbidden
			}
			return c.Create(ctx, obj, opts...)
		},
	})
}

func newIngestionToken() *o2operator.OpenObserveIngestionToken {
	off := false
	return &o2operator.OpenObserveIngestionToken{ObjectMeta: entMeta(ingestionTokenFinalizer), Spec: o2operator.OpenObserveIngestionTokenSpec{
		ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "ship", Enabled: &off,
		TokenSecretRef: &o2operator.IngestionTokenSecretRef{Name: "ship-token"}}}
}

func newServiceAccount() *o2operator.OpenObserveServiceAccount {
	return &o2operator.OpenObserveServiceAccount{ObjectMeta: entMeta(serviceAccountFinalizer), Spec: o2operator.OpenObserveServiceAccountSpec{
		ConfigRef: o2operator.ConfigReference{Name: "o2"}, Email: "CI@example.com", FirstName: "CI",
		TokenSecretRef: &o2operator.ServiceAccountTokenSecretRef{Name: "ci-creds"}}}
}

func newRole() *o2operator.OpenObserveRole {
	return &o2operator.OpenObserveRole{ObjectMeta: entMeta(roleFinalizer), Spec: o2operator.OpenObserveRoleSpec{
		ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "readers",
		Permissions: []o2operator.RolePermission{{Object: "stream", Permission: "AllowList"}, {Object: "dashboard:d1", Permission: "AllowGet"}}}}
}

func newGroup() *o2operator.OpenObserveGroup {
	return &o2operator.OpenObserveGroup{ObjectMeta: entMeta(groupFinalizer), Spec: o2operator.OpenObserveGroupSpec{
		ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "sre", Roles: []string{"extra"}}}
}

func TestDisabledIdentityKindRunsDormantWithoutCallingOpenObserve(t *testing.T) {
	it := newIngestionToken()
	now := metav1.Now()
	it.DeletionTimestamp = &now
	k8s, o2 := identityFixture(t, true, nil, it)
	r := &IdentityDormantReconciler{Client: k8s, Kind: IdentityKindIngestionToken, NewObject: func() client.Object { return &o2operator.OpenObserveIngestionToken{} }}
	got := &o2operator.OpenObserveIngestionToken{}
	ready := identityReconcile(t, k8s, r, got)
	if ready == nil || ready.Reason != "KindDisabled" || !strings.Contains(ready.Message, "O2_ENABLE_IDENTITY_KINDS") || !strings.Contains(ready.Message, "remove its finalizer by hand") {
		t.Fatalf("Ready = %+v", ready)
	}
	if len(got.Finalizers) != 1 {
		t.Fatal("a dormant controller must never remove the finalizer")
	}
	if o2.total() != 0 {
		t.Fatalf("a disabled kind sent %d requests to OpenObserve", o2.total())
	}
}

func TestIdentityKindsWithoutConsentWriteNothing(t *testing.T) {
	cases := []struct {
		obj client.Object
		r   func(client.Client) reconcile.Reconciler
	}{
		{newIngestionToken(), func(c client.Client) reconcile.Reconciler {
			return &IngestionTokenReconciler{Client: c, Scheme: c.Scheme()}
		}},
		{newServiceAccount(), func(c client.Client) reconcile.Reconciler {
			return &ServiceAccountReconciler{Client: c, Scheme: c.Scheme()}
		}},
		{newRole(), func(c client.Client) reconcile.Reconciler { return &RoleReconciler{Client: c, Scheme: c.Scheme()} }},
		{newGroup(), func(c client.Client) reconcile.Reconciler { return &GroupReconciler{Client: c, Scheme: c.Scheme()} }},
	}
	for _, tc := range cases {
		k8s, o2 := identityFixture(t, false, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)}, tc.obj)
		got := tc.obj.DeepCopyObject().(client.Object)
		ready := identityReconcile(t, k8s, tc.r(k8s), got)
		if ready == nil || ready.Reason != "OrgWideNotAllowed" || !strings.Contains(ready.Message, identityConsentAnnotation) || !strings.Contains(ready.Message, "ns/o2") {
			t.Errorf("%T: Ready = %+v", tc.obj, ready)
		}
		if o2.total() != 0 {
			t.Errorf("%T: %d requests without consent", tc.obj, o2.total())
		}
	}
}

func TestIngestionTokenGoesToAnOwnedSecretAndIsCreatedDisabled(t *testing.T) {
	it := newIngestionToken()
	it.UID = "uid-1"
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":                   answer(orgsBody),
		"GET /api/default/ingestion-tokens":        answer(`{"data":[{"name":"default","token":"o2oi_DEF","is_default":true,"enabled":true}]}`),
		"POST /api/default/ingestion-tokens":       answer(`{"data":{"name":"ship","token":"o2oi_NEW","enabled":true}}`),
		"PATCH /api/default/ingestion-tokens/ship": answer(`{"code":200}`),
	}, it)
	r := &IngestionTokenReconciler{Client: k8s, Scheme: k8s.Scheme()}
	got := &o2operator.OpenObserveIngestionToken{}
	if ready := identityReconcile(t, k8s, r, got); ready == nil || ready.Reason != "Created" {
		t.Fatalf("Ready = %+v", ready)
	}
	if p := o2.find("PATCH", "/api/default/ingestion-tokens/ship"); len(p) != 1 || p[0].Body["enabled"] != false {
		t.Fatalf("a token with enabled: false must be disabled right after create, got %+v", p)
	}
	if string(secretData(t, k8s, "ship-token")["token"]) != "o2oi_NEW" {
		t.Fatal("the Secret must hold the new token")
	}
	if strings.Contains(fmt.Sprintf("%+v", got.Status), "o2oi_") {
		t.Fatal("a token must never reach the status")
	}
}

func TestIngestionTokenDeleteDisablesAndSaysSo(t *testing.T) {
	it := newIngestionToken()
	now := metav1.Now()
	it.DeletionTimestamp = &now
	it.Status.Organization = "default"
	k8s, o2 := identityFixture(t, false, map[string]http.HandlerFunc{
		"GET /api/organizations":                   answer(orgsBody),
		"GET /api/default/ingestion-tokens":        answer(`{"data":[{"name":"ship","token":"o2oi_X","enabled":true}]}`),
		"PATCH /api/default/ingestion-tokens/ship": answer(`{"code":200}`),
	}, it)
	rec := record.NewFakeRecorder(5)
	r := &IngestionTokenReconciler{Client: k8s, Scheme: k8s.Scheme(), Recorder: rec}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey}); err != nil {
		t.Fatal(err)
	}
	if p := o2.find("PATCH", "/api/default/ingestion-tokens/ship"); len(p) != 1 || p[0].Body["enabled"] != false {
		t.Fatalf("delete must send PATCH enabled=false even after consent is withdrawn, got %+v", p)
	}
	select {
	case ev := <-rec.Events:
		if !strings.Contains(ev, "disabled, not deleted: OpenObserve has no delete API") {
			t.Fatalf("event = %s", ev)
		}
	default:
		t.Fatal("no event says the token was only disabled")
	}
	if err := k8s.Get(context.Background(), entKey, &o2operator.OpenObserveIngestionToken{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the resource must be gone once the token is disabled, got %v", err)
	}
}

func TestIngestionTokenNameTakenNeedsAdoptAndAdoptReEnables(t *testing.T) {
	it := newIngestionToken()
	on := true
	it.Spec.Enabled = &on
	it.UID = "uid-1"
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":                   answer(orgsBody),
		"GET /api/default/ingestion-tokens":        answer(`{"data":[{"name":"ship","token":"o2oi_OLD","enabled":false}]}`),
		"PATCH /api/default/ingestion-tokens/ship": answer(`{"code":200}`),
	}, it)
	r := &IngestionTokenReconciler{Client: k8s, Scheme: k8s.Scheme()}
	got := &o2operator.OpenObserveIngestionToken{}
	if ready := identityReconcile(t, k8s, r, got); ready == nil || ready.Reason != "IngestionTokenExists" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/default/ingestion-tokens")+o2.count("PATCH", "/api/default/ingestion-tokens/ship") != 0 {
		t.Fatal("nothing may be written without adopt")
	}
	got.Spec.Adopt, got.Generation = true, 2
	_ = k8s.Update(context.Background(), got)
	if ready := identityReconcile(t, k8s, r, got); ready == nil || ready.Reason != "Adopted" {
		t.Fatalf("Ready = %+v", ready)
	}
	if p := o2.find("PATCH", "/api/default/ingestion-tokens/ship"); len(p) != 1 || p[0].Body["enabled"] != true {
		t.Fatalf("adopting with enabled: true must re-enable the token, got %+v", p)
	}
	if string(secretData(t, k8s, "ship-token")["token"]) != "o2oi_OLD" {
		t.Fatal("an adopted token's value comes from the list")
	}
}

func TestIngestionTokenRefusesTheDefaultTokenWithoutAdopt(t *testing.T) {
	it := newIngestionToken()
	it.Spec.Name = "default"
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":            answer(orgsBody),
		"GET /api/default/ingestion-tokens": answer(`{"data":[{"name":"default","token":"o2oi_DEF","is_default":true,"enabled":true}]}`),
	}, it)
	ready := identityReconcile(t, k8s, &IngestionTokenReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveIngestionToken{})
	if ready == nil || ready.Reason != "DefaultToken" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("PATCH", "/api/default/ingestion-tokens/default") != 0 {
		t.Fatal("the default token must not be touched")
	}
}

func TestIdentitySecretWriteForbiddenIsReportedBeforeAnyCreate(t *testing.T) {
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":             answer(orgsBody),
		"GET /api/default/ingestion-tokens":  answer(`{"data":[]}`),
		"POST /api/default/ingestion-tokens": answer(`{"data":{"name":"ship","token":"o2oi_NEW"}}`),
		"GET /api/default/service_accounts":  answer(`{"data":[]}`),
		"POST /api/default/service_accounts": answer(`{"token":"SA","user":"ci@example.com"}`),
	}, newIngestionToken())
	denied := denySecretWrites(k8s)
	ready := identityReconcile(t, denied, &IngestionTokenReconciler{Client: denied, Scheme: k8s.Scheme()}, &o2operator.OpenObserveIngestionToken{})
	if ready == nil || ready.Reason != "SecretWriteForbidden" || !strings.Contains(ready.Message, "rbac.secretsWrite") {
		t.Fatalf("token: Ready = %+v", ready)
	}
	k8s2, o2sa := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":             answer(orgsBody),
		"POST /api/default/service_accounts": answer(`{"token":"SA","user":"ci@example.com"}`),
	}, newServiceAccount())
	denied2 := denySecretWrites(k8s2)
	ready = identityReconcile(t, denied2, &ServiceAccountReconciler{Client: denied2, Scheme: k8s2.Scheme()}, &o2operator.OpenObserveServiceAccount{})
	if ready == nil || ready.Reason != "SecretWriteForbidden" {
		t.Fatalf("service account: Ready = %+v", ready)
	}
	if o2.count("POST", "/api/default/ingestion-tokens")+o2sa.count("POST", "/api/default/service_accounts") != 0 {
		t.Fatal("nothing may be created whose token could not be stored")
	}
}

// setIdentityConsent adds or removes the identity consent on the fixture's Config.
func setIdentityConsent(t *testing.T, k8s client.Client, consent bool) {
	t.Helper()
	cfg := &o2operator.OpenObserveConfig{}
	if err := k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "o2"}, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Annotations = map[string]string{}
	if consent {
		cfg.Annotations[identityConsentAnnotation] = "org, identity"
	}
	if err := k8s.Update(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
}

func TestIdentityKindsRecoverWhenConsentIsRestoredWithResyncOff(t *testing.T) {
	synced := []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Updated", LastTransitionTime: metav1.Now()}}
	it := newIngestionToken()
	it.UID, it.Status = "uid-1", o2operator.OpenObserveIngestionTokenStatus{Organization: "default", ObservedGeneration: 1, Conditions: synced}
	sa := newServiceAccount()
	sa.UID, sa.Status = "uid-1", o2operator.OpenObserveServiceAccountStatus{Organization: "default", ObservedGeneration: 1, Conditions: synced}
	role := newRole()
	role.Status = o2operator.OpenObserveRoleStatus{Organization: "default", ObservedGeneration: 1, Conditions: synced}
	g := newGroup()
	g.Status = o2operator.OpenObserveGroupStatus{Organization: "default", ObservedGeneration: 1, ResolvedRoles: []string{"extra"}, Conditions: synced}
	api := map[string]http.HandlerFunc{
		"GET /api/organizations":                     answer(orgsBody),
		"GET /api/default/ingestion-tokens":          answer(`{"data":[{"name":"ship","token":"o2oi_X","enabled":false}]}`),
		"GET /api/default/service_accounts":          answer(`{"data":[{"email":"ci@example.com","first_name":"CI","role":"service_account","token":"SATOKEN1"}]}`),
		"GET /api/default/roles":                     answer(`["readers"]`),
		"GET /api/default/roles/readers/permissions": answer(`[{"object":"stream:_all_default","permission":"AllowList"},{"object":"dashboard:d1","permission":"AllowGet"}]`),
		"PUT /api/default/roles/readers":             answer(`{"code":200}`),
		"GET /api/default/groups":                    answer(`["sre"]`),
		"GET /api/default/groups/sre":                answer(`{"name":"sre","users":[],"roles":["extra"]}`),
	}
	cases := []struct {
		obj, got client.Object
		r        func(client.Client) reconcile.Reconciler
	}{
		{it, &o2operator.OpenObserveIngestionToken{}, func(c client.Client) reconcile.Reconciler {
			return &IngestionTokenReconciler{Client: c, Scheme: c.Scheme()}
		}},
		{sa, &o2operator.OpenObserveServiceAccount{}, func(c client.Client) reconcile.Reconciler {
			return &ServiceAccountReconciler{Client: c, Scheme: c.Scheme()}
		}},
		{role, &o2operator.OpenObserveRole{}, func(c client.Client) reconcile.Reconciler { return &RoleReconciler{Client: c, Scheme: c.Scheme()} }},
		{g, &o2operator.OpenObserveGroup{}, func(c client.Client) reconcile.Reconciler { return &GroupReconciler{Client: c, Scheme: c.Scheme()} }},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%T", tc.obj), func(t *testing.T) {
			k8s, _ := identityFixture(t, false, api, tc.obj)
			if ready := identityReconcile(t, k8s, tc.r(k8s), tc.got); ready == nil || ready.Reason != "OrgWideNotAllowed" {
				t.Fatalf("without consent: Ready = %+v", ready)
			}
			setIdentityConsent(t, k8s, true)
			for range 2 {
				_, _ = tc.r(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
			}
			if ready := identityReconcile(t, k8s, tc.r(k8s), tc.got); ready == nil || ready.Status != metav1.ConditionTrue {
				t.Fatalf("must recover once consent is restored: Ready = %+v", ready)
			}
		})
	}
}

func TestServiceAccountSecretWorksAsConfigCredentials(t *testing.T) {
	sa := newServiceAccount()
	sa.UID = "uid-1"
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":             answer(orgsBody),
		"GET /api/default/service_accounts":  answer(`{"data":[]}`),
		"POST /api/default/service_accounts": answer(`{"token":"SATOKEN1","user":"ci@example.com"}`),
	}, sa)
	r := &ServiceAccountReconciler{Client: k8s, Scheme: k8s.Scheme()}
	got := &o2operator.OpenObserveServiceAccount{}
	if ready := identityReconcile(t, k8s, r, got); ready == nil || ready.Reason != "Created" {
		t.Fatalf("Ready = %+v", ready)
	}
	if b := o2.find("POST", "/api/default/service_accounts")[0].Body; b["email"] != "ci@example.com" || b["first_name"] != "CI" {
		t.Fatalf("create body = %v", b)
	}
	data := secretData(t, k8s, "ci-creds")
	if string(data["username"]) != "ci@example.com" || string(data["token"]) != "SATOKEN1" || len(data) != 2 {
		t.Fatalf("the Secret must hold exactly the username and token keys a key: token Config reads, got keys %d", len(data))
	}
}

func TestServiceAccountRotationSendsRotateTokenAndUpdatesTheSecret(t *testing.T) {
	sa := newServiceAccount()
	sa.UID, sa.Generation = "uid-1", 2
	sa.Spec.RotateToken = 1
	sa.Status = o2operator.OpenObserveServiceAccountStatus{Organization: "default", ObservedGeneration: 1, TokenSecret: "ci-creds"}
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":                           answer(orgsBody),
		"GET /api/default/service_accounts":                answer(`{"data":[{"email":"ci@example.com","first_name":"CI","role":"service_account","token":"SATOKEN1"}]}`),
		"PUT /api/default/service_accounts/ci@example.com": answer(`{"token":"SATOKEN2","user":"ci@example.com"}`),
	}, sa)
	r := &ServiceAccountReconciler{Client: k8s, Scheme: k8s.Scheme()}
	got := &o2operator.OpenObserveServiceAccount{}
	if ready := identityReconcile(t, k8s, r, got); ready == nil || ready.Reason != "TokenRotated" || got.Status.TokenRotation != 1 {
		t.Fatalf("Ready = %+v status %+v", ready, got.Status)
	}
	puts := o2.find("PUT", "/api/default/service_accounts/ci@example.com")
	if len(puts) != 1 || puts[0].Query != "rotateToken=true" {
		t.Fatalf("rotation = %+v", puts)
	}
	if string(secretData(t, k8s, "ci-creds")["token"]) != "SATOKEN2" {
		t.Fatal("the Secret must hold the rotated token")
	}
}

func TestServiceAccountUsernameKeyChangeRewritesTheSecretWithTheStoredToken(t *testing.T) {
	sa := newServiceAccount()
	sa.UID, sa.Generation = "uid-1", 2
	sa.Spec.TokenSecretRef.UsernameKey = "email"
	sa.Status = o2operator.OpenObserveServiceAccountStatus{Organization: "default", ObservedGeneration: 1, TokenSecret: "ci-creds"}
	yes := true
	owned := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ci-creds", Namespace: "ns", Annotations: map[string]string{serviceAccountSecretAnn: "ci@example.com"},
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "openobserve.ai/v1alpha1", Kind: "ServiceAccount", Name: "e1", UID: "uid-1", Controller: &yes}}},
		Data: map[string][]byte{"token": []byte("SATOKEN1"), "username": []byte("ci@example.com")}}
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":            answer(orgsBody),
		"GET /api/default/service_accounts": answer(`{"data":[{"email":"ci@example.com","first_name":"CI","role":"service_account"}]}`),
	}, sa, owned)
	got := &o2operator.OpenObserveServiceAccount{}
	if ready := identityReconcile(t, k8s, &ServiceAccountReconciler{Client: k8s, Scheme: k8s.Scheme()}, got); ready == nil || ready.Status != metav1.ConditionTrue {
		t.Fatalf("Ready = %+v", ready)
	}
	data := secretData(t, k8s, "ci-creds")
	if string(data["email"]) != "ci@example.com" || string(data["token"]) != "SATOKEN1" || len(data) != 2 {
		t.Fatalf("the Secret must hold the stored token under token and the email under the new key, got keys %v", slices.Sorted(maps.Keys(data)))
	}
	if o2.count("PUT", "/api/default/service_accounts/ci@example.com") != 0 {
		t.Fatal("a key change must not rotate the token")
	}
}

// immutableOwnedSecret is an immutable Secret name owned by the e1 resource of kind with UID uid-1.
func immutableOwnedSecret(name, kind string, annotations map[string]string) *corev1.Secret {
	yes := true
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Annotations: annotations,
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "openobserve.ai/v1alpha1", Kind: kind, Name: "e1", UID: "uid-1", Controller: &yes}}},
		Immutable: &yes, Data: map[string][]byte{"token": []byte("old")}}
}

func TestIdentityTokenIsNotIssuedIntoAnImmutableSecret(t *testing.T) {
	it := newIngestionToken()
	it.UID = "uid-1"
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":             answer(orgsBody),
		"GET /api/default/ingestion-tokens":  answer(`{"data":[]}`),
		"POST /api/default/ingestion-tokens": answer(`{"data":{"name":"ship","token":"o2oi_NEW"}}`),
	}, it, immutableOwnedSecret("ship-token", "IngestionToken", map[string]string{ingestionTokenSecretAnn: "ship"}))
	ready := identityReconcile(t, k8s, &IngestionTokenReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveIngestionToken{})
	if ready == nil || ready.Reason != "SecretImmutable" {
		t.Fatalf("token: Ready = %+v", ready)
	}
	if o2.count("POST", "/api/default/ingestion-tokens") != 0 {
		t.Fatal("no token may be created whose Secret is immutable")
	}

	sa := newServiceAccount()
	sa.UID, sa.Generation = "uid-1", 2
	sa.Spec.RotateToken = 1
	sa.Status = o2operator.OpenObserveServiceAccountStatus{Organization: "default", ObservedGeneration: 1, TokenSecret: "ci-creds"}
	k8s, o2 = identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":                           answer(orgsBody),
		"GET /api/default/service_accounts":                answer(`{"data":[{"email":"ci@example.com","first_name":"CI","role":"service_account"}]}`),
		"PUT /api/default/service_accounts/ci@example.com": answer(`{"token":"SATOKEN2","user":"ci@example.com"}`),
	}, sa, immutableOwnedSecret("ci-creds", "ServiceAccount", map[string]string{serviceAccountSecretAnn: "ci@example.com"}))
	ready = identityReconcile(t, k8s, &ServiceAccountReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveServiceAccount{})
	if ready == nil || ready.Reason != "SecretImmutable" {
		t.Fatalf("service account: Ready = %+v", ready)
	}
	if o2.count("PUT", "/api/default/service_accounts/ci@example.com") != 0 {
		t.Fatal("a token whose Secret is immutable must not be rotated")
	}
}

func TestServiceAccountForTheConfigsOwnAccountIsRefused(t *testing.T) {
	sa := newServiceAccount()
	sa.Spec.Email = " U "
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)}, sa)
	ready := identityReconcile(t, k8s, &ServiceAccountReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveServiceAccount{})
	if ready == nil || ready.Reason != "SelfReference" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.total() != 0 {
		t.Fatal("nothing may be sent for the Config's own account")
	}
}

func TestServiceAccountExistsNeedsAdoptAndSystemAccountsAreNeverManaged(t *testing.T) {
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":            answer(orgsBody),
		"GET /api/default/service_accounts": answer(`{"data":[{"email":"ci@example.com","token":"T"}]}`),
	}, newServiceAccount())
	if ready := identityReconcile(t, k8s, &ServiceAccountReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveServiceAccount{}); ready == nil || ready.Reason != "ServiceAccountExists" {
		t.Fatalf("Ready = %+v", ready)
	}
	sa := newServiceAccount()
	sa.Spec.Adopt = true
	k8s, _ = identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":            answer(orgsBody),
		"GET /api/default/service_accounts": answer(`{"data":[{"email":"ci@example.com","token":"T","is_system":true}]}`),
	}, sa)
	if ready := identityReconcile(t, k8s, &ServiceAccountReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveServiceAccount{}); ready == nil || ready.Reason != "SystemAccount" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("PUT", "/api/default/service_accounts/ci@example.com") != 0 {
		t.Fatal("nothing may be written")
	}
}

func TestServiceAccountCustomRolesOnOpenSourceCreateNothing(t *testing.T) {
	sa := newServiceAccount()
	sa.Spec.CustomRoles = []string{"readers"}
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations": answer(orgsBody),
		"GET /config":            answer(`{"build_type":"opensource"}`),
		"GET /api/default/roles": reply(403, `{"code":403,"message":"Not Supported"}`),
	}, sa)
	ready := identityReconcile(t, k8s, &ServiceAccountReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveServiceAccount{})
	if ready == nil || ready.Reason != "EnterpriseRequired" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/default/service_accounts") != 0 {
		t.Fatal("no account may be created when its roles cannot be granted")
	}
}

func TestServiceAccountDeleteSendsDelete(t *testing.T) {
	sa := newServiceAccount()
	now := metav1.Now()
	sa.DeletionTimestamp = &now
	sa.Status.Organization = "default"
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":                              answer(orgsBody),
		"DELETE /api/default/service_accounts/ci@example.com": answer(`{"code":200}`),
	}, sa)
	if _, err := (&ServiceAccountReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey}); err != nil {
		t.Fatal(err)
	}
	if o2.count("DELETE", "/api/default/service_accounts/ci@example.com") != 1 {
		t.Fatal("delete must remove the account")
	}
}

func TestRoleCreateSendsOneDeltaAndLeavesUnsetUsersAlone(t *testing.T) {
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":                     answer(orgsBody),
		"GET /api/default/roles":                     answer(`[]`),
		"POST /api/default/roles":                    answer(`{"code":200}`),
		"GET /api/default/roles/readers/permissions": answer(`[{"object":"stream:_all_default","permission":"AllowList"},{"object":"alert:a1","permission":"AllowAll"}]`),
		"PUT /api/default/roles/readers":             answer(`{"code":200}`),
	}, newRole())
	ready := identityReconcile(t, k8s, &RoleReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveRole{})
	if ready == nil || ready.Reason != "Created" {
		t.Fatalf("Ready = %+v", ready)
	}
	puts := o2.find("PUT", "/api/default/roles/readers")
	if len(puts) != 1 {
		t.Fatalf("want one delta, got %d", len(puts))
	}
	b := puts[0].Body
	if fmt.Sprint(b["add"]) != "[map[object:dashboard:d1 permission:AllowGet]]" || fmt.Sprint(b["remove"]) != "[map[object:alert:a1 permission:AllowAll]]" {
		t.Fatalf("delta = %v", b)
	}
	if _, ok := b["add_users"]; ok || o2.count("GET", "/api/default/roles/readers/users") != 0 {
		t.Fatal("users must be untouched when spec.users is unset")
	}
}

func TestRoleOwnedUsersAreDiffedIgnoringCase(t *testing.T) {
	role := newRole()
	role.Spec.Permissions = []o2operator.RolePermission{{Object: "stream", Permission: "AllowList"}}
	users := []string{"Kept@Example.com", "new@example.com"}
	role.Spec.Users = &users
	role.Status.Organization = "default"
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":                     answer(orgsBody),
		"GET /api/default/roles":                     answer(`["readers"]`),
		"GET /api/default/roles/readers/permissions": answer(`[{"object":"stream:_all_default","permission":"AllowList"}]`),
		"GET /api/default/roles/readers/users":       answer(`["gone@example.com","kept@example.com"]`),
		"PUT /api/default/roles/readers":             answer(`{"code":200}`),
	}, role)
	if ready := identityReconcile(t, k8s, &RoleReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveRole{}); ready == nil || ready.Reason != "Updated" {
		t.Fatalf("Ready = %+v", ready)
	}
	b := o2.find("PUT", "/api/default/roles/readers")[0].Body
	if fmt.Sprint(b["add_users"]) != "[new@example.com]" || fmt.Sprint(b["remove_users"]) != "[gone@example.com]" || fmt.Sprint(b["add"]) != "[]" {
		t.Fatalf("delta = %v", b)
	}
	if o2.count("POST", "/api/default/roles") != 0 {
		t.Fatal("an existing role it owns must not be created again")
	}
}

func TestRoleExistsNeedsAdopt(t *testing.T) {
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations": answer(orgsBody),
		"GET /api/default/roles": answer(`["readers"]`),
	}, newRole())
	if ready := identityReconcile(t, k8s, &RoleReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveRole{}); ready == nil || ready.Reason != "RoleExists" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("PUT", "/api/default/roles/readers") != 0 {
		t.Fatal("nothing may be written without adopt")
	}
}

func TestRoleOnEnterpriseWithoutOpenFGAIsFeatureDisabled(t *testing.T) {
	k8s, _ := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations": answer(orgsBody),
		"GET /config":            answer(`{"build_type":"enterprise"}`),
		"GET /api/default/roles": reply(500, `{"code":500,"message":"Failed to list roles"}`),
	}, newRole())
	ready := identityReconcile(t, k8s, &RoleReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveRole{})
	if ready == nil || ready.Reason != "FeatureDisabled" || !strings.Contains(ready.Message, "O2_OPENFGA_ENABLED is not true") {
		t.Fatalf("Ready = %+v", ready)
	}
}

func TestGroupResolvesRoleRefsAndSendsADelta(t *testing.T) {
	g := newGroup()
	g.Spec.RoleRefs = []string{"readers-role"}
	users := []string{"a@example.com"}
	g.Spec.Users = &users
	role := newRole()
	role.Name = "readers-role"
	role.Status = o2operator.OpenObserveRoleStatus{Organization: "default", Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Created"}}}
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":      answer(orgsBody),
		"GET /api/default/groups":     answer(`[]`),
		"POST /api/default/groups":    answer(`{"code":200}`),
		"PUT /api/default/groups/sre": answer(`{"code":200}`),
	}, g, role)
	got := &o2operator.OpenObserveGroup{}
	if ready := identityReconcile(t, k8s, &GroupReconciler{Client: k8s, Scheme: k8s.Scheme()}, got); ready == nil || ready.Reason != "Created" {
		t.Fatalf("Ready = %+v", ready)
	}
	if b := o2.find("POST", "/api/default/groups")[0].Body; fmt.Sprint(b["users"]) != "[]" {
		t.Fatalf("a group must be created empty, got %v", b)
	}
	b := o2.find("PUT", "/api/default/groups/sre")[0].Body
	if fmt.Sprint(b["add_roles"]) != "[extra readers]" || fmt.Sprint(b["add_users"]) != "[a@example.com]" {
		t.Fatalf("delta = %v", b)
	}
	if strings.Join(got.Status.ResolvedRoles, ",") != "extra,readers" {
		t.Fatalf("resolved roles = %v", got.Status.ResolvedRoles)
	}
}

func TestGroupPassesOnItsRolesEditionError(t *testing.T) {
	g := newGroup()
	g.Spec.RoleRefs = []string{"readers-role"}
	role := newRole()
	role.Name = "readers-role"
	role.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse, Reason: "EnterpriseRequired", Message: "Custom roles and groups requires OpenObserve Enterprise"}}
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)}, g, role)
	ready := identityReconcile(t, k8s, &GroupReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveGroup{})
	if ready == nil || ready.Reason != "EnterpriseRequired" || !strings.Contains(ready.Message, "OpenObserveRole readers-role") {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/default/groups") != 0 {
		t.Fatal("nothing may be written")
	}
}

func TestGroupUnsetUsersAreNeverTouched(t *testing.T) {
	g := newGroup()
	g.Status.Organization = "default"
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":      answer(orgsBody),
		"GET /api/default/groups":     answer(`["sre"]`),
		"GET /api/default/groups/sre": answer(`{"name":"sre","users":["someone@example.com"],"roles":["extra"]}`),
	}, g)
	if ready := identityReconcile(t, k8s, &GroupReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveGroup{}); ready == nil || ready.Reason != "Updated" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("PUT", "/api/default/groups/sre") != 0 {
		t.Fatal("an unchanged group with unset users needs no write")
	}
}
