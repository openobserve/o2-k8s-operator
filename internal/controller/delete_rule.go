package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// leftInOpenObserve is the event reason, and remoteCleanup's reason, of a finalizer released without its delete.
const leftInOpenObserve = "LeftInOpenObserve"

// deleteTemporaryRetry is how often a delete that failed for a reason that may pass is tried again.
const deleteTemporaryRetry = 30 * time.Second

// deleteRefusedRetry is how often a delete OpenObserve refused is tried again; only a person releases that finalizer.
const deleteRefusedRetry = 5 * time.Minute

// inUseRetry is how often a delete refused because the object is in use is tried again; a dependent deleted in the same
// apply usually releases it soon after, and nothing else enqueues an object being deleted.
const inUseRetry = time.Minute

// namespaceDeleteGrace is how long a temporary or in-use delete failure keeps its finalizer in a namespace being deleted.
const namespaceDeleteGrace = 2 * time.Minute

// deletingUpdates passes every update but those of an object already being deleted, so a failed delete's own status
// write never re-queues it ahead of its retry schedule; the update that starts the deletion still passes.
var deletingUpdates = predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
	return e.ObjectNew.GetDeletionTimestamp() == nil || e.ObjectOld.GetDeletionTimestamp() == nil
}}

// finalizerEvents records the Warning a finalizer released without its delete leaves; nil records none.
var finalizerEvents record.EventRecorder

// inUseError is a delete the operator holds back itself because something still uses the object.
type inUseError struct{ msg string }

func (e *inUseError) Error() string { return e.msg }

// SetFinalizerEvents sets the recorder for Warnings about finalizers released without deleting the object in OpenObserve.
func SetFinalizerEvents(rec record.EventRecorder) {
	finalizerEvents = rec
}

// connectionGone reports a connection that can never work again from here: the Config or its credentials Secret is gone.
func connectionGone(err error) bool {
	return configref.IsConfigNotFound(err) || configref.IsSecretNotFound(err)
}

// keepForDelete reports whether a failed connection keeps the finalizer: every failure does but a missing Config or Secret.
func keepForDelete(err error) bool {
	return err != nil && !connectionGone(err)
}

// keepFinalizer reports whether a failed delete keeps obj's finalizer. A missing Config or Secret, or a namespace being
// deleted (after namespaceDeleteGrace for a temporary or in-use error), releases it with a Warning naming left, what stays.
func keepFinalizer(ctx context.Context, c client.Reader, obj client.Object, left string, err error) bool {
	// Events are readable by anyone who may list them, so a reply or a redirect target never goes into one.
	cause := eventCause(err)
	switch {
	case !keepForDelete(err):
		leftBehind(ctx, obj, left, cause.Error())
	case !namespaceDeleting(ctx, c, obj.GetNamespace()):
		return true
	// A dependent deleted with the same namespace usually releases an in-use object soon after.
	case (temporary(err) || inUse(err)) && withinNamespaceGrace(obj, time.Now()):
		return true
	default:
		leftBehind(ctx, obj, left, fmt.Sprintf("namespace %s is being deleted and the delete failed: %v", obj.GetNamespace(), cause))
	}
	return false
}

// inUse reports a delete refused because something still uses the object: a 409, the server's in-use wording, a regex
// pattern or function that streams use, or an inUseError the operator found itself.
func inUse(err error) bool {
	var found *inUseError
	return openobserve.HTTPStatus(err) == http.StatusConflict || openobserve.IsConflictError(err) ||
		openobserve.IsRegexPatternInUse(err) || openobserve.IsFunctionInUse(err) || errors.As(err, &found)
}

// eventCause is err as an event may show it: a typed reply keeps only its status, as some kinds put the body before it.
func eventCause(err error) error {
	var page *openobserve.StatusPageAPIError
	if code := openobserve.HTTPStatus(err); code != 0 && !errors.As(err, &page) {
		return &redactedError{msg: fmt.Sprintf("OpenObserve answered (status %d); the reply is not kept", code), cause: err}
	}
	return withoutReply(err)
}

// leftBehind logs and announces that obj's finalizer goes although left was not deleted from OpenObserve.
func leftBehind(ctx context.Context, obj client.Object, left, cause string) {
	msg := fmt.Sprintf("%s was not deleted from OpenObserve and is left there; delete it in OpenObserve if it is not wanted (%s)", left, cause)
	log.FromContext(ctx).Info("Removing the finalizer without deleting the object", "object", left, "cause", cause)
	if finalizerEvents != nil {
		finalizerEvents.Event(obj, "Warning", leftInOpenObserve, msg)
	}
}

// namespaceDeleting reports whether namespace ns is being deleted; a read that fails counts as not, which keeps the finalizer.
func namespaceDeleting(ctx context.Context, c client.Reader, ns string) bool {
	list := &corev1.NamespaceList{}
	// The operator may list namespaces but get only kube-system, so the one namespace is listed by name.
	if err := c.List(ctx, list, client.MatchingFields{"metadata.name": ns}); err != nil {
		return false
	}
	for _, n := range list.Items {
		if n.Name == ns && n.DeletionTimestamp != nil {
			return true
		}
	}
	return false
}

