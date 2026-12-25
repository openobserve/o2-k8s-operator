package controller

import (
	"context"
	stderrors "errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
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

const statusPageFinalizer = "openobserve.ai/statuspage-finalizer"

// statusPagePasswordCheck is how often a password page rereads its Secret, whatever RESYNC_INTERVAL_SECONDS is.
const statusPagePasswordCheck = 2 * time.Minute

// statusPageQuietWindow is how long after its first transient failure a synced page retries quietly before it is reported.
const statusPageQuietWindow = 3 * enterpriseRetry

// statusPageDraftRetry is how soon a failed draft write is retried, since the page may stay visible to an audience it should not have.
const statusPageDraftRetry = 10 * time.Second

// restrictedPrefix starts the Ready message of a page drafted because a change cannot be applied, which restrict recognizes.
const restrictedPrefix = "the page is draft until the change can be applied: "

// draftFailedPrefix starts the Ready message when that draft write failed, so the reply stripping cannot drop the warning.
const draftFailedPrefix = "setting the page to draft failed and is retried, so it may still be published: "

// statusPageChanges passes spec changes and deletions, which bump the generation, but not the controller's own status writes,
// so a blocked page is rechecked on its RequeueAfter rather than at once after each write.
var statusPageChanges = predicate.GenerationChangedPredicate{}

// replyText matches an API error's status and everything after it, which is the reply of a server the operator does not trust.
var replyText = regexp.MustCompile(`(?s)\(status (\d{3})\):? ?.*$`)

// StatusPageReconciler reconciles an OpenObserveStatusPage object
type StatusPageReconciler struct {
	client.Client
	// APIReader rereads the resource and its Secret past any cache right before a page is published; nil uses Client.
	APIReader      client.Reader
	Scheme         *runtime.Scheme
	Recorder       record.EventRecorder
	Concurrency    int
	ResyncInterval time.Duration

	// now is the clock the quiet retries are timed by; nil is time.Now.
	now func() time.Time

	mu sync.Mutex
	// retries holds each page's quiet retries in a row; a reconcile that gets past the checks, or the page going, clears it.
	retries map[types.NamespacedName]quietRetries
}

// quietRetries is a page's run of quiet retries since its first failure; uid keeps a re-created page from inheriting it.
type quietRetries struct {
	uid   types.UID
	first time.Time
	n     int
}

// statusPagePassword is the password a page is to be sent with and the Secret version it was read from.
type statusPagePassword struct {
	value   string
	version *o2operator.StatusPageSecretVersion
}

// Format prints no password for any verb, so a log line or test failure that formats one cannot leak it.
func (p statusPagePassword) Format(f fmt.State, _ rune) {
	fmt.Fprint(f, "statusPagePassword{value: (redacted)}")
}

// redactedError is an error whose message dropped OpenObserve's reply; the cause stays reachable for errors.As.
type redactedError struct {
	msg   string
	cause error
}

func (e *redactedError) Error() string { return e.msg }

func (e *redactedError) Unwrap() error { return e.cause }

// unusableSecret is a password Secret whose content cannot be sent, which only a write to the Secret can change.
type unusableSecret struct{ msg string }

func (e *unusableSecret) Error() string { return e.msg }

// +kubebuilder:rbac:groups=openobserve.ai,resources=statuspages,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=statuspages/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=statuspages/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=synthetics,verbs=get;list;watch
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// Reconcile creates, updates and deletes the status page a StatusPage resource declares.
func (r *StatusPageReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	page := &o2operator.OpenObserveStatusPage{}
	if err := r.Get(ctx, req.NamespacedName, page); err != nil {
		if errors.IsNotFound(err) {
			r.forgetRetries(req.NamespacedName)
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, page, statusPageFinalizer, r.dryRunKind(page)); handled {
		return result, err
	}
	if !page.DeletionTimestamp.IsZero() {
		r.forgetRetries(req.NamespacedName)
		return r.finalize(ctx, page)
	}
	if !controllerutil.ContainsFinalizer(page, statusPageFinalizer) {
		controllerutil.AddFinalizer(page, statusPageFinalizer)
		if err := r.Update(ctx, page); err != nil {
			return ctrl.Result{}, err
		}
	}
	if b := unresolvedCredentials(openobserve.PlaceholderPaths(page.Spec)); b != nil {
		return r.block(ctx, page, b)
	}

	o2, org, reason, err := connectOrg(ctx, r.Client, page.Spec.ConfigRef, page.Namespace, page.Spec.Org)
	if err != nil && r.quietRetry(ctx, page, err) {
		return ctrl.Result{RequeueAfter: enterpriseRetry}, nil
	}
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, page, reason, err)
	}
	server := openobserve.CanonicalEndpoint(o2.BaseURL)
	if b := movedPage(page, server, org); b != nil {
		return r.block(ctx, page, b)
	}
	comps, refs, compErr := r.components(ctx, page, o2, org, server)
	// The password is read even when the components cannot be, so a changed one can still take access away.
	password, pwErr := r.password(ctx, page)
	if pwErr != nil || compErr != nil {
		return r.unready(ctx, page, o2, org, password, pwErr, compErr)
	}
	if r.inSync(page, comps, password) {
		r.clearRetries(page)
		return r.next(page), nil
	}
	if err := checksOnServer(ctx, o2, org, refs); err != nil {
		return r.unready(ctx, page, o2, org, password, nil, err)
	}
	r.clearRetries(page)

	action, dropped, err := r.sync(ctx, page, o2, org, server, comps, password)
	if err != nil {
		if draftWriteFailed(err) {
			return r.draftRetry(ctx, page, statusPageReason(err, o2operator.ReasonSyncFailed), err)
		}
		if b, ok := statusPageBlocked(err).(*blocked); ok {
			return r.block(ctx, page, b)
		}
		return ctrl.Result{}, r.fail(ctx, page, o2operator.ReasonSyncFailed, err)
	}
	page.Status.ObservedGeneration = page.Generation
	page.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	status, reason, msg := metav1.ConditionTrue, action, fmt.Sprintf("status page %q synced as %s", page.Spec.Name, page.Status.StatusPageID)
	if len(dropped) > 0 {
		status, reason = metav1.ConditionFalse, o2operator.ReasonEnterpriseRequired
		msg = fmt.Sprintf("status page %q synced as %s, but OpenObserve did not store %s: logos and favicons need OpenObserve Enterprise",
			page.Spec.Name, page.Status.StatusPageID, strings.Join(dropped, " and "))
	}
	// A dropped image leaves Synced True, so the next reconcile does not write the page again in a loop.
	for _, c := range []metav1.Condition{{Type: "Ready", Status: status, Reason: reason}, {Type: "Synced", Status: metav1.ConditionTrue, Reason: action}} {
		c.ObservedGeneration, c.LastTransitionTime, c.Message = page.Generation, metav1.Now(), msg
		meta.SetStatusCondition(&page.Status.Conditions, c)
	}
	if err := writeStatusRetrying(ctx, r.Client, page, func(fresh client.Object) {
		fresh.(*o2operator.OpenObserveStatusPage).Status = page.Status
	}); err != nil {
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Status page synced", "name", page.Spec.Name, "statusPageID", page.Status.StatusPageID, "action", action)
	return r.next(page), nil
}

// next requeues for the drift resync, and a password page also every statusPagePasswordCheck to notice a rotated Secret.
func (r *StatusPageReconciler) next(page *o2operator.OpenObserveStatusPage) ctrl.Result {
	res := resyncResult(r.ResyncInterval)
	if page.Spec.PasswordSecretRef == nil {
		return res
	}
	if t := page.Status.LastSyncTime; res.RequeueAfter > 0 && t != nil {
		// The drift resync is due counting from the last sync, not from this check.
		res.RequeueAfter = max(res.RequeueAfter-time.Since(t.Time), time.Second)
	}
	return passwordCheckSooner(res)
}

// settled reports whether the last sync of this generation succeeded and no drift resync is due.
func (r *StatusPageReconciler) settled(page *o2operator.OpenObserveStatusPage) bool {
	s := page.Status
	return s.StatusPageID != "" && s.ObservedGeneration == page.Generation && syncedAt(s.Conditions, page.Generation) &&
		!resyncDue(s.LastSyncTime, r.ResyncInterval)
}

// quietRetry reports whether a transient err on a synced page is retried without a condition, with a Warning event, for
// statusPageQuietWindow after the first failure in a row; time, not a count, so a burst of reconciles cannot use it up.
func (r *StatusPageReconciler) quietRetry(ctx context.Context, page *o2operator.OpenObserveStatusPage, err error) bool {
	key := client.ObjectKeyFromObject(page)
	r.mu.Lock()
	defer r.mu.Unlock()
	count := r.retries[key]
	if count.uid != page.UID {
		count = quietRetries{uid: page.UID}
	}
	// Only a transient error counts; another one in the same reconcile must not restart the count.
	if !transientRead(err) {
		return false
	}
	now := time.Now()
	if r.now != nil {
		now = r.now()
	}
	if count.n == 0 {
		count.first = now
	}
	// An expired window is kept until the checks pass, so a report whose status write failed is not followed by a new window.
	if !lastSyncSucceeded(page) || now.Sub(count.first) >= statusPageQuietWindow {
		return false
	}
	if r.retries == nil {
		r.retries = map[types.NamespacedName]quietRetries{}
	}
	count.n++
	r.retries[key] = count
	msg := fmt.Sprintf("could not check the synced status page (try %d; reported once it has failed for %v; again in %v): %s", count.n,
		statusPageQuietWindow, enterpriseRetry, withoutReply(err).Error())
	log.FromContext(ctx).Info(msg)
	if r.Recorder != nil {
		r.Recorder.Event(page, "Warning", o2operator.ReasonCheckRetrying, msg)
	}
	return true
}

// clearRetries forgets the page's quiet retries once a reconcile gets past the checks.
func (r *StatusPageReconciler) clearRetries(page *o2operator.OpenObserveStatusPage) {
	r.forgetRetries(client.ObjectKeyFromObject(page))
}

// forgetRetries drops the quiet retries kept for key, for a page that is checked, deleted or gone.
func (r *StatusPageReconciler) forgetRetries(key types.NamespacedName) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.retries, key)
}

