package controller

import (
	"context"
	"net/http"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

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

// nonGETs counts the requests that could change something on the fake OpenObserve.
func nonGETs(o2 *driftO2) int {
	o2.mu.Lock()
	defer o2.mu.Unlock()
	n := 0
	for _, c := range o2.calls {
		if c.Method != http.MethodGet {
			n++
		}
	}
	return n
}

func TestSyntheticWithASecretHoldingThePlaceholderIsNeverWritten(t *testing.T) {
	placeholder := "Bearer " + openobserve.SecretPlaceholder
	cases := []struct {
		name, field string
		edit        func(*o2operator.OpenObserveSynthetic, *corev1.Secret)
	}{
		{"basic auth password", "spec.auth (Secret probe, key password)", func(_ *o2operator.OpenObserveSynthetic, s *corev1.Secret) {
			s.Data["password"] = []byte(openobserve.SecretPlaceholder)
		}},
		{"bearer token", "spec.auth (Secret probe, key token)", func(syn *o2operator.OpenObserveSynthetic, s *corev1.Secret) {
			syn.Spec.Auth.Type = "bearer"
			s.Data["token"] = []byte(placeholder)
		}},
		{"cookie", "spec.cookies[0] (Secret probe, key session)", func(syn *o2operator.OpenObserveSynthetic, s *corev1.Secret) {
			syn.Spec.Cookies = []o2operator.SyntheticCookie{{Name: "sid", Domain: "example.com", ValueFrom: o2operator.SyntheticSecretKeyRef{Name: "probe", Key: "session"}}}
			s.Data["session"] = []byte(openobserve.SecretPlaceholder)
		}},
		{"secure variable", "spec.variables[1] (Secret probe, key api-key)", func(_ *o2operator.OpenObserveSynthetic, s *corev1.Secret) {
			s.Data["api-key"] = []byte(openobserve.SecretPlaceholder)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			syn, sec := newSynthetic(true), probeSecret()
			tc.edit(syn, sec)
			k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
				"GET /api/organizations":           answer(orgsBody),
				"GET /api/default/synthetics":      answer(`{"checks":[{"id":"SYN1","name":"homepage"}],"total":1}`),
				"GET /api/default/synthetics/SYN1": answer(`{"id":"SYN1","name":"homepage","folder_id":"default"}`),
				"PUT /api/default/synthetics/SYN1": answer(`{}`),
				"POST /api/default/synthetics":     answer(`{"id":"SYN2","name":"homepage"}`),
			}, syn, sec)
			got, err := reconcileSynthetic(t, k8s)
			if err != nil {
				t.Fatalf("a placeholder in a Secret is rechecked on a schedule, not retried as an error: %v", err)
			}
			ready := meta.FindStatusCondition(got.Status.Conditions, "Ready")
			if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != "UnresolvedCredentials" || !strings.Contains(ready.Message, tc.field) {
				t.Fatalf("Ready = %+v", ready)
			}
			for _, v := range []string{"bob", "pw-1", "k-1"} {
				if strings.Contains(ready.Message, v) {
					t.Fatalf("a Secret's value reached the status: %q", ready.Message)
				}
			}
			if n := nonGETs(o2); n != 0 || len(o2.find("GET", "/api/default/synthetics")) != 0 {
				t.Fatalf("a resolved body holding a placeholder sent %d writes: %+v", n, o2.calls)
			}
		})
	}
}

func TestSyntheticIsWrittenOnceItsSecretNoLongerHoldsThePlaceholder(t *testing.T) {
	sec := probeSecret()
	sec.Data["password"] = []byte(openobserve.SecretPlaceholder)
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":       answer(orgsBody),
		"GET /api/default/synthetics":  answer(`{"checks":[],"total":0}`),
		"POST /api/default/synthetics": answer(`{"id":"SYN1","name":"homepage"}`),
	}, newSynthetic(false), sec)
	r := &SyntheticReconciler{Client: k8s, Scheme: k8s.Scheme()}
	res, _ := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: syntheticKey})
	if res.RequeueAfter != syntheticRetry || o2.count("POST", "/api/default/synthetics") != 0 {
		t.Fatalf("a Secret holding a placeholder must be rechecked without a write: %+v, %+v", res, o2.calls)
	}
	sec.Data["password"] = []byte("pw-2")
	if err := k8s.Update(context.Background(), sec); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: syntheticKey}); err != nil {
		t.Fatal(err)
	}
	if post := o2.find("POST", "/api/default/synthetics"); len(post) != 1 || post[0].Body["auth"].(map[string]interface{})["password"] != "pw-2" {
		t.Fatalf("create calls = %+v", post)
	}
}

func TestOncallTeamWithAnEmailSecretHoldingThePlaceholderWritesNothing(t *testing.T) {
	team := newTeam()
	team.Spec.Members = append(team.Spec.Members, o2operator.OncallPerson{EmailFrom: &o2operator.OncallSecretKeyRef{Name: "people", Key: "lead"}})
	people := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "people", Namespace: "ns"},
		Data: map[string][]byte{"lead": []byte(openobserve.SecretPlaceholder + "@example.com")}}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":         answer(orgsBody),
		"GET /api/default/oncall/teams":  answer(`[]`),
		"POST /api/default/oncall/teams": answer(`{"id":"T1","name":"sre","timezone":"UTC"}`),
	}, team, people)
	ready := reconcileOnce(t, k8s, &OncallTeamReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveOncallTeam{})
	if ready == nil || ready.Reason != "UnresolvedCredentials" || !strings.Contains(ready.Message, "spec.members[1].emailFrom (Secret people, key lead)") {
		t.Fatalf("Ready = %+v", ready)
	}
	if n := nonGETs(o2); n != 0 {
		t.Fatalf("a member email holding a placeholder sent %d writes: %+v", n, o2.calls)
	}
}

