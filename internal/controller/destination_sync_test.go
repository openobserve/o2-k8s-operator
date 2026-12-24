package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

var destKey = types.NamespacedName{Name: "d1", Namespace: "ns"}

// plainDestination is a new http destination d1.
func plainDestination() *o2operator.OpenObserveDestination {
	return &o2operator.OpenObserveDestination{
		ObjectMeta: metav1.ObjectMeta{Name: "d1", Namespace: "ns", Generation: 1, Finalizers: []string{destinationFinalizer}},
		Spec: o2operator.OpenObserveDestinationSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "d1", Type: "http",
			URL: "https://example.com/hook", Template: "tmpl", Headers: map[string]string{"Content-Type": "application/json"}},
	}
}

// ownedDestination is plainDestination as last written to organization org.
func ownedDestination(org string) *o2operator.OpenObserveDestination {
	dest := plainDestination()
	dest.Status = o2operator.OpenObserveDestinationStatus{Organization: org, ObservedGeneration: 1}
	return dest
}

// destinationServer is a fake destination API that stores what was last written.
type destinationServer struct {
	mu     sync.Mutex
	stored map[string]interface{}
}

func (s *destinationServer) handlers() map[string]http.HandlerFunc {
	write := func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.stored = body
		fmt.Fprint(w, `{}`)
	}
	return map[string]http.HandlerFunc{
		"GET /api/organizations": answer(orgsBody),
		"GET /api/default/alerts/destinations/d1": func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.stored == nil {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(s.stored)
		},
		"POST /api/default/alerts/destinations":      write,
		"PUT /api/default/alerts/destinations/d1":    write,
		"DELETE /api/default/alerts/destinations/d1": answer(`{}`),
	}
}

func reconcileDestination(t *testing.T, k8s client.Client) (*o2operator.OpenObserveDestination, ctrl.Result, error) {
	t.Helper()
	r := &DestinationReconciler{Client: k8s, Scheme: k8s.Scheme()}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: destKey})
	got := &o2operator.OpenObserveDestination{}
	if getErr := k8s.Get(context.Background(), destKey, got); getErr != nil {
		t.Fatal(getErr)
	}
	return got, res, err
}

// cutShort answers with status and a Content-Length the body never reaches, then closes the connection.
func cutShort(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, _ := w.(http.Hijacker).Hijack()
		fmt.Fprintf(buf, "HTTP/1.1 %d %s\r\nContent-Length: 100\r\n\r\n{", status, http.StatusText(status))
		_ = buf.Flush()
		_ = conn.Close()
	}
}

// recordedDestination records the fixture's server as the one d1 was last written to.
func recordedDestination(t *testing.T, k8s client.Client) {
	t.Helper()
	stored := &o2operator.OpenObserveDestination{ObjectMeta: metav1.ObjectMeta{Name: destKey.Name, Namespace: destKey.Namespace}}
	recordEndpoint(t, k8s, stored, func(s string) { stored.Status.Endpoint = s })
}

func TestDestinationTakesOverASameNameDestination(t *testing.T) {
	// Scope change (v2.2.0): ownership is main's, so a same-name destination is updated and recorded after the write.
	server := &destinationServer{stored: map[string]interface{}{"name": "d1", "type": "http", "url": "https://theirs.example.com"}}
	k8s, o2 := driftFixture(t, server.handlers(), plainDestination())
	got, _, err := reconcileDestination(t, k8s)
	if err != nil || readyOf(got.Status.Conditions).Reason != "Synced" || o2.count("PUT", "/api/default/alerts/destinations/d1") != 1 {
		t.Fatalf("the same-name destination is updated: %v %+v", err, readyOf(got.Status.Conditions))
	}
	if got.Status.Organization != "default" || got.Status.Endpoint == "" || got.Status.ObservedGeneration != 1 {
		t.Fatalf("the target is recorded after the write: %+v", got.Status)
	}
}

func TestDestinationIsNotReadBetweenSyncs(t *testing.T) {
	k8s, o2 := driftFixture(t, (&destinationServer{}).handlers(), plainDestination())
	if _, _, err := reconcileDestination(t, k8s); err != nil {
		t.Fatal(err)
	}
	reads := o2.count("GET", "/api/default/alerts/destinations/d1")
	_, res, err := reconcileDestination(t, k8s)
	if err != nil || o2.count("GET", "/api/default/alerts/destinations/d1") != reads || res.RequeueAfter != 0 {
		t.Fatalf("a synced destination is not read again until it changes or the resync is due: %v %+v", err, res)
	}
}

func TestDestinationOrgMoveWritesTheNewCopyBeforeDeletingTheOld(t *testing.T) {
	// F2: the old organization's copy goes only once the new one is written, so a failed move never loses it.
	dest := ownedDestination("default")
	dest.Spec.Org, dest.Generation = "two", 2
	var order []string
	k8s, _ := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations": answer(twoOrgs),
		"POST /api/two/alerts/destinations": func(w http.ResponseWriter, _ *http.Request) {
			order = append(order, "create two")
			fmt.Fprint(w, `{}`)
		},
		"DELETE /api/default/alerts/destinations/d1": func(w http.ResponseWriter, _ *http.Request) {
			order = append(order, "delete default")
			fmt.Fprint(w, `{}`)
		},
	}, dest)
	got, _, err := reconcileDestination(t, k8s)
	if err != nil || fmt.Sprint(order) != "[create two delete default]" || got.Status.Organization != "two" {
		t.Fatalf("the move writes two, records it, then deletes default: %v %v %+v", err, order, got.Status)
	}
}

