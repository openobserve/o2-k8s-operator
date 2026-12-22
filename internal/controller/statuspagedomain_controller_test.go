package controller

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

var domainKey = types.NamespacedName{Name: "status-acme-com", Namespace: "ns"}

func newDomain(status o2operator.OpenObserveStatusPageDomainStatus) *o2operator.OpenObserveStatusPageDomain {
	return &o2operator.OpenObserveStatusPageDomain{
		ObjectMeta: metav1.ObjectMeta{Name: "status-acme-com", Namespace: "ns", Generation: 1, Finalizers: []string{statusPageDomainFinalizer}},
		Spec: o2operator.OpenObserveStatusPageDomainSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, StatusPageRef: "page1",
			Domain: "status.acme.com"},
		Status: status,
	}
}

func syncedPage() *o2operator.OpenObserveStatusPage {
	p := newStatusPage(nil)
	p.Status = o2operator.OpenObserveStatusPageStatus{StatusPageID: "P1", Organization: "default"}
	readyCondition(&p.Status.Conditions, p.Generation, metav1.ConditionTrue, "Updated", "synced")
	return p
}

func reconcileDomain(t *testing.T, k8s client.Client) (*o2operator.OpenObserveStatusPageDomain, ctrl.Result, *record.FakeRecorder, error) {
	t.Helper()
	events := record.NewFakeRecorder(10)
	r := &StatusPageDomainReconciler{Client: k8s, Scheme: k8s.Scheme(), Recorder: events, ResyncInterval: time.Hour}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: domainKey})
	got := &o2operator.OpenObserveStatusPageDomain{}
	_ = k8s.Get(context.Background(), domainKey, got)
	return got, res, events, err
}

const pendingClaim = `{"id":"%s","domain":"status.acme.com","verification_state":%d,"verification_failure_reason":%s,
	"txt_name":"_o2-verify.status.acme.com","verification_token":"%s","is_holder":%v,"serving_state":"%s"}`

