package controller

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func TestStatusPageCheckOnAServerWithoutSynthetics(t *testing.T) {
	// #38: a bare 404 from the synthetics route is the feature switched off, not a wrong reference.
	h, _ := pageHandlers(nil)
	h["GET /api/default/synthetics/K1"] = func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }
	k8s, o2 := driftFixture(t, h, newStatusPage(nil), syncedSynthetic("api-check", "K1"))
	got, res, err := reconcileStatusPage(t, k8s)
	if c := readyOf(got.Status.Conditions); err != nil || c.Reason != "SyntheticsDisabled" || res.RequeueAfter != 5*time.Minute {
		t.Fatalf("SyntheticsDisabled is rechecked every 5 minutes, not InvalidReference: %v %+v %+v", err, c, res)
	}
	if writes(o2) != 0 {
		t.Fatalf("nothing is written: %+v", o2.calls)
	}
}

func TestStatusPageCheckOfAnotherIDIsRefused(t *testing.T) {
	// #38: a reply for check K9 to a read of K1 never satisfies the reference.
	h, _ := pageHandlers(nil)
	h["GET /api/default/synthetics/K1"] = answer(`{"id":"K9","name":"homepage"}`)
	k8s, o2 := driftFixture(t, h, newStatusPage(nil), syncedSynthetic("api-check", "K1"))
	got, _, _ := reconcileStatusPage(t, k8s)
	if c := readyOf(got.Status.Conditions); c.Status != metav1.ConditionFalse || c.Reason == "SyntheticsDisabled" || writes(o2) != 0 {
		t.Fatalf("another check's reply is refused and nothing is written: %+v %+v", c, o2.calls)
	}
}

func TestStatusPageFailedDraftWriteIsRetriedSoon(t *testing.T) {
	// #39: the page may still be visible to the audience the spec takes away, so the draft write is not left for 5 minutes.
	page := publicPage("public", []o2operator.StatusPageComponent{{Name: "API", SyntheticRefs: []string{"api-check"}}})
	syn := syncedSynthetic("api-check", "")
	syn.Status.Conditions = nil
	readyCondition(&syn.Status.Conditions, 1, metav1.ConditionFalse, "SyntheticsDisabled", "synthetics are off")
	server := existingPage(page.Spec, 1, false, `[]`)
	server.refuse = func(kind string) int {
		if kind == "visibility 0" {
			return http.StatusServiceUnavailable
		}
		return 0
	}
	k8s, _ := driftFixture(t, server.handlers(), page, syn)
	got, res, err := reconcileStatusPage(t, k8s)
	c := readyOf(got.Status.Conditions)
	if err != nil || res.RequeueAfter != statusPageDraftRetry || !strings.HasPrefix(c.Message, draftFailedPrefix) || c.Reason != "SyntheticsDisabled" {
		t.Fatalf("a failed draft write is retried after %v: %v %+v %+v", statusPageDraftRetry, err, res, c)
	}
}

func TestStatusPageQuietRetriesAreBoundedByTime(t *testing.T) {
	// #39: a burst of reconciles within the window stays quiet however many there are; the first after it reports.
	base, k8s, _, _ := transientFixture(t, time.Now(), secretRead)
	now := time.Now()
	r := &StatusPageReconciler{Client: k8s, Scheme: k8s.Scheme(), now: func() time.Time { return now }}
	got := &o2operator.OpenObserveStatusPage{}
	for i := 0; i < 10; i++ {
		_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
	}
	_ = base.Get(context.Background(), statusPageKey, got)
	if readyOf(got.Status.Conditions).Status != metav1.ConditionTrue {
		t.Fatalf("ten reconciles within a second stay quiet: %+v", readyOf(got.Status.Conditions))
	}
	now = now.Add(statusPageQuietWindow)
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
	_ = base.Get(context.Background(), statusPageKey, got)
	if readyOf(got.Status.Conditions).Status != metav1.ConditionFalse {
		t.Fatalf("a failure that lasts the window is reported: %+v", readyOf(got.Status.Conditions))
	}
}

