package webhook

import (
	"context"
	"strings"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

func TestFleetConfigWithAnExportPlaceholderIsRefused(t *testing.T) {
	c := orgWebhookClient(t)
	v := orgValidatorFor(t, c, NewFleetConfigValidator(c, true))
	fc := &v1.OpenObserveFleetConfig{ObjectMeta: metav1.ObjectMeta{Name: "otel", Namespace: "ns"}, Spec: v1.OpenObserveFleetConfigSpec{
		ConfigRef: v1.ConfigReference{Name: "o2"}, Adopt: true, YAML: "exporters:\n  otlp:\n    headers:\n      X-Key: " + openobserve.SecretPlaceholder + "\n"}}
	resp := v.Handle(context.Background(), orgRequest(t, admissionv1.Create, fc, nil))
	if resp.Allowed || !strings.Contains(resp.Result.Message, "spec.yaml:exporters.otlp.headers.X-Key: still holds "+openobserve.SecretPlaceholder) {
		t.Fatalf("create: %+v", resp.Result)
	}
	finalized := fc.DeepCopy()
	finalized.Finalizers = []string{"openobserve.ai/fleetconfig-finalizer"}
	if resp := v.Handle(context.Background(), orgRequest(t, admissionv1.Update, finalized, fc)); !resp.Allowed {
		t.Fatalf("a metadata change of an object that holds a placeholder must pass, or it could not be cleaned up: %+v", resp.Result)
	}
}

func TestFleetConfigWithAPlaceholderInALaterDocumentIsRefused(t *testing.T) {
	c := orgWebhookClient(t)
	v := orgValidatorFor(t, c, NewFleetConfigValidator(c, true))
	fc := &v1.OpenObserveFleetConfig{ObjectMeta: metav1.ObjectMeta{Name: "otel", Namespace: "ns"}, Spec: v1.OpenObserveFleetConfigSpec{
		ConfigRef: v1.ConfigReference{Name: "o2"}, YAML: "receivers:\n  otlp: {}\n---\nexporters:\n  otlp:\n    headers:\n      X-Key: " + openobserve.SecretPlaceholder + "\n"}}
	resp := v.Handle(context.Background(), orgRequest(t, admissionv1.Create, fc, nil))
	if resp.Allowed || !strings.Contains(resp.Result.Message, "spec.yaml:exporters.otlp.headers.X-Key (document 2): still holds "+openobserve.SecretPlaceholder) {
		t.Fatalf("a placeholder in document 2 must be refused: %+v", resp.Result)
	}
}

func TestSyntheticWithAnExportPlaceholderIsRefused(t *testing.T) {
	spec := v1.OpenObserveSyntheticSpec{Name: "n", Type: "http", Target: "https://example.com", Locations: []string{"l1"},
		Auth: &v1.SyntheticAuth{Type: "bearer", SecretRef: &v1.SyntheticAuthSecretRef{Name: openobserve.SecretPlaceholder}}}
	checkErrors(t, "auth secret placeholder", syntheticSpecErrors(&v1.OpenObserveSynthetic{Spec: spec}), "spec.auth.secretRef.name: still holds")
}

func TestDestinationWithAnExportPlaceholderIsRefusedBeforeAnyLookup(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	v := &DestinationValidator{}
	_ = v.InjectDecoder(admission.NewDecoder(scheme))
	dest := &v1.OpenObserveDestination{ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "ns"}, Spec: v1.OpenObserveDestinationSpec{
		ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "d", Type: "http", URL: "https://example.com", Template: "t",
		Metadata: map[string]string{"routing_key": openobserve.SecretPlaceholder}}}
	resp := v.Handle(context.Background(), orgRequest(t, admissionv1.Create, dest, nil))
	if resp.Allowed || !strings.Contains(resp.Result.Message, "spec.metadata.routing_key: still holds") {
		t.Fatalf("create: %+v", resp.Result)
	}
}
