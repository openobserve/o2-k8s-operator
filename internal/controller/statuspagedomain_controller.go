package controller

import (
	"context"
	stderrors "errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const statusPageDomainFinalizer = "openobserve.ai/statuspagedomain-finalizer"

// reclaimHint ends every DomainReclaimed event: the claim that follows, new or adopted, may ask for another record.
const reclaimHint = "the hostname is claimed again, and a new claim has a new DNS record: publish the record in status.dnsRecord"

// domainVerifyInterval is how often a pending or failed claim is verified, which also keeps it from expiring.
const domainVerifyInterval = 15 * time.Minute

// StatusPageDomainReconciler reconciles an OpenObserveStatusPageDomain object
type StatusPageDomainReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	Recorder       record.EventRecorder
	Concurrency    int
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=statuspagedomains,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=statuspagedomains/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=statuspagedomains/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=statuspages,verbs=get;list;watch
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// Reconcile claims, verifies and releases the custom domain a StatusPageDomain resource declares.
func (r *StatusPageDomainReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	d := &o2operator.OpenObserveStatusPageDomain{}
	if err := r.Get(ctx, req.NamespacedName, d); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, d, statusPageDomainFinalizer, r.dryRunKind(d)); handled {
		return result, err
	}
	if !d.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, d)
	}
	if !controllerutil.ContainsFinalizer(d, statusPageDomainFinalizer) {
		controllerutil.AddFinalizer(d, statusPageDomainFinalizer)
		if err := r.Update(ctx, d); err != nil {
			return ctrl.Result{}, err
		}
	}

	o2, org, reason, err := connectOrg(ctx, r.Client, d.Spec.ConfigRef, d.Namespace, d.Spec.Org)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, d, reason, err)
	}
	server := openobserve.CanonicalEndpoint(o2.BaseURL)
	if s := d.Status; s.DomainID != "" && (!sameServer(s.Endpoint, server) || s.Organization != org) {
		// Claiming the hostname here would abandon the recorded claim, which then could never be released.
		return r.block(ctx, d, &blocked{o2operator.ReasonServerChanged, fmt.Sprintf("claim %s is recorded on %s in organization %s, but the Config now points "+
			"at %s in organization %s; point the Config back, or delete this resource while it points there, so the claim is not left behind",
			s.DomainID, openobserve.CanonicalEndpoint(s.Endpoint), s.Organization, server, org)})
	}
	pageID, pageSynced, err := r.pageID(ctx, d, org, server)
	if b, ok := err.(*blocked); ok {
		unverified(d, b.reason, b)
		return r.block(ctx, d, b)
	}
	if isRefNotReady(err) {
		unverified(d, o2operator.ReasonChildNotReady, err)
		return ctrl.Result{RequeueAfter: enterpriseRetry}, r.fail(ctx, d, o2operator.ReasonChildNotReady, err)
	}
	if err != nil {
		unverified(d, o2operator.ReasonInvalidReference, err)
		return ctrl.Result{}, r.fail(ctx, d, o2operator.ReasonInvalidReference, err)
	}
	if d.Status.DomainID != "" && d.Status.StatusPageID != "" && d.Status.StatusPageID != pageID {
		if !pageSynced {
			err := &refNotReady{fmt.Sprintf("StatusPage %s now records page %s, but its last sync failed; claim %s on page %s is kept until it syncs",
				d.Spec.StatusPageRef, pageID, d.Status.DomainID, d.Status.StatusPageID)}
			// Replacing or deleting the old page can release the claim, so what was verified is no longer known.
			unverified(d, o2operator.ReasonChildNotReady, err)
			return ctrl.Result{RequeueAfter: enterpriseRetry}, r.fail(ctx, d, o2operator.ReasonChildNotReady, err)
		}
		// The referenced page was replaced; a claim cannot move, so the old one is released and the new page claims the hostname.
		if err := releaseOwnClaim(ctx, o2, d); err != nil {
			if b, ok := enterpriseBlocked(err).(*blocked); ok {
				return r.block(ctx, d, b)
			}
			return ctrl.Result{}, r.fail(ctx, d, o2operator.ReasonSyncFailed, err)
		}
		r.reclaimed(ctx, d, fmt.Sprintf("the page of claim %s on %s was replaced by page %s, so the claim was released; %s",
			d.Status.DomainID, d.Spec.Domain, pageID, reclaimHint))
	}
	if r.inSync(d) {
		return r.next(d), nil
	}

	claim, action, err := r.sync(ctx, d, o2, org, server, pageID, pageSynced)
	if b, ok := enterpriseBlocked(err).(*blocked); ok {
		return r.block(ctx, d, b)
	}
	if isRefNotReady(err) {
		return ctrl.Result{RequeueAfter: enterpriseRetry}, r.fail(ctx, d, o2operator.ReasonChildNotReady, err)
	}
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, d, o2operator.ReasonSyncFailed, err)
	}
	r.record(d, claim, action)
	if err := writeStatusRetrying(ctx, r.Client, d, func(fresh client.Object) {
		fresh.(*o2operator.OpenObserveStatusPageDomain).Status = d.Status
	}); err != nil {
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Status page domain synced", "domain", d.Spec.Domain, "domainID", claim.ID, "verification", claim.VerificationState)
	return r.next(d), nil
}