// placeholderCredentials replaces the fixture Config's password with an export placeholder.
func placeholderCredentials(t *testing.T, k8s client.Client) {
	t.Helper()
	sec := &corev1.Secret{}
	if err := k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "creds"}, sec); err != nil {
		t.Fatal(err)
	}
	sec.Data["password"] = []byte(openobserve.SecretPlaceholder)
	if err := k8s.Update(context.Background(), sec); err != nil {
		t.Fatal(err)
	}
}

func TestConfigWhoseSecretHoldsThePlaceholderIsNeverContacted(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)})
	placeholderCredentials(t, k8s)
	key := types.NamespacedName{Name: "o2", Namespace: "ns"}
	_, _ = (&OpenObserveConfigReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	got := &o2operator.OpenObserveConfig{}
	_ = k8s.Get(context.Background(), key, got)
	ready := meta.FindStatusCondition(got.Status.Conditions, "Ready")
	if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != "UnresolvedCredentials" ||
		!strings.Contains(ready.Message, "credentialsSecretRef: Secret creds, key password still holds "+openobserve.SecretPlaceholder) {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.total() != 0 {
		t.Fatalf("credentials holding a placeholder reached OpenObserve: %+v", o2.calls)
	}
}

func TestResourceOnAConfigWhoseSecretHoldsThePlaceholderSendsNothing(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)}, newSynthetic(false), probeSecret())
	placeholderCredentials(t, k8s)
	got, _ := reconcileSynthetic(t, k8s)
	if ready := meta.FindStatusCondition(got.Status.Conditions, "Ready"); ready == nil || ready.Reason != "UnresolvedCredentials" {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.total() != 0 {
		t.Fatalf("credentials holding a placeholder reached OpenObserve: %+v", o2.calls)
	}

	syn := &o2operator.OpenObserveSynthetic{}
	_ = k8s.Get(context.Background(), syntheticKey, syn)
	syn.Status = o2operator.OpenObserveSyntheticStatus{SyntheticID: "SYN1", Organization: "default"}
	_ = k8s.Status().Update(context.Background(), syn)
	_ = k8s.Delete(context.Background(), syn)
	_, _ = reconcileSynthetic(t, k8s)
	if err := k8s.Get(context.Background(), syntheticKey, syn); err != nil || o2.total() != 0 {
		t.Fatalf("a delete without usable credentials must keep the resource rather than orphan the check: %v, %+v", err, o2.calls)
	}
}

func TestUnresolvedOutboundNamesARequestFieldWithoutASecret(t *testing.T) {
	body := &openobserve.Synthetic{Name: "x", Config: []byte(`{"headers":[{"value":"` + openobserve.SecretPlaceholder + `"}]}`)}
	b := unresolvedOutbound(body, secretSources{{field: "spec.auth", secret: "probe", key: "password", value: "pw"}})
	if b == nil || b.reason != "UnresolvedCredentials" || !strings.HasPrefix(b.msg, "request field config.headers[0].value still holds") || strings.Contains(b.msg, "pw") {
		t.Fatalf("blocked = %+v", b)
	}
	if b := unresolvedOutbound(&openobserve.Synthetic{Name: "x", Config: []byte(`{}`)}, secretSources{{field: "f", secret: "s", key: "k", value: "v"}}); b != nil {
		t.Fatalf("a resolved body without a placeholder must pass: %+v", b)
	}
}

// emptyCredentials leaves the credentials Secret's password key present but empty.
func emptyCredentials(t *testing.T, k8s client.Client) {
	t.Helper()
	sec := &corev1.Secret{}
	if err := k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "creds"}, sec); err != nil {
		t.Fatal(err)
	}
	sec.Data["password"] = []byte{}
	if err := k8s.Update(context.Background(), sec); err != nil {
		t.Fatal(err)
	}
}

func TestConfigWhoseSecretHasAnEmptyPasswordIsNeverContacted(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)})
	emptyCredentials(t, k8s)
	key := types.NamespacedName{Name: "o2", Namespace: "ns"}
	_, _ = (&OpenObserveConfigReconciler{Client: k8s, Scheme: k8s.Scheme()}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	got := &o2operator.OpenObserveConfig{}
	_ = k8s.Get(context.Background(), key, got)
	ready := meta.FindStatusCondition(got.Status.Conditions, "Ready")
	if ready == nil || ready.Status != metav1.ConditionFalse || !strings.Contains(ready.Message, "credentialsSecretRef: Secret creds, key password is empty") {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.total() != 0 {
		t.Fatalf("an empty password reached OpenObserve: %+v", o2.calls)
	}
}

func TestResourceOnAConfigWithAnEmptyPasswordKeepsItsFinalizer(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)}, newSynthetic(false), probeSecret())
	emptyCredentials(t, k8s)
	_, _ = reconcileSynthetic(t, k8s)
	syn := &o2operator.OpenObserveSynthetic{}
	_ = k8s.Get(context.Background(), syntheticKey, syn)
	syn.Status = o2operator.OpenObserveSyntheticStatus{SyntheticID: "SYN1", Organization: "default"}
	_ = k8s.Status().Update(context.Background(), syn)
	_ = k8s.Delete(context.Background(), syn)
	_, _ = reconcileSynthetic(t, k8s)
	if err := k8s.Get(context.Background(), syntheticKey, syn); err != nil || o2.total() != 0 {
		t.Fatalf("a delete without usable credentials must keep the resource and send nothing: %v, %+v", err, o2.calls)
	}
}