func domainHandlers(list string) map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"GET /api/organizations":                           answer(orgsBody),
		"GET /api/default/status_pages":                    answer(`{"pages":[{"id":"P1","name":"Acme status"}],"total":1}`),
		"GET /api/default/status_pages/P1/domains":         answer(list),
		"POST /api/default/status_pages/P1/domains":        answer(`{"id":"D2","domain":"status.acme.com","txt_name":"_o2-verify.status.acme.com","txt_value":"o2v_new"}`),
		"POST /api/default/status_pages/domains/D2/verify": answer(fmt.Sprintf(pendingClaim, "D2", 2, "0", "o2v_new", false, "pending")),
		"POST /api/default/status_pages/domains/D1/verify": answer(fmt.Sprintf(pendingClaim, "D1", 1, "null", "o2v_old", true, "verified")),
		"DELETE /api/default/status_pages/domains/D1":      answer(`{"code":200,"message":"deleted"}`),
		"POST /api/default/status_pages/domains/D1/check": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"code":400,"message":"validation: domain not found"}`, http.StatusBadRequest)
		},
	}
}

func TestStatusPageDomainClaimsAndWaitsForDNS(t *testing.T) {
	k8s, o2 := driftFixture(t, domainHandlers(`[]`), newDomain(o2operator.OpenObserveStatusPageDomainStatus{}), syncedPage())
	got, res, _, err := reconcileDomain(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	post := o2.find("POST", "/api/default/status_pages/P1/domains")
	if len(post) != 1 || post[0].Body["domain"] != "status.acme.com" {
		t.Fatalf("claim = %+v", post)
	}
	if o2.count("POST", "/api/default/status_pages/domains/D2/verify") != 1 {
		t.Fatal("a new claim is verified at once")
	}
	s := got.Status
	if s.DomainID != "D2" || s.StatusPageID != "P1" || s.DNSRecord == nil || s.DNSRecord.Type != "TXT" || s.DNSRecord.Value != "o2v_new" ||
		s.VerificationState != "failed" || s.FailureReason != "record_missing" || s.LastVerifyTime == nil {
		t.Fatalf("status = %+v", s)
	}
	if c := meta.FindStatusCondition(s.Conditions, "Synced"); c == nil || c.Status != metav1.ConditionTrue {
		t.Fatalf("synced = %+v", c)
	}
	// DP-31: the verification token is published in status.dnsRecord only, never in a condition or an event.
	ready := readyOf(s.Conditions)
	if ready.Status != metav1.ConditionFalse || ready.Reason != "AwaitingDNS" || !strings.Contains(ready.Message, "status.dnsRecord") {
		t.Fatalf("ready = %+v", ready)
	}
	for _, c := range s.Conditions {
		if strings.Contains(c.Message, "o2v_new") {
			t.Fatalf("condition %s repeats the token: %s", c.Type, c.Message)
		}
	}
	if v := meta.FindStatusCondition(s.Conditions, "Verified"); v == nil || v.Status != metav1.ConditionFalse {
		t.Fatalf("verified = %+v", v)
	}
	if res.RequeueAfter < 14*time.Minute || res.RequeueAfter > domainVerifyInterval {
		t.Fatalf("a waiting claim comes back for its next verification, got %v", res.RequeueAfter)
	}
}

func TestStatusPageDomainVerifiesEveryFifteenMinutesWhileWaiting(t *testing.T) {
	list := "[" + fmt.Sprintf(pendingClaim, "D2", 0, "null", "o2v_new", false, "pending") + "]"
	recent := &metav1.Time{Time: time.Now().Add(-time.Minute)}
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D2", StatusPageID: "P1", Organization: "default",
		VerificationState: "pending", LastVerifyTime: recent, LastSyncTime: recent, ObservedGeneration: 1, Conditions: syncedConditions()}
	k8s, o2 := driftFixture(t, domainHandlers(list), newDomain(status), syncedPage())
	if _, _, _, err := reconcileDomain(t, k8s); err != nil {
		t.Fatal(err)
	}
	if len(o2.calls) != 0 {
		t.Fatalf("a claim verified a minute ago is left alone, got %+v", o2.calls)
	}

	status.LastVerifyTime = &metav1.Time{Time: time.Now().Add(-16 * time.Minute)}
	k8s, o2 = driftFixture(t, domainHandlers(list), newDomain(status), syncedPage())
	got, _, _, err := reconcileDomain(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if o2.count("POST", "/api/default/status_pages/domains/D2/verify") != 1 || o2.count("POST", "/api/default/status_pages/P1/domains") != 0 {
		t.Fatalf("a due claim is verified, not claimed again: %+v", o2.calls)
	}
	if time.Since(got.Status.LastVerifyTime.Time) > time.Minute {
		t.Fatalf("lastVerifyTime = %v", got.Status.LastVerifyTime)
	}
}

func TestStatusPageDomainVerifiedHolderIsReadyAndOnlyRead(t *testing.T) {
	list := "[" + fmt.Sprintf(pendingClaim, "D1", 0, "null", "o2v_old", false, "pending") + "]"
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default",
		DNSRecord: &o2operator.StatusPageDNSRecord{Type: "TXT", Name: "_o2-verify.status.acme.com", Value: "o2v_old"}}
	k8s, o2 := driftFixture(t, domainHandlers(list), newDomain(status), syncedPage())
	got, _, _, err := reconcileDomain(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if o2.count("POST", "/api/default/status_pages/domains/D1/verify") != 1 {
		t.Fatal("a pending claim is verified")
	}
	if r := readyOf(got.Status.Conditions); r.Status != metav1.ConditionTrue || got.Status.VerificationState != "verified" || !got.Status.IsHolder {
		t.Fatalf("status = %+v", got.Status)
	}

	verified := "[" + fmt.Sprintf(pendingClaim, "D1", 1, "null", "", true, "serving") + "]"
	// The next fixture is another httptest server, so the recorded endpoint is dropped to keep the claim.
	got.Status.LastSyncTime, got.Status.Endpoint = &metav1.Time{Time: time.Now().Add(-2 * time.Hour)}, ""
	k8s, o2 = driftFixture(t, domainHandlers(verified), newDomain(got.Status), syncedPage())
	got, _, _, err = reconcileDomain(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if o2.count("POST", "/api/default/status_pages/domains/D1/verify") != 0 || o2.count("GET", "/api/default/status_pages/P1/domains") != 1 {
		t.Fatalf("a verified claim is only read: %+v", o2.calls)
	}
	if got.Status.DNSRecord == nil || got.Status.DNSRecord.Value != "o2v_old" || got.Status.ServingState != "serving" {
		t.Fatalf("a read without the token keeps the record: %+v", got.Status)
	}
}

func TestStatusPageDomainGoneIsClaimedAgain(t *testing.T) {
	expired := `[{"id":"D1","domain":"status.acme.com","verification_state":0,"serving_state":"expired","released_at":1766300000000000}]`
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default",
		DNSRecord: &o2operator.StatusPageDNSRecord{Type: "TXT", Name: "_o2-verify.status.acme.com", Value: "o2v_old"}}
	k8s, o2 := driftFixture(t, domainHandlers(expired), newDomain(status), syncedPage())
	got, _, events, err := reconcileDomain(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if o2.count("POST", "/api/default/status_pages/P1/domains") != 1 || got.Status.DomainID != "D2" || got.Status.DNSRecord.Value != "o2v_new" {
		t.Fatalf("a released claim is replaced with a new one and its new record: %+v", got.Status)
	}
	select {
	case e := <-events.Events:
		if !strings.Contains(e, "DomainReclaimed") || !strings.Contains(e, "status.dnsRecord") {
			t.Fatalf("event = %s", e)
		}
	default:
		t.Fatal("the new record must be announced in an event")
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, "Synced"); c == nil || c.Reason != "Reclaimed" {
		t.Fatalf("synced = %+v", c)
	}
}

func TestStatusPageDomainExistingClaimNeedsAdopt(t *testing.T) {
	list := "[" + fmt.Sprintf(pendingClaim, "D1", 0, "null", "o2v_old", false, "pending") + "]"
	k8s, o2 := driftFixture(t, domainHandlers(list), newDomain(o2operator.OpenObserveStatusPageDomainStatus{}), syncedPage())
	got, _, _, err := reconcileDomain(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := readyOf(got.Status.Conditions); r.Reason != "DomainExists" || got.Status.DomainID != "" {
		t.Fatalf("ready = %+v, status %+v", r, got.Status)
	}
	if o2.count("POST", "/api/default/status_pages/P1/domains") != 0 || o2.count("POST", "/api/default/status_pages/domains/D1/verify") != 0 {
		t.Fatal("an existing claim is neither replaced nor touched without adopt")
	}

	d := newDomain(o2operator.OpenObserveStatusPageDomainStatus{})
	d.Spec.Adopt = true
	k8s, _ = driftFixture(t, domainHandlers(list), d, syncedPage())
	got, _, _, err = reconcileDomain(t, k8s)
	if err != nil || got.Status.DomainID != "D1" {
		t.Fatalf("adopt takes the claim over: %v %+v", err, got.Status)
	}
}

func TestStatusPageDomainFeatureGating(t *testing.T) {
	for _, tc := range []struct {
		build, body string
		code        int
		reason      string
	}{
		{"opensource", `{"code":403,"message":"Notices and Custom Domains require an enterprise license"}`, 403, "EnterpriseRequired"},
		{"enterprise", `{"code":400,"message":"validation: custom domains are not enabled on this installation"}`, 400, "FeatureDisabled"},
	} {
		h := map[string]http.HandlerFunc{
			"GET /api/organizations": answer(orgsBody),
			"GET /config":            answer(fmt.Sprintf(`{"build_type":%q}`, tc.build)),
			"GET /api/default/status_pages/P1/domains": func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, tc.body, tc.code)
			},
		}
		k8s, _ := driftFixture(t, h, newDomain(o2operator.OpenObserveStatusPageDomainStatus{}), syncedPage())
		got, res, _, err := reconcileDomain(t, k8s)
		if err != nil {
			t.Fatal(err)
		}
		if r := readyOf(got.Status.Conditions); r.Reason != tc.reason || res.RequeueAfter != 5*time.Minute {
			t.Fatalf("%s: ready = %+v, requeue %v", tc.build, r, res.RequeueAfter)
		}
	}
}

func TestStatusPageDomainWaitsForItsPage(t *testing.T) {
	page := syncedPage()
	page.Status = o2operator.OpenObserveStatusPageStatus{Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse,
		Reason: "SyntheticsDisabled", Message: "off"}}}
	k8s, _ := driftFixture(t, domainHandlers(`[]`), newDomain(o2operator.OpenObserveStatusPageDomainStatus{}), page)
	got, _, _, err := reconcileDomain(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := readyOf(got.Status.Conditions); r.Reason != "SyntheticsDisabled" {
		t.Fatalf("a blocked page passes its reason on: %+v", r)
	}
	k8s, o2 := driftFixture(t, domainHandlers(`[]`), newDomain(o2operator.OpenObserveStatusPageDomainStatus{}))
	got, _, _, _ = reconcileDomain(t, k8s)
	if r := readyOf(got.Status.Conditions); r.Reason != "ChildNotReady" || o2.count("POST", "/api/default/status_pages/P1/domains") != 0 {
		t.Fatalf("a missing page is waited for: %+v", r)
	}
}

func TestStatusPageDomainWithoutItsPageIsNotShownVerified(t *testing.T) {
	// A verified, served claim whose StatusPage was deleted, which released the claim on the server.
	d := newDomain(o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default",
		VerificationState: "verified", ServingState: "serving", IsHolder: true, ObservedGeneration: 1})
	readyCondition(&d.Status.Conditions, 1, metav1.ConditionTrue, "Verified", "verified")
	setDomainCondition(d, "Verified", metav1.ConditionTrue, "Verified", "verified")
	k8s, _ := driftFixture(t, domainHandlers(`[]`), d)
	got, _, _, _ := reconcileDomain(t, k8s)
	v := meta.FindStatusCondition(got.Status.Conditions, "Verified")
	if readyOf(got.Status.Conditions).Reason != "ChildNotReady" || v == nil || v.Status != metav1.ConditionUnknown || v.Reason != "ChildNotReady" ||
		got.Status.VerificationState != "" || got.Status.ServingState != "" || got.Status.IsHolder {
		t.Fatalf("a claim whose page does not resolve is not shown as verified or served: %+v %+v", v, got.Status)
	}
}

func TestStatusPageDomainDeletionReleasesTheClaim(t *testing.T) {
	deleting := func() *o2operator.OpenObserveStatusPageDomain {
		d := newDomain(o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default"})
		now := metav1.Now()
		d.DeletionTimestamp = &now
		return d
	}
	pending := "[" + fmt.Sprintf(pendingClaim, "D1", 0, "null", "o2v_old", false, "pending") + "]"
	h := domainHandlers(pending)
	h["GET /api/default/status_pages/P1/domains"] = listSeq(pending, `[]`)
	h["DELETE /api/default/status_pages/domains/D1"] = func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":404,"message":"not found"}`, http.StatusNotFound)
	}
	k8s, o2 := driftFixture(t, h, deleting())
	if _, _, _, err := reconcileDomain(t, k8s); err != nil {
		t.Fatal(err)
	}
	if o2.count("DELETE", "/api/default/status_pages/domains/D1") != 1 {
		t.Fatal("deletion releases the listed claim through the page-less route")
	}
	if err := k8s.Get(context.Background(), domainKey, &o2operator.OpenObserveStatusPageDomain{}); err == nil {
		t.Fatal("a 404 whose page list then leaves the claim out lets the resource go")
	}

	// S2: a 404 while the page still lists the claim live is no release, so the finalizer stays.
	h = domainHandlers(pending)
	h["DELETE /api/default/status_pages/domains/D1"] = func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":404,"message":"not found"}`, http.StatusNotFound)
	}
	k8s, _ = driftFixture(t, h, deleting())
	_, _, _, _ = reconcileDomain(t, k8s)
	if err := k8s.Get(context.Background(), domainKey, &o2operator.OpenObserveStatusPageDomain{}); err != nil {
		t.Fatalf("a claim still listed after a 404 keeps its resource: %v", err)
	}

	// A claim its page's list no longer shows is gone already: nothing is deleted, and the resource goes.
	k8s, o2 = driftFixture(t, domainHandlers(`[]`), deleting())
	if _, _, _, err := reconcileDomain(t, k8s); err != nil || o2.count("DELETE", "/api/default/status_pages/domains/D1") != 0 {
		t.Fatalf("a claim the list confirms gone is not deleted: %v %+v", err, o2.calls)
	}

	// The recorded ID listed for another hostname is never deleted, and the resource stays until that is sorted out.
	other := strings.ReplaceAll(pending, "status.acme.com", "other.acme.com")
	k8s, o2 = driftFixture(t, domainHandlers(other), deleting())
	_, res, _, _ := reconcileDomain(t, k8s)
	if o2.count("DELETE", "/api/default/status_pages/domains/D1") != 0 || res.RequeueAfter == 0 ||
		k8s.Get(context.Background(), domainKey, &o2operator.OpenObserveStatusPageDomain{}) != nil {
		t.Fatalf("a claim for another hostname is not deleted, and the finalizer stays: %+v", o2.calls)
	}
}

