package controller

import (
	"context"
	"net/http"
	"testing"

	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func TestATemporaryDeleteFailureIsRequeuedOnItsOwnSchedule(t *testing.T) {
	// RE1: the error backoff of an object grows with every earlier failure, sync ones included, and an object being deleted
	// is not enqueued by its own updates or its Config, so a kept temporary failure schedules its own retry.
	for _, kind := range deleteKinds()[:6] {
		t.Run(kind.name, func(t *testing.T) {
			k8s, _, obj, r := deleteFixture(t, kind, http.StatusServiceUnavailable)
			res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
			if err != nil || res.RequeueAfter != deleteTemporaryRetry || !finalizerKept(t, k8s, obj) {
				t.Fatalf("a 503 keeps the finalizer and is retried after %v: %v %+v", deleteTemporaryRetry, err, res)
			}
		})
	}
	t.Run("config not ready", func(t *testing.T) {
		kind := deleteKinds()[4]
		k8s, _, obj, r := deleteFixture(t, kind, http.StatusOK)
		setConfigReady(t, k8s, "False")
		res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
		if err != nil || res.RequeueAfter != deleteTemporaryRetry {
			t.Fatalf("an unready Config is retried after %v, so its recovery is seen: %v %+v", deleteTemporaryRetry, err, res)
		}
	})
	t.Run("binding", func(t *testing.T) {
		h := newHarness(t, promRule("r", syncLabels, nodeDown()))
		h.reconcile()
		cfg := &o2operator.OpenObserveConfig{}
		_ = h.k8s.Get(context.Background(), types.NamespacedName{Namespace: "observability", Name: "o2"}, cfg)
		cfg.Status.Conditions[0].Status = "False"
		_ = h.k8s.Status().Update(context.Background(), cfg)
		b := &o2operator.PrometheusRuleBinding{}
		_ = h.k8s.Get(context.Background(), h.binding, b)
		_ = h.k8s.Delete(context.Background(), b)
		res, err := h.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: h.binding})
		if err != nil || res.RequeueAfter != deleteTemporaryRetry {
			t.Fatalf("a binding's temporary cleanup failure is retried after %v: %v %+v", deleteTemporaryRetry, err, res)
		}
	})
}
