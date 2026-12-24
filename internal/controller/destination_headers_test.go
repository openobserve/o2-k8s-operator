package controller

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

const hookToken = "tok-0001-abc"

// headersFromDestination is plainDestination taking X-Api-Key from key token of Secret hook-creds.
func headersFromDestination() *o2operator.OpenObserveDestination {
	dest := plainDestination()
	dest.Spec.HeadersFrom = []o2operator.HeaderFromSecret{{Name: "X-Api-Key", ValueFrom: o2operator.SecretKeyRef{Name: "hook-creds", Key: "token"}}}
	return dest
}

// hookSecret is Secret hook-creds in ns holding data, labelled for destination headers when labelled is set.
func hookSecret(labelled bool, data map[string][]byte) *corev1.Secret {
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "hook-creds", Namespace: "ns"}, Data: data}
	if labelled {
		sec.Labels = map[string]string{o2operator.DestinationHeadersLabel: "true"}
	}
	return sec
}

// sentHeaders is the headers object of the last write to d1, in the order the server received them.
func sentHeaders(t *testing.T, o2 *driftO2) map[string]interface{} {
	t.Helper()
	o2.mu.Lock()
	defer o2.mu.Unlock()
	var last *driftCall
	for i, c := range o2.calls {
		if (c.Method == "POST" && c.Path == "/api/default/alerts/destinations") || (c.Method == "PUT" && c.Path == "/api/default/alerts/destinations/d1") {
			last = &o2.calls[i]
		}
	}
	if last == nil {
		t.Fatal("nothing was written")
	}
	h, _ := last.Body["headers"].(map[string]interface{})
	return h
}

func destWrites(o2 *driftO2) int {
	return o2.count("POST", "/api/default/alerts/destinations") + o2.count("PUT", "/api/default/alerts/destinations/d1")
}

func TestDestinationHeadersFromIsSentWithThePlainHeaders(t *testing.T) {
	k8s, o2 := driftFixture(t, (&destinationServer{}).handlers(), headersFromDestination(),
		hookSecret(true, map[string][]byte{"token": []byte(hookToken)}))
	got, res, err := reconcileDestination(t, k8s)
	if err != nil || readyOf(got.Status.Conditions).Reason != "Synced" {
		t.Fatalf("the destination syncs: %v %+v", err, readyOf(got.Status.Conditions))
	}
	if h := sentHeaders(t, o2); h["X-Api-Key"] != hookToken || h["Content-Type"] != "application/json" {
		t.Fatalf("the Secret's value is merged into the plain headers: %v", h)
	}
	if res.RequeueAfter <= 0 || res.RequeueAfter > headersFromRecheck {
		t.Fatalf("a destination with headersFrom is rechecked within 5 minutes even with resync off: %v", res.RequeueAfter)
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), hookToken) {
		t.Fatalf("the resolved value never reaches the resource: %s", raw)
	}
	if got.Spec.Headers["X-Api-Key"] != "" {
		t.Fatalf("the spec is not changed: %v", got.Spec.Headers)
	}
}