// inSync reports whether the last sync of this generation succeeded for these checks and this password, and no drift check is due.
func (r *StatusPageReconciler) inSync(page *o2operator.OpenObserveStatusPage, comps []openobserve.StatusPageComponent, password *statusPagePassword) bool {
	s := page.Status
	if !r.settled(page) {
		return false
	}
	if password != nil && !sameSecretVersion(s.PasswordSecret, password.version) {
		return false
	}
	if len(s.Components) != len(comps) {
		return false
	}
	for i, c := range comps {
		if s.Components[i].Name != c.Name || !sameCheckIDs(s.Components[i].CheckIDs, c.CheckIDs) {
			return false
		}
	}
	return true
}

// sync finds, creates or adopts the page and, when anything differs from the spec, edits it while it is draft: settings and
// password, then components, then a full read back, and only then the target visibility. It returns the action and any
// image the server dropped.
func (r *StatusPageReconciler) sync(ctx context.Context, page *o2operator.OpenObserveStatusPage, o2 *openobserve.Client, org, server string,
	comps []openobserve.StatusPageComponent, password *statusPagePassword) (string, []string, error) {
	recorded := page.Status.StatusPageID
	current, action, created, err := r.find(ctx, page, o2, org, server)
	if err != nil {
		// A known change to a page that cannot be read may narrow its audience, so it is drafted; a reply naming another page writes nothing.
		if recorded != "" && page.Status.StatusPageID == recorded && r.knownChange(page, password, nil) && !openobserve.IsNotFoundError(err) &&
			!openobserve.IsAnotherStatusPage(err) {
			return "", nil, r.restrict(ctx, page, o2, org, err, o2operator.ReasonSyncFailed)
		}
		return "", nil, err
	}
	id := current.ID
	settings := openobserve.StatusPageSettingsFromSpec(page.Spec)
	target := *settings.Visibility
	want := withServerIDs(current.Components, comps)
	rotate := password != nil && (created || !current.PasswordSet || !sameSecretVersion(page.Status.PasswordSecret, password.version))
	clearPassword := password == nil && current.PasswordSet
	same := !created && !rotate && !clearPassword && current.Visibility == target && sameSettings(current, settings, true) &&
		sameComponents(current.Components, want)
	// /config is read only when an image the server lacks is the sole difference, so no other change ever waits on it.
	if same && !sameSettings(current, settings, false) {
		if same, err = imagesSkipped(ctx, page, o2, org); err != nil {
			return "", nil, err
		}
	}
	if same {
		r.record(page, current, password, org, server)
		return action, droppedImages(page.Spec.Branding, current), nil
	}

	// Rule: never edit a published page in place. Even a page that reads as draft is set to draft, since a read can be stale.
	state := current
	if !created {
		if state, err = setDraft(ctx, o2, org, id); err != nil {
			return "", nil, withNote(fmt.Errorf("status page %s could not be set to draft before it is edited, so nothing else was written: %w",
				id, err), draftFailedPrefix, "")
		}
		page.Status.PublicURL = ""
	}
	if page.Status.PasswordSecret != nil && (rotate || clearPassword) {
		// A password write can take effect even when its reply is lost, so the recorded version is dropped before it is tried.
		page.Status.PasswordSecret = nil
		if err := writeStatusRetrying(ctx, r.Client, page, func(fresh client.Object) {
			fresh.(*o2operator.OpenObserveStatusPage).Status.PasswordSecret = nil
		}); err != nil {
			return "", nil, fmt.Errorf("could not record that the password of status page %s is being replaced: %w", id, err)
		}
	}
	draft := "draft"
	if rotate && state.PasswordSet {
		// The server reports only whether a password is set, so a rotation is confirmed by seeing it cleared, then set.
		if err := writePassword(ctx, o2, org, id, ""); err != nil {
			return "", nil, err
		}
	}
	settings.Visibility = &draft
	switch {
	case rotate:
		settings.Password = &password.value
	case clearPassword:
		empty := ""
		settings.Password = &empty
	}
	if _, err := o2.UpdateStatusPage(ctx, org, id, settings); err != nil {
		return "", nil, fmt.Errorf("status page %s stays draft: %w", id, err)
	}
	if err := o2.PutStatusPageComponents(ctx, org, id, want); err != nil {
		return "", nil, fmt.Errorf("status page %s stays draft: %w", id, err)
	}
	read, err := o2.GetStatusPage(ctx, org, id)
	if err != nil {
		return "", nil, fmt.Errorf("status page %s stays draft: %w", id, err)
	}
	if err := readBackError(page, read, settings, want, password != nil); err != nil {
		return "", nil, fmt.Errorf("status page %s stays draft: %w", id, err)
	}
	r.record(page, read, password, org, server)
	if target == "draft" {
		return action, droppedImages(page.Spec.Branding, read), nil
	}
	if err := r.unchanged(ctx, page, password); err != nil {
		return "", nil, fmt.Errorf("status page %s stays draft: %w", id, err)
	}
	if err := publish(ctx, o2, org, id, target, password != nil); err != nil {
		if _, draftErr := setDraft(ctx, o2, org, id); draftErr != nil {
			return "", nil, withNote(fmt.Errorf("status page %s could not be published (%w), and setting it back to draft failed: %s", id, err,
				withoutReply(draftErr).Error()), draftFailedPrefix, "")
		}
		return "", nil, fmt.Errorf("status page %s stays draft: %w", id, err)
	}
	page.Status.PublicURL = publicURL(server, read.Slug)
	return action, droppedImages(page.Spec.Branding, read), nil
}