// withinNamespaceGrace reports whether obj's deletion started less than namespaceDeleteGrace before now.
func withinNamespaceGrace(obj client.Object, now time.Time) bool {
	ts := obj.GetDeletionTimestamp()
	return ts != nil && now.Sub(ts.Time) < namespaceDeleteGrace
}

// temporary reports an error that may pass on its own: a transient read, or a Config or credentials Secret that could not
// be read or is not ready yet.
func temporary(err error) bool {
	return transientRead(err) || configref.IsUnreadable(err) || errors.Is(err, errConfigNotReady)
}

// transientRead reports an error that says nothing about the resources: a timeout, a network failure, a cut-short reply,
// or a 429 or 5xx from Kubernetes or OpenObserve, each recognized by its type or status code, never by its text.
func transientRead(err error) bool {
	if err == nil {
		return false
	}
	if openobserve.IsTemporary(err) {
		return true
	}
	var k8sStatus apierrors.APIStatus
	if errors.As(err, &k8sStatus) && k8sStatus.Status().Code >= 500 {
		return true
	}
	return apierrors.IsTimeout(err) || apierrors.IsServerTimeout(err) || apierrors.IsServiceUnavailable(err) ||
		apierrors.IsTooManyRequests(err) || apierrors.IsInternalError(err) || apierrors.IsUnexpectedServerError(err)
}

// deleteReason is the Ready reason of a delete that failed: DeleteFailed while it may pass, DeleteRefused otherwise.
func deleteReason(err error) string {
	if temporary(err) {
		return "DeleteFailed"
	}
	return "DeleteRefused"
}

// deleteFailure sets Ready to the failed delete err and reports whether that changed it, so the same failure is not
// written again on each retry.
func deleteFailure(conds *[]metav1.Condition, generation int64, err error) (string, bool) {
	msg := "Failed to delete from OpenObserve; the finalizer stays until it is deleted: " + err.Error()
	reason := deleteReason(err)
	if c := meta.FindStatusCondition(*conds, "Ready"); c != nil && c.Status == metav1.ConditionFalse && c.Reason == reason &&
		c.Message == msg && c.ObservedGeneration == generation {
		return msg, false
	}
	meta.SetStatusCondition(conds, metav1.Condition{Type: "Ready", Status: metav1.ConditionFalse, ObservedGeneration: generation,
		Reason: reason, Message: msg, LastTransitionTime: metav1.Now()})
	return msg, true
}

// sameFailure reports whether conds already hold Ready=False with reason and msg for generation, so writing it again
// would only resend the status.
func sameFailure(conds []metav1.Condition, generation int64, reason, msg string) bool {
	c := meta.FindStatusCondition(conds, "Ready")
	return c != nil && c.Status == metav1.ConditionFalse && c.Reason == reason && c.Message == msg && c.ObservedGeneration == generation
}

// inUseFailure sets Ready to reason and msg for a delete refused as in use and reports whether that changed it.
func inUseFailure(conds *[]metav1.Condition, generation int64, reason, msg string) bool {
	if sameFailure(*conds, generation, reason, msg) {
		return false
	}
	meta.SetStatusCondition(conds, metav1.Condition{Type: "Ready", Status: metav1.ConditionFalse, ObservedGeneration: generation,
		Reason: reason, Message: msg, LastTransitionTime: metav1.Now()})
	return true
}

// deleteKept reports a reason under which a kept finalizer is retried on keptResult's schedule rather than the error backoff.
func deleteKept(reason string) bool {
	return reason == "DeleteFailed" || reason == "DeleteRefused"
}

// keptResult is the result of a reconcile that kept a finalizer for err with reason: an in-use refusal is tried again
// within inUseRetry, as a dependent may go any moment, another refusal after deleteRefusedRetry, and the rest after retry.
func keptResult(reason string, err error, retry time.Duration) ctrl.Result {
	switch {
	case inUse(err):
		return ctrl.Result{RequeueAfter: min(retry, inUseRetry)}
	case reason == "DeleteRefused":
		return ctrl.Result{RequeueAfter: deleteRefusedRetry}
	}
	return ctrl.Result{RequeueAfter: retry}
}

// deleteRetry is what a reconcile that keeps the finalizer returns once Ready shows err: a temporary error is tried again
// every deleteTemporaryRetry, as the error backoff grows with earlier failures, and a refusal every deleteRefusedRetry.
func deleteRetry(err error) (ctrl.Result, error) {
	if temporary(err) {
		return ctrl.Result{RequeueAfter: deleteTemporaryRetry}, nil
	}
	return ctrl.Result{RequeueAfter: deleteRefusedRetry}, nil
}