// listSeq answers the claim lists in order, then the last one again.
func listSeq(lists ...string) http.HandlerFunc {
	n := 0
	return func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, lists[min(n, len(lists)-1)])
		n++
	}
}

// syncedConditions are the conditions of a claim whose last sync of generation 1 succeeded and waits for DNS.
func syncedConditions() []metav1.Condition {
	return []metav1.Condition{
		{Type: "Synced", Status: metav1.ConditionTrue, ObservedGeneration: 1, Reason: "Updated", LastTransitionTime: metav1.Now()},
		{Type: "Ready", Status: metav1.ConditionFalse, ObservedGeneration: 1, Reason: "AwaitingDNS", LastTransitionTime: metav1.Now()},
	}
}

func TestStatusPageDomainRecoversReadyAfterATransientFailure(t *testing.T) {
	verified := "[" + fmt.Sprintf(pendingClaim, "D1", 1, "null", "o2v_old", true, "verified") + "]"
	recent := &metav1.Time{Time: time.Now()}
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default",
		VerificationState: "verified", IsHolder: true, ServingState: "verified", LastSyncTime: recent, ObservedGeneration: 1}
	readyCondition(&status.Conditions, 1, metav1.ConditionFalse, "ChildNotReady", "StatusPage page1 is not synced to OpenObserve yet")
	k8s, o2 := driftFixture(t, domainHandlers(verified), newDomain(status), syncedPage())
	got, _, _, err := reconcileDomain(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := readyOf(got.Status.Conditions); r.Status != metav1.ConditionTrue || o2.count("GET", "/api/default/status_pages/P1/domains") != 1 {
		t.Fatalf("a verified claim whose last reconcile failed is read again and Ready: %+v", r)
	}
}