// inSync reports whether the last sync of this generation succeeded and no verification, read or drift check is due.
func (r *StatusPageDomainReconciler) inSync(d *o2operator.OpenObserveStatusPageDomain) bool {
	s := d.Status
	if s.DomainID == "" || s.ObservedGeneration != d.Generation || !syncedAt(s.Conditions, d.Generation) ||
		resyncDue(s.LastSyncTime, r.ResyncInterval) {
		return false
	}
	return domainSettled(s) || !domainCheckDue(s)
}

// next requeues a waiting claim for its next verification or read, and a settled one for the next drift check.
func (r *StatusPageDomainReconciler) next(d *o2operator.OpenObserveStatusPageDomain) ctrl.Result {
	if domainSettled(d.Status) {
		return resyncResult(r.ResyncInterval)
	}
	wait := domainVerifyInterval
	if t := domainCheckedAt(d.Status); t != nil {
		wait = max(domainVerifyInterval-time.Since(t.Time), time.Second)
	}
	if res := resyncResult(r.ResyncInterval); res.RequeueAfter > 0 && res.RequeueAfter < wait {
		return res
	}
	return ctrl.Result{RequeueAfter: wait}
}

// sync finds the recorded claim, adopts or makes one once the page has synced, and verifies a waiting claim when it is due.
func (r *StatusPageDomainReconciler) sync(ctx context.Context, d *o2operator.OpenObserveStatusPageDomain, o2 *openobserve.Client, org, server, pageID string,
	pageSynced bool) (*openobserve.StatusPageDomain, string, error) {
	claims, err := o2.ListStatusPageDomains(ctx, org, pageID)
	if err != nil {
		return nil, "", err
	}
	claim, action, err := r.find(ctx, d, o2, org, pageID, claims)
	if err != nil {
		return nil, "", err
	}
	if claim == nil && !pageSynced {
		// A page that is created but not configured yet must not get a hostname pointed at it.
		return nil, "", &refNotReady{fmt.Sprintf("StatusPage %s records page %s, but it has not synced yet; %s is claimed once it has",
			d.Spec.StatusPageRef, pageID, d.Spec.Domain)}
	}
	if claim == nil {
		for i := range claims {
			if c := claims[i]; c.Live() && strings.EqualFold(c.Domain, d.Spec.Domain) {
				if !d.Spec.Adopt {
					return nil, "", &blocked{o2operator.ReasonDomainExists, fmt.Sprintf("status page %s already claims %s (it may be a claim this resource made but "+
						"could not record); set spec.adopt: true to manage that claim", pageID, d.Spec.Domain)}
				}
				claim, action = &c, o2operator.ReasonAdopted
				break
			}
		}
	}
	if claim == nil {
		created, err := o2.CreateStatusPageDomain(ctx, org, pageID, d.Spec.Domain)
		if openobserve.IsStatusPageDomainTaken(err) {
			return nil, "", &blocked{o2operator.ReasonDomainExists, fmt.Sprintf("another status page of this organization claims %s", d.Spec.Domain)}
		}
		if err != nil {
			return nil, "", err
		}
		// A claim ID the page already listed is another claim, so it is neither recorded nor verified.
		if slices.ContainsFunc(claims, func(c openobserve.StatusPageDomain) bool { return c.ID == created.ID }) {
			return nil, "", fmt.Errorf("OpenObserve answered the claim of %s with the ID of a claim the page already had; nothing is recorded", d.Spec.Domain)
		}
		claim, action = created, orDefault(action, o2operator.ReasonClaimed)
		// The claim exists from this moment, so it is recorded before anything else can fail and claim the hostname twice.
		d.Status.DomainID, d.Status.StatusPageID, d.Status.Organization, d.Status.Endpoint = claim.ID, pageID, org, server
		d.Status.DNSRecord, d.Status.LastVerifyTime = dnsRecord(*claim), nil
		msg := fmt.Sprintf("%s is claimed as %s and is being verified; publish %s", d.Spec.Domain, claim.ID, recordText(d.Status.DNSRecord))
		readyCondition(&d.Status.Conditions, d.Generation, metav1.ConditionFalse, o2operator.ReasonClaimed, msg)
		setDomainCondition(d, "Verified", metav1.ConditionFalse, o2operator.ReasonAwaitingDNS, msg)
		if err := writeStatusRetrying(ctx, r.Client, d, func(fresh client.Object) {
			fresh.(*o2operator.OpenObserveStatusPageDomain).Status = d.Status
		}); err != nil {
			return nil, "", fmt.Errorf("claimed %s as %s but could not record it: %w", d.Spec.Domain, claim.ID, err)
		}
	}
	d.Status.DomainID, d.Status.StatusPageID, d.Status.Organization, d.Status.Endpoint = claim.ID, pageID, org, server
	// What the list shows is kept even when the verify below fails or leaves the token out.
	r.observe(d, claim)
	if claim.VerificationState != "verified" && verifyDue(d.Status.LastVerifyTime) {
		verified, err := o2.VerifyStatusPageDomain(ctx, org, claim.ID)
		if err == nil {
			err = sameHostname(d, verified)
		}
		if err == nil && !verified.Live() {
			err = &openobserve.StatusPageAPIError{Code: http.StatusNotFound, Missing: true}
		}
		if err != nil && claimGone(ctx, o2, org, pageID, claim.ID, err) {
			// Released between the list and the verify; a later reconcile, not this one, claims the hostname again.
			r.reclaimed(ctx, d, fmt.Sprintf("the claim %s on %s was released while it was verified; %s", claim.ID, d.Spec.Domain, reclaimHint))
			return nil, "", &refNotReady{fmt.Sprintf("the claim on %s was released while it was verified", d.Spec.Domain)}
		}
		if err != nil {
			return nil, "", err
		}
		verified.StatusPageID = pageID
		claim = verified
		d.Status.LastVerifyTime = &metav1.Time{Time: time.Now()}
	}
	return claim, action, nil
}