func TestDestinationHeadersFromRefusesUnusableSecrets(t *testing.T) {
	for name, tc := range map[string]struct {
		secret *corev1.Secret
		want   []string
	}{
		"unlabelled": {hookSecret(false, map[string][]byte{"token": []byte(hookToken)}),
			[]string{"hook-creds", `"token"`, o2operator.DestinationHeadersLabel + "=true"}},
		"missing":   {nil, []string{"hook-creds", `"token"`, o2operator.DestinationHeadersLabel + "=true"}},
		"keyless":   {hookSecret(true, map[string][]byte{"other": []byte(hookToken)}), []string{"hook-creds", `"token"`}},
		"empty":     {hookSecret(true, map[string][]byte{"token": {}}), []string{"hook-creds", `"token"`, "empty"}},
		"not UTF-8": {hookSecret(true, map[string][]byte{"token": {0xff, 0xfe}}), []string{"hook-creds", `"token"`, "UTF-8"}},
		"CR LF":     {hookSecret(true, map[string][]byte{"token": []byte(hookToken + "\r\nX-Evil: 1")}), []string{"hook-creds", `"token"`, "control"}},
		"NUL":       {hookSecret(true, map[string][]byte{"token": []byte(hookToken + "\x00")}), []string{"hook-creds", `"token"`, "control"}},
		"too long":  {hookSecret(true, map[string][]byte{"token": []byte(strings.Repeat("a", 8193))}), []string{"hook-creds", `"token"`, "8192"}},
		"short":     {hookSecret(true, map[string][]byte{"token": []byte("tok-1")}), []string{"hook-creds", `"token"`, "shorter than 8 bytes"}},
		"placeholder": {hookSecret(true, map[string][]byte{"token": []byte("REDACTED_BY_O2_EXPORT")}),
			[]string{"hook-creds", "token"}},
	} {
		t.Run(name, func(t *testing.T) {
			objs := []client.Object{headersFromDestination()}
			if tc.secret != nil {
				objs = append(objs, tc.secret)
			}
			k8s, o2 := driftFixture(t, (&destinationServer{}).handlers(), objs...)
			got, res, err := reconcileDestination(t, k8s)
			ready := readyOf(got.Status.Conditions)
			wantReason := "SecretError"
			if name == "placeholder" {
				wantReason = "UnresolvedCredentials"
			}
			if err != nil || ready.Status != metav1.ConditionFalse || ready.Reason != wantReason || res.RequeueAfter != headersFromRetry {
				t.Fatalf("Ready=False %s, retried soon: %v %+v %+v", wantReason, err, res, ready)
			}
			for _, w := range tc.want {
				if !strings.Contains(ready.Message, w) {
					t.Fatalf("the message names %s: %s", w, ready.Message)
				}
			}
			if strings.Contains(ready.Message, hookToken) {
				t.Fatalf("the message never holds the value: %s", ready.Message)
			}
			if n := destWrites(o2); n != 0 || len(o2.find("GET", "/api/default/alerts/destinations/d1")) != 0 {
				t.Fatalf("nothing is sent: %d writes", n)
			}
			if got.Status.ObservedGeneration != 0 || got.Status.LastSyncTime != nil || got.Status.Endpoint != "" {
				t.Fatalf("no write is recorded: %+v", got.Status)
			}
		})
	}
}

func TestDestinationHeadersFromPicksUpARotatedSecret(t *testing.T) {
	sec := hookSecret(true, map[string][]byte{"token": []byte(hookToken)})
	k8s, o2 := driftFixture(t, (&destinationServer{}).handlers(), headersFromDestination(), sec)
	if _, _, err := reconcileDestination(t, k8s); err != nil {
		t.Fatal(err)
	}
	if _, _, err := reconcileDestination(t, k8s); err != nil || destWrites(o2) != 1 {
		t.Fatalf("an unchanged Secret writes nothing: %v %d", err, destWrites(o2))
	}
	if n := o2.count("GET", "/api/default/alerts/destinations/d1"); n < 2 {
		t.Fatalf("the recheck compares with the server's headers: %d reads", n)
	}
	fresh := &corev1.Secret{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "hook-creds"}, fresh)
	fresh.Data["token"] = []byte("tok-0002-abc")
	if err := k8s.Update(context.Background(), fresh); err != nil {
		t.Fatal(err)
	}
	got, _, err := reconcileDestination(t, k8s)
	if err != nil || destWrites(o2) != 2 || sentHeaders(t, o2)["X-Api-Key"] != "tok-0002-abc" || readyOf(got.Status.Conditions).Reason != "Synced" {
		t.Fatalf("the rotated value is written on the next check: %v %d %v", err, destWrites(o2), sentHeaders(t, o2))
	}
}