// find reads the recorded page, or looks it up by name and creates it when no page has the name; created reports a page
// this call made, which is draft and recorded in status.
func (r *StatusPageReconciler) find(ctx context.Context, page *o2operator.OpenObserveStatusPage, o2 *openobserve.Client, org, server string) (
	*openobserve.StatusPage, string, bool, error) {
	id := page.Status.StatusPageID
	if id != "" {
		current, err := o2.GetStatusPage(ctx, org, id)
		if err == nil {
			return current, o2operator.ReasonUpdated, false, nil
		}
		if !openobserve.IsNotFoundError(err) {
			return nil, "", false, err
		}
		log.FromContext(ctx).Info("The status page is gone from OpenObserve; creating it again", "statusPageID", id)
		forgetStatusPage(&page.Status)
	}
	pages, err := o2.ListStatusPages(ctx, org)
	if err != nil {
		return nil, "", false, err
	}
	var matches []openobserve.StatusPage
	for _, p := range pages {
		if p.Name == page.Spec.Name {
			matches = append(matches, p)
		}
	}
	switch {
	case len(matches) == 0:
		return r.create(ctx, page, o2, org, server, pages)
	case !page.Spec.Adopt:
		return nil, "", false, &blocked{o2operator.ReasonStatusPageExists, fmt.Sprintf("a status page named %q already exists (it may be one this resource "+
			"created but could not confirm); set spec.adopt: true to manage it", page.Spec.Name)}
	case len(matches) > 1:
		return nil, "", false, fmt.Errorf("%d status pages are named %q; adopt needs exactly one, so rename the others or give this page a unique name",
			len(matches), page.Spec.Name)
	}
	current, err := o2.GetStatusPage(ctx, org, matches[0].ID)
	if err != nil {
		return nil, "", false, err
	}
	if current.Name != page.Spec.Name {
		return nil, "", false, fmt.Errorf("status page %s was listed as %q but reads back under another name; it is not adopted, and the lookup is retried",
			current.ID, page.Spec.Name)
	}
	return current, o2operator.ReasonAdopted, false, nil
}

// create makes the page and records it once OpenObserve's reply names a new draft page of the spec's name; an ID the
// listing taken just before already had is another page, so nothing is recorded or written then.
func (r *StatusPageReconciler) create(ctx context.Context, page *o2operator.OpenObserveStatusPage, o2 *openobserve.Client, org, server string,
	before []openobserve.StatusPage) (*openobserve.StatusPage, string, bool, error) {
	p, err := o2.CreateStatusPage(ctx, org, page.Spec.Name, page.Spec.Description)
	if err != nil {
		return nil, "", false, fmt.Errorf("%w; if a page named %q now exists it was not confirmed as this resource's, so set spec.adopt: true "+
			"to manage it or delete it in OpenObserve", err, page.Spec.Name)
	}
	if slices.ContainsFunc(before, func(q openobserve.StatusPage) bool { return q.ID == p.ID }) {
		return nil, "", false, fmt.Errorf("OpenObserve answered the create of status page %q with the ID of a page that already existed; "+
			"nothing is recorded or written", page.Spec.Name)
	}
	// The page exists from this moment, so it is recorded before anything else can fail and create a second one.
	page.Status.StatusPageID, page.Status.Organization, page.Status.Endpoint, page.Status.PasswordSecret = p.ID, org, server, nil
	readyCondition(&page.Status.Conditions, page.Generation, metav1.ConditionFalse, o2operator.ReasonCreating,
		fmt.Sprintf("status page %s was created as a draft; its settings and components are being written", p.ID))
	if err := writeStatusRetrying(ctx, r.Client, page, func(fresh client.Object) {
		fresh.(*o2operator.OpenObserveStatusPage).Status = page.Status
	}); err != nil {
		return nil, "", false, fmt.Errorf("created status page %s but could not record it: %w", p.ID, err)
	}
	read, err := o2.GetStatusPage(ctx, org, p.ID)
	if err != nil {
		return nil, "", false, err
	}
	if read.Name != page.Spec.Name || read.Visibility != "draft" {
		return nil, "", false, fmt.Errorf("status page %s reads back under another name or not as draft right after it was created; nothing is written", p.ID)
	}
	return read, o2operator.ReasonCreated, true, nil
}