func TestDestinationFailedOrgMoveKeepsTheOldCopy(t *testing.T) {
	dest := ownedDestination("default")
	dest.Spec.Org, dest.Generation = "two", 2
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":                     answer(twoOrgs),
		"POST /api/two/alerts/destinations":          reply(http.StatusBadRequest, `{"message":"no"}`),
		"DELETE /api/default/alerts/destinations/d1": answer(`{}`),
	}, dest)
	got, _, err := reconcileDestination(t, k8s)
	if err == nil || o2.count("DELETE", "/api/default/alerts/destinations/d1") != 0 || got.Status.Organization != "default" {
		t.Fatalf("a refused write to two leaves default's copy and record: %v %+v", err, got.Status)
	}
}

func TestDestinationFailedCheckDoesNotPostponeTheResync(t *testing.T) {
	// F4: only an accepted write sets lastSyncTime.
	k8s, _ := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/alerts/destinations/d1": reply(http.StatusServiceUnavailable, "busy"),
	}, ownedDestination("default"))
	stale := metav1.NewTime(time.Now().Add(-time.Hour).Truncate(time.Second))
	stored := &o2operator.OpenObserveDestination{ObjectMeta: metav1.ObjectMeta{Name: destKey.Name, Namespace: destKey.Namespace}}
	recordEndpoint(t, k8s, stored, func(s string) {
		stored.Status.Endpoint, stored.Status.LastSyncTime = s, &stale
	})
	r := &DestinationReconciler{Client: k8s, Scheme: k8s.Scheme(), ResyncInterval: time.Minute}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: destKey}); err == nil {
		t.Fatal("a failed check is retried")
	}
	got := &o2operator.OpenObserveDestination{}
	_ = k8s.Get(context.Background(), destKey, got)
	if got.Status.LastSyncTime == nil || !got.Status.LastSyncTime.Equal(&stale) || readyOf(got.Status.Conditions).Reason != "CheckFailed" {
		t.Fatalf("a failed check leaves lastSyncTime as it was: %+v", got.Status)
	}
}

func TestDestinationCutShortUpdateIsRetried(t *testing.T) {
	// R05 (round 3): a 2xx update reply cut short is not recorded as written.
	server := &destinationServer{stored: map[string]interface{}{"name": "d1", "type": "http", "url": "https://example.com/hook", "method": "post"}}
	h := server.handlers()
	h["PUT /api/default/alerts/destinations/d1"] = cutShort(http.StatusOK)
	dest := ownedDestination("default")
	dest.Spec.Method, dest.Generation = "put", 2
	k8s, _ := driftFixture(t, h, dest)
	recordedDestination(t, k8s)
	got, _, err := reconcileDestination(t, k8s)
	if err == nil || got.Status.ObservedGeneration != 1 || readyOf(got.Status.Conditions).Reason != "UpdateFailed" {
		t.Fatalf("a cut-short update is retried and not recorded: %v %+v", err, got.Status)
	}
}

func TestDestinationLookupCutShortIsNotAbsence(t *testing.T) {
	// R11 (round 3): a 404 whose body never arrived is not proof that the destination is missing.
	h := (&destinationServer{}).handlers()
	h["GET /api/default/alerts/destinations/d1"] = cutShort(http.StatusNotFound)
	k8s, o2 := driftFixture(t, h, plainDestination())
	got, _, err := reconcileDestination(t, k8s)
	if err == nil || o2.count("POST", "/api/default/alerts/destinations") != 0 || readyOf(got.Status.Conditions).Reason != "CheckFailed" {
		t.Fatalf("an incomplete lookup is retried, and nothing is created: %v %+v", err, readyOf(got.Status.Conditions))
	}
}

func TestDestinationTheOpenSourceEditionRefusesReportsEnterpriseRequired(t *testing.T) {
	// KE1: today's open source server refuses pipeline destinations; that is a state to report and recheck, not a failed sync.
	const notSupported = `{"code":403,"message":"Not supported in the open source version"}`
	for name, stored := range map[string]map[string]interface{}{"create": nil, "update": {"name": "d1", "type": "http"}} {
		t.Run(name, func(t *testing.T) {
			h := (&destinationServer{stored: stored}).handlers()
			h["POST /api/default/alerts/destinations"] = reply(http.StatusForbidden, notSupported)
			h["PUT /api/default/alerts/destinations/d1"] = reply(http.StatusForbidden, notSupported)
			dest := plainDestination()
			dest.Spec.Template, dest.Spec.DestinationTypeName = "", "openobserve"
			k8s, _ := driftFixture(t, h, dest)
			got, res, err := reconcileDestination(t, k8s)
			ready := readyOf(got.Status.Conditions)
			if err != nil || ready.Reason != "EnterpriseRequired" || res.RequeueAfter != 5*time.Minute || got.Status.ObservedGeneration != 0 ||
				!strings.Contains(ready.Message, "requires OpenObserve Enterprise") {
				t.Fatalf("the refusal is EnterpriseRequired, rechecked, and records no write: %v %+v %+v", err, res, ready)
			}
		})
	}
}