// find returns the recorded claim, or nil after reporting that it is gone; a claim the list leaves out is read by its ID first.
func (r *StatusPageDomainReconciler) find(ctx context.Context, d *o2operator.OpenObserveStatusPageDomain, o2 *openobserve.Client, org, pageID string,
	claims []openobserve.StatusPageDomain) (*openobserve.StatusPageDomain, string, error) {
	id := d.Status.DomainID
	if id == "" {
		return nil, "", nil
	}
	var claim *openobserve.StatusPageDomain
	for i := range claims {
		if claims[i].ID == id {
			claim = &claims[i]
		}
	}
	verified := false
	if claim == nil {
		c, err := o2.CheckStatusPageDomain(ctx, org, id)
		if openobserve.IsFeatureDisabled(err) || openobserve.IsEnterpriseRequired(err) {
			// Servers before v1.3.0 have no check route; verify reads the claim by its ID there.
			c, err = o2.VerifyStatusPageDomain(ctx, org, id)
			verified = err == nil
		}
		switch {
		case refusedClaimID(err):
			// The complete list just left the claim out, and OpenObserve refuses its ID: two answers that it is gone.
		case err != nil:
			return nil, "", fmt.Errorf("claim %s is missing from the claims of page %s and could not be read: %w", id, pageID, err)
		default:
			c.StatusPageID, claim = pageID, c
		}
	}
	// The claim's ID was recorded from this resource's own claim, so it is this page's; its hostname must be the spec's too.
	if claim != nil {
		if err := sameHostname(d, claim); err != nil {
			return nil, "", err
		}
	}
	if claim != nil && claim.Live() {
		if verified {
			// That read was a verification of this live claim, so sync does not verify it a second time.
			d.Status.LastVerifyTime = &metav1.Time{Time: time.Now()}
		}
		return claim, o2operator.ReasonUpdated, nil
	}
	r.reclaimed(ctx, d, fmt.Sprintf("the claim %s on %s is gone (expired, released, or its page was deleted); %s", id, d.Spec.Domain, reclaimHint))
	return nil, o2operator.ReasonReclaimed, nil
}

