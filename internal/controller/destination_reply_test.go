package controller

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/go-logr/logr/funcr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const (
	oldHeaderValue = `region-"east"`
	newHeaderValue = `region-west-2`
)

// everyForm is v raw, JSON-escaped once and twice, URL-escaped and base64-encoded, as a hostile reply may echo it.
func everyForm(v string) []string {
	once, _ := json.Marshal(v)
	twice, _ := json.Marshal(string(once))
	return []string{v, string(once[1 : len(once)-1]), string(twice[1 : len(twice)-1]), url.QueryEscape(v), url.PathEscape(v),
		base64.StdEncoding.EncodeToString([]byte(v))}
}

// hostileReply answers status with a body echoing both header values in every form, and a reply marker.
func hostileReply(status int) http.HandlerFunc {
	var parts []string
	for _, v := range []string{oldHeaderValue, newHeaderValue} {
		parts = append(parts, everyForm(v)...)
	}
	body, _ := json.Marshal(map[string]string{"message": "HOSTILE-REPLY " + strings.Join(parts, " | ")})
	return reply(status, string(body))
}

// capture records every log line and event of a reconcile.
type capture struct {
	mu    sync.Mutex
	lines []string
}

func (c *capture) ctx() context.Context {
	return log.IntoContext(context.Background(), funcr.New(func(prefix, args string) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.lines = append(c.lines, prefix+" "+args)
	}, funcr.Options{Verbosity: 10}))
}

// assertNoReply fails when any text holds the reply marker or a header value in any form.
func assertNoReply(t *testing.T, where string, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if strings.Contains(text, "HOSTILE-REPLY") {
			t.Fatalf("%s: the reply reached it: %s", where, text)
		}
		for _, v := range []string{oldHeaderValue, newHeaderValue} {
			for _, f := range everyForm(v) {
				if strings.Contains(text, f) {
					t.Fatalf("%s: form %q of a header value reached it: %s", where, f, text)
				}
			}
		}
	}
}

// runHostile reconciles d1 once under a capturing logger and event recorder and checks every output.
func runHostile(t *testing.T, k8s client.Client, wantReason string) *o2operator.OpenObserveDestination {
	t.Helper()
	rec := recordFinalizerEvents(t)
	c := &capture{}
	r := &DestinationReconciler{Client: k8s, Scheme: k8s.Scheme()}
	_, err := r.Reconcile(c.ctx(), ctrl.Request{NamespacedName: destKey})
	got := &o2operator.OpenObserveDestination{}
	_ = k8s.Get(context.Background(), destKey, got)
	ready := readyOf(got.Status.Conditions)
	if ready.Reason == "" || (wantReason != "" && ready.Reason != wantReason) {
		t.Fatalf("Ready is %s: %+v (err %v)", wantReason, ready, err)
	}
	texts := []string{ready.Message}
	if err != nil {
		texts = append(texts, err.Error())
	}
	for _, cond := range got.Status.Conditions {
		texts = append(texts, cond.Message)
	}
	c.mu.Lock()
	texts = append(texts, c.lines...)
	c.mu.Unlock()
	close(rec.Events)
	for e := range rec.Events {
		texts = append(texts, e)
	}
	assertNoReply(t, wantReason, texts...)
	return got
}

func rotatedSecret(t *testing.T, k8s client.Client, value string) {
	t.Helper()
	sec := &corev1.Secret{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "hook-creds"}, sec)
	sec.Data["token"] = []byte(value)
	if err := k8s.Update(context.Background(), sec); err != nil {
		t.Fatal(err)
	}
}

