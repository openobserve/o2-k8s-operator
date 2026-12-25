package controller

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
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

const compositeAlertFinalizer = "openobserve.ai/compositealert-finalizer"

// compositeRetry is how long a composite waits for its children, or before retrying a delete.
const compositeRetry = 30 * time.Second

// CompositeAlertReconciler reconciles an OpenObserveCompositeAlert object
type CompositeAlertReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	Concurrency    int
	ResyncInterval time.Duration
}

// compositeTarget is the resolved desired state of one composite.
type compositeTarget struct {
	client   *openobserve.Client
	org      string
	folderID string
	children []o2operator.CompositeAlertChildStatus
	body     openobserve.CompositeAlertWrite
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=compositealerts,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=compositealerts/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=compositealerts/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=alerts,verbs=get;list;watch
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

// Reconcile creates, updates and deletes the composite alert a CompositeAlert resource declares.
func (r *CompositeAlertReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	ca := &o2operator.OpenObserveCompositeAlert{}
	if err := r.Get(ctx, req.NamespacedName, ca); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, ca, compositeAlertFinalizer, r.dryRunKind(ca)); handled {
		return result, err
	}
	if !ca.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, ca)
	}
	if !controllerutil.ContainsFinalizer(ca, compositeAlertFinalizer) {
		controllerutil.AddFinalizer(ca, compositeAlertFinalizer)
		if err := r.Update(ctx, ca); err != nil {
			return ctrl.Result{}, err
		}
	}

	o2, org, reason, err := connectOrg(ctx, r.Client, ca.Spec.ConfigRef, ca.Namespace, ca.Spec.Org)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, ca, reason, err)
	}
	t, err := r.target(ctx, ca, o2, org)
	if isRefNotReady(err) {
		return ctrl.Result{RequeueAfter: compositeRetry}, r.fail(ctx, ca, o2operator.ReasonChildNotReady, err)
	}
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, ca, o2operator.ReasonInvalidSpec, err)
	}
	if ca.Status.AlertID != "" && ca.Status.ObservedGeneration == ca.Generation && sameChildren(ca.Status.Children, t.children) &&
		!resyncDue(ca.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}
	if res, err := r.validate(ctx, ca, t); err != nil || !res.IsZero() {
		return res, err
	}
	if t.folderID, err = resolveFolderID(o2, org, "alerts", ca.Spec.FolderName, ca.Spec.FolderID); err != nil {
		return ctrl.Result{}, r.fail(ctx, ca, o2operator.ReasonFolderError, err)
	}

	id, action, err := r.write(ctx, ca, t)
	if b, ok := err.(*blocked); ok {
		readyCondition(&ca.Status.Conditions, ca.Generation, metav1.ConditionFalse, b.reason, b.msg)
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, r.Status().Update(ctx, ca)
	}
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, ca, o2operator.ReasonSyncFailed, err)
	}
	ca.Status.AlertID, ca.Status.Organization, ca.Status.FolderID = id, org, t.folderID
	ca.Status.Children = t.children
	if stored, err := t.client.GetCompositeAlert(ctx, org, id); err == nil && stored != nil {
		ca.Status.Expression = stored.CompositeCondition.Expression
		names := map[string]string{}
		for _, c := range stored.Children {
			if c.Name != nil {
				names[c.AlertID] = *c.Name
			}
		}
		for i := range ca.Status.Children {
			ca.Status.Children[i].AlertName = names[ca.Status.Children[i].AlertID]
		}
	} else {
		ca.Status.Expression = t.body.CompositeCondition.Expression
	}
	ca.Status.ObservedGeneration = ca.Generation
	ca.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&ca.Status.Conditions, ca.Generation, metav1.ConditionTrue, action, fmt.Sprintf("composite alert %q synced as %s", ca.Spec.Name, id))
	if err := r.Status().Update(ctx, ca); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Composite alert synced", "name", ca.Spec.Name, "alertID", id, "action", action)
	return resyncResult(r.ResyncInterval), nil
}