func TestDestinationHeadersFromValuesAreScrubbedFromErrors(t *testing.T) {
	const value = `s3cr<et>&"v/al ue+`
	jsonForm, _ := json.Marshal(value)
	echo := fmt.Sprintf(`{"message":"bad header %s json %s url %s path %s b64 %s"}`, value, strings.Trim(string(jsonForm), `"`),
		url.QueryEscape(value), url.PathEscape(value), base64.StdEncoding.EncodeToString([]byte(value)))
	h := (&destinationServer{}).handlers()
	h["POST /api/default/alerts/destinations"] = reply(http.StatusBadRequest, echo)
	k8s, _ := driftFixture(t, h, headersFromDestination(), hookSecret(true, map[string][]byte{"token": []byte(value)}))
	got, _, err := reconcileDestination(t, k8s)
	ready := readyOf(got.Status.Conditions)
	// Round 5: the reply is dropped whole, and only the status is told.
	if err == nil || ready.Reason != "CreateFailed" || !strings.Contains(ready.Message, "status 400") || strings.Contains(ready.Message, "bad header") {
		t.Fatalf("the refusal is recorded without the reply: %v %+v", err, ready)
	}
	for _, form := range []string{value, strings.Trim(string(jsonForm), `"`), `s3cr<et>&\"v/al ue+`, url.QueryEscape(value),
		url.PathEscape(value), base64.StdEncoding.EncodeToString([]byte(value))} {
		if strings.Contains(ready.Message, form) || strings.Contains(err.Error(), form) {
			t.Fatalf("form %q survives: %s", form, ready.Message)
		}
	}
}

func TestDestinationHeadersFromOnEmailIsRefusedWithoutAWebhook(t *testing.T) {
	dest := headersFromDestination()
	dest.Spec.Type, dest.Spec.URL, dest.Spec.Emails = "email", "", []string{"a@example.com"}
	k8s, o2 := driftFixture(t, (&destinationServer{}).handlers(), dest, hookSecret(true, map[string][]byte{"token": []byte(hookToken)}))
	got, _, err := reconcileDestination(t, k8s)
	if err == nil || readyOf(got.Status.Conditions).Reason != "ValidationError" || destWrites(o2) != 0 {
		t.Fatalf("an email destination never drops headersFrom silently: %v %+v", err, readyOf(got.Status.Conditions))
	}
}

func TestDestinationHeadersFromCaseVariantOfAPlainHeaderIsRefused(t *testing.T) {
	dest := headersFromDestination()
	dest.Spec.Headers["x-api-key"] = "plain"
	k8s, o2 := driftFixture(t, (&destinationServer{}).handlers(), dest, hookSecret(true, map[string][]byte{"token": []byte(hookToken)}))
	got, _, err := reconcileDestination(t, k8s)
	if err == nil || readyOf(got.Status.Conditions).Reason != "ValidationError" || destWrites(o2) != 0 {
		t.Fatalf("x-api-key and X-Api-Key are one header: %v %+v", err, readyOf(got.Status.Conditions))
	}
}

func TestHeadersFromResultCapsTheResync(t *testing.T) {
	h := &resolvedHeaders{readAt: time.Now()}
	now := metav1.Now()
	if res := headersFromResult(h, time.Hour, &now); res.RequeueAfter < headersFromRecheck*9/10 || res.RequeueAfter > headersFromRecheck {
		t.Fatalf("an hour's resync is capped at 5 minutes, spread by up to a tenth below: %v", res.RequeueAfter)
	}
	if res := headersFromResult(h, time.Minute, &now); res.RequeueAfter < time.Minute-time.Second || res.RequeueAfter > time.Minute+6*time.Second {
		t.Fatalf("a shorter resync is kept: %v", res.RequeueAfter)
	}
	if res := headersFromResult(h, time.Minute, nil); res.RequeueAfter < time.Minute || res.RequeueAfter > time.Minute+6*time.Second {
		t.Fatalf("without a write yet the resync's own spread is kept: %v", res.RequeueAfter)
	}
	// R03 (round 3): the 5 minutes run from the Secret read, so a slow reconcile does not stretch them.
	if res := headersFromResult(&resolvedHeaders{readAt: time.Now().Add(-31 * time.Second)}, 0, nil); res.RequeueAfter > headersFromRecheck-31*time.Second {
		t.Fatalf("a read 31s ago is rechecked within 5 minutes of it: %v", res.RequeueAfter)
	}
	if res := headersFromResult(nil, 0, nil); res.RequeueAfter != 0 {
		t.Fatalf("a destination without headersFrom is as on main: %v", res.RequeueAfter)
	}
}