// reclaimed announces that the hostname is claimed again and forgets the recorded claim, its record and its verification.
func (r *StatusPageDomainReconciler) reclaimed(ctx context.Context, d *o2operator.OpenObserveStatusPageDomain, msg string) {
	log.FromContext(ctx).Info(msg)
	if r.Recorder != nil {
		r.Recorder.Event(d, "Warning", o2operator.ReasonDomainReclaimed, msg)
	}
	d.Status = o2operator.OpenObserveStatusPageDomainStatus{Conditions: d.Status.Conditions}
	// Ready and Synced described the claim that is gone, so a status written before the next claim is recorded says so.
	readyCondition(&d.Status.Conditions, d.Generation, metav1.ConditionFalse, o2operator.ReasonClaimReleased, msg)
	meta.SetStatusCondition(&d.Status.Conditions, metav1.Condition{Type: "Verified", Status: metav1.ConditionFalse,
		ObservedGeneration: d.Generation, LastTransitionTime: metav1.Now(), Reason: o2operator.ReasonClaimReleased, Message: msg})
}

// record copies the claim into the status and sets Synced, Verified and Ready.
func (r *StatusPageDomainReconciler) record(d *o2operator.OpenObserveStatusPageDomain, c *openobserve.StatusPageDomain, action string) {
	s := &d.Status
	verified, msg := r.observe(d, c)
	s.ObservedGeneration = d.Generation
	s.LastSyncTime = &metav1.Time{Time: time.Now()}
	setDomainCondition(d, "Synced", metav1.ConditionTrue, action, fmt.Sprintf("%s is claimed as %s", d.Spec.Domain, c.ID))
	if verified {
		setDomainCondition(d, "Ready", metav1.ConditionTrue, o2operator.ReasonVerified, msg)
		return
	}
	setDomainCondition(d, "Ready", metav1.ConditionFalse, o2operator.ReasonAwaitingDNS, msg)
}

// observe copies what OpenObserve reports about the claim into the status and sets Verified, returning it and its message.
func (r *StatusPageDomainReconciler) observe(d *o2operator.OpenObserveStatusPageDomain, c *openobserve.StatusPageDomain) (bool, string) {
	s := &d.Status
	// The token is not returned in every state, so a read without a value never clears the record.
	if rec := dnsRecord(*c); rec != nil && rec.Value != "" {
		s.DNSRecord = rec
	}
	s.VerificationState, s.FailureReason, s.ServingState, s.IsHolder = c.VerificationState, c.FailureReason, c.ServingState, c.IsHolder
	s.LastCheckedAt, s.VerifiedAt, s.ExpiresAt = metaTime(c.LastCheckedAt), metaTime(c.VerifiedAt), metaTime(c.ExpiresAt)
	if c.VerificationState == "verified" && c.IsHolder {
		msg := fmt.Sprintf("%s is verified and this organization holds it; serving is %s", d.Spec.Domain, c.ServingState)
		if domainSettled(*s) {
			msg = fmt.Sprintf("%s is verified and serves the status page (serving state %s)", d.Spec.Domain, c.ServingState)
		}
		setDomainCondition(d, "Verified", metav1.ConditionTrue, o2operator.ReasonVerified, msg)
		return true, msg
	}
	msg := fmt.Sprintf("waiting for DNS: publish %s; verification is %s", recordText(s.DNSRecord), c.VerificationState)
	if c.FailureReason != "" {
		msg += " (" + c.FailureReason + ")"
	}
	if c.VerificationState == "verified" {
		msg = fmt.Sprintf("%s is verified, but another organization holds the hostname", d.Spec.Domain)
	}
	setDomainCondition(d, "Verified", metav1.ConditionFalse, o2operator.ReasonAwaitingDNS, msg)
	return false, msg
}

// pageID resolves the page the claim is for, a StatusPage resource's ID or the ID the spec names, and whether that page last synced.
func (r *StatusPageDomainReconciler) pageID(ctx context.Context, d *o2operator.OpenObserveStatusPageDomain, org, server string) (string, bool, error) {
	if d.Spec.StatusPageRef != "" {
		return statusPageRefID(ctx, r.Client, d.Namespace, d.Spec.StatusPageRef, org, server)
	}
	if d.Spec.StatusPageID == "" {
		return "", false, fmt.Errorf("spec: set statusPageRef or statusPageId")
	}
	return d.Spec.StatusPageID, true, nil
}

