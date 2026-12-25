package controller

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const patternAssociationFinalizer = "openobserve.ai/streampatternassociation-finalizer"

// StreamPatternAssociationReconciler reconciles an OpenObserveStreamPatternAssociation object
type StreamPatternAssociationReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	Concurrency    int
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=streampatternassociations,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=streampatternassociations/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=streampatternassociations/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=regexpatterns,verbs=get;list;watch
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

// Reconcile applies one regex pattern to one stream field and removes it again when the resource goes.
func (r *StreamPatternAssociationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	a := &o2operator.OpenObserveStreamPatternAssociation{}
	if err := r.Get(ctx, req.NamespacedName, a); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, a, patternAssociationFinalizer, r.dryRunKind(a)); handled {
		return result, err
	}
	if !a.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, a)
	}
	if !controllerutil.ContainsFinalizer(a, patternAssociationFinalizer) {
		controllerutil.AddFinalizer(a, patternAssociationFinalizer)
		if err := r.Update(ctx, a); err != nil {
			return ctrl.Result{}, err
		}
	}

	o2, org, reason, err := connectOrg(ctx, r.Client, a.Spec.ConfigRef, a.Namespace, a.Spec.Org)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, a, reason, err)
	}
	patternID, err := r.patternID(ctx, a, org)
	if b, ok := err.(*blocked); ok {
		readyCondition(&a.Status.Conditions, a.Generation, metav1.ConditionFalse, b.reason, b.msg)
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, r.Status().Update(ctx, a)
	}
	if err != nil {
		return ctrl.Result{RequeueAfter: enterpriseRetry}, r.fail(ctx, a, o2operator.ReasonPatternNotReady, err)
	}
	if a.Status.PatternID == patternID && a.Status.ObservedGeneration == a.Generation && !resyncDue(a.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}

	name, action, err := r.write(ctx, a, o2, org, patternID)
	if b, ok := enterpriseBlocked(err).(*blocked); ok {
		readyCondition(&a.Status.Conditions, a.Generation, metav1.ConditionFalse, b.reason, b.msg)
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, r.Status().Update(ctx, a)
	}
	if isRefNotReady(err) {
		return ctrl.Result{RequeueAfter: enterpriseRetry}, r.fail(ctx, a, o2operator.ReasonStreamNotFound, err)
	}
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, a, o2operator.ReasonSyncFailed, err)
	}
	s := &a.Status
	s.Organization, s.StreamName, s.StreamType, s.Field, s.PatternID, s.PatternName = org, a.Spec.StreamName, streamTypeOf(a), a.Spec.Field, patternID, name
	s.ObservedGeneration = a.Generation
	s.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&s.Conditions, a.Generation, metav1.ConditionTrue, action,
		fmt.Sprintf("pattern %s applies %s to field %q of %s stream %q", patternID, a.Spec.Policy, a.Spec.Field, streamTypeOf(a), a.Spec.StreamName))
	if err := r.Status().Update(ctx, a); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Stream pattern association synced", "stream", a.Spec.StreamName, "field", a.Spec.Field, "patternID", patternID, "action", action)
	return resyncResult(r.ResyncInterval), nil
}

// patternID resolves patternRef to the RegexPattern's ID, or returns patternId.
func (r *StreamPatternAssociationReconciler) patternID(ctx context.Context, a *o2operator.OpenObserveStreamPatternAssociation, org string) (string, error) {
	if a.Spec.PatternRef == "" {
		return a.Spec.PatternID, nil
	}
	p := &o2operator.OpenObserveRegexPattern{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: a.Namespace, Name: a.Spec.PatternRef}, p); err != nil {
		if errors.IsNotFound(err) {
			return "", &refNotReady{fmt.Sprintf("RegexPattern %s does not exist in namespace %s", a.Spec.PatternRef, a.Namespace)}
		}
		return "", err
	}
	if err := referenceBlocked("RegexPattern "+a.Spec.PatternRef, p.Status.Conditions); err != nil && p.Status.PatternID == "" {
		return "", err
	}
	if p.Status.PatternID == "" || !p.DeletionTimestamp.IsZero() {
		return "", &refNotReady{fmt.Sprintf("RegexPattern %s is not synced to OpenObserve yet", a.Spec.PatternRef)}
	}
	if p.Status.Organization != "" && p.Status.Organization != org {
		return "", fmt.Errorf("RegexPattern %s is in organization %s, not %s", a.Spec.PatternRef, p.Status.Organization, org)
	}
	return p.Status.PatternID, nil
}

