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
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// orgWebhookClient is a fake cluster with Configs o2 (consenting) and plain in ns, a shared Config in ns2 for the same server, and objs.
func orgWebhookClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1.AddToScheme(scheme)
	config := func(ns, name string, consent bool, endpoint string) *v1.OpenObserveConfig {
		c := &v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
			Spec: v1.OpenObserveConfigSpec{Endpoint: endpoint, Organization: "default", CredentialsSecretRef: v1.SecretReference{Name: "creds"}}}
		if consent {
			c.Annotations = map[string]string{orgWebhookConsentAnnotation: "org"}
		}
		return c
	}
	secret := func(ns string) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: ns}, Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}
	}
	objs = append(objs, config("ns", "o2", true, "https://o2.example.com"), config("ns", "plain", false, "https://o2.example.com"),
		config("ns2", "o2", true, "HTTPS://O2.example.com/"), secret("ns"), secret("ns2"))
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

func orgRequest(t *testing.T, op admissionv1.Operation, obj, old client.Object) admission.Request {
	t.Helper()
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	req := admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{Operation: op, Name: obj.GetName(), Namespace: obj.GetNamespace(), Object: runtime.RawExtension{Raw: raw}}}
	if old != nil {
		oldRaw, _ := json.Marshal(old)
		req.OldObject = runtime.RawExtension{Raw: oldRaw}
	}
	return req
}

func orgValidatorFor(t *testing.T, c client.Client, v *OrgValidator) *OrgValidator {
	t.Helper()
	_ = v.InjectDecoder(admission.NewDecoder(c.Scheme()))
	return v
}