// syncedHeadersFrom is headersFromDestination as last written to the fixture's server, taking X-Region from key region too.
func syncedHeadersFrom(t *testing.T, h map[string]http.HandlerFunc, secretData map[string][]byte, lastSync *metav1.Time) client.Client {
	t.Helper()
	dest := headersFromDestination()
	dest.Spec.HeadersFrom = append(dest.Spec.HeadersFrom, o2operator.HeaderFromSecret{Name: "X-Region",
		ValueFrom: o2operator.SecretKeyRef{Name: "hook-creds", Key: "region"}})
	dest.Status = o2operator.OpenObserveDestinationStatus{Organization: "default", ObservedGeneration: 1}
	k8s, _ := driftFixture(t, h, dest, hookSecret(true, secretData))
	stored := &o2operator.OpenObserveDestination{ObjectMeta: metav1.ObjectMeta{Name: destKey.Name, Namespace: destKey.Namespace}}
	recordEndpoint(t, k8s, stored, func(s string) { stored.Status.Endpoint, stored.Status.LastSyncTime = s, lastSync })
	return k8s
}

func TestDestinationHeadersFromResolvesEveryEntry(t *testing.T) {
	// R07 (round 2): every entry is resolved, refused and rotated, not only the first.
	dest := headersFromDestination()
	dest.Spec.HeadersFrom = append(dest.Spec.HeadersFrom, o2operator.HeaderFromSecret{Name: "X-Region",
		ValueFrom: o2operator.SecretKeyRef{Name: "hook-creds", Key: "region"}})
	k8s, o2 := driftFixture(t, (&destinationServer{}).handlers(), dest, hookSecret(true, map[string][]byte{"token": []byte(hookToken), "region": []byte("region-north")}))
	if _, _, err := reconcileDestination(t, k8s); err != nil {
		t.Fatal(err)
	}
	if h := sentHeaders(t, o2); h["X-Api-Key"] != hookToken || h["X-Region"] != "region-north" {
		t.Fatalf("both entries are sent: %v", h)
	}
	fresh := &corev1.Secret{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "hook-creds"}, fresh)
	fresh.Data["region"] = []byte("region-west")
	if err := k8s.Update(context.Background(), fresh); err != nil {
		t.Fatal(err)
	}
	if _, _, err := reconcileDestination(t, k8s); err != nil || sentHeaders(t, o2)["X-Region"] != "region-west" || sentHeaders(t, o2)["X-Api-Key"] != hookToken {
		t.Fatalf("a rotation of the second key alone is written: %v %v", err, sentHeaders(t, o2))
	}
	delete(fresh.Data, "region")
	if err := k8s.Update(context.Background(), fresh); err != nil {
		t.Fatal(err)
	}
	got, _, _ := reconcileDestination(t, k8s)
	if r := readyOf(got.Status.Conditions); r.Reason != "SecretError" || !strings.Contains(r.Message, `"region"`) || !strings.Contains(r.Message, "headersFrom[1]") {
		t.Fatalf("a missing second key is refused by name: %+v", r)
	}
}

