package controller

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

func TestDryRunCF06DeleteReleasesOnlyItsOwnFinalizer(t *testing.T) {
	o2, url := readOnlyServer(t, alertServer(true, true))
	alert := dryRunAlert()
	alert.Finalizers = []string{alertFinalizer, "openobserve.ai/archive", "example.org/keep"}
	now := metav1.Now()
	alert.DeletionTimestamp = &now
	k8s := dryRunCluster(t, url, alert)
	key := types.NamespacedName{Namespace: "ns", Name: "a"}
	if _, err := alertRec(k8s).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if w := o2.violations(); len(w) > 0 {
		t.Fatalf("a DryRun delete sent %v", w)
	}
	got := &o2operator.OpenObserveAlert{}
	if err := k8s.Get(context.Background(), key, got); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Finalizers, []string{"openobserve.ai/archive", "example.org/keep"}) {
		t.Errorf("finalizers %v; only %s may be removed", got.Finalizers, alertFinalizer)
	}
}

// unrelatedSecret is a Secret named name that no resource of the test controls.
func unrelatedSecret(name string) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"}, Data: map[string][]byte{"token": []byte("other")}}
}

func TestDryRunCF04TokenKindsNameSecretNotOwned(t *testing.T) {
	cases := dryRunCases()
	ft := cases["FleetToken"].obj.(*o2operator.OpenObserveFleetToken)
	it := cases["IngestionToken"].obj.(*o2operator.OpenObserveIngestionToken)
	it.Spec.TokenSecretRef = &o2operator.IngestionTokenSecretRef{Name: "taken"}
	sa := cases["OpenObserveServiceAccount"].obj.(*o2operator.OpenObserveServiceAccount)
	sa.Spec.TokenSecretRef = &o2operator.ServiceAccountTokenSecretRef{Name: "taken"}
	ii := cases["IncidentIntegration"].obj.(*o2operator.OpenObserveIncidentIntegration)
	ii.Spec.TokenSecretRef = &o2operator.IncidentTokenSecretRef{Name: "taken"}
	for kind, secret := range map[string]string{"FleetToken": ft.Spec.TokenSecretRef.Name, "IngestionToken": "taken",
		"OpenObserveServiceAccount": "taken", "IncidentIntegration": "taken"} {
		t.Run(kind, func(t *testing.T) {
			p, _, _ := planOf(t, map[string]http.HandlerFunc{}, cases[kind].obj, cases[kind].rec, unrelatedSecret(secret))
			if p.Action != o2operator.PlanActionUnknown || !strings.Contains(p.Message, o2operator.ReasonSecretNotOwned) {
				t.Errorf("plan = %+v, want Unknown naming SecretNotOwned", p)
			}
		})
	}
}

// ownedTokenSecret is the token Secret name controlled by owner, with annotations and a token value.
func ownedTokenSecret(owner client.Object, kind, name string, ann map[string]string, token string) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Annotations: ann,
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "openobserve.ai/v1alpha1", Kind: kind, Name: owner.GetName(), UID: owner.GetUID(),
			Controller: ptrTo(true)}}}, Data: map[string][]byte{"token": []byte(token)}}
}

func TestDryRunCF09TokensRecoverableFromTheirOwnSecret(t *testing.T) {
	cases := dryRunCases()
	ft := cases["FleetToken"].obj.(*o2operator.OpenObserveFleetToken)
	ft.UID = "uid-ft"
	sec := ownedTokenSecret(ft, "FleetToken", ft.Spec.TokenSecretRef.Name, map[string]string{fleetTokenIDAnnotation: "K1"}, "held")
	p, _, _ := planOf(t, map[string]http.HandlerFunc{}, ft, cases["FleetToken"].rec, sec)
	if p.Action != o2operator.PlanActionUnknown || !strings.Contains(p.Message, "K1") {
		t.Errorf("fleet token plan = %+v, want Unknown naming the token K1 its Secret already holds", p)
	}

	it := cases["IngestionToken"].obj.(*o2operator.OpenObserveIngestionToken)
	it.UID, it.Spec.TokenSecretRef = "uid-it", &o2operator.IngestionTokenSecretRef{Name: "it-token"}
	sec = ownedTokenSecret(it, "IngestionToken", "it-token", map[string]string{ingestionTokenSecretAnn: "it"}, "SERVER-TOKEN")
	p, _, _ = planOf(t, map[string]http.HandlerFunc{
		"GET /api/default/ingestion-tokens": answer(`{"data":[{"name":"it","description":"","enabled":false,"token":"SERVER-TOKEN","is_default":false}]}`),
	}, it, cases["IngestionToken"].rec, sec)
	if p.Action != o2operator.PlanActionUpdate || strings.Contains(p.Message, o2operator.ReasonIngestionTokenExists) {
		t.Errorf("ingestion token plan = %+v, want Update: Enforce owns the token its own Secret holds", p)
	}
}

func TestDryRunCF08ForcedObserveOnlyClearsAnEnforcePlan(t *testing.T) {
	_, url := readOnlyServer(t, map[string]http.HandlerFunc{})
	fl := dryRunCases()["Fleet"].obj.(*o2operator.OpenObserveFleet)
	fl.Spec.ManagementPolicy, fl.Generation = o2operator.ManagementPolicyEnforce, 2
	fl.Status.PlannedChanges = &o2operator.PlannedChanges{Action: o2operator.PlanActionNoChange, ObservedGeneration: 1}
	k8s := dryRunCluster(t, url, fl)
	key := types.NamespacedName{Namespace: "ns", Name: fl.Name}
	_, _ = (&FleetReconciler{Client: k8s, Scheme: k8s.Scheme(), ObserveOnly: true}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	got := &o2operator.OpenObserveFleet{}
	_ = k8s.Get(context.Background(), key, got)
	if got.Status.PlannedChanges != nil {
		t.Errorf("an Enforce Fleet under forced observe-only keeps the generation-1 plan: %+v", got.Status.PlannedChanges)
	}
}

func TestDryRunCF14HandBuiltChangesStayWithinTheLimit(t *testing.T) {
	long := strings.Repeat("rule-", 80)
	k := dryRunKind{
		connect: func(context.Context) (dryRunEnv, error) {
			return dryRunEnv{ro: &openobserve.Client{}, org: "default"}, nil
		},
		plan: func(context.Context, dryRunEnv) (*dryRunPlan, error) {
			return &dryRunPlan{extra: []o2operator.PlannedChange{rawChange("alerts.NodeDown", "(absent)", "create from ns/"+long)}}, nil
		},
	}
	out, err := computePlan(context.Background(), nil, dryRunAlert(), k)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Truncated {
		t.Error("a cut value must set truncated")
	}
	for _, c := range out.Changes {
		if n := utf8.RuneCountInString(c.Desired); n > o2operator.PlannedValueLimit {
			t.Errorf("%s: desired has %d characters, the limit is %d", c.Path, n, o2operator.PlannedValueLimit)
		}
	}
}