func TestDestinationHeadersFromNoReplyTextOnAnyPath(t *testing.T) {
	// R01, R02, R03 (round 5): a hostile reply echoing the old and new values in every form reaches no condition, event, log
	// or returned error, on create, on rotation, on the drift read, on the organization lookup and on delete.
	t.Run("create", func(t *testing.T) {
		h := (&destinationServer{}).handlers()
		h["POST /api/default/alerts/destinations"] = hostileReply(http.StatusBadRequest)
		k8s, _ := driftFixture(t, h, headersFromDestination(), hookSecret(true, map[string][]byte{"token": []byte(newHeaderValue)}))
		got := runHostile(t, k8s, "CreateFailed")
		if !strings.Contains(readyOf(got.Status.Conditions).Message, "status 400") {
			t.Fatalf("the status is told: %s", readyOf(got.Status.Conditions).Message)
		}
	})
	t.Run("rotation", func(t *testing.T) {
		server := &destinationServer{}
		h := server.handlers()
		k8s, _ := driftFixture(t, h, headersFromDestination(), hookSecret(true, map[string][]byte{"token": []byte(oldHeaderValue)}))
		if _, _, err := reconcileDestination(t, k8s); err != nil {
			t.Fatal(err)
		}
		rotatedSecret(t, k8s, newHeaderValue)
		h["PUT /api/default/alerts/destinations/d1"] = hostileReply(http.StatusBadRequest)
		runHostile(t, k8s, "UpdateFailed")
	})
	t.Run("drift read", func(t *testing.T) {
		h := map[string]http.HandlerFunc{
			"GET /api/organizations":                  answer(orgsBody),
			"GET /api/default/alerts/destinations/d1": hostileReply(http.StatusServiceUnavailable),
		}
		k8s := syncedHeadersFrom(t, h, map[string][]byte{"token": []byte(newHeaderValue), "region": []byte("region-north")}, nil)
		runHostile(t, k8s, "CheckFailed")
	})
	t.Run("organization lookup", func(t *testing.T) {
		// The lookup falls back to the name as the identifier, so the failure may surface on the next call instead.
		h := map[string]http.HandlerFunc{"GET /api/organizations": hostileReply(http.StatusInternalServerError),
			"GET /api/default/alerts/destinations/d1": hostileReply(http.StatusInternalServerError),
			"POST /api/default/alerts/destinations":   hostileReply(http.StatusInternalServerError)}
		k8s, _ := driftFixture(t, h, headersFromDestination(), hookSecret(true, map[string][]byte{"token": []byte(newHeaderValue)}))
		runHostile(t, k8s, "")
	})
	t.Run("delete", func(t *testing.T) {
		h := map[string]http.HandlerFunc{
			"GET /api/organizations":                     answer(orgsBody),
			"DELETE /api/default/alerts/destinations/d1": hostileReply(http.StatusServiceUnavailable),
		}
		dest := headersFromDestination()
		dest.Status = o2operator.OpenObserveDestinationStatus{Organization: "default", ObservedGeneration: 1}
		now := metav1.Now()
		dest.DeletionTimestamp = &now
		k8s, _ := driftFixture(t, h, dest)
		stored := &o2operator.OpenObserveDestination{ObjectMeta: metav1.ObjectMeta{Name: destKey.Name, Namespace: destKey.Namespace}}
		recordEndpoint(t, k8s, stored, func(s string) { stored.Status.Endpoint = s })
		runHostile(t, k8s, "DeleteFailed")
	})
	t.Run("plain destination keeps the reply", func(t *testing.T) {
		h := (&destinationServer{}).handlers()
		h["POST /api/default/alerts/destinations"] = hostileReply(http.StatusBadRequest)
		k8s, _ := driftFixture(t, h, plainDestination())
		got, _, _ := reconcileDestination(t, k8s)
		if !strings.Contains(readyOf(got.Status.Conditions).Message, "HOSTILE-REPLY") {
			t.Fatalf("a destination without headersFrom is as on main: %+v", readyOf(got.Status.Conditions))
		}
	})
}

func TestDestinationHeadersFromFailuresWriteTheSameMessage(t *testing.T) {
	// R07 (round 5): replies that differ, as request IDs do, give one fixed message; this pins the message, not the writes.
	var messages []string
	for _, body := range []string{`{"message":"busy, request 1"}`, `{"message":"busy, request 2"}`} {
		h := map[string]http.HandlerFunc{
			"GET /api/organizations":                  answer(orgsBody),
			"GET /api/default/alerts/destinations/d1": reply(http.StatusServiceUnavailable, body),
		}
		k8s := syncedHeadersFrom(t, h, map[string][]byte{"token": []byte(hookToken), "region": []byte("region-north")}, nil)
		got, _, _ := reconcileDestination(t, k8s)
		messages = append(messages, readyOf(got.Status.Conditions).Message)
	}
	if messages[0] != messages[1] || !strings.Contains(messages[0], "status 503") {
		t.Fatalf("one fixed message: %q", messages)
	}
}