// write moves the association off what it last applied when that changed, then adds or edits it; it returns the pattern's name.
func (r *StreamPatternAssociationReconciler) write(ctx context.Context, a *o2operator.OpenObserveStreamPatternAssociation, o2 *openobserve.Client, org, patternID string) (string, string, error) {
	pattern, err := o2.GetRegexPattern(ctx, org, patternID)
	if err != nil {
		return "", "", err
	}
	if pattern == nil {
		return "", "", &blocked{o2operator.ReasonPatternNotFound, fmt.Sprintf("regex pattern %s does not exist in organization %s", patternID, org)}
	}
	s := a.Status
	if s.PatternID != "" && (s.PatternID != patternID || s.StreamName != a.Spec.StreamName || s.StreamType != streamTypeOf(a) || s.Field != a.Spec.Field) {
		if err := removeAssociation(ctx, o2, org, s.StreamType, s.StreamName, s.Field, s.PatternID); err != nil {
			return "", "", err
		}
		a.Status.PatternID = ""
	}
	list, found, err := o2.GetStreamPatternAssociations(ctx, org, streamTypeOf(a), a.Spec.StreamName)
	if err != nil {
		return "", "", err
	}
	if !found {
		return "", "", &refNotReady{fmt.Sprintf("%s stream %q does not exist yet; create it with a Stream resource or ingest into it", streamTypeOf(a), a.Spec.StreamName)}
	}
	want := openobserve.PatternAssociation{Field: a.Spec.Field, PatternName: pattern.Name, Description: pattern.Description,
		Pattern: pattern.Pattern, PatternID: patternID, Policy: a.Spec.Policy, ApplyAt: orDefault(a.Spec.ApplyAt, "AtIngestion")}
	existing := findAssociation(list, a.Spec.Field, patternID)
	action := o2operator.ReasonUpdated
	switch {
	case existing == nil:
		action = o2operator.ReasonCreated
		err = o2.UpdateStreamPatternAssociations(ctx, org, streamTypeOf(a), a.Spec.StreamName, patternID, []openobserve.PatternAssociation{want}, nil)
	case a.Status.PatternID == "" && !a.Spec.Adopt:
		return "", "", &blocked{o2operator.ReasonAssociationExists, fmt.Sprintf("pattern %s is already applied to field %q of %s stream %q; set spec.adopt: true to manage it",
			patternID, a.Spec.Field, streamTypeOf(a), a.Spec.StreamName)}
	case existing.Policy != want.Policy || existing.ApplyAt != want.ApplyAt:
		if a.Status.PatternID == "" {
			action = o2operator.ReasonAdopted
		}
		// The server tells an edit from a duplicate by a remove of the old association with the add of the new one.
		err = o2.UpdateStreamPatternAssociations(ctx, org, streamTypeOf(a), a.Spec.StreamName, patternID, []openobserve.PatternAssociation{want}, []openobserve.PatternAssociation{*existing})
	case a.Status.PatternID == "":
		action = o2operator.ReasonAdopted
	}
	return pattern.Name, action, err
}

// finalize removes the association from the stream it was last applied to.
func (r *StreamPatternAssociationReconciler) finalize(ctx context.Context, a *o2operator.OpenObserveStreamPatternAssociation) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(a, patternAssociationFinalizer) {
		return ctrl.Result{}, nil
	}
	if s := a.Status; s.PatternID != "" {
		reason, err := remoteDelete(ctx, r.Client, a.Spec.ConfigRef, a, a.Spec.Org, "stream pattern association", func(o2 *openobserve.Client) error {
			return removeAssociation(ctx, o2, s.Organization, s.StreamType, s.StreamName, s.Field, s.PatternID)
		})
		if err != nil {
			return keptResult(reason, err, enterpriseRetry), r.fail(ctx, a, reason, err)
		}
	}
	controllerutil.RemoveFinalizer(a, patternAssociationFinalizer)
	return ctrl.Result{}, r.Update(ctx, a)
}

// removeAssociation removes field's association with patternID from a stream; a missing stream or association needs nothing.
func removeAssociation(ctx context.Context, o2 *openobserve.Client, org, streamType, stream, field, patternID string) error {
	list, found, err := o2.GetStreamPatternAssociations(ctx, org, streamType, stream)
	if err != nil || !found {
		return err
	}
	existing := findAssociation(list, field, patternID)
	if existing == nil {
		return nil
	}
	return o2.UpdateStreamPatternAssociations(ctx, org, streamType, stream, patternID, nil, []openobserve.PatternAssociation{*existing})
}

func findAssociation(list []openobserve.PatternAssociation, field, patternID string) *openobserve.PatternAssociation {
	for i := range list {
		if list[i].Field == field && list[i].PatternID == patternID {
			return &list[i]
		}
	}
	return nil
}

func streamTypeOf(a *o2operator.OpenObserveStreamPatternAssociation) string {
	return orDefault(a.Spec.StreamType, "logs")
}

// fail records Ready=False and returns err for a retry, or nil when the reconcile retries on its own schedule.
func (r *StreamPatternAssociationReconciler) fail(ctx context.Context, a *o2operator.OpenObserveStreamPatternAssociation, reason string, err error) error {
	// A deleting object's same failure is not written again, so a kept finalizer does not rewrite it on each retry.
	if readyCondition(&a.Status.Conditions, a.Generation, metav1.ConditionFalse, reason, err.Error()) || a.DeletionTimestamp.IsZero() {
		if updateErr := r.Status().Update(ctx, a); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	if isRefNotReady(err) || deleteKept(reason) {
		return nil
	}
	return err
}

// associationsReferencing maps a RegexPattern to the associations in its namespace that name it by patternRef.
func (r *StreamPatternAssociationReconciler) associationsReferencing(ctx context.Context, obj client.Object) []reconcile.Request {
	list := &o2operator.OpenObserveStreamPatternAssociationList{}
	err := r.List(ctx, list, client.InNamespace(obj.GetNamespace()))
	var names []types.NamespacedName
	for _, a := range list.Items {
		if a.Spec.PatternRef == obj.GetName() {
			names = append(names, types.NamespacedName{Namespace: a.Namespace, Name: a.Name})
		}
	}
	return requestsFor(ctx, err, names)
}

// SetupWithManager sets up the controller with the Manager
func (r *StreamPatternAssociationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveStreamPatternAssociation{}).
		Watches(&o2operator.OpenObserveRegexPattern{}, handler.EnqueueRequestsFromMapFunc(r.associationsReferencing)).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency}).
		Complete(r)
}