func settings(ns, name, config string) *v1.OpenObserveOrgSettings {
	interval := int64(30)
	return &v1.OpenObserveOrgSettings{TypeMeta: metav1.TypeMeta{APIVersion: "openobserve.ai/v1alpha1", Kind: "OrgSettings"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       v1.OpenObserveOrgSettingsSpec{ConfigRef: v1.ConfigReference{Name: config}, ScrapeInterval: &interval}}
}

func TestOrgWebhookGate(t *testing.T) {
	c := orgWebhookClient(t)
	off := orgValidatorFor(t, c, NewOrgSettingsValidator(c, false))
	resp := off.Handle(context.Background(), orgRequest(t, admissionv1.Create, settings("ns", "s", "o2"), nil))
	if resp.Allowed || !strings.Contains(resp.Result.Message, "O2_ENABLE_ORG_KINDS") || !strings.Contains(resp.Result.Message, "config.orgKinds") {
		t.Fatalf("disabled kind: %+v", resp.Result)
	}
	on := orgValidatorFor(t, c, NewOrgSettingsValidator(c, true))
	if resp := on.Handle(context.Background(), orgRequest(t, admissionv1.Create, settings("ns", "s", "o2"), nil)); !resp.Allowed {
		t.Fatalf("enabled kind refused: %+v", resp.Result)
	}
}

func TestOrgWebhookLetsMetadataChangesAndDeletesThroughWhileOff(t *testing.T) {
	c := orgWebhookClient(t)
	off := orgValidatorFor(t, c, NewOrgSettingsValidator(c, false))
	old := settings("ns", "s", "o2")
	obj := settings("ns", "s", "o2")
	obj.Finalizers = nil
	old.Finalizers = []string{"openobserve.ai/orgsettings-finalizer"}
	if resp := off.Handle(context.Background(), orgRequest(t, admissionv1.Update, obj, old)); !resp.Allowed {
		t.Fatalf("finalizer removal refused: %+v", resp.Result)
	}
	if resp := off.Handle(context.Background(), orgRequest(t, admissionv1.Delete, obj, nil)); !resp.Allowed {
		t.Fatalf("delete refused: %+v", resp.Result)
	}
	changed := settings("ns", "s", "o2")
	interval := int64(60)
	changed.Spec.ScrapeInterval = &interval
	if resp := off.Handle(context.Background(), orgRequest(t, admissionv1.Update, changed, old)); resp.Allowed {
		t.Fatal("a spec change must be refused while the kind is off")
	}
}

func TestOrgWebhookNeedsConsent(t *testing.T) {
	c := orgWebhookClient(t)
	v := orgValidatorFor(t, c, NewOrgSettingsValidator(c, true))
	resp := v.Handle(context.Background(), orgRequest(t, admissionv1.Create, settings("ns", "s", "plain"), nil))
	if resp.Allowed || !strings.Contains(resp.Result.Message, "ns/plain") || !strings.Contains(resp.Result.Message, orgWebhookConsentAnnotation) {
		t.Fatalf("no consent: %+v", resp.Result)
	}
}

func TestOrgWebhookOnePerOrganizationAcrossNamespaces(t *testing.T) {
	held := settings("ns", "first", "o2")
	c := orgWebhookClient(t, held)
	v := orgValidatorFor(t, c, NewOrgSettingsValidator(c, true))
	resp := v.Handle(context.Background(), orgRequest(t, admissionv1.Create, settings("ns2", "second", "o2"), nil))
	if resp.Allowed || !strings.Contains(resp.Result.Message, "ns/first") {
		t.Fatalf("second OrgSettings for the same server and organization: %+v", resp.Result)
	}
	other := settings("ns2", "other-org", "o2")
	other.Spec.Org = "another"
	if resp := v.Handle(context.Background(), orgRequest(t, admissionv1.Create, other, nil)); !resp.Allowed {
		t.Fatalf("another organization refused: %+v", resp.Result)
	}
}

func TestOncallRoutingExactlyOneTeam(t *testing.T) {
	for _, tc := range []struct {
		name string
		spec v1.OpenObserveOncallRoutingConfigSpec
		want string
	}{
		{"ref", v1.OpenObserveOncallRoutingConfigSpec{DefaultTeamRef: "ops"}, ""},
		{"id", v1.OpenObserveOncallRoutingConfigSpec{DefaultTeamID: "T1"}, ""},
		{"name", v1.OpenObserveOncallRoutingConfigSpec{DefaultTeamName: "ops"}, ""},
		{"none", v1.OpenObserveOncallRoutingConfigSpec{}, "exactly one"},
		{"two", v1.OpenObserveOncallRoutingConfigSpec{DefaultTeamRef: "ops", DefaultTeamID: "T1"}, "exactly one"},
	} {
		checkErrors(t, tc.name, oncallRoutingSpecErrors(&tc.spec), tc.want)
	}
}

func TestOrgKindSpecErrors(t *testing.T) {
	v, dup, bad := "0.163.1", []string{"otlp_http", "OTLPHTTP"}, int64(2)
	checkErrors(t, "fleet settings valid", fleetSettingsSpecErrors(&v1.OpenObserveFleetSettingsSpec{TargetCollectorVersion: &v, RestrictedComponents: []string{"exec"}}), "")
	checkErrors(t, "components the server merges", fleetSettingsSpecErrors(&v1.OpenObserveFleetSettingsSpec{RestrictedComponents: dup}), "same component")
	vbad := "v1.0.0"
	checkErrors(t, "version with v", fleetSettingsSpecErrors(&v1.OpenObserveFleetSettingsSpec{TargetCollectorVersion: &vbad}), "MAJOR.MINOR.PATCH")
	checkErrors(t, "heartbeat too short", fleetSettingsSpecErrors(&v1.OpenObserveFleetSettingsSpec{FleetDefaults: &v1.FleetSettingsValues{HeartbeatIntervalSecs: &bad}}), "between 5 and 3600")
	checkErrors(t, "fleet default name", fleetSpecErrors(&v1.OpenObserveFleetSpec{Name: "default"}), "built-in fleet")
	checkErrors(t, "fleet two configs", fleetSpecErrors(&v1.OpenObserveFleetSpec{Name: "edge", FleetConfigRef: "a", ConfigID: "b"}), "set one, not both")
	checkErrors(t, "token two fleets", fleetTokenSpecErrors(&v1.OpenObserveFleetTokenSpec{Name: "t", FleetRef: "a", FleetID: "b", TokenSecretRef: v1.FleetTokenSecretRef{Name: "s"}}), "set one")
	checkErrors(t, "token padded name", fleetTokenSpecErrors(&v1.OpenObserveFleetTokenSpec{Name: " t", TokenSecretRef: v1.FleetTokenSecretRef{Name: "s"}}), "whitespace")
	fc := &v1.OpenObserveFleetConfig{ObjectMeta: metav1.ObjectMeta{Name: "validate"}, Spec: v1.OpenObserveFleetConfigSpec{YAML: "x"}}
	checkErrors(t, "reserved config id", fleetConfigSpecErrors(fc), "reserved")
	freq := int64(30)
	checkErrors(t, "calibration too often", alertCalibrationSpecErrors(&v1.OpenObserveAlertCalibrationConfigSpec{FrequencyMinutes: &freq}), "between 60 and 43200")
	series := int64(10)
	checkErrors(t, "series too low", orgSettingsSpecErrors(&v1.OpenObserveOrgSettingsSpec{MaxSeriesPerQuery: &series}), "between 1000 and 1000000")
}

func TestFleetConfigDescriptionAndTokenFieldsAreFixed(t *testing.T) {
	c := orgWebhookClient(t)
	fcv := orgValidatorFor(t, c, NewFleetConfigValidator(c, true))
	old := &v1.OpenObserveFleetConfig{ObjectMeta: metav1.ObjectMeta{Name: "otel", Namespace: "ns"},
		Spec: v1.OpenObserveFleetConfigSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, YAML: "x", Description: "a"}}
	changed := old.DeepCopy()
	changed.Spec.Description = "b"
	if resp := fcv.Handle(context.Background(), orgRequest(t, admissionv1.Update, changed, old)); resp.Allowed || !strings.Contains(resp.Result.Message, "description") {
		t.Fatalf("description change: %+v", resp.Result)
	}
	ftv := orgValidatorFor(t, c, NewFleetTokenValidator(c, true))
	tok := &v1.OpenObserveFleetToken{ObjectMeta: metav1.ObjectMeta{Name: "t", Namespace: "ns"},
		Spec: v1.OpenObserveFleetTokenSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Name: "edge", TokenSecretRef: v1.FleetTokenSecretRef{Name: "s"}}}
	rotated := tok.DeepCopy()
	rotated.Spec.RotateToken = 1
	if resp := ftv.Handle(context.Background(), orgRequest(t, admissionv1.Update, rotated, tok)); !resp.Allowed {
		t.Fatalf("rotation refused: %+v", resp.Result)
	}
	renamed := tok.DeepCopy()
	renamed.Spec.Name = "edge2"
	if resp := ftv.Handle(context.Background(), orgRequest(t, admissionv1.Update, renamed, tok)); resp.Allowed {
		t.Fatal("a token rename must be refused")
	}
}

func TestOrgWebhookOnePerOrganizationIgnoresTheDefaultPort(t *testing.T) {
	port := &v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns3", Annotations: map[string]string{orgWebhookConsentAnnotation: "org"}},
		Spec: v1.OpenObserveConfigSpec{Endpoint: "https://o2.example.com:443", Organization: "default", CredentialsSecretRef: v1.SecretReference{Name: "creds"}}}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns3"}, Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}
	c := orgWebhookClient(t, settings("ns", "first", "o2"), port, secret)
	v := orgValidatorFor(t, c, NewOrgSettingsValidator(c, true))
	resp := v.Handle(context.Background(), orgRequest(t, admissionv1.Create, settings("ns3", "second", "o2"), nil))
	if resp.Allowed || !strings.Contains(resp.Result.Message, "ns/first") {
		t.Fatalf("https://o2.example.com:443 is the server of ns/first: %+v", resp.Result)
	}
}
