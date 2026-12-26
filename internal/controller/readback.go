package controller

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// readbackPass is how long one list of a kind in an organization answers every resource that reads it.
const readbackPass = 30 * time.Second

// readbackRetry is how soon a failed read, or one that did not find the resource, is tried again; above readbackPass,
// so the retry never gets the same cached list.
const readbackRetry = time.Minute

// readbackForgetAfter bounds the memory of read times; a resource not reconciled for this long reads on its next sync.
const readbackForgetAfter = 24 * time.Hour

// Readback reads the live state of Alerts, SLOs and Streams into their status and the Healthy condition.
type Readback struct {
	// Enabled is STATUS_READBACK_ENABLED; off, the controllers remove Healthy and the live fields
	Enabled bool
	// Interval is STATUS_READBACK_INTERVAL_SECONDS: each resource reads at most this often; 0 reads on every successful sync
	Interval time.Duration
	// Reader reads the resource past the informer cache right before a write, which lags the sync's own; nil uses the client
	Reader client.Reader

	mu sync.Mutex
	// next is when each resource reads again; a resource without an entry reads on its next successful sync
	next  map[string]time.Time
	lists map[string]*readbackList
	// targets is the server object each resource's live fields describe, to clear them when it changes
	targets map[string]string
	// accounts numbers each endpoint and credential seen, so lists are cached per account
	accounts map[readbackAccount]int
}

// NewReadback is the read-back every controller that has one shares.
func NewReadback(enabled bool, interval time.Duration) *Readback {
	return &Readback{Enabled: enabled, Interval: interval}
}

// on reports whether obj reads back: the operator's switch is on and the resource does not opt out.
func (rb *Readback) on(obj client.Object) bool {
	v := strings.TrimSpace(obj.GetAnnotations()[o2operator.StatusReadbackAnnotation])
	return rb != nil && rb.Enabled && !strings.EqualFold(v, "false")
}

// stopped reports whether obj gets no read-back now: off, opted out, not Enforce, or its last sync did not succeed.
func (rb *Readback) stopped(obj liveObject) bool {
	policy := obj.ManagementPolicyOf()
	conds, _ := obj.PlanStatus()
	return !rb.on(obj) || o2operator.IsDryRun(policy) || policy == o2operator.ManagementPolicyObserve ||
		!meta.IsStatusConditionTrue(*conds, "Ready")
}

// due reports whether the resource's next read has come.
func (rb *Readback) due(uid string) bool {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	next, ok := rb.next[uid]
	return !ok || !time.Now().Before(next)
}

// schedule sets the resource's next read after d from now; d of 0 or less reads on its next successful sync.
func (rb *Readback) schedule(uid string, d time.Duration) {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	if rb.next == nil {
		rb.next = map[string]time.Time{}
	}
	now := time.Now()
	if len(rb.next) > 4096 {
		for k, at := range rb.next {
			if now.Sub(at) > readbackForgetAfter {
				delete(rb.next, k)
			}
		}
	}
	if d <= 0 {
		delete(rb.next, uid)
		return
	}
	rb.next[uid] = now.Add(d)
}

// targetChanged records the server object obj now describes and reports whether its live fields came from another.
func (rb *Readback) targetChanged(obj client.Object, k liveKind) bool {
	if k.target == nil {
		return false
	}
	target := k.target()
	rb.mu.Lock()
	defer rb.mu.Unlock()
	if rb.targets == nil {
		rb.targets = map[string]string{}
	}
	id := liveID(obj)
	old, seen := rb.targets[id]
	rb.targets[id] = target
	return seen && old != target
}

// forget drops the resource's next read, so its next successful sync reads again.
func (rb *Readback) forget(uid string) {
	if rb == nil {
		return
	}
	rb.schedule(uid, 0)
}

// requeue shortens res to the resource's next read when that comes sooner than res's own requeue.
func (rb *Readback) requeue(res ctrl.Result, uid string) ctrl.Result {
	rb.mu.Lock()
	next, ok := rb.next[uid]
	rb.mu.Unlock()
	if !ok {
		return res
	}
	d := max(time.Until(next), time.Second)
	if res.RequeueAfter == 0 || d < res.RequeueAfter {
		res.RequeueAfter = d
	}
	return res
}

// retryAfter is how soon a read without an answer for the resource is tried again, never later than the interval.
func (rb *Readback) retryAfter() time.Duration {
	if rb.Interval > 0 && rb.Interval < readbackRetry {
		return rb.Interval
	}
	return readbackRetry
}

