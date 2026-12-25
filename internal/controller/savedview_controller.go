package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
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

const savedViewFinalizer = "openobserve.ai/savedview-finalizer"

// savedViewRetry is how long a view that cannot be managed or deleted yet waits before the next attempt.
const savedViewRetry = time.Minute

// SavedViewReconciler reconciles an OpenObserveSavedView object
type SavedViewReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	Concurrency    int
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=savedviews,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=savedviews/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=savedviews/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

// Reconcile creates, updates and deletes the OpenObserve saved view a SavedView resource declares.
func (r *SavedViewReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	view := &o2operator.OpenObserveSavedView{}
	if err := r.Get(ctx, req.NamespacedName, view); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, view, savedViewFinalizer, r.dryRunKind(view)); handled {
		return result, err
	}
	if !view.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, view)
	}
	if !controllerutil.ContainsFinalizer(view, savedViewFinalizer) {
		controllerutil.AddFinalizer(view, savedViewFinalizer)
		if err := r.Update(ctx, view); err != nil {
			return ctrl.Result{}, err
		}
	}

	c, org, reason, err := r.connect(ctx, view)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, view, reason, err)
	}
	if view.Status.ViewID != "" && view.Status.ObservedGeneration == view.Generation && !resyncDue(view.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}

	s := view.Spec
	viewType := savedViewType(view)
	viewID := view.Status.ViewID
	if viewID == "" {
		existing, err := c.FindSavedView(ctx, org, viewType, s.Name)
		if err != nil {
			return ctrl.Result{}, r.fail(ctx, view, o2operator.ReasonLookupFailed, err)
		}
		if existing != nil {
			if !s.Adopt {
				msg := fmt.Sprintf("a %s saved view named %q already exists in OpenObserve; set spec.adopt: true to manage it", viewType, existing.ViewName)
				r.setCondition(view, metav1.ConditionFalse, o2operator.ReasonSavedViewExists, msg)
				return ctrl.Result{RequeueAfter: 5 * savedViewRetry}, r.Status().Update(ctx, view)
			}
			viewID = existing.ViewID
		}
	}
	saved, err := c.SaveSavedView(ctx, org, viewID, viewType, s.Name, s.Data.Raw)
	if err != nil && viewID != "" && openobserve.IsSavedViewMissing(err) {
		// Deleted outside the operator; create it again under the same name.
		saved, err = c.SaveSavedView(ctx, org, "", viewType, s.Name, s.Data.Raw)
	}
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, view, o2operator.ReasonSyncFailed, err)
	}

	view.Status.ViewID = saved
	view.Status.Organization = org
	view.Status.ObservedGeneration = view.Generation
	view.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	r.setCondition(view, metav1.ConditionTrue, o2operator.ReasonSynced, fmt.Sprintf("%s saved view %q synced as %s", viewType, s.Name, saved))
	if err := r.Status().Update(ctx, view); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Saved view synced", "type", viewType, "name", s.Name, "viewID", saved)
	return resyncResult(r.ResyncInterval), nil
}

// finalize deletes the saved view from OpenObserve before the resource goes.
func (r *SavedViewReconciler) finalize(ctx context.Context, view *o2operator.OpenObserveSavedView) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(view, savedViewFinalizer) {
		return ctrl.Result{}, nil
	}
	if view.Status.ViewID != "" {
		c, org, _, err := r.connect(ctx, view)
		switch {
		case err != nil && keepFinalizer(ctx, r.Client, view, fmt.Sprintf("saved view %s in organization %s", view.Status.ViewID, view.Status.Organization), err):
			return keptResult(deleteReason(err), err, savedViewRetry), r.fail(ctx, view, deleteReason(err), err)
		case err != nil:
			// keepFinalizer announced what is left in OpenObserve.
		default:
			if view.Status.Organization != "" {
				org = view.Status.Organization
			}
			if err := c.DeleteSavedView(ctx, org, view.Status.ViewID); err != nil && keepFinalizer(ctx, r.Client, view, "saved view "+view.Status.ViewID, err) {
				return keptResult(deleteReason(err), err, savedViewRetry), r.fail(ctx, view, deleteReason(err), err)
			}
		}
	}
	controllerutil.RemoveFinalizer(view, savedViewFinalizer)
	return ctrl.Result{}, r.Update(ctx, view)
}

// connect resolves the Config, client and organization; the reason names what failed.
func (r *SavedViewReconciler) connect(ctx context.Context, view *o2operator.OpenObserveSavedView) (*openobserve.Client, string, string, error) {
	config, err := resolveReadyConfig(ctx, r.Client, view.Spec.ConfigRef, view.Namespace)
	if err != nil {
		return nil, "", configErrorReason(err), err
	}
	c, err := newClientFromConfig(ctx, r.Client, config)
	if err != nil {
		return nil, "", credentialsReason(err, o2operator.ReasonClientError), err
	}
	orgName := view.Spec.Org
	if orgName == "" {
		orgName = config.Spec.Organization
	}
	org, err := c.ResolveOrgIdentifier(ctx, orgName)
	if err != nil {
		return nil, "", o2operator.ReasonOrgResolveFailed, err
	}
	return c, org, "", nil
}

// fail records a Ready=False condition and returns err for a retry.
func (r *SavedViewReconciler) fail(ctx context.Context, view *o2operator.OpenObserveSavedView, reason string, err error) error {
	msg := strings.TrimSpace(err.Error())
	// A deleting object's same failure is not written again, so a kept finalizer does not rewrite it on each retry.
	same := !view.DeletionTimestamp.IsZero() && sameFailure(view.Status.Conditions, view.Generation, reason, msg)
	r.setCondition(view, metav1.ConditionFalse, reason, msg)
	if !same {
		if updateErr := r.Status().Update(ctx, view); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	if deleteKept(reason) {
		return nil
	}
	return err
}

func (r *SavedViewReconciler) setCondition(view *o2operator.OpenObserveSavedView, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&view.Status.Conditions, metav1.Condition{
		Type: "Ready", Status: status, ObservedGeneration: view.Generation,
		LastTransitionTime: metav1.Now(), Reason: reason, Message: message,
	})
}

// savedViewType is the spec's view type; the CRD defaults it, objects built in code may leave it empty.
func savedViewType(view *o2operator.OpenObserveSavedView) string {
	if view.Spec.ViewType == "" {
		return "logs"
	}
	return view.Spec.ViewType
}

// SetupWithManager sets up the controller with the Manager
func (r *SavedViewReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveSavedView{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency}).
		Complete(r)
}