// record copies what a read of the page shows, and the password version confirmed with it, into the status.
func (r *StatusPageReconciler) record(page *o2operator.OpenObserveStatusPage, read *openobserve.StatusPage, password *statusPagePassword, org, server string) {
	s := &page.Status
	s.StatusPageID, s.Organization, s.Endpoint, s.Slug = read.ID, org, server, read.Slug
	s.PublicURL = ""
	if read.Visibility != "draft" {
		s.PublicURL = publicURL(server, read.Slug)
	}
	s.PasswordSecret = nil
	if password != nil {
		v := *password.version
		s.PasswordSecret = &v
	}
	s.Components = make([]o2operator.StatusPageComponentStatus, 0, len(read.Components))
	for _, c := range read.Components {
		s.Components = append(s.Components, o2operator.StatusPageComponentStatus{Name: c.Name, ID: c.ID, CheckIDs: slices.Clone(c.CheckIDs)})
	}
	s.ComponentCount = int32(len(s.Components))
}

// unchanged rereads the resource and its password Secret past any cache right before the page is published, so a spec or
// Secret that changed while the page was written is synced next instead of being published from stale state.
func (r *StatusPageReconciler) unchanged(ctx context.Context, page *o2operator.OpenObserveStatusPage, password *statusPagePassword) error {
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}
	fresh := &o2operator.OpenObserveStatusPage{}
	if err := reader.Get(ctx, client.ObjectKeyFromObject(page), fresh); err != nil {
		return fmt.Errorf("rereading the resource before publishing: %w", err)
	}
	if fresh.UID != page.UID || fresh.Generation != page.Generation || !fresh.DeletionTimestamp.IsZero() {
		return &refNotReady{"the resource changed while the page was written, so it is synced again before it is published"}
	}
	if password == nil {
		return nil
	}
	ref := page.Spec.PasswordSecretRef
	sec := &corev1.Secret{}
	if err := reader.Get(ctx, types.NamespacedName{Namespace: page.Namespace, Name: ref.Name}, sec); err != nil {
		return fmt.Errorf("rereading the password Secret before publishing: %w", err)
	}
	now := o2operator.StatusPageSecretVersion{UID: string(sec.UID), ResourceVersion: sec.ResourceVersion, Key: password.version.Key}
	if now != *password.version || sec.Labels[o2operator.StatusPagePasswordLabel] != "true" {
		return &refNotReady{"the password Secret changed while the page was written, so it is synced again before it is published"}
	}
	return nil
}

// components resolves the spec's components to the check IDs they show, in display order, and maps each check ID a
// syntheticRefs entry gave to the check that Synthetic synced.
func (r *StatusPageReconciler) components(ctx context.Context, page *o2operator.OpenObserveStatusPage, o2 *openobserve.Client,
	org, server string) ([]openobserve.StatusPageComponent, map[string]syntheticTarget, error) {
	out := make([]openobserve.StatusPageComponent, 0, len(page.Spec.Components))
	refs := map[string]syntheticTarget{}
	// Each Synthetic is resolved once per reconcile, however many components or entries name it.
	resolved := map[string]syntheticTarget{}
	for _, c := range page.Spec.Components {
		checks := make([]string, 0, len(c.SyntheticRefs)+len(c.SyntheticIDs))
		seen := make(map[string]bool, cap(checks))
		for _, ref := range c.SyntheticRefs {
			target, known := resolved[ref]
			var err error
			if !known {
				target, err = syntheticRefID(ctx, r.Client, o2, page.Namespace, ref, org, server)
			}
			switch e := err.(type) {
			case nil:
			case *blocked:
				return nil, nil, &blocked{e.reason, fmt.Sprintf("component %q: %s", c.Name, e.msg)}
			case *refNotReady:
				return nil, nil, &refNotReady{fmt.Sprintf("component %q: %s", c.Name, e.msg)}
			default:
				return nil, nil, fmt.Errorf("component %q: %w", c.Name, err)
			}
			resolved[ref] = target
			if id := target.id; !seen[id] {
				seen[id] = true
				checks = append(checks, id)
			}
			refs[target.id] = target
		}
		for _, id := range c.SyntheticIDs {
			if !seen[id] {
				seen[id] = true
				checks = append(checks, id)
			}
		}
		out = append(out, openobserve.StatusPageComponent{Name: c.Name, Description: c.Description, CheckIDs: checks})
	}
	return out, refs, nil
}

// password reads the page password from its Secret, uncached, when the visibility is password; the Secret must carry the
// status page password label, so a Secret made for something else, such as a Config's credentials, is never sent.
func (r *StatusPageReconciler) password(ctx context.Context, page *o2operator.OpenObserveStatusPage) (*statusPagePassword, error) {
	ref := page.Spec.PasswordSecretRef
	if page.Spec.Visibility != "password" {
		return nil, nil
	}
	if ref == nil {
		return nil, &unusableSecret{"spec.passwordSecretRef: required when visibility is password"}
	}
	key := orDefault(ref.Key, "password")
	sec := &corev1.Secret{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: page.Namespace, Name: ref.Name}, sec); err != nil {
		return nil, fmt.Errorf("spec.passwordSecretRef: Secret %s: %w", ref.Name, err)
	}
	if sec.Labels[o2operator.StatusPagePasswordLabel] != "true" {
		return nil, &blocked{o2operator.ReasonSecretError, fmt.Sprintf("spec.passwordSecretRef: Secret %s is not labelled %s=true; only a Secret labelled for "+
			"status page passwords is sent as one", ref.Name, o2operator.StatusPagePasswordLabel)}
	}
	v := sec.Data[key]
	if len(v) == 0 {
		return nil, &unusableSecret{fmt.Sprintf("spec.passwordSecretRef: Secret %s has no key %q", ref.Name, key)}
	}
	if _, err := secretText("spec.passwordSecretRef", ref.Name, key, v); err != nil {
		return nil, &unusableSecret{err.Error()}
	}
	if b := unresolvedOutbound(nil, secretSources{{field: "spec.passwordSecretRef", secret: ref.Name, key: key, value: string(v)}}); b != nil {
		return nil, b
	}
	return &statusPagePassword{value: string(v), version: &o2operator.StatusPageSecretVersion{UID: string(sec.UID), ResourceVersion: sec.ResourceVersion, Key: key}}, nil
}