// target resolves every child to an alert ID and builds the write body; a child that is not synced yet is a refNotReady.
func (r *CompositeAlertReconciler) target(ctx context.Context, ca *o2operator.OpenObserveCompositeAlert, o2 *openobserve.Client, org string) (*compositeTarget, error) {
	s := ca.Spec
	t := &compositeTarget{client: o2, org: org}
	ids := map[string]string{}
	for _, child := range s.Children {
		id := child.AlertID
		if child.AlertRef != "" {
			var err error
			if id, err = alertRefID(ctx, r.Client, ca.Namespace, child.AlertRef, org); err != nil {
				return nil, err
			}
		}
		ids[child.Key()] = id
		t.children = append(t.children, o2operator.CompositeAlertChildStatus{Name: child.Key(), AlertRef: child.AlertRef, AlertID: id})
	}
	expr, err := openobserve.ResolveCompositeExpression(s.Expression, ids)
	if err != nil {
		return nil, fmt.Errorf("spec.expression: %w", err)
	}
	warning := true
	if s.WarningCountsAsFiring != nil {
		warning = *s.WarningCountsAsFiring
	}
	policy := s.StaleChildPolicy
	if policy == "" {
		policy = "use_last_state"
	}
	t.body = openobserve.CompositeAlertWrite{
		Name: s.Name, Description: s.Description, Enabled: s.Enabled, Destinations: s.Destinations, Template: s.Template,
		ContextAttributes: s.ContextAttributes, PendingPeriodSec: s.PendingPeriodSec, Priority: s.Priority, Tags: s.Tags,
		CompositeCondition: openobserve.CompositeCondition{Expression: expr, WarningCountsAsFiring: warning, StaleChildPolicy: policy},
	}
	if t.body.Destinations == nil {
		t.body.Destinations = []string{}
	}
	if t.body.Tags == nil {
		t.body.Tags = []string{}
	}
	t.body.TriggerCondition.Silence = s.Silence
	return t, nil
}

// validate asks the server to check the expression and its children; a refusal stops the sync with Ready=False.
func (r *CompositeAlertReconciler) validate(ctx context.Context, ca *o2operator.OpenObserveCompositeAlert, t *compositeTarget) (ctrl.Result, error) {
	cond, err := jsonRaw(t.body.CompositeCondition)
	if err != nil {
		return ctrl.Result{}, err
	}
	res, err := t.client.ValidateCompositeCondition(ctx, t.org, cond, ca.Status.AlertID)
	if err != nil && !openobserve.IsNotFoundError(err) {
		if hint := openobserve.CompositeErrorHint(err); hint != "" {
			err = fmt.Errorf("%w (%s)", err, hint)
		}
		return ctrl.Result{RequeueAfter: compositeRetry}, r.fail(ctx, ca, o2operator.ReasonValidationFailed, err)
	}
	if res == nil {
		// Servers without the validate endpoint (404) are checked by the write itself.
		return ctrl.Result{}, nil
	}
	var codes []string
	for _, w := range res.Warnings {
		codes = append(codes, fmt.Sprintf("%s (%s)", w.Code, w.AlertID))
	}
	if !res.Valid {
		return ctrl.Result{RequeueAfter: compositeRetry}, r.fail(ctx, ca, o2operator.ReasonValidationFailed,
			fmt.Errorf("OpenObserve refused the expression: %s", strings.Join(codes, ", ")))
	}
	msg := "OpenObserve accepted the expression and every child"
	if len(codes) > 0 {
		msg = "OpenObserve accepted the expression with warnings: " + strings.Join(codes, ", ")
	}
	meta.SetStatusCondition(&ca.Status.Conditions, metav1.Condition{Type: "Validated", Status: metav1.ConditionTrue,
		ObservedGeneration: ca.Generation, LastTransitionTime: metav1.Now(), Reason: o2operator.ReasonValid, Message: msg})
	return ctrl.Result{}, nil
}

// write creates, adopts or updates the composite and returns its ID and the action taken.
func (r *CompositeAlertReconciler) write(ctx context.Context, ca *o2operator.OpenObserveCompositeAlert, t *compositeTarget) (string, string, error) {
	id, action := ca.Status.AlertID, o2operator.ReasonUpdated
	if id == "" {
		existing, err := t.client.FindAlertByNameInFolder(t.org, t.folderID, ca.Spec.Name)
		if err != nil {
			return "", "", fmt.Errorf("failed to look for an existing alert named %s: %w", ca.Spec.Name, err)
		}
		if existing != nil {
			if !ca.Spec.Adopt {
				return "", "", &blocked{o2operator.ReasonCompositeAlertExists,
					fmt.Sprintf("an alert named %q already exists in the folder; set spec.adopt: true to manage it", ca.Spec.Name)}
			}
			id, action = existing.AlertID, o2operator.ReasonAdopted
		}
	}
	if id != "" {
		current, err := t.client.GetCompositeAlert(ctx, t.org, id)
		if err != nil {
			return "", "", err
		}
		if current == nil {
			id = ""
		} else if !sameFolder(current.FolderID, t.folderID) {
			if err := t.client.MoveAlerts(ctx, t.org, current.FolderID, t.folderID, []string{id}); err != nil {
				return "", "", fmt.Errorf("failed to move the composite to folder %s: %w", t.folderID, err)
			}
		}
	}
	if id == "" {
		created, err := t.client.CreateCompositeAlert(ctx, t.org, t.folderID, t.body)
		return created, o2operator.ReasonCreated, withCompositeHint(err)
	}
	return id, action, withCompositeHint(t.client.UpdateCompositeAlert(ctx, t.org, id, t.folderID, t.body))
}

