package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// scopeHarness has one selected rule in the binding's namespace and one in namespace "other"
func scopeHarness(t *testing.T) *harness {
	t.Helper()
	own := promRule("own", syncLabels, nodeDown())
	foreign := promRule("foreign", syncLabels, map[string]interface{}{"alert": "OtherDown", "expr": "zo_node_up < 1"})
	foreign.SetNamespace("other")
	h := newHarness(t, own, foreign)
	for _, ns := range []string{"observability", "other"} {
		obj := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: map[string]string{"team": "platform"}}}
		if err := h.k8s.Create(context.Background(), obj); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func (h *harness) setNamespaceSelector(sel *metav1.LabelSelector) {
	h.t.Helper()
	b := &o2operator.PrometheusRuleBinding{}
	if err := h.k8s.Get(context.Background(), h.binding, b); err != nil {
		h.t.Fatal(err)
	}
	b.Spec.NamespaceSelector = sel
	if err := h.k8s.Update(context.Background(), b); err != nil {
		h.t.Fatal(err)
	}
}

func alertNames(h *harness) map[string]bool {
	out := map[string]bool{}
	for _, a := range h.alerts() {
		out[a["name"].(string)] = true
	}
	return out
}

func TestBindingReadsOnlyItsNamespaceByDefault(t *testing.T) {
	h := scopeHarness(t)
	h.reconcile()
	if names := alertNames(h); len(names) != 1 || !names["NodeDown"] {
		t.Fatalf("a binding without namespaceSelector must read only its namespace, got %v", names)
	}
}

func TestCrossNamespaceSelectorRefusedWithoutGrant(t *testing.T) {
	for name, sel := range map[string]*metav1.LabelSelector{
		"empty selector":                {},
		"selector matching another one": {MatchLabels: map[string]string{"team": "platform"}},
	} {
		t.Run(name, func(t *testing.T) {
			h := scopeHarness(t)
			h.setNamespaceSelector(sel)
			b := h.reconcile()
			ready := meta.FindStatusCondition(b.Status.Conditions, "Ready")
			if ready == nil || ready.Reason != "CrossNamespaceNotAllowed" {
				t.Fatalf("expected CrossNamespaceNotAllowed, got %+v", ready)
			}
			if len(h.alerts()) != 0 {
				t.Fatalf("a refused binding must not create alerts, got %v", alertNames(h))
			}
		})
	}
}

func TestCrossNamespaceSelectorWithGrant(t *testing.T) {
	t.Setenv(EnvCrossNamespaceBindings, "observability")
	h := scopeHarness(t)
	h.setNamespaceSelector(&metav1.LabelSelector{})
	h.reconcile()
	if names := alertNames(h); !names["NodeDown"] || !names["OtherDown"] {
		t.Fatalf("a granted binding must read every selected namespace, got %v", names)
	}
}

func TestRevokedGrantKeepsExistingAlerts(t *testing.T) {
	t.Setenv(EnvCrossNamespaceBindings, "*")
	h := scopeHarness(t)
	h.setNamespaceSelector(&metav1.LabelSelector{})
	h.reconcile()
	if len(h.alerts()) != 2 {
		t.Fatalf("setup: expected 2 alerts, got %v", alertNames(h))
	}

	t.Setenv(EnvCrossNamespaceBindings, "")
	writes := h.o2.count("PUT") + h.o2.count("POST") + h.o2.count("DELETE")
	b := h.reconcile()
	if ready := meta.FindStatusCondition(b.Status.Conditions, "Ready"); ready == nil || ready.Reason != "CrossNamespaceNotAllowed" {
		t.Fatalf("expected CrossNamespaceNotAllowed, got %+v", ready)
	}
	if len(h.alerts()) != 2 || h.o2.count("PUT")+h.o2.count("POST")+h.o2.count("DELETE") != writes {
		t.Fatalf("alerts from other namespaces must be kept untouched, got %v", alertNames(h))
	}
}

func TestSelectorMatchingOnlyOwnNamespaceAllowed(t *testing.T) {
	h := scopeHarness(t)
	h.setNamespaceSelector(&metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "observability"}})
	ns := &corev1.Namespace{}
	_ = h.k8s.Get(context.Background(), clientKey("observability"), ns)
	ns.Labels["kubernetes.io/metadata.name"] = "observability"
	if err := h.k8s.Update(context.Background(), ns); err != nil {
		t.Fatal(err)
	}
	b := h.reconcile()
	if ready := meta.FindStatusCondition(b.Status.Conditions, "Ready"); ready == nil || ready.Status != metav1.ConditionTrue {
		t.Fatalf("a selector matching only the binding's namespace needs no grant, got %+v", ready)
	}
}

func clientKey(name string) types.NamespacedName { return types.NamespacedName{Name: name} }