// unready handles a password or component that cannot be used: when the spec or Secret is known to change the page, it is
// set to draft first, since the change cannot be applied and the access in place may be the access taken away.
func (r *StatusPageReconciler) unready(ctx context.Context, page *o2operator.OpenObserveStatusPage, o2 *openobserve.Client, org string,
	password *statusPagePassword, pwErr, compErr error) (ctrl.Result, error) {
	cause := compErr
	if pwErr != nil {
		cause = pwErr
	}
	known := r.knownChange(page, password, pwErr)
	change := known
	if transientRead(cause) && !change {
		if r.quietRetry(ctx, page, cause) {
			return ctrl.Result{RequeueAfter: enterpriseRetry}, nil
		}
		// A password Secret unreadable past the quiet retries can no longer be trusted to protect the page.
		change = pwErr != nil && page.Spec.Visibility == "password"
	}
	if change {
		recordErr := r.markUnsynced(ctx, page)
		// Only a change the retry is sure to see again may draft the page before that is recorded.
		if recordErr != nil && !durableChange(page, password, pwErr) {
			return ctrl.Result{}, recordErr
		}
		cause = r.restrict(ctx, page, o2, org, cause, unreadyReason(cause, pwErr))
		if recordErr != nil {
			return ctrl.Result{}, recordErr
		}
	}
	if draftWriteFailed(cause) {
		return r.draftRetry(ctx, page, unreadyReason(cause, pwErr), cause)
	}
	switch {
	case pwErr != nil:
		if b, ok := cause.(*blocked); ok {
			// Only a block from the Secret can be lifted by the Secret, so only it is reread sooner.
			res, err := r.block(ctx, page, b)
			if err != nil {
				return ctrl.Result{}, err
			}
			return passwordCheckSooner(res), nil
		}
		return ctrl.Result{RequeueAfter: enterpriseRetry}, r.fail(ctx, page, o2operator.ReasonSecretError, cause)
	case transientRead(cause):
		return ctrl.Result{RequeueAfter: enterpriseRetry}, r.fail(ctx, page, o2operator.ReasonSyncFailed, cause)
	}
	return r.refFailed(ctx, page, cause)
}

// knownChange reports whether the spec or the password Secret is known to differ from what was last synced.
func (r *StatusPageReconciler) knownChange(page *o2operator.OpenObserveStatusPage, password *statusPagePassword, pwErr error) bool {
	switch {
	case page.Generation != page.Status.ObservedGeneration:
		return true
	case password != nil:
		return !sameSecretVersion(page.Status.PasswordSecret, password.version)
	case pwErr != nil:
		return !transientRead(pwErr)
	}
	return false
}

// durableChange reports a known change that a later reconcile sees whatever became of this one's status write: a new
// generation, another Secret version, or a Secret that only a write to it, or its re-creation, can make usable.
func durableChange(page *o2operator.OpenObserveStatusPage, password *statusPagePassword, pwErr error) bool {
	switch {
	case page.Generation != page.Status.ObservedGeneration:
		return true
	case password != nil:
		return !sameSecretVersion(page.Status.PasswordSecret, password.version)
	}
	var unusable *unusableSecret
	_, isBlocked := pwErr.(*blocked)
	return isBlocked || errors.IsNotFound(pwErr) || stderrors.As(pwErr, &unusable)
}

// markUnsynced records Ready and Synced False before a page recorded as synced is drafted, so a status write lost afterwards
// cannot leave a drafted page reported as synced; a page already recorded as not synced is not written again.
func (r *StatusPageReconciler) markUnsynced(ctx context.Context, page *o2operator.OpenObserveStatusPage) error {
	if page.Status.StatusPageID == "" || !syncedAt(page.Status.Conditions, page.Generation) {
		return nil
	}
	const msg = "the status page is set to draft until the change can be applied"
	readyCondition(&page.Status.Conditions, page.Generation, metav1.ConditionFalse, o2operator.ReasonRestricting, msg)
	var latest client.Object
	if err := writeStatusRetrying(ctx, r.Client, page, func(fresh client.Object) {
		readyCondition(&fresh.(*o2operator.OpenObserveStatusPage).Status.Conditions, page.Generation, metav1.ConditionFalse, o2operator.ReasonRestricting, msg)
		latest = fresh
	}); err != nil {
		return fmt.Errorf("could not record that status page %s is not synced: %w", page.Status.StatusPageID, err)
	}
	// A write retried on a fresh copy leaves page one version behind, and the final reason must not be lost to a conflict.
	if latest != nil {
		page.ResourceVersion = latest.GetResourceVersion()
	}
	return nil
}

// restrict sets the recorded page to draft, sending no password, on every check while cause stands, since a read showing
// draft can be stale; the event is sent only when the stored status does not already report the page drafted for reason.
func (r *StatusPageReconciler) restrict(ctx context.Context, page *o2operator.OpenObserveStatusPage, o2 *openobserve.Client, org string,
	cause error, reason string) error {
	id := page.Status.StatusPageID
	if id == "" {
		return cause
	}
	_, err := setDraft(ctx, o2, org, id)
	switch {
	case openobserve.IsNotFoundError(err):
		return cause
	case err != nil:
		return withNote(cause, draftFailedPrefix, "; the draft write: "+withoutReply(err).Error())
	}
	page.Status.PublicURL = ""
	if r.Recorder != nil && !restrictedFor(page, reason) {
		r.Recorder.Event(page, "Warning", o2operator.ReasonRestricted, "status page set to draft until the change can be applied: "+withoutReply(cause).Error())
	}
	return withNote(cause, restrictedPrefix, "")
}

// draftWriteFailed reports an error restrict noted as a failed draft write; the note leads the message.
func draftWriteFailed(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), draftFailedPrefix)
}

// withNote is cause with its reply text dropped and prefix and suffix added, keeping cause's kind so its reason is reported;
// the prefix leads, because a later pass that drops reply text cuts everything after a status code.
func withNote(cause error, prefix, suffix string) error {
	msg := prefix + withoutReply(cause).Error() + suffix
	switch e := cause.(type) {
	case *blocked:
		return &blocked{e.reason, msg}
	case *refNotReady:
		return &refNotReady{msg}
	}
	return &redactedError{msg: msg, cause: cause}
}

// restrictedFor reports a page whose stored Ready condition of this generation already says it was drafted for reason.
func restrictedFor(page *o2operator.OpenObserveStatusPage, reason string) bool {
	c := meta.FindStatusCondition(page.Status.Conditions, "Ready")
	return c != nil && c.Status == metav1.ConditionFalse && c.ObservedGeneration == page.Generation && c.Reason == reason &&
		strings.HasPrefix(c.Message, restrictedPrefix)
}