func TestDestinationHeadersFromIncompleteReadWritesNothing(t *testing.T) {
	// R04, R08 (round 5): a read that is another destination, none, or one without its type is never written over, on the
	// drift read or on the update's own read, and the server's settings stay as they were.
	stored := `{"name":"d1","type":"http","output_format":"nestedevent","destination_type_name":"slack","metadata":{"channel":"ops"},"headers":{"X-Api-Key":"old-value-1"}}`
	for _, read := range []string{`null`, `{}`, `{"name":"d1"}`, `{"name":"d2","type":"http","metadata":{"channel":"other"}}`} {
		// R03 (round 7): read 2, the existence lookup, is checked too.
		for _, at := range []int{1, 2, 3} {
			reads := 0
			h := map[string]http.HandlerFunc{
				"GET /api/organizations": answer(orgsBody),
				"GET /api/default/alerts/destinations/d1": func(w http.ResponseWriter, _ *http.Request) {
					reads++
					if reads == at {
						fmt.Fprint(w, read)
						return
					}
					fmt.Fprint(w, stored)
				},
			}
			k8s, o2 := driftFixture(t, h, func() *o2operator.OpenObserveDestination {
				d := headersFromDestination()
				d.Status = o2operator.OpenObserveDestinationStatus{Organization: "default", ObservedGeneration: 1}
				return d
			}(), hookSecret(true, map[string][]byte{"token": []byte(hookToken)}))
			rec := &o2operator.OpenObserveDestination{ObjectMeta: metav1.ObjectMeta{Name: destKey.Name, Namespace: destKey.Namespace}}
			recordEndpoint(t, k8s, rec, func(s string) { rec.Status.Endpoint = s })
			got, _, err := reconcileDestination(t, k8s)
			if err == nil || destWrites(o2) != 0 {
				t.Fatalf("read %d answered %s: nothing is written: %v, %d writes, %+v", at, read, err, destWrites(o2), readyOf(got.Status.Conditions))
			}
		}
	}
}

// deletingHeadersFrom is headersFromDestination being deleted after a write recorded in organization org.
func deletingHeadersFrom(t *testing.T, h map[string]http.HandlerFunc, org string) client.Client {
	t.Helper()
	dest := headersFromDestination()
	dest.Spec.Org = "team"
	dest.Status = o2operator.OpenObserveDestinationStatus{Organization: org, ObservedGeneration: 1}
	now := metav1.Now()
	dest.DeletionTimestamp = &now
	k8s, _ := driftFixture(t, h, dest)
	stored := &o2operator.OpenObserveDestination{ObjectMeta: metav1.ObjectMeta{Name: destKey.Name, Namespace: destKey.Namespace}}
	recordEndpoint(t, k8s, stored, func(s string) { stored.Status.Endpoint = s })
	return k8s
}

func TestDestinationHeadersFromInUseDeleteIsStillRecognised(t *testing.T) {
	// F21, R02 (round 6): the server's in-use wording on a refusal that is not a 409 is classified before the reply is
	// dropped, so the finalizer stays and the delete is retried on the in-use schedule.
	h := map[string]http.HandlerFunc{
		"GET /api/organizations":                     answer(orgsBody),
		"DELETE /api/default/alerts/destinations/d1": reply(http.StatusBadRequest, `{"message":"Destination is in use for pipeline p1 HOSTILE-REPLY"}`),
	}
	k8s := deletingHeadersFrom(t, h, "default")
	r := &DestinationReconciler{Client: k8s, Scheme: k8s.Scheme()}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: destKey})
	got := &o2operator.OpenObserveDestination{}
	if getErr := k8s.Get(context.Background(), destKey, got); getErr != nil {
		t.Fatalf("the finalizer is kept: %v", getErr)
	}
	ready := readyOf(got.Status.Conditions)
	if err != nil || res.RequeueAfter != inUseRetry || ready.Reason != "DestinationInUse" || got.Status.DeletionRetryCount != 0 {
		t.Fatalf("an in-use refusal is DestinationInUse, retried on its schedule: %v %+v %+v count=%d", err, res, ready, got.Status.DeletionRetryCount)
	}
	assertNoReply(t, "in use", ready.Message)
}