func TestStatusPageDomainOnAReplacedPageWarns(t *testing.T) {
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "OLD", Organization: "default"}
	h := domainHandlers(`[]`)
	h["GET /api/default/status_pages/OLD/domains"] = answer("[" + fmt.Sprintf(pendingClaim, "D1", 0, "null", "o2v_old", false, "pending") + "]")
	k8s, o2 := driftFixture(t, h, newDomain(status), syncedPage())
	got, _, events, err := reconcileDomain(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if o2.count("DELETE", "/api/default/status_pages/domains/D1") != 1 || got.Status.DomainID != "D2" || got.Status.StatusPageID != "P1" {
		t.Fatalf("the old claim is released and the new page claims the hostname: %+v", got.Status)
	}
	if e := reclaimEvent(t, events); !strings.Contains(e, "so the claim was released") || strings.Contains(e, "the new claim has") {
		t.Fatalf("the event says what happened and points at status.dnsRecord, not at a claim that may not be made: %s", e)
	}
}

func TestStatusPageDomainVerifiedButNotServingIsReadAgain(t *testing.T) {
	notHolder := "[" + fmt.Sprintf(pendingClaim, "D1", 1, "null", "o2v_old", false, "verified") + "]"
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default"}
	k8s, _ := driftFixture(t, domainHandlers(notHolder), newDomain(status), syncedPage())
	got, res, _, err := reconcileDomain(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if readyOf(got.Status.Conditions).Status != metav1.ConditionFalse || res.RequeueAfter > domainVerifyInterval {
		t.Fatalf("a verified claim that does not hold the hostname comes back within %v, got %v", domainVerifyInterval, res.RequeueAfter)
	}

	got.Status.LastSyncTime, got.Status.Endpoint = &metav1.Time{Time: time.Now().Add(-16 * time.Minute)}, ""
	k8s, o2 := driftFixture(t, domainHandlers(notHolder), newDomain(got.Status), syncedPage())
	if _, _, _, err := reconcileDomain(t, k8s); err != nil {
		t.Fatal(err)
	}
	if o2.count("GET", "/api/default/status_pages/P1/domains") != 1 || o2.count("POST", "/api/default/status_pages/domains/D1/verify") != 0 {
		t.Fatalf("it is read, not verified, every %v: %+v", domainVerifyInterval, o2.calls)
	}
}

// reclaimEvent returns the first DomainReclaimed event, or fails the test.
func reclaimEvent(t *testing.T, events *record.FakeRecorder) string {
	t.Helper()
	select {
	case e := <-events.Events:
		if !strings.Contains(e, "DomainReclaimed") || !strings.Contains(e, "status.dnsRecord") {
			t.Fatalf("event = %s", e)
		}
		return e
	default:
		t.Fatal("the hostname being claimed again must be announced in an event")
	}
	return ""
}

func TestStatusPageDomainReleasedDuringVerifyWarns(t *testing.T) {
	// The verify refuses the ID, and the page's list read after it no longer shows the claim.
	h := domainHandlers(`[]`)
	h["GET /api/default/status_pages/P1/domains"] = listSeq("["+fmt.Sprintf(pendingClaim, "D2", 0, "null", "o2v_new", false, "pending")+"]", `[]`)
	h["POST /api/default/status_pages/domains/D2/verify"] = func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":400,"message":"validation: domain not found"}`, http.StatusBadRequest)
	}
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D2", StatusPageID: "P1", Organization: "default",
		DNSRecord: &o2operator.StatusPageDNSRecord{Type: "TXT", Name: "_o2-verify.status.acme.com", Value: "o2v_new"}}
	k8s, o2 := driftFixture(t, h, newDomain(status), syncedPage())
	got, res, events, _ := reconcileDomain(t, k8s)
	if got.Status.DomainID != "" || got.Status.DNSRecord != nil || got.Status.LastVerifyTime != nil {
		t.Fatalf("the released claim and its record are forgotten: %+v", got.Status)
	}
	if e := reclaimEvent(t, events); !strings.Contains(e, "released while it was verified") {
		t.Fatalf("event = %s", e)
	}
	// DP-36: the hostname is claimed again by a later reconcile, after a wait, never in the same one.
	if o2.count("POST", "/api/default/status_pages/P1/domains") != 0 || res.RequeueAfter == 0 {
		t.Fatalf("no claim is made in the reconcile that found the old one gone: %+v %v", o2.calls, res)
	}

	// A refusal while the list still shows the claim live is no proof it is gone: the claim is kept.
	h = domainHandlers("[" + fmt.Sprintf(pendingClaim, "D2", 0, "null", "o2v_new", false, "pending") + "]")
	h["POST /api/default/status_pages/domains/D2/verify"] = func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":400,"message":"validation: domain not found"}`, http.StatusBadRequest)
	}
	k8s, _ = driftFixture(t, h, newDomain(status), syncedPage())
	got, _, _, err := reconcileDomain(t, k8s)
	if err == nil || got.Status.DomainID != "D2" {
		t.Fatalf("a claim still listed is kept: %v %+v", err, got.Status)
	}
}