// unreadyReason is the Ready reason unready reports for cause, as restrict keeps cause's kind.
func unreadyReason(cause, pwErr error) string {
	if b, ok := cause.(*blocked); ok {
		return b.reason
	}
	switch {
	case pwErr != nil:
		return o2operator.ReasonSecretError
	case transientRead(cause):
		return o2operator.ReasonSyncFailed
	case isRefNotReady(cause):
		return o2operator.ReasonChildNotReady
	}
	return o2operator.ReasonInvalidReference
}

// refFailed reports a component reference that cannot be used yet, is blocked, or is wrong.
func (r *StatusPageReconciler) refFailed(ctx context.Context, page *o2operator.OpenObserveStatusPage, err error) (ctrl.Result, error) {
	if b, ok := err.(*blocked); ok {
		return r.block(ctx, page, b)
	}
	if isRefNotReady(err) {
		return ctrl.Result{RequeueAfter: enterpriseRetry}, r.fail(ctx, page, o2operator.ReasonChildNotReady, err)
	}
	return ctrl.Result{}, r.fail(ctx, page, o2operator.ReasonInvalidReference, err)
}

// draftRetry reports cause, whose draft write failed, and retries on statusPageDraftRetry rather than cause's own schedule.
func (r *StatusPageReconciler) draftRetry(ctx context.Context, page *o2operator.OpenObserveStatusPage, reason string, cause error) (ctrl.Result, error) {
	if b, ok := cause.(*blocked); ok {
		reason = b.reason
	}
	readyCondition(&page.Status.Conditions, page.Generation, metav1.ConditionFalse, reason, withoutReply(cause).Error())
	if err := r.writeStatus(ctx, page); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: statusPageDraftRetry}, nil
}

// block records a state the page reports and rechecks every five minutes.
func (r *StatusPageReconciler) block(ctx context.Context, page *o2operator.OpenObserveStatusPage, b *blocked) (ctrl.Result, error) {
	readyCondition(&page.Status.Conditions, page.Generation, metav1.ConditionFalse, b.reason, withoutReply(b).Error())
	if err := r.writeStatus(ctx, page); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: 5 * time.Minute}, nil
}

// finalize deletes the page, which also releases its custom domains, before the resource goes; the finalizer stays until
// the page is deleted or a list confirms it gone.
func (r *StatusPageReconciler) finalize(ctx context.Context, page *o2operator.OpenObserveStatusPage) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(page, statusPageFinalizer) {
		return ctrl.Result{}, nil
	}
	if id := page.Status.StatusPageID; id != "" {
		reason, err := statusPageCleanup(ctx, r.Client, page.Spec.ConfigRef, page, page.Spec.Org, "status page", func(o2 *openobserve.Client) error {
			if server := openobserve.CanonicalEndpoint(o2.BaseURL); !sameServer(page.Status.Endpoint, server) {
				return fmt.Errorf("status page %s is on %s, but the Config now points at %s; point the Config back so the page is deleted, "+
					"or remove the finalizer to leave the page there", id, openobserve.CanonicalEndpoint(page.Status.Endpoint), server)
			}
			return o2.DeleteStatusPage(ctx, page.Status.Organization, id)
		})
		if err != nil {
			reason = statusPageReason(err, reason)
			return keptResult(reason, err, enterpriseRetry), r.fail(ctx, page, reason, err)
		}
	}
	controllerutil.RemoveFinalizer(page, statusPageFinalizer)
	return ctrl.Result{}, r.Update(ctx, page)
}

// fail records Ready=False and returns err for a retry, or nil when the reconcile retries on its own schedule; neither the
// condition nor the returned error keeps OpenObserve's reply.
func (r *StatusPageReconciler) fail(ctx context.Context, page *o2operator.OpenObserveStatusPage, reason string, err error) error {
	err = withoutReply(err)
	// A deleting page's same failure is not written again, so a kept finalizer does not rewrite it on each retry.
	if readyCondition(&page.Status.Conditions, page.Generation, metav1.ConditionFalse, reason, err.Error()) || page.DeletionTimestamp.IsZero() {
		if updateErr := r.writeStatus(ctx, page); updateErr != nil {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	if reason == o2operator.ReasonSecretError || deleteKept(reason) || reason == o2operator.ReasonChildNotReady || reason == o2operator.ReasonSyntheticsDisabled {
		return nil
	}
	return err
}

// writeStatus stores the page's status, onto a fresh copy after a conflict: the status event no longer re-enqueues the page,
// so a write lost to a conflict would stand until the next requeue.
func (r *StatusPageReconciler) writeStatus(ctx context.Context, page *o2operator.OpenObserveStatusPage) error {
	return writeStatusRetrying(ctx, r.Client, page, func(fresh client.Object) {
		s := &fresh.(*o2operator.OpenObserveStatusPage).Status
		// Only the outcome is copied, so a newer sync's IDs, versions and components are never reverted.
		for _, t := range []string{"Ready", "Synced"} {
			if c := meta.FindStatusCondition(page.Status.Conditions, t); c != nil {
				meta.SetStatusCondition(&s.Conditions, *c)
			}
		}
		if page.Status.PublicURL == "" {
			s.PublicURL = ""
		}
	})
}

// pagesReferencing maps a Synthetic to the StatusPages in its namespace whose components name it.
func (r *StatusPageReconciler) pagesReferencing(ctx context.Context, obj client.Object) []reconcile.Request {
	list := &o2operator.OpenObserveStatusPageList{}
	err := r.List(ctx, list, client.InNamespace(obj.GetNamespace()))
	var names []types.NamespacedName
	for _, p := range list.Items {
		for _, c := range p.Spec.Components {
			if slices.Contains(c.SyntheticRefs, obj.GetName()) {
				names = append(names, types.NamespacedName{Namespace: p.Namespace, Name: p.Name})
				break
			}
		}
	}
	return requestsFor(ctx, err, names)
}

// SetupWithManager sets up the controller with the Manager
func (r *StatusPageReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveStatusPage{}, builder.WithPredicates(statusPageChanges)).
		Watches(&o2operator.OpenObserveSynthetic{}, handler.EnqueueRequestsFromMapFunc(r.pagesReferencing)).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency}).
		Complete(r)
}

// movedPage blocks a page recorded on another server or organization than the Config's: syncing a new page there would
// abandon the recorded one, which then could never be deleted.
func movedPage(page *o2operator.OpenObserveStatusPage, server, org string) *blocked {
	s := page.Status
	if s.StatusPageID == "" || (sameServer(s.Endpoint, server) && s.Organization == org) {
		return nil
	}
	return &blocked{o2operator.ReasonServerChanged, fmt.Sprintf("status page %s is recorded on %s in organization %s, but the Config now points at %s in "+
		"organization %s; point the Config back, or delete this resource while it points there, so the page is not left behind",
		s.StatusPageID, openobserve.CanonicalEndpoint(s.Endpoint), s.Organization, server, org)}
}

