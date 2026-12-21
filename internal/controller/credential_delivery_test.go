package controller

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// failSecretWriteOnce makes the first real (not dry-run) Secret update fail, as a transient API server error would.
func failSecretWriteOnce(k8s client.Client) client.Client {
	var failed atomic.Bool
	return interceptor.NewClient(k8s.(client.WithWatch), interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			uo := &client.UpdateOptions{}
			uo.ApplyOptions(opts)
			if _, ok := obj.(*corev1.Secret); ok && len(uo.DryRun) == 0 && failed.CompareAndSwap(false, true) {
				return apierrors.NewServiceUnavailable("etcd")
			}
			return c.Update(ctx, obj, opts...)
		},
	})
}

// ownedSecret is a Secret controlled by the e1 resource with UID uid.
func ownedSecret(name, uid string, annotations map[string]string, data map[string][]byte) *corev1.Secret {
	yes := true
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Annotations: annotations,
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "openobserve.ai/v1alpha1", Kind: "Owner", Name: "e1", UID: types.UID(uid), Controller: &yes}}},
		Data: data}
}

// ingestionTokenAPI lists no token until one is created, then lists the created, enabled token.
func ingestionTokenAPI() map[string]http.HandlerFunc {
	var created atomic.Bool
	return map[string]http.HandlerFunc{
		"GET /api/organizations": answer(orgsBody),
		"GET /api/default/ingestion-tokens": func(w http.ResponseWriter, r *http.Request) {
			if !created.Load() {
				fmt.Fprint(w, `{"data":[]}`)
				return
			}
			fmt.Fprint(w, `{"data":[{"name":"ship","token":"o2oi_NEW","enabled":true}]}`)
		},
		"POST /api/default/ingestion-tokens": func(w http.ResponseWriter, r *http.Request) {
			created.Store(true)
			fmt.Fprint(w, `{"data":{"name":"ship","token":"o2oi_NEW","enabled":true}}`)
		},
		"PATCH /api/default/ingestion-tokens/ship": answer(`{"code":200}`),
	}
}

func enabledIngestionToken() *o2operator.OpenObserveIngestionToken {
	it := newIngestionToken()
	on := true
	it.UID, it.Spec.Enabled = "uid-1", &on
	return it
}

func disables(o2 *driftO2) int {
	n := 0
	for _, p := range o2.find("PATCH", "/api/default/ingestion-tokens/ship") {
		if p.Body["enabled"] == false {
			n++
		}
	}
	return n
}

func TestIngestionTokenStatusConflictKeepsTheIssuedToken(t *testing.T) {
	k8s, o2 := identityFixture(t, true, ingestionTokenAPI(), enabledIngestionToken())
	racy := statusRace(k8s, 1, nil)
	_, _ = (&IngestionTokenReconciler{Client: racy, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	r := &IngestionTokenReconciler{Client: k8s, Scheme: k8s.Scheme()}
	got := &o2operator.OpenObserveIngestionToken{}
	if ready := identityReconcile(t, k8s, r, got); ready == nil || ready.Status != metav1.ConditionTrue || got.Status.Organization != "default" {
		t.Fatalf("the issued token must stay owned after a status conflict: Ready %+v, status %+v", ready, got.Status)
	}
	_ = deleteAndReconcile(t, k8s, got, r)
	if disables(o2) != 1 {
		t.Fatalf("deleting the IngestionToken must disable the token it issued, calls %+v", o2.calls)
	}
}

func TestIngestionTokenLostStatusIsRecoveredFromItsSecret(t *testing.T) {
	k8s, _ := identityFixture(t, true, ingestionTokenAPI(), enabledIngestionToken())
	down := statusRace(k8s, 100, apierrors.NewServiceUnavailable("etcd"))
	_, _ = (&IngestionTokenReconciler{Client: down, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	got := &o2operator.OpenObserveIngestionToken{}
	ready := identityReconcile(t, k8s, &IngestionTokenReconciler{Client: k8s, Scheme: k8s.Scheme()}, got)
	if ready == nil || ready.Status != metav1.ConditionTrue || got.Status.Organization != "default" {
		t.Fatalf("the token whose value the owned Secret holds must be taken back: Ready %+v, status %+v", ready, got.Status)
	}

	k8s, o2 := identityFixture(t, true, ingestionTokenAPI(), enabledIngestionToken())
	down = statusRace(k8s, 100, apierrors.NewServiceUnavailable("etcd"))
	_, _ = (&IngestionTokenReconciler{Client: down, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveIngestionToken{ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "ns"}},
		&IngestionTokenReconciler{Client: k8s, Scheme: k8s.Scheme()})
	if disables(o2) != 1 {
		t.Fatalf("deleting with a lost status must disable the token the owned Secret holds, calls %+v", o2.calls)
	}
}

func TestIngestionTokenSecretWithAnotherValueIsNotOwnership(t *testing.T) {
	it := enabledIngestionToken()
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":            answer(orgsBody),
		"GET /api/default/ingestion-tokens": answer(`{"data":[{"name":"ship","token":"o2oi_THEIRS","enabled":true}]}`),
	}, it, ownedSecret("ship-token", "uid-1", map[string]string{ingestionTokenSecretAnn: "ship"}, map[string][]byte{"token": []byte("o2oi_MINE")}))
	r := &IngestionTokenReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if ready := identityReconcile(t, k8s, r, &o2operator.OpenObserveIngestionToken{}); ready == nil || ready.Reason != "IngestionTokenExists" {
		t.Fatalf("Ready = %+v", ready)
	}
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveIngestionToken{ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "ns"}}, r)
	if disables(o2) != 0 {
		t.Fatal("a token whose value the Secret does not hold is not ours to disable")
	}
}