func TestStatusPageDomainReleasedVerifyReplyIsNotReady(t *testing.T) {
	// DP-37: verify answers with the claim released, alongside stale verified, holder and serving fields.
	h := domainHandlers(`[]`)
	h["GET /api/default/status_pages/P1/domains"] = listSeq("["+fmt.Sprintf(pendingClaim, "D2", 0, "null", "o2v_new", false, "pending")+"]",
		`[{"id":"D2","domain":"status.acme.com","verification_state":1,"is_holder":true,"serving_state":"serving","released_at":1766300000000000}]`)
	h["POST /api/default/status_pages/domains/D2/verify"] = answer(`{"id":"D2","domain":"status.acme.com","verification_state":1,"is_holder":true,
		"serving_state":"serving","released_at":1766300000000000}`)
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D2", StatusPageID: "P1", Organization: "default"}
	k8s, _ := driftFixture(t, h, newDomain(status), syncedPage())
	got, _, _, _ := reconcileDomain(t, k8s)
	if readyOf(got.Status.Conditions).Status == metav1.ConditionTrue || got.Status.ServingState == "serving" || got.Status.DomainID != "" {
		t.Fatalf("a released claim is neither Ready nor serving, and is forgotten: %+v", got.Status)
	}
}

func TestStatusPageDomainClaimAnsweredWithAListedIDIsRefused(t *testing.T) {
	// DP-14: the page already lists D2 for an unrelated hostname, and the claim answers with D2 for the spec's hostname.
	h := domainHandlers(`[{"id":"D2","domain":"unrelated.example.com","verification_state":1,"is_holder":true,"serving_state":"serving"}]`)
	k8s, o2 := driftFixture(t, h, newDomain(o2operator.OpenObserveStatusPageDomainStatus{}), syncedPage())
	got, _, _, err := reconcileDomain(t, k8s)
	if err == nil || got.Status.DomainID != "" || o2.count("POST", "/api/default/status_pages/domains/D2/verify") != 0 {
		t.Fatalf("a claim ID the page already had is neither recorded nor verified: %v %+v", err, got.Status)
	}
	if err := k8s.Delete(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	_, _, _, _ = reconcileDomain(t, k8s)
	if o2.count("DELETE", "/api/default/status_pages/domains/D2") != 0 {
		t.Fatalf("the unrelated claim is never deleted: %+v", o2.calls)
	}
}

func TestStatusPageDomainOnAnotherServerKeepsItsClaim(t *testing.T) {
	// DP-20: the Config now points at another server; the recorded claim is neither abandoned nor made again there.
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default",
		Endpoint: "https://other.example.com"}
	k8s, o2 := driftFixture(t, domainHandlers(`[]`), newDomain(status), syncedPage())
	got, res, _, err := reconcileDomain(t, k8s)
	if err != nil || readyOf(got.Status.Conditions).Reason != "ServerChanged" || got.Status.DomainID != "D1" || res.RequeueAfter == 0 {
		t.Fatalf("a moved Config is reported and the claim kept: %v %+v", err, got.Status)
	}
	if o2.count("POST", "/api/default/status_pages/P1/domains") != 0 || o2.count("DELETE", "/api/default/status_pages/domains/D1") != 0 {
		t.Fatalf("nothing is claimed or released: %+v", o2.calls)
	}
	now := metav1.Now()
	got.DeletionTimestamp = &now
	if err := k8s.Delete(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	_, res, _, _ = reconcileDomain(t, k8s)
	if k8s.Get(context.Background(), domainKey, &o2operator.OpenObserveStatusPageDomain{}) != nil || res.RequeueAfter == 0 {
		t.Fatal("deleting while the Config points elsewhere keeps the finalizer, so the claim is not left behind")
	}
}

func TestStatusPageDomainDroppedClaimLeavesNoRecordOrVerification(t *testing.T) {
	oldRecord := &o2operator.StatusPageDNSRecord{Type: "TXT", Name: "_o2-verify.status.acme.com", Value: "o2v_old"}
	verifiedConds := func() []metav1.Condition {
		var c []metav1.Condition
		readyCondition(&c, 1, metav1.ConditionTrue, "Verified", "status.acme.com is verified")
		meta.SetStatusCondition(&c, metav1.Condition{Type: "Verified", Status: metav1.ConditionTrue, ObservedGeneration: 1, Reason: "Verified"})
		return c
	}
	pending := "[" + fmt.Sprintf(pendingClaim, "D1", 0, "null", "o2v_old", false, "pending") + "]"
	for _, tc := range []struct {
		name, list, endpoint, page string
		verifyGone                 bool
	}{
		{name: "claim gone", list: `[]`},
		{name: "page replaced", list: `[]`, page: "OLD"},
		{name: "released during verify", list: pending, verifyGone: true},
	} {
		h := domainHandlers(tc.list)
		if tc.verifyGone {
			h["GET /api/default/status_pages/P1/domains"] = listSeq(tc.list, `[]`)
		}
		// No new claim can be made, so only the reset shows in the status.
		h["POST /api/default/status_pages/P1/domains"] = func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"code":500,"message":"boom"}`, http.StatusInternalServerError)
		}
		h["POST /api/default/status_pages/domains/D1/verify"] = func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"code":400,"message":"validation: domain not found"}`, http.StatusBadRequest)
		}
		status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: orDefault(tc.page, "P1"), Organization: "default",
			Endpoint: tc.endpoint, DNSRecord: oldRecord, VerificationState: "verified", IsHolder: true, ServingState: "verified",
			LastVerifyTime: &metav1.Time{Time: time.Now().Add(-time.Hour)}, Conditions: verifiedConds()}
		if tc.verifyGone {
			status.VerificationState, status.IsHolder = "pending", false
		}
		k8s, _ := driftFixture(t, h, newDomain(status), syncedPage())
		got, _, _, _ := reconcileDomain(t, k8s)
		s := got.Status
		if s.DomainID != "" || s.DNSRecord != nil || s.LastVerifyTime != nil || s.VerificationState != "" || s.IsHolder {
			t.Fatalf("%s: the dropped claim's id, record and state are cleared: %+v", tc.name, s)
		}
		if v := meta.FindStatusCondition(s.Conditions, "Verified"); v == nil || v.Status != metav1.ConditionFalse {
			t.Fatalf("%s: Verified must not stay True for a claim that is gone: %+v", tc.name, v)
		}
		if r := readyOf(s.Conditions); r.Status == metav1.ConditionTrue {
			t.Fatalf("%s: Ready = %+v", tc.name, r)
		}
	}
}