func TestDestinationHeadersFromFailedCheckUsesErrorBackoff(t *testing.T) {
	// Round 3 direction: a failed drift check is recorded and returned for the controller's error backoff, as on main.
	h := map[string]http.HandlerFunc{
		"GET /api/organizations":                  answer(orgsBody),
		"GET /api/default/alerts/destinations/d1": reply(http.StatusServiceUnavailable, "busy"),
	}
	k8s := syncedHeadersFrom(t, h, map[string][]byte{"token": []byte(hookToken), "region": []byte("region-north")}, nil)
	got, res, err := reconcileDestination(t, k8s)
	if err == nil || res.RequeueAfter != 0 || readyOf(got.Status.Conditions).Reason != "CheckFailed" {
		t.Fatalf("the failure is recorded and returned for backoff: %v %+v %+v", err, res, readyOf(got.Status.Conditions))
	}
}

func TestDestinationHeadersFromKeepsTheResyncDeadline(t *testing.T) {
	// R03 (round 2): with RESYNC_INTERVAL 6m and the last write 5m ago, the next reconcile is the resync, not 5m later.
	server := &destinationServer{stored: map[string]interface{}{"name": "d1", "type": "http", "url": "https://example.com/hook",
		"headers": map[string]interface{}{"Content-Type": "application/json", "X-Api-Key": hookToken, "X-Region": "region-north"}}}
	last := metav1.NewTime(time.Now().Add(-5 * time.Minute))
	k8s := syncedHeadersFrom(t, server.handlers(), map[string][]byte{"token": []byte(hookToken), "region": []byte("region-north")}, &last)
	r := &DestinationReconciler{Client: k8s, Scheme: k8s.Scheme(), ResyncInterval: 6 * time.Minute}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: destKey})
	if err != nil || res.RequeueAfter <= 0 || res.RequeueAfter > time.Minute+36*time.Second+time.Second {
		t.Fatalf("the resync due in a minute, spread by up to a tenth of 6m, is not postponed: %v %v", err, res.RequeueAfter)
	}
}

func TestDestinationHeadersFromRecreatedDestinationGetsTheCurrentValue(t *testing.T) {
	// R09 (round 2): a destination deleted on the server is created again with the Secret's current value.
	server := &destinationServer{}
	k8s, o2 := driftFixture(t, server.handlers(), headersFromDestination(), hookSecret(true, map[string][]byte{"token": []byte(hookToken)}))
	if _, _, err := reconcileDestination(t, k8s); err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	server.stored["headers"] = map[string]interface{}{"Content-Type": "application/json", "X-Api-Key": "drifted"}
	server.mu.Unlock()
	if _, _, err := reconcileDestination(t, k8s); err != nil || o2.count("PUT", "/api/default/alerts/destinations/d1") != 1 {
		t.Fatalf("drift is corrected with a PUT: %v", err)
	}
	server.mu.Lock()
	server.stored = nil
	server.mu.Unlock()
	fresh := &corev1.Secret{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "hook-creds"}, fresh)
	fresh.Data["token"] = []byte("tok-0003-abc")
	_ = k8s.Update(context.Background(), fresh)
	if _, _, err := reconcileDestination(t, k8s); err != nil || o2.count("POST", "/api/default/alerts/destinations") != 2 || sentHeaders(t, o2)["X-Api-Key"] != "tok-0003-abc" {
		t.Fatalf("the last write, a POST, holds the new value: %v %v", err, sentHeaders(t, o2))
	}
}

func TestDestinationHeadersFromChecksTheRequiredPrefix(t *testing.T) {
	// F3 (round 1): a required header from a Secret must have the prefix the service needs, as a plain one must.
	for value, want := range map[string]string{"bare-hec-token": "SecretError", "Splunk hec-token": "Synced"} {
		dest := plainDestination()
		dest.Spec.Template, dest.Spec.DestinationTypeName, dest.Spec.OutputFormat = "", "splunk", "nestedevent"
		dest.Spec.HeadersFrom = []o2operator.HeaderFromSecret{{Name: "authorization", ValueFrom: o2operator.SecretKeyRef{Name: "hook-creds", Key: "token"}}}
		k8s, _ := driftFixture(t, (&destinationServer{}).handlers(), dest, hookSecret(true, map[string][]byte{"token": []byte(value)}))
		got, _, _ := reconcileDestination(t, k8s)
		r := readyOf(got.Status.Conditions)
		if r.Reason != want || strings.Contains(r.Message, "hec-token") || (want == "SecretError" && !strings.Contains(r.Message, `"Splunk "`)) {
			t.Fatalf("%s: %+v", want, r)
		}
	}
}