func TestIngestionTokenInANewOrganizationNeedsAdopt(t *testing.T) {
	it := newIngestionToken()
	it.UID, it.Generation = "uid-1", 2
	it.Status = o2operator.OpenObserveIngestionTokenStatus{Organization: "old", ObservedGeneration: 1}
	k8s, o2 := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":                   answer(orgsBody),
		"GET /api/default/ingestion-tokens":        answer(`{"data":[{"name":"ship","token":"o2oi_THEIRS","enabled":true}]}`),
		"PATCH /api/default/ingestion-tokens/ship": answer(`{"code":200}`),
	}, it)
	got := &o2operator.OpenObserveIngestionToken{}
	ready := identityReconcile(t, k8s, &IngestionTokenReconciler{Client: k8s, Scheme: k8s.Scheme()}, got)
	if ready == nil || ready.Reason != "IngestionTokenExists" || got.Status.Organization != "old" {
		t.Fatalf("a same-name token in another organization needs adopt: Ready %+v, status %+v", ready, got.Status)
	}
	if o2.count("PATCH", "/api/default/ingestion-tokens/ship") != 0 {
		t.Fatal("default/ship must not be touched without adopt")
	}
}

func TestServiceAccountRotationRetriedAfterAFailedSecretWriteDeliversTheNewToken(t *testing.T) {
	sa := newServiceAccount()
	sa.UID, sa.Generation = "uid-1", 2
	sa.Spec.RotateToken = 1
	sa.Status = o2operator.OpenObserveServiceAccountStatus{Organization: "default", ObservedGeneration: 1, TokenSecret: "ci-creds"}
	var puts atomic.Int32
	k8s, _ := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":            answer(orgsBody),
		"GET /api/default/service_accounts": answer(`{"data":[{"email":"ci@example.com","first_name":"CI","role":"service_account"}]}`),
		"PUT /api/default/service_accounts/ci@example.com": func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"token":"SATOKEN%d","user":"ci@example.com"}`, puts.Add(1)+1)
		},
	}, sa, ownedSecret("ci-creds", "uid-1", map[string]string{serviceAccountSecretAnn: "ci@example.com"},
		map[string][]byte{"token": []byte("SATOKEN1"), "username": []byte("ci@example.com")}))
	flaky := failSecretWriteOnce(k8s)
	_, _ = (&ServiceAccountReconciler{Client: flaky, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	got := &o2operator.OpenObserveServiceAccount{}
	ready := identityReconcile(t, flaky, &ServiceAccountReconciler{Client: flaky, Scheme: k8s.Scheme()}, got)
	token := string(secretData(t, k8s, "ci-creds")["token"])
	if ready == nil || ready.Status != metav1.ConditionTrue || got.Status.TokenRotation != 1 || token != fmt.Sprintf("SATOKEN%d", puts.Load()+1) {
		t.Fatalf("Ready must wait for the Secret to hold the current token: Ready %+v, rotation %d, PUTs %d, Secret token %s",
			ready, got.Status.TokenRotation, puts.Load(), token)
	}
}

func TestAdoptedServiceAccountWithoutATokenIsNotReady(t *testing.T) {
	sa := newServiceAccount()
	sa.UID, sa.Spec.Adopt = "uid-1", true
	k8s, _ := identityFixture(t, true, map[string]http.HandlerFunc{
		"GET /api/organizations":                           answer(orgsBody),
		"GET /api/default/service_accounts":                answer(`{"data":[{"email":"ci@example.com","first_name":"CI","role":"service_account"}]}`),
		"PUT /api/default/service_accounts/ci@example.com": answer(`{"token":"SATOKEN2","user":"ci@example.com"}`),
	}, sa)
	r := &ServiceAccountReconciler{Client: k8s, Scheme: k8s.Scheme()}
	got := &o2operator.OpenObserveServiceAccount{}
	ready := identityReconcile(t, k8s, r, got)
	if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != "TokenUnavailable" || !strings.Contains(ready.Message, "spec.rotateToken") {
		t.Fatalf("an adopted account whose token cannot be delivered must not be Ready: %+v", ready)
	}
	if err := k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "ci-creds"}, &corev1.Secret{}); !apierrors.IsNotFound(err) {
		t.Fatalf("no Secret can be written without a token: %v", err)
	}
	got.Spec.RotateToken, got.Generation = 1, 2
	if err := k8s.Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	if ready := identityReconcile(t, k8s, r, got); ready == nil || ready.Reason != "TokenRotated" || string(secretData(t, k8s, "ci-creds")["token"]) != "SATOKEN2" {
		t.Fatalf("raising spec.rotateToken must deliver a token: %+v", ready)
	}
}

func TestIncidentRotationRetriedAfterAFailedSecretWriteDeliversTheNewToken(t *testing.T) {
	ii, owned := syncedIntegration(map[string][]byte{"token": []byte("old"), "url": []byte("/api/v2/default/incidents/events/old")})
	ii.Spec.RotateToken = 1
	var rotations atomic.Int32
	api := map[string]http.HandlerFunc{}
	for k, v := range syncedIntegrationAPI {
		api[k] = v
	}
	api["POST /api/v2/default/incidents/integrations/I1/rotate"] = func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"token":"o2iat_r%d"}`, rotations.Add(1))
	}
	k8s, _ := driftFixture(t, api, ii, owned)
	flaky := failSecretWriteOnce(k8s)
	_, _ = (&IncidentIntegrationReconciler{Client: flaky, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
	got := &o2operator.OpenObserveIncidentIntegration{}
	ready := reconcileOnce(t, flaky, &IncidentIntegrationReconciler{Client: flaky, Scheme: k8s.Scheme()}, got)
	data := secretData(t, k8s, "grafana-token")
	want := fmt.Sprintf("o2iat_r%d", rotations.Load())
	if ready == nil || ready.Status != metav1.ConditionTrue || string(data["token"]) != want || string(data["url"]) != "/api/v2/default/incidents/events/"+want {
		t.Fatalf("Ready must wait for the Secret to hold the current token and URL: Ready %+v, rotations %d, Secret %s %s",
			ready, rotations.Load(), data["token"], data["url"])
	}
}

func TestFleetTokenIsNotRotatedIntoAnImmutableSecret(t *testing.T) {
	ft := fleetTokenObject()
	ft.Generation, ft.Spec.RotateToken = 2, 1
	ft.Status = o2operator.OpenObserveFleetTokenStatus{TokenID: "K1", TokenName: "edge", FleetID: "F1", Organization: "default", ObservedGeneration: 1, TokenSecret: "edge-token"}
	sec := ownedSecret("edge-token", "uid-ft", map[string]string{fleetTokenIDAnnotation: "K1"}, map[string][]byte{"token": []byte("o2ft_secret_1")})
	yes := true
	sec.Immutable = &yes
	k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{
		"POST /api/default/fleet/tokens":           answer(`{"id":"K2","name":"edge-r1","prefix":"o2ft_2","token":"o2ft_secret_2","fleet":{"id":"F1"}}`),
		"GET /api/default/fleet/tokens":            answer(`{"total":1,"items":[{"id":"K1","name":"edge","prefix":"o2ft_1","revoked":false,"fleet":{"id":"F1"}}]}`),
		"POST /api/default/fleet/tokens/K1/revoke": answer(`{}`),
	}, true, ft, sec)
	ready, _ := orgReady(t, k8s, &FleetTokenReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveFleetToken{})
	if ready == nil || ready.Reason != "SecretImmutable" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/default/fleet/tokens/K1/revoke")+o2.count("POST", "/api/default/fleet/tokens") != 0 {
		t.Fatal("the working token must not be revoked, nor a new one issued, while its Secret is immutable")
	}
}