func TestStatusPageDomainKeepsItsClaimUntilThePageIsUsable(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*o2operator.OpenObserveStatusPage)
	}{
		{"page on another server", func(p *o2operator.OpenObserveStatusPage) { p.Status.Endpoint = "https://other.example.com" }},
		{"page whose settings failed", func(p *o2operator.OpenObserveStatusPage) {
			readyCondition(&p.Status.Conditions, p.Generation, metav1.ConditionFalse, "SyncFailed", "boom")
		}},
		{"page re-created at the same generation", func(p *o2operator.OpenObserveStatusPage) {
			meta.SetStatusCondition(&p.Status.Conditions, metav1.Condition{Type: "Synced", Status: metav1.ConditionFalse,
				ObservedGeneration: p.Generation, Reason: "Creating"})
		}},
	} {
		page := syncedPage()
		tc.mutate(page)
		status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "OLD", Organization: "default"}
		k8s, o2 := driftFixture(t, domainHandlers(`[]`), newDomain(status), page)
		got, _, _, _ := reconcileDomain(t, k8s)
		if o2.count("DELETE", "/api/default/status_pages/domains/D1") != 0 || o2.count("POST", "/api/default/status_pages/P1/domains") != 0 {
			t.Fatalf("%s: the working claim is kept: %+v", tc.name, o2.calls)
		}
		if got.Status.DomainID != "D1" || readyOf(got.Status.Conditions).Status == metav1.ConditionTrue {
			t.Fatalf("%s: status = %+v", tc.name, got.Status)
		}
	}
}

func TestStatusPageDomainKeepsAClaimMissingFromAStaleList(t *testing.T) {
	h := domainHandlers(`[]`)
	h["POST /api/default/status_pages/domains/D1/check"] = answer(fmt.Sprintf(pendingClaim, "D1", 0, "null", "o2v_old", false, "pending"))
	h["POST /api/default/status_pages/P1/domains"] = func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":400,"message":"validation: domain is already claimed"}`, http.StatusBadRequest)
	}
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default",
		DNSRecord: &o2operator.StatusPageDNSRecord{Type: "TXT", Name: "_o2-verify.status.acme.com", Value: "o2v_old"}}
	k8s, o2 := driftFixture(t, h, newDomain(status), syncedPage())
	got, _, _, _ := reconcileDomain(t, k8s)
	if got.Status.DomainID != "D1" || readyOf(got.Status.Conditions).Reason == "DomainExists" || o2.count("POST", "/api/default/status_pages/P1/domains") != 0 {
		t.Fatalf("a claim the list missed once is still ours: %+v", got.Status)
	}
	h["GET /api/default/status_pages/P1/domains"] = answer("[" + fmt.Sprintf(pendingClaim, "D1", 0, "null", "o2v_old", false, "pending") + "]")
	if err := k8s.Delete(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	_, _, _, _ = reconcileDomain(t, k8s)
	if o2.count("DELETE", "/api/default/status_pages/domains/D1") != 1 {
		t.Fatal("deleting the resource releases the claim its page lists")
	}

	// A server before v1.3.0 has no check route, so the claim is read through verify.
	h = domainHandlers(`[]`)
	h["GET /config"] = answer(`{"build_type":"enterprise"}`)
	delete(h, "POST /api/default/status_pages/domains/D1/check")
	h["POST /api/default/status_pages/P1/domains"] = func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":400,"message":"validation: domain is already claimed"}`, http.StatusBadRequest)
	}
	k8s, o2 = driftFixture(t, h, newDomain(status), syncedPage())
	got, _, _, _ = reconcileDomain(t, k8s)
	if got.Status.DomainID != "D1" || o2.count("POST", "/api/default/status_pages/domains/D1/verify") == 0 {
		t.Fatalf("the claim is read through verify and kept: %+v %+v", got.Status, o2.calls)
	}
}

func TestStatusPageDomainNullListKeepsTheClaim(t *testing.T) {
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default"}
	k8s, o2 := driftFixture(t, domainHandlers(`null`), newDomain(status), syncedPage())
	got, _, _, err := reconcileDomain(t, k8s)
	if err == nil || got.Status.DomainID != "D1" || o2.count("POST", "/api/default/status_pages/P1/domains") != 0 {
		t.Fatalf("a null list is an error, not an empty one: %v %+v", err, got.Status)
	}
}