// clearStopped removes Healthy and the live fields of a resource whose read-back stopped, so they never go stale; it
// runs first in each reconcile and reports, with the result to return, when its own status write failed.
func (rb *Readback) clearStopped(ctx context.Context, c client.Client, obj liveObject, k liveKind) (bool, ctrl.Result, error) {
	if !obj.GetDeletionTimestamp().IsZero() || !rb.stopped(obj) {
		return false, ctrl.Result{}, nil
	}
	rb.forget(liveKey(obj, k))
	if rb != nil {
		rb.mu.Lock()
		delete(rb.targets, liveID(obj))
		rb.mu.Unlock()
	}
	conds, _ := obj.PlanStatus()
	before := liveSnapshot(conds, k)
	k.clear()
	meta.RemoveStatusCondition(conds, o2operator.ConditionHealthy)
	if equality.Semantic.DeepEqual(before, liveSnapshot(conds, k)) {
		return false, ctrl.Result{}, nil
	}
	err := c.Status().Update(ctx, obj)
	switch {
	case err == nil:
		return false, ctrl.Result{}, nil
	case apierrors.IsConflict(err):
		return true, ctrl.Result{RequeueAfter: time.Second}, nil
	}
	return true, ctrl.Result{}, err
}

// readBack runs after a successful Enforce sync: it never writes to OpenObserve and never changes Ready, and it writes
// status only when a live field or Healthy changed. It returns res, shortened to the next read when that comes sooner.
func (rb *Readback) readBack(ctx context.Context, c client.Client, obj liveObject, o2 *openobserve.Client, k liveKind, res ctrl.Result) (ctrl.Result, error) {
	if rb.stopped(obj) || o2 == nil {
		return res, nil
	}
	conds, _ := obj.PlanStatus()
	uid := liveKey(obj, k)
	before := liveSnapshot(conds, k)
	if rb.targetChanged(obj, k) {
		// The live fields describe the server object this resource had before, such as an alert recreated elsewhere.
		k.clear()
		setHealthy(conds, obj.GetGeneration(), metav1.ConditionUnknown, o2operator.ReasonStatusUnavailable,
			"The object in OpenObserve changed; its live status is read in the next pass")
	}
	if !rb.due(uid) {
		return rb.requeue(res, uid), nil
	}
	settled, err := k.read(ctx, o2.ReadOnly())
	var deferred *deferredRead
	if errors.As(err, &deferred) {
		rb.schedule(uid, deferred.wait)
		if equality.Semantic.DeepEqual(before, liveSnapshot(conds, k)) {
			return rb.requeue(res, uid), nil
		}
		return writeLiveStatus(ctx, c, rb, obj, k, uid, rb.requeue(res, uid))
	}
	if err != nil {
		log.FromContext(ctx).Info("Status read-back failed; Ready is unchanged", "error", err.Error())
		setHealthy(conds, obj.GetGeneration(), metav1.ConditionUnknown, o2operator.ReasonReadbackFailed,
			"The live status could not be read from OpenObserve: "+withoutReply(err).Error())
	}
	if err != nil || !settled {
		rb.schedule(uid, rb.retryAfter())
	} else {
		rb.schedule(uid, rb.Interval)
	}
	if equality.Semantic.DeepEqual(before, liveSnapshot(conds, k)) {
		return rb.requeue(res, uid), nil
	}
	return writeLiveStatus(ctx, c, rb, obj, k, uid, rb.requeue(res, uid))
}

// readbackAccount is the endpoint and credentials one OpenObserve client uses.
type readbackAccount struct {
	endpoint, username, password, token string
}

// readbackList is one cached list call; its lock makes concurrent reconciles share a single request.
type readbackList struct {
	mu  sync.Mutex
	at  time.Time
	val any
	err error
}

// liveObject is a resource with a status read-back.
type liveObject interface {
	client.Object
	o2operator.PlannedObject
}

// liveKind is one kind's read-back of one resource, working on the resource in memory.
type liveKind struct {
	// fields copies the live status fields, to tell whether a read changed anything
	fields func() any
	// clear removes the live status fields
	clear func()
	// copyTo sets dst's live status fields to the resource's, for a write onto a fresh read of it
	copyTo func(dst liveObject)
	// target names the server object the live fields describe; another one is read at once, not on the old schedule
	target func() string
	// read lists the live state through a read-only client and sets the live fields and Healthy; false means the list
	// had no answer for this resource, which is read again soon
	read func(ctx context.Context, ro *openobserve.Client) (bool, error)
}

// liveSnapshot copies the live fields and Healthy, to tell whether a read changed anything.
func liveSnapshot(conds *[]metav1.Condition, k liveKind) []any {
	var healthy *metav1.Condition
	if h := meta.FindStatusCondition(*conds, o2operator.ConditionHealthy); h != nil {
		healthy = h.DeepCopy()
	}
	return []any{k.fields(), healthy}
}