// block records a state the claim reports and rechecks every five minutes.
func (r *StatusPageDomainReconciler) block(ctx context.Context, d *o2operator.OpenObserveStatusPageDomain, b *blocked) (ctrl.Result, error) {
	readyCondition(&d.Status.Conditions, d.Generation, metav1.ConditionFalse, b.reason, withoutReply(b).Error())
	if err := r.Status().Update(ctx, d); err != nil && !errors.IsConflict(err) {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: 5 * time.Minute}, nil
}

// finalize releases the claim before the resource goes; a claim the server already released counts as released.
func (r *StatusPageDomainReconciler) finalize(ctx context.Context, d *o2operator.OpenObserveStatusPageDomain) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(d, statusPageDomainFinalizer) {
		return ctrl.Result{}, nil
	}
	if id := d.Status.DomainID; id != "" {
		reason, err := statusPageCleanup(ctx, r.Client, d.Spec.ConfigRef, d, d.Spec.Org, "custom domain", func(o2 *openobserve.Client) error {
			if server := openobserve.CanonicalEndpoint(o2.BaseURL); !sameServer(d.Status.Endpoint, server) {
				return fmt.Errorf("claim %s is on %s, but the Config now points at %s; point the Config back so the claim is released, "+
					"or remove the finalizer to leave it there", id, openobserve.CanonicalEndpoint(d.Status.Endpoint), server)
			}
			return releaseOwnClaim(ctx, o2, d)
		})
		if err != nil {
			return keptResult(reason, err, enterpriseRetry), r.fail(ctx, d, reason, err)
		}
	}
	controllerutil.RemoveFinalizer(d, statusPageDomainFinalizer)
	return ctrl.Result{}, r.Update(ctx, d)
}

// fail records Ready=False and returns err for a retry, or nil when the reconcile retries on its own schedule.
func (r *StatusPageDomainReconciler) fail(ctx context.Context, d *o2operator.OpenObserveStatusPageDomain, reason string, err error) error {
	err = withoutReply(err)
	// A deleting object's same failure is not written again, so a kept finalizer does not rewrite it on each retry.
	if readyCondition(&d.Status.Conditions, d.Generation, metav1.ConditionFalse, reason, err.Error()) || d.DeletionTimestamp.IsZero() {
		if updateErr := r.Status().Update(ctx, d); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	if deleteKept(reason) || reason == o2operator.ReasonChildNotReady {
		return nil
	}
	return err
}

// domainsReferencing maps a StatusPage to the StatusPageDomains in its namespace that name it.
func (r *StatusPageDomainReconciler) domainsReferencing(ctx context.Context, obj client.Object) []reconcile.Request {
	list := &o2operator.OpenObserveStatusPageDomainList{}
	err := r.List(ctx, list, client.InNamespace(obj.GetNamespace()))
	var names []types.NamespacedName
	for _, d := range list.Items {
		if d.Spec.StatusPageRef == obj.GetName() {
			names = append(names, types.NamespacedName{Namespace: d.Namespace, Name: d.Name})
		}
	}
	return requestsFor(ctx, err, names)
}

// SetupWithManager sets up the controller with the Manager
func (r *StatusPageDomainReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	return ctrl.NewControllerManagedBy(mgr).
		// Its own status writes must not wake it, or a claim that keeps vanishing is claimed again at once in a loop.
		For(&o2operator.OpenObserveStatusPageDomain{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&o2operator.OpenObserveStatusPage{}, handler.EnqueueRequestsFromMapFunc(r.domainsReferencing)).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency}).
		Complete(r)
}

// sameHostname refuses a claim OpenObserve returned for another hostname than the spec's, before anything is recorded or written.
func sameHostname(d *o2operator.OpenObserveStatusPageDomain, c *openobserve.StatusPageDomain) error {
	if strings.EqualFold(c.Domain, d.Spec.Domain) {
		return nil
	}
	return fmt.Errorf("OpenObserve returned claim %s for another hostname than %s; nothing is recorded, and the claim is read again", c.ID, d.Spec.Domain)
}

// releaseOwnClaim deletes the recorded claim only after its page's list shows it under that ID for the spec's hostname; a
// claim or page the list confirms gone is already released, and a claim listed for another hostname is never deleted.
func releaseOwnClaim(ctx context.Context, o2 *openobserve.Client, d *o2operator.OpenObserveStatusPageDomain) error {
	s := d.Status
	claims, err := o2.ListStatusPageDomains(ctx, s.Organization, s.StatusPageID)
	if openobserve.IsNotFoundError(err) {
		return nil
	}
	if err != nil {
		return err
	}
	i := slices.IndexFunc(claims, func(c openobserve.StatusPageDomain) bool { return c.ID == s.DomainID })
	switch {
	case i < 0 || !claims[i].Live():
		return nil
	case !strings.EqualFold(claims[i].Domain, d.Spec.Domain):
		return fmt.Errorf("claim %s is listed for another hostname than %s, so it is not deleted; release it in OpenObserve, or remove the "+
			"finalizer to leave it", s.DomainID, d.Spec.Domain)
	}
	return o2.DeleteStatusPageDomainOfPage(ctx, s.Organization, s.StatusPageID, s.DomainID)
}