func TestStatusPageDomainAdoptionKeepsTheListedRecord(t *testing.T) {
	h := domainHandlers("[" + fmt.Sprintf(pendingClaim, "D1", 0, "null", "o2v_old", false, "pending") + "]")
	h["POST /api/default/status_pages/domains/D1/verify"] = answer(fmt.Sprintf(pendingClaim, "D1", 1, "null", "", true, "verified"))
	d := newDomain(o2operator.OpenObserveStatusPageDomainStatus{})
	d.Spec.Adopt = true
	k8s, _ := driftFixture(t, h, d, syncedPage())
	got, _, _, err := reconcileDomain(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status.DomainID != "D1" || got.Status.DNSRecord == nil || got.Status.DNSRecord.Value != "o2v_old" {
		t.Fatalf("the record the list showed is kept when the verify answer leaves it out: %+v", got.Status)
	}
}

func TestStatusPageDomainLostProofIsRecordedWhenVerifyFails(t *testing.T) {
	h := domainHandlers("[" + fmt.Sprintf(pendingClaim, "D1", 2, "4", "", false, "not_serving") + "]")
	h["POST /api/default/status_pages/domains/D1/verify"] = func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":503,"message":"unavailable"}`, http.StatusServiceUnavailable)
	}
	var conds []metav1.Condition
	readyCondition(&conds, 1, metav1.ConditionTrue, "Verified", "status.acme.com is verified")
	meta.SetStatusCondition(&conds, metav1.Condition{Type: "Verified", Status: metav1.ConditionTrue, ObservedGeneration: 1, Reason: "Verified"})
	old := &metav1.Time{Time: time.Now().Add(-2 * time.Hour)}
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default",
		VerificationState: "verified", IsHolder: true, ServingState: "verified", LastSyncTime: old, LastVerifyTime: old,
		ObservedGeneration: 1, Conditions: conds}
	k8s, _ := driftFixture(t, h, newDomain(status), syncedPage())
	got, _, _, err := reconcileDomain(t, k8s)
	if err == nil {
		t.Fatal("the failed verification is an error")
	}
	s := got.Status
	if v := meta.FindStatusCondition(s.Conditions, "Verified"); s.VerificationState != "failed" || s.IsHolder || s.FailureReason != "proof_lost" ||
		v == nil || v.Status != metav1.ConditionFalse {
		t.Fatalf("the list's lost proof is recorded although the verify failed: %+v", s)
	}
}

func TestStatusPageDomainSettingUpIsNotCalledServing(t *testing.T) {
	list := "[" + fmt.Sprintf(pendingClaim, "D1", 1, "null", "o2v_old", true, "setting_up") + "]"
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default"}
	k8s, _ := driftFixture(t, domainHandlers(list), newDomain(status), syncedPage())
	got, _, _, err := reconcileDomain(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := readyOf(got.Status.Conditions); strings.Contains(r.Message, "serves the status page") || !strings.Contains(r.Message, "setting_up") {
		t.Fatalf("a hostname still being set up is not said to serve the page: %+v", r)
	}
}

func TestStatusPageDomainReleaseOfAReplacedPageReportsAMissingFeature(t *testing.T) {
	h := domainHandlers(`[]`)
	h["GET /config"] = answer(`{"build_type":"enterprise"}`)
	h["GET /api/default/status_pages/OLD/domains"] = answer("[" + fmt.Sprintf(pendingClaim, "D1", 0, "null", "o2v_old", false, "pending") + "]")
	h["DELETE /api/default/status_pages/domains/D1"] = func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":400,"message":"validation: custom domains are not enabled on this installation"}`, http.StatusBadRequest)
	}
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "OLD", Organization: "default"}
	k8s, _ := driftFixture(t, h, newDomain(status), syncedPage())
	got, res, _, err := reconcileDomain(t, k8s)
	if r := readyOf(got.Status.Conditions); err != nil || r.Reason != "FeatureDisabled" || res.RequeueAfter != 5*time.Minute {
		t.Fatalf("a missing feature is reported and rechecked, not retried as a failure: %v %+v %v", err, r, res.RequeueAfter)
	}
}

func TestStatusPageDomainExistsSaysItMayBeTheResourcesOwn(t *testing.T) {
	list := "[" + fmt.Sprintf(pendingClaim, "D1", 0, "null", "o2v_old", false, "pending") + "]"
	k8s, _ := driftFixture(t, domainHandlers(list), newDomain(o2operator.OpenObserveStatusPageDomainStatus{}), syncedPage())
	got, _, _, _ := reconcileDomain(t, k8s)
	if r := readyOf(got.Status.Conditions); r.Reason != "DomainExists" || !strings.Contains(r.Message, "could not record") {
		t.Fatalf("the message says an unrecorded claim of this resource is taken back with spec.adopt: %+v", r)
	}
}