// failingSecrets fails every read of Secret hook-creds with a server error.
type failingSecrets struct{ client.Client }

func (f failingSecrets) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*corev1.Secret); ok && key.Name == "hook-creds" {
		return apierrors.NewInternalError(fmt.Errorf("etcd timeout"))
	}
	return f.Client.Get(ctx, key, obj, opts...)
}

func TestDestinationHeadersFromSecretReadFailureSaysSo(t *testing.T) {
	// F1 (round 1): a Secret that cannot be read is not reported as one that is missing or unlabelled.
	k8s, _ := driftFixture(t, (&destinationServer{}).handlers(), headersFromDestination(), hookSecret(true, map[string][]byte{"token": []byte(hookToken)}))
	got, res, err := reconcileDestination(t, failingSecrets{k8s})
	r := readyOf(got.Status.Conditions)
	// R06 (round 4): the key is named too.
	if err != nil || r.Reason != "SecretError" || !strings.Contains(r.Message, "could not be read") || strings.Contains(r.Message, "labelled") ||
		!strings.Contains(r.Message, `key "token"`) ||
		res.RequeueAfter != headersFromRetry {
		t.Fatalf("the read failure is named as one: %v %+v %+v", err, res, r)
	}
}

func TestDestinationHeadersFromDriftCheckRefusesAReadOfAnotherDestination(t *testing.T) {
	// R01 (round 3): a drift check whose read is not this destination writes nothing, so stored settings are kept.
	for _, body := range []string{`null`, `{}`, `{"name":"d1"}`, `{"name":"d2","type":"http","metadata":{"channel":"other"}}`} {
		writes := 0
		write := func(w http.ResponseWriter, _ *http.Request) { writes++; fmt.Fprint(w, `{}`) }
		h := map[string]http.HandlerFunc{
			"GET /api/organizations":                  answer(orgsBody),
			"GET /api/default/alerts/destinations/d1": answer(body),
			"PUT /api/default/alerts/destinations/d1": write,
			"POST /api/default/alerts/destinations":   write,
		}
		k8s := syncedHeadersFrom(t, h, map[string][]byte{"token": []byte(hookToken), "region": []byte("region-north")}, nil)
		r := &DestinationReconciler{Client: k8s, Scheme: k8s.Scheme()}
		_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: destKey})
		got := &o2operator.OpenObserveDestination{}
		_ = k8s.Get(context.Background(), destKey, got)
		if err == nil || readyOf(got.Status.Conditions).Reason != "CheckFailed" || writes != 0 {
			t.Fatalf("%s: the check fails and is retried, writing nothing: %v %+v", body, err, readyOf(got.Status.Conditions))
		}
	}
}