// claimGone confirms that claim id of page pageID is gone after err: a refusal of its ID, then a complete list of the page
// that leaves it out or shows it released.
func claimGone(ctx context.Context, o2 *openobserve.Client, org, pageID, id string, err error) bool {
	if !refusedClaimID(err) {
		return false
	}
	claims, listErr := o2.ListStatusPageDomains(ctx, org, pageID)
	if openobserve.IsNotFoundError(listErr) {
		return true
	}
	if listErr != nil {
		return false
	}
	i := slices.IndexFunc(claims, func(c openobserve.StatusPageDomain) bool { return c.ID == id })
	return i < 0 || !claims[i].Live()
}

// refusedClaimID reports OpenObserve refusing a claim ID as invalid or not found, as it does for a claim it no longer has.
func refusedClaimID(err error) bool {
	var apiErr *openobserve.StatusPageAPIError
	return stderrors.As(err, &apiErr) && (apiErr.Code == http.StatusBadRequest || apiErr.Code == http.StatusNotFound)
}

// unverified forgets everything a verification or read reported about the claim while its page does not resolve, since
// deleting a page releases its claims; the claim ID and DNS record stay for recovery, and the next read records the rest.
func unverified(d *o2operator.OpenObserveStatusPageDomain, reason string, err error) {
	setDomainCondition(d, "Verified", metav1.ConditionUnknown, reason, withoutReply(err).Error())
	s := &d.Status
	s.VerificationState, s.FailureReason, s.ServingState, s.IsHolder = "", "", "", false
	s.LastCheckedAt, s.VerifiedAt, s.ExpiresAt, s.LastVerifyTime = nil, nil, nil, nil
}

// setDomainCondition sets one condition of the claim at its generation.
func setDomainCondition(d *o2operator.OpenObserveStatusPageDomain, t string, status metav1.ConditionStatus, reason, msg string) {
	meta.SetStatusCondition(&d.Status.Conditions, metav1.Condition{Type: t, Status: status, ObservedGeneration: d.Generation,
		LastTransitionTime: metav1.Now(), Reason: reason, Message: msg})
}

// domainSettled reports a claim that holds its hostname and serves the page; proxy TLS mode stops at verified.
func domainSettled(s o2operator.OpenObserveStatusPageDomainStatus) bool {
	return s.VerificationState == "verified" && s.IsHolder && (s.ServingState == "serving" || s.ServingState == "verified")
}

// domainCheckedAt is when a claim that is not settled was last looked at: verified, or for a verified claim only read.
func domainCheckedAt(s o2operator.OpenObserveStatusPageDomainStatus) *metav1.Time {
	if s.VerificationState == "verified" {
		return s.LastSyncTime
	}
	return s.LastVerifyTime
}

// domainCheckDue reports whether a claim that is not settled is due its next verification or read.
func domainCheckDue(s o2operator.OpenObserveStatusPageDomainStatus) bool {
	return verifyDue(domainCheckedAt(s))
}

// verifyDue reports whether a waiting claim is due its next verification.
func verifyDue(last *metav1.Time) bool {
	return last == nil || time.Since(last.Time) >= domainVerifyInterval
}

// dnsRecord is the record a claim asks for, or nil when the read carries none.
func dnsRecord(c openobserve.StatusPageDomain) *o2operator.StatusPageDNSRecord {
	t, name, value := c.DNSRecord()
	if t == "" {
		return nil
	}
	return &o2operator.StatusPageDNSRecord{Type: t, Name: name, Value: value}
}

// recordText points at the record to publish; its value, a verification token, stays in status.dnsRecord only.
func recordText(rec *o2operator.StatusPageDNSRecord) string {
	if rec == nil {
		return "the record OpenObserve shows for the domain"
	}
	return "the " + rec.Type + " record in status.dnsRecord"
}

func metaTime(t *time.Time) *metav1.Time {
	if t == nil {
		return nil
	}
	return &metav1.Time{Time: *t}
}
