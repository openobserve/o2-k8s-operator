package controller

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// exportedFleetYAML is collector YAML as o2 export writes it, with one credential withheld.
var exportedFleetYAML = "exporters:\n  otlp:\n    endpoint: https://example.com\n    headers:\n      Authorization: " + openobserve.SecretPlaceholder + "\n"

func TestFleetConfigWithAnExportPlaceholderIsNeverPublished(t *testing.T) {
	fc := fleetConfigObject(exportedFleetYAML)
	fc.Spec.Adopt = true
	k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/fleet/configs/otel":            answer(`{"id":"otel","latest_version":1}`),
		"GET /api/default/fleet/configs/otel/versions/1": answer(`{"yaml":"exporters: {}"}`),
		"POST /api/default/fleet/configs/validate":       answer(`{"issues":{}}`),
		"POST /api/default/fleet/configs/otel/versions":  answer(`{"version":2}`),
	}, true, fc)
	key := types.NamespacedName{Namespace: "ns", Name: "otel"}
	r := &FleetConfigReconciler{Client: k8s, Scheme: k8s.Scheme()}
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	got := &o2operator.OpenObserveFleetConfig{}
	_ = k8s.Get(context.Background(), key, got)
	ready := meta.FindStatusCondition(got.Status.Conditions, "Ready")
	if ready == nil || ready.Reason != "UnresolvedCredentials" || !strings.Contains(ready.Message, "spec.yaml:exporters.otlp.headers.Authorization") {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.total() != 0 {
		t.Fatalf("a spec holding a placeholder sent %d requests", o2.total())
	}
	got.Spec.YAML, got.Generation = strings.Replace(exportedFleetYAML, openobserve.SecretPlaceholder, "${env:O2_AUTH}", 1), 2
	_ = k8s.Update(context.Background(), got)
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	if pubs := o2.find("POST", "/api/default/fleet/configs/otel/versions"); len(pubs) != 1 || strings.Contains(pubs[0].Body["yaml"].(string), openobserve.SecretPlaceholder) {
		t.Fatalf("the resolved yaml must be published once: %+v", pubs)
	}
}

func TestFleetConfigWithAPlaceholderInALaterDocumentIsNeverPublished(t *testing.T) {
	fc := fleetConfigObject("receivers:\n  otlp: {}\n---\n" + exportedFleetYAML)
	fc.Spec.Adopt = true
	k8s, o2 := orgFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/fleet/configs/otel":            answer(`{"id":"otel","latest_version":1}`),
		"GET /api/default/fleet/configs/otel/versions/1": answer(`{"yaml":"exporters: {}"}`),
		"POST /api/default/fleet/configs/validate":       answer(`{"issues":{}}`),
		"POST /api/default/fleet/configs/otel/versions":  answer(`{"version":2}`),
	}, true, fc)
	key := types.NamespacedName{Namespace: "ns", Name: "otel"}
	r := &FleetConfigReconciler{Client: k8s, Scheme: k8s.Scheme()}
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	got := &o2operator.OpenObserveFleetConfig{}
	_ = k8s.Get(context.Background(), key, got)
	ready := meta.FindStatusCondition(got.Status.Conditions, "Ready")
	if ready == nil || ready.Reason != "UnresolvedCredentials" || !strings.Contains(ready.Message, "exporters.otlp.headers.Authorization (document 2)") || o2.total() != 0 {
		t.Fatalf("a placeholder in document 2 must block the sync: %+v, %d requests", ready, o2.total())
	}
}

func TestSyntheticWithAnExportPlaceholderIsNeverWritten(t *testing.T) {
	syn := newSynthetic(true)
	syn.Spec.Config = &runtime.RawExtension{Raw: []byte(`{"method":"GET","headers":[{"name":"X-Key","value":"` + openobserve.SecretPlaceholder + `"}]}`)}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":       answer(orgsBody),
		"GET /api/default/synthetics":  answer(`{"checks":[{"id":"SYN1","name":"homepage"}],"total":1}`),
		"POST /api/default/synthetics": answer(`{"id":"SYN2","name":"homepage"}`),
	}, syn, probeSecret())
	got, _ := reconcileSynthetic(t, k8s)
	ready := meta.FindStatusCondition(got.Status.Conditions, "Ready")
	if ready == nil || ready.Reason != "UnresolvedCredentials" || !strings.Contains(ready.Message, "spec.config.headers[0].value") {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.total() != 0 {
		t.Fatalf("a spec holding a placeholder sent %d requests", o2.total())
	}
}

func TestDestinationWithAnExportPlaceholderIsNeverWritten(t *testing.T) {
	dest := &o2operator.OpenObserveDestination{
		ObjectMeta: metav1.ObjectMeta{Name: "dest", Namespace: "ns", Generation: 1, Finalizers: []string{destinationFinalizer}},
		Spec: o2operator.OpenObserveDestinationSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "dest", Type: "http",
			URL: "https://user:" + openobserve.SecretPlaceholder + "@example.com/hook", Template: "tmpl",
			Headers: map[string]string{"Authorization": openobserve.SecretPlaceholder, "Content-Type": "application/json"}},
	}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)}, dest)
	key := types.NamespacedName{Namespace: "ns", Name: "dest"}
	if _, err := (&DestinationReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("a placeholder waits for a spec change, it is no error to retry: %v", err)
	}
	got := &o2operator.OpenObserveDestination{}
	_ = k8s.Get(context.Background(), key, got)
	ready := meta.FindStatusCondition(got.Status.Conditions, "Ready")
	if ready == nil || ready.Reason != "UnresolvedCredentials" || !strings.Contains(ready.Message, "spec.headers.Authorization, spec.url") {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.total() != 0 {
		t.Fatalf("a spec holding a placeholder sent %d requests", o2.total())
	}
}