func TestStatusPageDomainMismatchedClaimIsNeverTakenOver(t *testing.T) {
	other := `{"id":"D1","domain":"other.acme.com","verification_state":1,"is_holder":true,"serving_state":"verified"}`
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D2", StatusPageID: "P1", Organization: "default"}
	// The list misses D2 once, and its check answers with another claim.
	h := domainHandlers(`[]`)
	h["POST /api/default/status_pages/domains/D2/check"] = answer(other)
	h["DELETE /api/default/status_pages/domains/D2"] = answer(`{"code":200,"message":"deleted"}`)
	k8s, o2 := driftFixture(t, h, newDomain(status), syncedPage())
	got, _, _, err := reconcileDomain(t, k8s)
	if err == nil || got.Status.DomainID != "D2" || readyOf(got.Status.Conditions).Status == metav1.ConditionTrue {
		t.Fatalf("a check of D2 that returns D1 is an error, and D2 stays recorded: %v %+v", err, got.Status)
	}
	if err := k8s.Delete(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	_, _, _, _ = reconcileDomain(t, k8s)
	if o2.count("DELETE", "/api/default/status_pages/domains/D1") != 0 {
		t.Fatalf("the claim another reply named is never released: %+v", o2.calls)
	}

	// The recorded claim listed under another hostname is not recorded or reported as this one.
	listed := strings.ReplaceAll(fmt.Sprintf(pendingClaim, "D2", 1, "null", "o2v", true, "verified"), "status.acme.com", "other.acme.com")
	k8s, _ = driftFixture(t, domainHandlers("["+listed+"]"), newDomain(status), syncedPage())
	got, _, _, err = reconcileDomain(t, k8s)
	if err == nil || readyOf(got.Status.Conditions).Status == metav1.ConditionTrue || got.Status.DNSRecord != nil {
		t.Fatalf("a claim for another hostname is an error and leaves nothing recorded: %v %+v", err, got.Status)
	}
}

func TestStatusPageDomainDeletionWaitsOutATimedOutCredentialsRead(t *testing.T) {
	d := newDomain(o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default"})
	now := metav1.Now()
	d.DeletionTimestamp = &now
	base, o2 := driftFixture(t, domainHandlers(`[]`), d)
	k8s := interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Secret); ok && key.Name == "creds" {
				return apierrors.NewTimeoutError("etcd is slow", 1)
			}
			return c.Get(ctx, key, obj, opts...)
		}})
	_, res, _, _ := reconcileDomain(t, k8s)
	if err := base.Get(context.Background(), domainKey, &o2operator.OpenObserveStatusPageDomain{}); err != nil || res.RequeueAfter == 0 {
		t.Fatalf("a timed-out read of the credentials keeps the finalizer: %v %v", err, res)
	}
	if len(o2.calls) != 0 {
		t.Fatalf("nothing is released yet: %+v", o2.calls)
	}
}

func TestStatusPageDomainWaitsForItsPageToSyncBeforeClaiming(t *testing.T) {
	page := syncedPage()
	readyCondition(&page.Status.Conditions, page.Generation, metav1.ConditionFalse, "Creating", "status page P1 was created")
	k8s, o2 := driftFixture(t, domainHandlers(`[]`), newDomain(o2operator.OpenObserveStatusPageDomainStatus{}), page)
	got, res, _, err := reconcileDomain(t, k8s)
	if err != nil || res.RequeueAfter == 0 || readyOf(got.Status.Conditions).Reason != "ChildNotReady" {
		t.Fatalf("a page that has not synced is waited for: %v %v %+v", err, res, readyOf(got.Status.Conditions))
	}
	if o2.count("POST", "/api/default/status_pages/P1/domains") != 0 || got.Status.DomainID != "" {
		t.Fatalf("no hostname is claimed for an unconfigured page: %+v", o2.calls)
	}
}

func TestStatusPageDomainReclaimIsNeverRecordedAsReady(t *testing.T) {
	released := `[{"id":"D1","domain":"status.acme.com","verification_state":1,"is_holder":false,"serving_state":"expired","released_at":1766300000000000}]`
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default",
		VerificationState: "verified", IsHolder: true, ServingState: "verified", ObservedGeneration: 1,
		LastSyncTime: &metav1.Time{Time: time.Now().Add(-2 * time.Hour)}}
	readyCondition(&status.Conditions, 1, metav1.ConditionTrue, "Verified", "status.acme.com is verified and serves the status page")
	base, _ := driftFixture(t, domainHandlers(released), newDomain(status), syncedPage())
	var written []o2operator.OpenObserveStatusPageDomainStatus
	k8s := interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if d, ok := obj.(*o2operator.OpenObserveStatusPageDomain); ok {
				written = append(written, *d.Status.DeepCopy())
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		}})
	if _, _, _, err := reconcileDomain(t, k8s); err != nil {
		t.Fatal(err)
	}
	for i, s := range written {
		if s.DomainID == "D2" && i < len(written)-1 && readyOf(s.Conditions).Status != metav1.ConditionFalse {
			t.Fatalf("the status written with the new claim before it is verified is not Ready: %+v", readyOf(s.Conditions))
		}
	}
	if len(written) < 2 || written[0].DomainID != "D2" {
		t.Fatalf("the new claim is recorded before it is verified: %+v", written)
	}
}

func TestStatusPageDomainLegacyReadVerifiesOnce(t *testing.T) {
	h := domainHandlers(`[]`)
	h["GET /config"] = answer(`{"build_type":"enterprise"}`)
	delete(h, "POST /api/default/status_pages/domains/D1/check")
	h["POST /api/default/status_pages/domains/D1/verify"] = answer(fmt.Sprintf(pendingClaim, "D1", 0, "null", "o2v_old", false, "pending"))
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default"}
	k8s, o2 := driftFixture(t, h, newDomain(status), syncedPage())
	got, _, _, err := reconcileDomain(t, k8s)
	if err != nil || got.Status.DomainID != "D1" || got.Status.LastVerifyTime == nil {
		t.Fatalf("the claim read through verify is kept, and that verification counts: %v %+v", err, got.Status)
	}
	if n := o2.count("POST", "/api/default/status_pages/domains/D1/verify"); n != 1 {
		t.Fatalf("one reconcile verifies a pending claim once, got %d", n)
	}
}

func TestStatusPageDomainNullVerificationIsNoVerification(t *testing.T) {
	list := "[" + fmt.Sprintf(pendingClaim, "D1", 0, "null", "o2v_old", false, "pending") + "]"
	h := domainHandlers(list)
	h["POST /api/default/status_pages/domains/D1/verify"] = answer(`null`)
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default"}
	k8s, _ := driftFixture(t, h, newDomain(status), syncedPage())
	got, _, _, err := reconcileDomain(t, k8s)
	if err == nil || got.Status.LastVerifyTime != nil || syncedAt(got.Status.Conditions, got.Generation) {
		t.Fatalf("a null verification is an error that leaves the next one due: %v %+v", err, got.Status)
	}
}
