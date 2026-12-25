package controller

import (
	"context"
	"fmt"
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

const roleFinalizer = "openobserve.ai/role-finalizer"

// RoleReconciler reconciles an OpenObserveRole object
type RoleReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=openobserveroles,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=openobserveroles/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=openobserveroles/finalizers,verbs=update

// Reconcile creates the custom role an OpenObserveRole declares and brings its permissions and users to the spec by deltas.
func (r *RoleReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	role := &o2operator.OpenObserveRole{}
	if err := r.Get(ctx, req.NamespacedName, role); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, role, roleFinalizer, r.dryRunKind(role)); handled {
		return result, err
	}
	if !role.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, role)
	}
	if err := identityEnsureFinalizer(ctx, r.Client, role, roleFinalizer); err != nil {
		return ctrl.Result{}, err
	}
	if _, reason, err := identityConsent(ctx, r.Client, role.Spec.ConfigRef, role.Namespace); err != nil {
		if b, ok := err.(*blocked); ok {
			return identityBlocked(ctx, r.Client, role, b)
		}
		return ctrl.Result{}, identityFail(ctx, r.Client, role, reason, err)
	}
	o2, org, reason, err := connectOrg(ctx, r.Client, role.Spec.ConfigRef, role.Namespace, role.Spec.Org)
	if err != nil {
		return ctrl.Result{}, identityFail(ctx, r.Client, role, reason, err)
	}
	if role.Status.Organization != "" && role.Status.ObservedGeneration == role.Generation && meta.IsStatusConditionTrue(role.Status.Conditions, "Ready") &&
		!resyncDue(role.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}
	action, err := r.write(ctx, role, o2, org)
	if b, ok := enterpriseBlocked(err).(*blocked); ok {
		return identityBlocked(ctx, r.Client, role, b)
	}
	if err != nil {
		return ctrl.Result{}, identityFail(ctx, r.Client, role, o2operator.ReasonSyncFailed, err)
	}
	role.Status.ObservedGeneration = role.Generation
	role.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&role.Status.Conditions, role.Generation, metav1.ConditionTrue, action, fmt.Sprintf("role %q synced", role.Spec.Name))
	if err := r.Status().Update(ctx, role); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Role synced", "name", role.Spec.Name, "action", action)
	return resyncResult(r.ResyncInterval), nil
}

// write creates or adopts the role, then sends one delta: missing grants and users added, extra ones removed.
func (r *RoleReconciler) write(ctx context.Context, role *o2operator.OpenObserveRole, o2 *openobserve.Client, org string) (string, error) {
	s := role.Spec
	exists, err := o2.FGARoleExists(ctx, org, s.Name)
	if err != nil {
		return "", err
	}
	action := o2operator.ReasonUpdated
	switch {
	case exists && role.Status.Organization == "" && !s.Adopt:
		return "", &blocked{o2operator.ReasonRoleExists, fmt.Sprintf("a role named %q already exists; set spec.adopt: true to manage it", s.Name)}
	case exists && role.Status.Organization == "":
		action = o2operator.ReasonAdopted
	case !exists:
		if err := o2.CreateFGARole(ctx, org, s.Name); err != nil {
			return "", err
		}
		action = o2operator.ReasonCreated
	}
	role.Status.Organization = org
	desired := make([]openobserve.FGAPermission, 0, len(s.Permissions))
	for _, p := range s.Permissions {
		desired = append(desired, openobserve.FGAPermission{Object: openobserve.FGAPermissionObject(p.Object, org), Permission: p.Permission})
	}
	current, err := o2.FGARolePermissions(ctx, org, s.Name)
	if err != nil {
		return "", err
	}
	var u openobserve.FGARoleUpdate
	u.Add, u.Remove = openobserve.DiffFGAPermissions(current, desired)
	if s.Users != nil {
		users, err := o2.FGARoleUsers(ctx, org, s.Name)
		if err != nil {
			return "", err
		}
		u.AddUsers, u.RemoveUsers = openobserve.DiffFGAEmails(users, *s.Users)
	}
	if !u.Empty() {
		if err := o2.UpdateFGARole(ctx, org, s.Name, u); err != nil {
			return "", err
		}
	}
	role.Status.Permissions = len(desired)
	return action, nil
}

// finalize deletes the role.
func (r *RoleReconciler) finalize(ctx context.Context, role *o2operator.OpenObserveRole) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(role, roleFinalizer) {
		return ctrl.Result{}, nil
	}
	if role.Status.Organization != "" {
		reason, err := remoteDelete(ctx, r.Client, role.Spec.ConfigRef, role, role.Spec.Org, "role", func(o2 *openobserve.Client) error {
			return o2.DeleteFGARole(ctx, role.Status.Organization, role.Spec.Name)
		})
		if err != nil {
			return keptResult(reason, err, enterpriseRetry), identityFail(ctx, r.Client, role, reason, err)
		}
	}
	controllerutil.RemoveFinalizer(role, roleFinalizer)
	return ctrl.Result{}, client.IgnoreNotFound(r.Update(ctx, role))
}

// SetupWithManager sets up the controller with the Manager; one reconcile at a time, as for every identity kind.
func (r *RoleReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveRole{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: 1}).
		Complete(r)
}