func TestStatusPageQuietRetryCountsOnlyTypedTransientErrors(t *testing.T) {
	page := settledPasswordPage("", time.Now())
	r := &StatusPageReconciler{}
	if r.quietRetry(context.Background(), page, fmt.Errorf("the server said: API error (status 503): copied text")) {
		t.Fatal("text that mentions a 5xx is not a transient error")
	}
	if !r.quietRetry(context.Background(), page, apierrors.NewServiceUnavailable("busy")) {
		t.Fatal("a 503 from the API server is retried quietly")
	}
}

func TestStatusPageDomainReplacedByAnUnsyncedPageIsNotShownVerified(t *testing.T) {
	// #37: replacing or deleting the old page can release the claim, so its verified and serving state is not kept.
	page := syncedPage()
	readyCondition(&page.Status.Conditions, page.Generation, metav1.ConditionFalse, "SyncFailed", "boom")
	now := metav1.Now()
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "OLD", Organization: "default",
		VerificationState: "verified", ServingState: "serving", IsHolder: true, FailureReason: "none", LastCheckedAt: &now,
		VerifiedAt: &now, ExpiresAt: &now, LastVerifyTime: &now, DNSRecord: &o2operator.StatusPageDNSRecord{Value: "o2v_old"}}
	k8s, o2 := driftFixture(t, domainHandlers(`[]`), newDomain(status), page)
	got, _, _, _ := reconcileDomain(t, k8s)
	s := got.Status
	v := meta.FindStatusCondition(s.Conditions, "Verified")
	if v == nil || v.Status != metav1.ConditionUnknown || readyOf(s.Conditions).Reason != "ChildNotReady" {
		t.Fatalf("Verified is Unknown while the replacement page has not synced: %+v %+v", v, readyOf(s.Conditions))
	}
	if s.VerificationState != "" || s.ServingState != "" || s.IsHolder || s.FailureReason != "" || s.LastCheckedAt != nil ||
		s.VerifiedAt != nil || s.ExpiresAt != nil || s.LastVerifyTime != nil {
		t.Fatalf("every observed field is cleared: %+v", s)
	}
	if s.DomainID != "D1" || s.DNSRecord == nil || s.DNSRecord.Value != "o2v_old" || o2.count("DELETE", "/api/default/status_pages/domains/D1") != 0 {
		t.Fatalf("the claim and its DNS record are kept for recovery: %+v", s)
	}
}

func TestStatusPageDomainLegacyVerifyOfAnotherHostnameRecordsNoVerification(t *testing.T) {
	// #37: an older server's verify fallback answers with a claim for another hostname, which must not count as verified.
	h := domainHandlers(`[]`)
	h["GET /config"] = answer(`{"build_type":"enterprise"}`)
	delete(h, "POST /api/default/status_pages/domains/D1/check")
	other := strings.Replace(fmt.Sprintf(pendingClaim, "D1", 0, "null", "o2v_old", false, "pending"), "status.acme.com", "other.acme.com", 2)
	h["POST /api/default/status_pages/domains/D1/verify"] = answer(other)
	status := o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default"}
	k8s, _ := driftFixture(t, h, newDomain(status), syncedPage())
	got, _, _, err := reconcileDomain(t, k8s)
	if err == nil || got.Status.LastVerifyTime != nil {
		t.Fatalf("a claim for another hostname is refused and leaves the verification due: %v %+v", err, got.Status)
	}
}

func TestStatusPageDraftWriteBeforeAnEditIsRetriedSoon(t *testing.T) {
	// R10: the draft write that comes before an edit is the same draft write, so its failure gets the same short retry.
	page := publicPage("draft", nil)
	server := existingPage(page.Spec, 1, false, `[]`)
	server.refuse = func(kind string) int {
		if kind == "visibility 0" {
			return http.StatusServiceUnavailable
		}
		return 0
	}
	k8s, _ := driftFixture(t, server.handlers(), page)
	got, res, err := reconcileStatusPage(t, k8s)
	c := readyOf(got.Status.Conditions)
	if err != nil || res.RequeueAfter != statusPageDraftRetry || !strings.HasPrefix(c.Message, draftFailedPrefix) || server.visibility() != 1 {
		t.Fatalf("a failed draft write before an edit is retried after %v: %v %+v %+v", statusPageDraftRetry, err, res, c)
	}
}