func TestDestinationHeadersFromOrganizationLookupsDropTheReply(t *testing.T) {
	// R06, F28 (round 6): the lookups of a named organization, on sync and on delete, keep no reply text.
	lookups := 0
	hostile := hostileReply(http.StatusInternalServerError)
	orgs := func(w http.ResponseWriter, r *http.Request) { lookups++; hostile(w, r) }
	dest := headersFromDestination()
	dest.Spec.Org = "team"
	k8s, _ := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": orgs}, dest,
		hookSecret(true, map[string][]byte{"token": []byte(newHeaderValue)}))
	runHostile(t, k8s, "OrgResolveFailed")
	if lookups == 0 {
		t.Fatal("the organization endpoint is asked")
	}
	lookups = 0
	k8s = deletingHeadersFrom(t, map[string]http.HandlerFunc{"GET /api/organizations": orgs}, "")
	runHostile(t, k8s, "")
	if lookups == 0 {
		t.Fatal("the delete path asks the organization endpoint")
	}
}

func TestDestinationHeadersFromDriftReadOfANameLikeA404IsRefused(t *testing.T) {
	// R03, F26 (round 6): a read of another destination is refused even when its name reads like a 404.
	h := map[string]http.HandlerFunc{
		"GET /api/organizations": answer(orgsBody),
		"GET /api/default/alerts/destinations/d1": answer(`{"name":"x (status 404)","type":"http","headers":` +
			`{"Content-Type":"application/json","X-Api-Key":"` + hookToken + `","X-Region":"region-north"}}`),
	}
	k8s := syncedHeadersFrom(t, h, map[string][]byte{"token": []byte(hookToken), "region": []byte("region-north")}, nil)
	got, _, err := reconcileDestination(t, k8s)
	if err == nil || readyOf(got.Status.Conditions).Reason != "CheckFailed" {
		t.Fatalf("the wrong read is a failed check: %v %+v", err, readyOf(got.Status.Conditions))
	}
}

func TestDestinationHeadersFromCutShortRepliesAreNeitherAbsenceNorInUse(t *testing.T) {
	// R01, R04, F30 (round 7): a 404 or 409 whose body never arrived proves nothing, with headersFrom as without.
	t.Run("lookup", func(t *testing.T) {
		h := (&destinationServer{}).handlers()
		h["GET /api/default/alerts/destinations/d1"] = cutShort(http.StatusNotFound)
		k8s, o2 := driftFixture(t, h, headersFromDestination(), hookSecret(true, map[string][]byte{"token": []byte(hookToken)}))
		got, _, err := reconcileDestination(t, k8s)
		if err == nil || destWrites(o2) != 0 || readyOf(got.Status.Conditions).Reason != "CheckFailed" || got.Status.ObservedGeneration != 0 {
			t.Fatalf("an incomplete lookup creates nothing and records nothing: %v, %d writes, %+v", err, destWrites(o2), got.Status)
		}
	})
	t.Run("delete", func(t *testing.T) {
		h := map[string]http.HandlerFunc{
			"GET /api/organizations":                     answer(orgsBody),
			"DELETE /api/default/alerts/destinations/d1": cutShort(http.StatusConflict),
		}
		k8s := deletingHeadersFrom(t, h, "default")
		r := &DestinationReconciler{Client: k8s, Scheme: k8s.Scheme()}
		res, _ := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: destKey})
		got := &o2operator.OpenObserveDestination{}
		_ = k8s.Get(context.Background(), destKey, got)
		if r := readyOf(got.Status.Conditions); r.Reason == "DestinationInUse" || res.RequeueAfter == inUseRetry || got.Status.DeletionRetryCount != 1 {
			t.Fatalf("a cut-short 409 is a failed delete, not in use: %+v %+v count=%d", r, res, got.Status.DeletionRetryCount)
		}
	})
}

func TestOldCopyEventKeepsTheMayHaveBeenAppliedWarning(t *testing.T) {
	// F31 (round 7): the old-copy event of a cut-short successful delete still says the delete may have been applied.
	cut := &openobserve.ReplyReadError{Method: "DELETE", Path: "/api/old/alerts/destinations/d1", Status: 200, Err: fmt.Errorf("unexpected EOF")}
	if msg := eventCause(openobserve.DropReply(cut)).Error(); !strings.Contains(msg, "may have been applied") {
		t.Fatalf("the warning is kept: %s", msg)
	}
}