func TestDestinationHeadersFromAuthorizationNeedsMoreThanItsPrefix(t *testing.T) {
	// R05 (round 3), F9 (round 2), R03 and R07 (round 4): a required header from a Secret needs a credential, after the
	// service's prefix if it has one; an export placeholder is reported as one, not as a bad value.
	for name, tc := range map[string]struct{ typeName, header, value, reason, says string }{
		"splunk prefix only":      {"splunk", "Authorization", "Splunk         ", "SecretError", `after "Splunk "`},
		"openobserve prefix only": {"openobserve", "authorization", "Basic         ", "SecretError", `after "Basic "`},
		"openobserve wrong":       {"openobserve", "Authorization", "Bearer abcdefgh", "SecretError", `must start with "Basic "`},
		"openobserve valid":       {"openobserve", "Authorization", "Basic dTpwYXNz", "Synced", ""},
		"dynatrace prefix only":   {"dynatrace", "Authorization", "Api-Token    ", "SecretError", `after "Api-Token "`},
		"datadog blank":           {"datadog", "dd-api-key", "        ", "SecretError", "not only spaces"},
		"datadog valid":           {"datadog", "DD-API-KEY", "dd-key-0001", "Synced", ""},
		"newrelic blank":          {"newrelic", "API-KEY", "          ", "SecretError", "credential"},
		"splunk placeholder":      {"splunk", "Authorization", "REDACTED_BY_O2_EXPORT", "UnresolvedCredentials", ""},
	} {
		dest := plainDestination()
		dest.Spec.Template, dest.Spec.DestinationTypeName, dest.Spec.OutputFormat = "", tc.typeName, "json"
		dest.Spec.Metadata = map[string]string{"ddsource": "o2", "ddtags": "a:b"}
		dest.Spec.HeadersFrom = []o2operator.HeaderFromSecret{{Name: tc.header, ValueFrom: o2operator.SecretKeyRef{Name: "hook-creds", Key: "token"}}}
		k8s, o2 := driftFixture(t, (&destinationServer{}).handlers(), dest, hookSecret(true, map[string][]byte{"token": []byte(tc.value)}))
		got, _, _ := reconcileDestination(t, k8s)
		r := readyOf(got.Status.Conditions)
		if r.Reason != tc.reason || !strings.Contains(r.Message, tc.says) || (tc.reason != "Synced") != (destWrites(o2) == 0) {
			t.Fatalf("%s: %+v, %d writes", name, r, destWrites(o2))
		}
		if strings.Contains(r.Message, "abcdefgh") || strings.Contains(r.Message, "dd-key") {
			t.Fatalf("%s: the message never quotes the value: %s", name, r.Message)
		}
	}
}

func TestDestinationHeadersFromUpdateIsNotBuiltFromAnotherDestination(t *testing.T) {
	// R01 (round 4), F14 (round 3): a rotation's write is refused when the read it is built from is not this destination.
	for _, body := range []string{`null`, `{"name":"d2","type":"http","metadata":{"channel":"other"}}`} {
		reads := 0
		h := map[string]http.HandlerFunc{
			"GET /api/organizations": answer(orgsBody),
			"GET /api/default/alerts/destinations/d1": func(w http.ResponseWriter, _ *http.Request) {
				reads++
				if reads < 3 {
					fmt.Fprint(w, `{"name":"d1","type":"http","metadata":{"channel":"ops"},"headers":{"X-Api-Key":"old-value-1"}}`)
					return
				}
				fmt.Fprint(w, body)
			},
			"PUT /api/default/alerts/destinations/d1": answer(`{}`),
		}
		k8s := syncedHeadersFrom(t, h, map[string][]byte{"token": []byte(hookToken), "region": []byte("region-north")}, nil)
		// R08 (round 5): the forbidden PUT itself is counted, not only the reason.
		puts := 0
		h["PUT /api/default/alerts/destinations/d1"] = func(w http.ResponseWriter, _ *http.Request) { puts++; fmt.Fprint(w, `{}`) }
		r := &DestinationReconciler{Client: k8s, Scheme: k8s.Scheme()}
		_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: destKey})
		got := &o2operator.OpenObserveDestination{}
		_ = k8s.Get(context.Background(), destKey, got)
		if err == nil || readyOf(got.Status.Conditions).Reason != "UpdateFailed" || reads != 3 || puts != 0 {
			t.Fatalf("%s: nothing is written from it: %v reads=%d puts=%d %+v", body, err, reads, puts, readyOf(got.Status.Conditions))
		}
	}
}