// setDraft makes the page visible to no one with a visibility-only write that sends no password, and returns the page as a
// read without the password shows it, which must be draft.
func setDraft(ctx context.Context, o2 *openobserve.Client, org, id string) (*openobserve.StatusPage, error) {
	draft := "draft"
	if _, err := o2.UpdateStatusPage(ctx, org, id, openobserve.StatusPageSettings{Visibility: &draft}); err != nil {
		return nil, err
	}
	read, err := o2.GetStatusPageState(ctx, org, id)
	if err != nil {
		return nil, err
	}
	if read.Visibility != "draft" {
		return nil, fmt.Errorf("status page %s does not read back as draft after it was set to draft", id)
	}
	return read, nil
}

// writePassword sends value as the password of draft page id and confirms with a read whether a password is now set.
func writePassword(ctx context.Context, o2 *openobserve.Client, org, id, value string) error {
	draft := "draft"
	if _, err := o2.UpdateStatusPage(ctx, org, id, openobserve.StatusPageSettings{Visibility: &draft, Password: &value}); err != nil {
		return fmt.Errorf("status page %s stays draft: %w", id, err)
	}
	read, err := o2.GetStatusPageState(ctx, org, id)
	if err != nil {
		return fmt.Errorf("status page %s stays draft: %w", id, err)
	}
	if read.Visibility != "draft" || read.PasswordSet != (value != "") {
		return fmt.Errorf("status page %s stays draft: its password state does not read back as written", id)
	}
	return nil
}

// publish sets draft page id to visibility target with a write that sends no password, and confirms it with a read.
func publish(ctx context.Context, o2 *openobserve.Client, org, id, target string, withPassword bool) error {
	if _, err := o2.UpdateStatusPage(ctx, org, id, openobserve.StatusPageSettings{Visibility: &target}); err != nil {
		return err
	}
	read, err := o2.GetStatusPageState(ctx, org, id)
	if err != nil {
		return err
	}
	if read.Visibility != target || read.PasswordSet != withPassword {
		return fmt.Errorf("status page %s does not read back with visibility %s and the password state the spec asks for", id, target)
	}
	return nil
}

// readBackError says how the page read after an edit differs from what was written, or nil when it matches.
func readBackError(page *o2operator.OpenObserveStatusPage, read *openobserve.StatusPage, settings openobserve.StatusPageSettings,
	want []openobserve.StatusPageComponent, withPassword bool) error {
	switch {
	case read.Name != page.Spec.Name:
		return fmt.Errorf("it reads back under another name than spec.name")
	case read.Visibility != "draft":
		return fmt.Errorf("it no longer reads back as draft")
	case read.PasswordSet != withPassword:
		return fmt.Errorf("its password state does not read back as written")
	case !sameSettings(read, settings, true):
		return fmt.Errorf("its settings do not read back as written")
	case !storedAsWritten(read.Components, want):
		return fmt.Errorf("it reads back %d components that differ from the %d written", len(read.Components), len(want))
	}
	return nil
}

// sameSettings compares every setting but visibility and the password; images the server is known to drop are skipped.
func sameSettings(p *openobserve.StatusPage, s openobserve.StatusPageSettings, skipDroppedImages bool) bool {
	same := p.Name == *s.Name && p.Description == *s.Description && p.Noindex == *s.Noindex && p.ShowUptimePercent == *s.ShowUptimePercent &&
		p.ShowTimelineBars == *s.ShowTimelineBars && p.ShowResponseTime == *s.ShowResponseTime && p.ConfirmFailures == *s.ConfirmFailures &&
		p.ConfirmRecovery == *s.ConfirmRecovery && p.BrandName == *s.BrandName && strings.EqualFold(p.AccentColor, *s.AccentColor)
	// OpenObserve cannot unset confirm_after_secs, so only a value the spec sets is compared.
	if s.ConfirmAfterSecs != nil && (p.ConfirmAfterSecs == nil || *p.ConfirmAfterSecs != *s.ConfirmAfterSecs) {
		same = false
	}
	for _, img := range [][2]string{{p.LogoImg, *s.LogoImg}, {p.FaviconImg, *s.FaviconImg}} {
		if img[0] != img[1] && (!skipDroppedImages || img[0] != "") {
			same = false
		}
	}
	return same
}

// imagesDroppedBefore reports whether the last sync of this generation found the server dropping the spec's images.
func imagesDroppedBefore(page *o2operator.OpenObserveStatusPage) bool {
	c := meta.FindStatusCondition(page.Status.Conditions, "Ready")
	return c != nil && c.Reason == o2operator.ReasonEnterpriseRequired && c.ObservedGeneration == page.Generation
}

// specHasImages reports whether the branding sets a logo or favicon.
func specHasImages(b *o2operator.StatusPageBranding) bool {
	return b != nil && (b.LogoImage != "" || b.FaviconImage != "")
}

// imagesSkipped reports whether an image missing on the server is not drift, so it never takes a published page offline:
// the image was dropped at this generation, or the server reads as an open source build. On a generation's first sync an
// unreadable /config is an error, so a passing failure cannot latch EnterpriseRequired; on a resync it counts as open source.
func imagesSkipped(ctx context.Context, page *o2operator.OpenObserveStatusPage, o2 *openobserve.Client, org string) (bool, error) {
	if imagesDroppedBefore(page) {
		return true, nil
	}
	if !specHasImages(page.Spec.Branding) {
		return false, nil
	}
	info, err := o2.GetConfigInfoForOrg(ctx, org)
	switch {
	case err == nil && info != nil:
		return info.BuildType == "opensource", nil
	case page.Status.ObservedGeneration != page.Generation:
		// The /config error is not kept: a redirect's text names its target, which the server chose.
		return false, stderrors.New("the server's build type, which tells whether it keeps images, could not be read; the sync is retried")
	}
	return true, nil
}

// checksOnServer refuses a check ID from syntheticRefs unless the page's server has that check under exactly that ID, with
// the Synthetic's name and pinned folder: otherwise the Synthetic was synced elsewhere, and the ID may name another check here.
func checksOnServer(ctx context.Context, o2 *openobserve.Client, org string, refs map[string]syntheticTarget) error {
	ids := slices.Sorted(maps.Keys(refs))
	for _, id := range ids {
		t := refs[id]
		check, err := o2.GetSynthetic(ctx, org, id)
		if openobserve.IsSyntheticsDisabled(err) {
			return &blocked{o2operator.ReasonSyntheticsDisabled, fmt.Sprintf("synthetic %s: the page's server does not serve synthetics, so check %s cannot be "+
				"confirmed; nothing is written until synthetics are switched on", t.resource, id)}
		}
		if err != nil {
			return &redactedError{msg: fmt.Sprintf("synthetic %s: checking that its check %s is on the page's server: %s", t.resource, id,
				withoutReply(err).Error()), cause: err}
		}
		if check == nil || check.ID != id || check.Name != t.name || (t.folder != "" && !sameFolder(check.FolderID, t.folder)) {
			return &refNotReady{fmt.Sprintf("Synthetic %s: the page's server in organization %s has no check %s with its name and folder; "+
				"a Synthetic whose Config was re-pointed is used once it has synced there, and nothing is written meanwhile", t.resource, org, id)}
		}
	}
	return nil
}