// finalize deletes the composite from OpenObserve before the resource goes.
func (r *CompositeAlertReconciler) finalize(ctx context.Context, ca *o2operator.OpenObserveCompositeAlert) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(ca, compositeAlertFinalizer) {
		return ctrl.Result{}, nil
	}
	if ca.Status.AlertID != "" {
		o2, _, _, err := connectOrg(ctx, r.Client, ca.Spec.ConfigRef, ca.Namespace, ca.Spec.Org)
		switch {
		case err != nil && keepFinalizer(ctx, r.Client, ca, fmt.Sprintf("composite alert %s in organization %s", ca.Status.AlertID, ca.Status.Organization), err):
			return keptResult(deleteReason(err), err, compositeRetry), r.fail(ctx, ca, deleteReason(err), err)
		case err != nil:
			// keepFinalizer announced what is left in OpenObserve.
		default:
			if err := o2.DeleteAlertWithFolder(ctx, ca.Status.Organization, ca.Status.AlertID, ca.Status.FolderID); err != nil &&
				keepFinalizer(ctx, r.Client, ca, "composite alert "+ca.Status.AlertID, err) {
				return keptResult(deleteReason(err), err, compositeRetry), r.fail(ctx, ca, deleteReason(err), withCompositeHint(err))
			}
		}
	}
	controllerutil.RemoveFinalizer(ca, compositeAlertFinalizer)
	return ctrl.Result{}, r.Update(ctx, ca)
}

// fail records Ready=False and returns err for a retry, or nil when the reconcile waits for a reference.
func (r *CompositeAlertReconciler) fail(ctx context.Context, ca *o2operator.OpenObserveCompositeAlert, reason string, err error) error {
	// A deleting object's same failure is not written again, so a kept finalizer does not rewrite it on each retry.
	if readyCondition(&ca.Status.Conditions, ca.Generation, metav1.ConditionFalse, reason, err.Error()) || ca.DeletionTimestamp.IsZero() {
		if updateErr := r.Status().Update(ctx, ca); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	if isRefNotReady(err) || reason == o2operator.ReasonValidationFailed || deleteKept(reason) {
		return nil
	}
	return err
}

// compositesReferencing maps an Alert to the composites in its namespace whose children name it.
func (r *CompositeAlertReconciler) compositesReferencing(ctx context.Context, obj client.Object) []reconcile.Request {
	list := &o2operator.OpenObserveCompositeAlertList{}
	err := r.List(ctx, list, client.InNamespace(obj.GetNamespace()))
	var names []types.NamespacedName
	for _, ca := range list.Items {
		for _, child := range ca.Spec.Children {
			if child.AlertRef == obj.GetName() {
				names = append(names, types.NamespacedName{Namespace: ca.Namespace, Name: ca.Name})
				break
			}
		}
	}
	return requestsFor(ctx, err, names)
}

// SetupWithManager sets up the controller with the Manager
func (r *CompositeAlertReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveCompositeAlert{}).
		Watches(&o2operator.OpenObserveAlert{}, handler.EnqueueRequestsFromMapFunc(r.compositesReferencing)).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency}).
		Complete(r)
}

// sameChildren reports whether two resolutions name the same alert IDs under the same keys.
func sameChildren(a, b []o2operator.CompositeAlertChildStatus) bool {
	key := func(s []o2operator.CompositeAlertChildStatus) string {
		parts := make([]string, 0, len(s))
		for _, c := range s {
			parts = append(parts, c.Name+"="+c.AlertID)
		}
		sort.Strings(parts)
		return strings.Join(parts, ",")
	}
	return key(a) == key(b)
}

// withCompositeHint appends the explanation of a composite error code to err.
func withCompositeHint(err error) error {
	if hint := openobserve.CompositeErrorHint(err); hint != "" {
		return fmt.Errorf("%w (%s)", err, hint)
	}
	return err
}
