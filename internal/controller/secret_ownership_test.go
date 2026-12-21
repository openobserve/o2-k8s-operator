package controller

import (
	"context"
	"net/http"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// replaceSecretAfterCheck swaps the Secret for a foreign one right after the dry run that ends each controller's ownership check.
func replaceSecretAfterCheck(k8s client.Client, name string) client.Client {
	swap := func(ctx context.Context, c client.WithWatch) error {
		sec := &corev1.Secret{}
		err := c.Get(ctx, types.NamespacedName{Namespace: "ns", Name: name}, sec)
		if apierrors.IsNotFound(err) {
			return c.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"}, Data: map[string][]byte{"token": []byte("foreign")}})
		}
		if err != nil {
			return err
		}
		sec.OwnerReferences, sec.Data = nil, map[string][]byte{"token": []byte("foreign")}
		return c.Update(ctx, sec)
	}
	return interceptor.NewClient(k8s.(client.WithWatch), interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			o := &client.CreateOptions{}
			o.ApplyOptions(opts)
			if err := c.Create(ctx, obj, opts...); err != nil || obj.GetName() != name || len(o.DryRun) == 0 {
				return err
			}
			return swap(ctx, c)
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			o := &client.UpdateOptions{}
			o.ApplyOptions(opts)
			if err := c.Update(ctx, obj, opts...); err != nil || obj.GetName() != name || len(o.DryRun) == 0 {
				return err
			}
			return swap(ctx, c)
		},
	})
}

func TestTokenSecretReplacedAfterTheCheckIsNeverWritten(t *testing.T) {
	ingestion := func() client.Object {
		it := newIngestionToken()
		it.UID = "uid-it"
		return it
	}
	account := func() client.Object {
		sa := newServiceAccount()
		sa.UID = "uid-sa"
		return sa
	}
	integration := func() client.Object {
		ii := newIntegration()
		ii.UID = "uid-ii"
		return ii
	}
	cases := []struct {
		name, secret string
		obj          func() client.Object
		handlers     map[string]http.HandlerFunc
		r            func(client.Client) reconcile.Reconciler
	}{
		{"IngestionToken", "ship-token", ingestion, map[string]http.HandlerFunc{
			"GET /api/organizations":                   answer(orgsBody),
			"GET /api/default/ingestion-tokens":        answer(`{"data":[]}`),
			"POST /api/default/ingestion-tokens":       answer(`{"data":{"name":"ship","token":"o2oi_NEW","enabled":true}}`),
			"PATCH /api/default/ingestion-tokens/ship": answer(`{"code":200}`),
		}, func(c client.Client) reconcile.Reconciler {
			return &IngestionTokenReconciler{Client: c, Scheme: c.Scheme()}
		}},
		{"ServiceAccount", "ci-creds", account, map[string]http.HandlerFunc{
			"GET /api/organizations":             answer(orgsBody),
			"GET /api/default/service_accounts":  answer(`{"data":[]}`),
			"POST /api/default/service_accounts": answer(`{"token":"SATOKEN1","user":"ci@example.com"}`),
		}, func(c client.Client) reconcile.Reconciler {
			return &ServiceAccountReconciler{Client: c, Scheme: c.Scheme()}
		}},
		{"FleetToken", "edge-token", func() client.Object { return fleetTokenObject() }, map[string]http.HandlerFunc{
			"POST /api/default/fleet/tokens": answer(`{"id":"K1","name":"edge","prefix":"o2ft_1","token":"o2ft_secret_1","fleet":{"id":"F1"}}`),
		}, func(c client.Client) reconcile.Reconciler {
			return &FleetTokenReconciler{Client: c, Scheme: c.Scheme()}
		}},
		{"IncidentIntegration", "grafana-token", integration, map[string]http.HandlerFunc{
			"GET /api/organizations":                                 answer(orgsBody),
			"POST /api/v2/default/incidents/integrations":            answer(`{"id":"I1","name":"grafana","token":"o2iat_one","enabled":true}`),
			"PATCH /api/v2/default/incidents/integrations/I1/enable": answer(`{}`),
		}, func(c client.Client) reconcile.Reconciler {
			return &IncidentIntegrationReconciler{Client: c, Scheme: c.Scheme()}
		}},
	}
	scheme := runtime.NewScheme()
	_ = o2operator.AddToScheme(scheme)
	for _, tc := range cases {
		for _, owned := range []bool{false, true} {
			obj := tc.obj()
			objs := []client.Object{obj}
			if owned {
				sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: tc.secret, Namespace: "ns"}, Data: map[string][]byte{"token": []byte("old")}}
				if err := controllerutil.SetControllerReference(obj, sec, scheme); err != nil {
					t.Fatal(err)
				}
				objs = append(objs, sec)
			}
			k8s, _ := orgFixture(t, tc.handlers, true, objs...)
			raced := replaceSecretAfterCheck(k8s, tc.secret)
			_, _ = tc.r(raced).Reconcile(context.Background(), ctrl.Request{NamespacedName: entKey})
			got := tc.obj()
			if err := k8s.Get(context.Background(), entKey, got); err != nil {
				t.Fatal(err)
			}
			if ready := meta.FindStatusCondition(testConditions(got), "Ready"); ready == nil || ready.Reason != "SecretNotOwned" {
				t.Errorf("%s (owned before: %v): Ready = %+v", tc.name, owned, ready)
			}
			sec := &corev1.Secret{}
			if err := k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: tc.secret}, sec); err != nil {
				t.Fatal(err)
			}
			if string(sec.Data["token"]) != "foreign" || len(sec.Data) != 1 || len(sec.OwnerReferences) != 0 {
				t.Errorf("%s (owned before: %v): the foreign Secret was written: %v", tc.name, owned, sec.Data)
			}
		}
	}
}

// testConditions returns the conditions of the token-writing kinds.
func testConditions(obj client.Object) []metav1.Condition {
	switch o := obj.(type) {
	case *o2operator.OpenObserveFleetToken:
		return o.Status.Conditions
	case *o2operator.OpenObserveIncidentIntegration:
		return o.Status.Conditions
	}
	if c := identityConditions(obj); c != nil {
		return *c
	}
	return nil
}