// withServerIDs is desired with each component's server ID, matched by name against current.
func withServerIDs(current, desired []openobserve.StatusPageComponent) []openobserve.StatusPageComponent {
	ids := map[string]string{}
	for _, c := range current {
		if _, seen := ids[c.Name]; !seen {
			ids[c.Name] = c.ID
		}
	}
	want := make([]openobserve.StatusPageComponent, len(desired))
	for i, c := range desired {
		want[i] = c
		want[i].ID = ids[c.Name]
	}
	return want
}

// droppedImages names the images the spec sets that the server did not store, which an open source build ignores.
func droppedImages(b *o2operator.StatusPageBranding, stored *openobserve.StatusPage) []string {
	if b == nil {
		return nil
	}
	var dropped []string
	if b.LogoImage != "" && stored.LogoImg != b.LogoImage {
		dropped = append(dropped, "spec.branding.logoImage")
	}
	if b.FaviconImage != "" && stored.FaviconImg != b.FaviconImage {
		dropped = append(dropped, "spec.branding.faviconImage")
	}
	return dropped
}

// publicURL is where a page with slug is served once its visibility is public or password.
func publicURL(server, slug string) string {
	return strings.TrimRight(server, "/") + "/status/" + slug
}

// forgetStatusPage clears everything recorded about a page that is gone; a page found by name next is another page.
func forgetStatusPage(s *o2operator.OpenObserveStatusPageStatus) {
	s.StatusPageID, s.Slug, s.PublicURL, s.Components, s.ComponentCount, s.PasswordSecret = "", "", "", nil, 0, nil
}

// storedAsWritten reports whether a read matches the components written, each with its kept ID or a new one.
func storedAsWritten(have, want []openobserve.StatusPageComponent) bool {
	if len(have) != len(want) {
		return false
	}
	for i := range want {
		h, w := have[i], want[i]
		if h.Name != w.Name || h.Description != w.Description || !sameCheckIDs(h.CheckIDs, w.CheckIDs) || h.ID == "" || (w.ID != "" && h.ID != w.ID) {
			return false
		}
	}
	return true
}

// sameComponents compares names, descriptions, check IDs and order; IDs are compared only where want has one.
func sameComponents(have, want []openobserve.StatusPageComponent) bool {
	if len(have) != len(want) {
		return false
	}
	for i := range want {
		h, w := have[i], want[i]
		if h.Name != w.Name || h.Description != w.Description || h.ID != w.ID || !sameCheckIDs(h.CheckIDs, w.CheckIDs) {
			return false
		}
	}
	return true
}

// sameCheckIDs compares check ID lists as sets, since the server does not keep their order.
func sameCheckIDs(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func sameSecretVersion(a, b *o2operator.StatusPageSecretVersion) bool {
	return a != nil && b != nil && *a == *b
}

// statusPageBlocked turns a server without status pages into SyntheticsDisabled, and other missing features into their reasons.
func statusPageBlocked(err error) error {
	if openobserve.IsFeatureDisabled(err) {
		return &blocked{o2operator.ReasonSyntheticsDisabled, err.Error()}
	}
	return enterpriseBlocked(err)
}

// statusPageReason is SyntheticsDisabled when the server does not serve status pages, else fallback.
func statusPageReason(err error, fallback string) string {
	if openobserve.IsFeatureDisabled(err) {
		return o2operator.ReasonSyntheticsDisabled
	}
	return fallback
}

// passwordCheckSooner is res, or the next password Secret check when that comes first; the check is spread like a resync.
func passwordCheckSooner(res ctrl.Result) ctrl.Result {
	check := resyncResult(statusPagePasswordCheck)
	if res.RequeueAfter == 0 || check.RequeueAfter < res.RequeueAfter {
		return check
	}
	return res
}

// lastSyncSucceeded reports whether the page's last sync of this generation succeeded, whether or not a drift resync is due.
func lastSyncSucceeded(page *o2operator.OpenObserveStatusPage) bool {
	s := page.Status
	return s.StatusPageID != "" && s.ObservedGeneration == page.Generation && syncedAt(s.Conditions, page.Generation)
}

// statusPageCleanup deletes through one checked connection. Every failure, a server that now refuses the feature included,
// keeps the finalizer unless keepFinalizer releases it: a missing Config or Secret, or a namespace being deleted.
func statusPageCleanup(ctx context.Context, c client.Client, ref o2operator.ConfigReference, obj client.Object, specOrg, what string,
	del func(*openobserve.Client) error) (string, error) {
	left := fmt.Sprintf("the %s of %s/%s", what, obj.GetNamespace(), obj.GetName())
	o2, _, _, err := connectOrg(ctx, c, ref, obj.GetNamespace(), specOrg)
	if err == nil {
		err = del(o2)
	}
	if err == nil || !keepFinalizer(ctx, c, obj, left, err) {
		return "", nil
	}
	return deleteReason(err), err
}

// withoutReply drops the reply text an API error carries after its status, keeping the status; status page and domain
// errors, whose text is fixed, are kept whole.
func withoutReply(err error) error {
	if err == nil {
		return nil
	}
	var fixed *openobserve.StatusPageAPIError
	var redacted *redactedError
	var dropped *openobserve.ReplyDroppedError
	if stderrors.As(err, &fixed) || stderrors.As(err, &redacted) || stderrors.As(err, &dropped) {
		return err
	}
	// A refused redirect's text names the Location the server chose, which may carry tokens.
	if stderrors.Is(err, openobserve.ErrRedirect) {
		return &redactedError{msg: "OpenObserve redirected a request; set the endpoint to the final URL", cause: err}
	}
	if b, ok := err.(*blocked); ok {
		return &blocked{b.reason, replyText.ReplaceAllString(b.msg, "(status $1): the reply is not kept")}
	}
	msg := err.Error()
	if !replyText.MatchString(msg) {
		return err
	}
	return &redactedError{msg: replyText.ReplaceAllString(msg, "(status $1): the reply is not kept"), cause: err}
}
