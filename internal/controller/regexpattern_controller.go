package controller

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const regexPatternFinalizer = "openobserve.ai/regexpattern-finalizer"

// RegexPatternReconciler reconciles an OpenObserveRegexPattern object
type RegexPatternReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	Concurrency    int
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=regexpatterns,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=regexpatterns/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=regexpatterns/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

// Reconcile creates, updates and deletes the regex pattern a RegexPattern resource declares.
func (r *RegexPatternReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	p := &o2operator.OpenObserveRegexPattern{}
	if err := r.Get(ctx, req.NamespacedName, p); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, p, regexPatternFinalizer, r.dryRunKind(p)); handled {
		return result, err
	}
	if !p.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, p)
	}
	if !controllerutil.ContainsFinalizer(p, regexPatternFinalizer) {
		controllerutil.AddFinalizer(p, regexPatternFinalizer)
		if err := r.Update(ctx, p); err != nil {
			return ctrl.Result{}, err
		}
	}

	o2, org, reason, err := connectOrg(ctx, r.Client, p.Spec.ConfigRef, p.Namespace, p.Spec.Org)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, p, reason, err)
	}
	if p.Status.PatternID != "" && p.Status.ObservedGeneration == p.Generation && !resyncDue(p.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}

	id, action, err := r.write(ctx, p, o2, org)
	if b, ok := enterpriseBlocked(err).(*blocked); ok {
		readyCondition(&p.Status.Conditions, p.Generation, metav1.ConditionFalse, b.reason, b.msg)
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, r.Status().Update(ctx, p)
	}
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, p, o2operator.ReasonSyncFailed, err)
	}
	p.Status.PatternID, p.Status.Organization = id, org
	p.Status.ObservedGeneration = p.Generation
	p.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&p.Status.Conditions, p.Generation, metav1.ConditionTrue, action, fmt.Sprintf("regex pattern %q synced as %s", p.Spec.Name, id))
	if err := r.Status().Update(ctx, p); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Regex pattern synced", "name", p.Spec.Name, "patternID", id, "action", action)
	return resyncResult(r.ResyncInterval), nil
}

// write creates, adopts or updates the pattern and returns its ID and the action taken.
func (r *RegexPatternReconciler) write(ctx context.Context, p *o2operator.OpenObserveRegexPattern, o2 *openobserve.Client, org string) (string, string, error) {
	id, action := p.Status.PatternID, o2operator.ReasonUpdated
	var current *openobserve.RegexPattern
	var err error
	if id == "" {
		if current, err = o2.FindRegexPattern(ctx, org, p.Spec.Name); err != nil {
			return "", "", err
		}
		if current != nil && !p.Spec.Adopt {
			return "", "", &blocked{o2operator.ReasonRegexPatternExists,
				fmt.Sprintf("a regex pattern named %q already exists; set spec.adopt: true to manage it", p.Spec.Name)}
		}
		if current != nil {
			action = o2operator.ReasonAdopted
		}
	} else if current, err = o2.GetRegexPattern(ctx, org, id); err != nil {
		return "", "", err
	}
	if current == nil {
		created, err := o2.CreateRegexPattern(ctx, org, p.Spec.Name, p.Spec.Description, p.Spec.Pattern)
		if err != nil {
			return "", "", err
		}
		return created.ID, o2operator.ReasonCreated, nil
	}
	if current.Pattern != p.Spec.Pattern {
		want := *current
		want.Pattern = p.Spec.Pattern
		if err := o2.UpdateRegexPattern(ctx, org, &want); err != nil {
			return "", "", err
		}
	}
	return current.ID, action, nil
}

// finalize deletes the pattern; the server refuses while a stream field still uses it, so the resource waits.
func (r *RegexPatternReconciler) finalize(ctx context.Context, p *o2operator.OpenObserveRegexPattern) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(p, regexPatternFinalizer) {
		return ctrl.Result{}, nil
	}
	if p.Status.PatternID != "" {
		reason, err := remoteDelete(ctx, r.Client, p.Spec.ConfigRef, p, p.Spec.Org, "regex pattern", func(o2 *openobserve.Client) error {
			return o2.DeleteRegexPattern(ctx, p.Status.Organization, p.Status.PatternID)
		})
		if err != nil {
			if openobserve.IsRegexPatternInUse(err) {
				reason = o2operator.ReasonPatternInUse
			}
			return keptResult(reason, err, enterpriseRetry), r.fail(ctx, p, reason, err)
		}
	}
	controllerutil.RemoveFinalizer(p, regexPatternFinalizer)
	return ctrl.Result{}, r.Update(ctx, p)
}

// fail records Ready=False and returns err for a retry, or nil when the reconcile retries on its own schedule.
func (r *RegexPatternReconciler) fail(ctx context.Context, p *o2operator.OpenObserveRegexPattern, reason string, err error) error {
	// A deleting object's same failure is not written again, so a kept finalizer does not rewrite it on each retry.
	if readyCondition(&p.Status.Conditions, p.Generation, metav1.ConditionFalse, reason, err.Error()) || p.DeletionTimestamp.IsZero() {
		if updateErr := r.Status().Update(ctx, p); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	if deleteKept(reason) || reason == o2operator.ReasonPatternInUse {
		return nil
	}
	return err
}

// SetupWithManager sets up the controller with the Manager
func (r *RegexPatternReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveRegexPattern{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency}).
		Complete(r)
}