// cachedList returns the list under key fetched within readbackPass, or fetches it, so N resources cost one call per
// pass. A cached list from before notBefore is not used: the read is deferred to the next pass, so none is judged by a
// list older than its own last sync.
func cachedList[T any](rb *Readback, key string, notBefore time.Time, fetch func() (T, error)) (T, error) {
	rb.mu.Lock()
	if rb.lists == nil {
		rb.lists = map[string]*readbackList{}
	}
	now := time.Now()
	for k, l := range rb.lists {
		// A zero time is an entry another reconcile has just created and not filled yet.
		if k != key && l.mu.TryLock() {
			if !l.at.IsZero() && now.Sub(l.at) > 4*readbackPass {
				delete(rb.lists, k)
			}
			l.mu.Unlock()
		}
	}
	l := rb.lists[key]
	if l == nil {
		l = &readbackList{}
		rb.lists[key] = l
	}
	rb.mu.Unlock()

	l.mu.Lock()
	defer l.mu.Unlock()
	var zero T
	switch {
	case l.at.IsZero() || time.Since(l.at) >= readbackPass:
		l.val, l.err = fetch()
		l.at = time.Now()
	case l.at.Before(notBefore):
		// Refetching here would cost one call per resource after every resync; the next pass serves them all.
		return zero, &deferredRead{wait: time.Until(l.at.Add(readbackPass)) + time.Second}
	}
	v, _ := l.val.(T)
	return v, l.err
}

// deferredRead is a read put off to the next pass because the cached list predates the resource's last sync.
type deferredRead struct {
	wait time.Duration
}

func (d *deferredRead) Error() string { return "the cached list predates the last sync" }

// listNotBefore is the time a cached list must not predate to describe a resource last synced at lastSync: the next
// whole second, since the stored sync time is cut to the second.
func listNotBefore(lastSync *metav1.Time) time.Time {
	if lastSync == nil {
		return time.Time{}
	}
	return lastSync.Add(time.Second)
}

// listKey names one kind's list in one organization as one account sees it, by an opaque number given to the account
// on first use, so different accounts never share a list and nothing is derived from the credentials.
func (rb *Readback) listKey(c *openobserve.Client, org, kind string) string {
	account := readbackAccount{openobserve.CanonicalEndpoint(c.BaseURL), c.Username, c.Password, c.Token}
	rb.mu.Lock()
	defer rb.mu.Unlock()
	if rb.accounts == nil {
		rb.accounts = map[readbackAccount]int{}
	}
	id, ok := rb.accounts[account]
	if !ok {
		id = len(rb.accounts) + 1
		rb.accounts[account] = id
	}
	return strconv.Itoa(id) + "/" + org + "/" + kind
}

// writeLiveStatus writes only the live fields and Healthy onto a fresh read of the resource, so a stale copy in
// memory never writes its metadata or status back, and a read-back stopped meanwhile (an opt-out) writes nothing.
func writeLiveStatus(ctx context.Context, c client.Client, rb *Readback, obj liveObject, k liveKind, key string, res ctrl.Result) (ctrl.Result, error) {
	var reader client.Reader = c
	if rb != nil && rb.Reader != nil {
		reader = rb.Reader
	}
	fresh := obj.DeepCopyObject().(liveObject)
	err := reader.Get(ctx, client.ObjectKeyFromObject(obj), fresh)
	if err == nil && (fresh.GetUID() != obj.GetUID() || rb.stopped(fresh)) {
		rb.forget(key)
		return res, nil
	}
	if err == nil {
		k.copyTo(fresh)
		src, _ := obj.PlanStatus()
		dst, _ := fresh.PlanStatus()
		if h := meta.FindStatusCondition(*src, o2operator.ConditionHealthy); h != nil {
			meta.SetStatusCondition(dst, *h)
		} else {
			meta.RemoveStatusCondition(dst, o2operator.ConditionHealthy)
		}
		err = c.Status().Update(ctx, fresh)
	}
	if err == nil {
		return res, nil
	}
	rb.forget(key)
	switch {
	case apierrors.IsNotFound(err):
		return res, nil
	case apierrors.IsConflict(err):
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	return res, err
}

// liveKey names a resource and the server object it describes in the read times, so a resource whose target changed,
// such as an alert recreated in another organization, is due again without waiting for its old schedule.
func liveKey(obj client.Object, k liveKind) string {
	id := liveID(obj)
	if k.target != nil {
		id += "|" + k.target()
	}
	return id
}

// liveID names a resource: its UID, or its namespace and name before it has one.
func liveID(obj client.Object) string {
	if uid := obj.GetUID(); uid != "" {
		return string(uid)
	}
	return obj.GetNamespace() + "/" + obj.GetName()
}

// setHealthy sets the Healthy condition, keeping its transition time while its status stays the same.
func setHealthy(conds *[]metav1.Condition, generation int64, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(conds, metav1.Condition{Type: o2operator.ConditionHealthy, Status: status, ObservedGeneration: generation,
		LastTransitionTime: metav1.Now(), Reason: reason, Message: message})
}