func TestDestinationHeadersFromRecoveryStatusFailureIsRetried(t *testing.T) {
	// R05 (round 4), F16 (round 4): an in-sync destination clearing a SecretError retries a failed status write, and writes
	// nothing to OpenObserve, so the in-sync branch is the one taken.
	server := &destinationServer{stored: map[string]interface{}{"name": "d1", "type": "http", "url": "https://example.com/hook",
		"headers": map[string]interface{}{"Content-Type": "application/json", "X-Api-Key": hookToken, "X-Region": "region-north"}}}
	h := server.handlers()
	writes := 0
	h["PUT /api/default/alerts/destinations/d1"] = func(w http.ResponseWriter, _ *http.Request) { writes++; fmt.Fprint(w, `{}`) }
	h["POST /api/default/alerts/destinations"] = h["PUT /api/default/alerts/destinations/d1"]
	k8s := syncedHeadersFrom(t, h, map[string][]byte{"token": []byte(hookToken), "region": []byte("region-north")}, nil)
	seeded := &o2operator.OpenObserveDestination{}
	_ = k8s.Get(context.Background(), destKey, seeded)
	seeded.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse, Reason: "SecretError", Message: "was missing",
		LastTransitionTime: metav1.Now(), ObservedGeneration: 1}}
	if err := k8s.Status().Update(context.Background(), seeded); err != nil {
		t.Fatal(err)
	}
	failing := interceptor.NewClient(k8s.(client.WithWatch), interceptor.Funcs{
		SubResourceUpdate: func(context.Context, client.Client, string, client.Object, ...client.SubResourceUpdateOption) error {
			return apierrors.NewServiceUnavailable("etcd")
		},
	})
	r := &DestinationReconciler{Client: failing, Scheme: k8s.Scheme()}
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: destKey})
	got := &o2operator.OpenObserveDestination{}
	_ = k8s.Get(context.Background(), destKey, got)
	if err == nil || writes != 0 || readyOf(got.Status.Conditions).Reason != "SecretError" {
		t.Fatalf("the failed status write is returned for a retry, with nothing written: %v, %d writes, %+v", err, writes, readyOf(got.Status.Conditions))
	}
	r = &DestinationReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: destKey}); err != nil {
		t.Fatal(err)
	}
	_ = k8s.Get(context.Background(), destKey, got)
	if readyOf(got.Status.Conditions).Reason != "InSync" || writes != 0 {
		t.Fatalf("the retry records the recovery: %+v, %d writes", readyOf(got.Status.Conditions), writes)
	}
}

func TestDestinationHeadersFromTwoSecretsWithTheSameKey(t *testing.T) {
	// R07 (round 3): each entry reads its own Secret; rotating or removing the second leaves the first alone.
	dest := headersFromDestination()
	dest.Spec.HeadersFrom = append(dest.Spec.HeadersFrom, o2operator.HeaderFromSecret{Name: "X-Region",
		ValueFrom: o2operator.SecretKeyRef{Name: "region-creds", Key: "token"}})
	second := hookSecret(true, map[string][]byte{"token": []byte("region-east")})
	second.Name = "region-creds"
	k8s, o2 := driftFixture(t, (&destinationServer{}).handlers(), dest, hookSecret(true, map[string][]byte{"token": []byte(hookToken)}), second)
	if _, _, err := reconcileDestination(t, k8s); err != nil || sentHeaders(t, o2)["X-Api-Key"] != hookToken || sentHeaders(t, o2)["X-Region"] != "region-east" {
		t.Fatalf("each header has its own Secret's value: %v %v", err, sentHeaders(t, o2))
	}
	fresh := &corev1.Secret{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "region-creds"}, fresh)
	fresh.Data["token"] = []byte("region-west")
	_ = k8s.Update(context.Background(), fresh)
	if _, _, err := reconcileDestination(t, k8s); err != nil || sentHeaders(t, o2)["X-Region"] != "region-west" || sentHeaders(t, o2)["X-Api-Key"] != hookToken {
		t.Fatalf("the second Secret rotates alone: %v %v", err, sentHeaders(t, o2))
	}
	_ = k8s.Delete(context.Background(), fresh)
	got, _, _ := reconcileDestination(t, k8s)
	if r := readyOf(got.Status.Conditions); r.Reason != "SecretError" || !strings.Contains(r.Message, "region-creds") || strings.Contains(r.Message, "hook-creds") {
		t.Fatalf("the missing second Secret is named: %+v", r)
	}
}
