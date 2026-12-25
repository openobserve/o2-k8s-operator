package controller

import (
	"context"
	"fmt"
	"slices"
	"sort"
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

const groupFinalizer = "openobserve.ai/group-finalizer"

// GroupReconciler reconciles an OpenObserveGroup object
type GroupReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=openobservegroups,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=openobservegroups/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=openobservegroups/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=openobserveroles,verbs=get;list;watch

// Reconcile creates the group an OpenObserveGroup declares and brings its users and roles to the spec by deltas.
func (r *GroupReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	g := &o2operator.OpenObserveGroup{}
	if err := r.Get(ctx, req.NamespacedName, g); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, g, groupFinalizer, r.dryRunKind(g)); handled {
		return result, err
	}
	if !g.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, g)
	}
	if err := identityEnsureFinalizer(ctx, r.Client, g, groupFinalizer); err != nil {
		return ctrl.Result{}, err
	}
	if _, reason, err := identityConsent(ctx, r.Client, g.Spec.ConfigRef, g.Namespace); err != nil {
		if b, ok := err.(*blocked); ok {
			return identityBlocked(ctx, r.Client, g, b)
		}
		return ctrl.Result{}, identityFail(ctx, r.Client, g, reason, err)
	}
	o2, org, reason, err := connectOrg(ctx, r.Client, g.Spec.ConfigRef, g.Namespace, g.Spec.Org)
	if err != nil {
		return ctrl.Result{}, identityFail(ctx, r.Client, g, reason, err)
	}
	roles, err := r.resolveRoles(ctx, g, org)
	if isRefNotReady(err) {
		readyCondition(&g.Status.Conditions, g.Generation, metav1.ConditionFalse, o2operator.ReasonRoleRefNotReady, err.Error())
		return ctrl.Result{RequeueAfter: enterpriseRetry}, r.Status().Update(ctx, g)
	}
	if b, ok := err.(*blocked); ok {
		return identityBlocked(ctx, r.Client, g, b)
	}
	if err != nil {
		return ctrl.Result{}, identityFail(ctx, r.Client, g, o2operator.ReasonRoleRefInvalid, err)
	}
	if g.Status.Organization != "" && g.Status.ObservedGeneration == g.Generation && slices.Equal(g.Status.ResolvedRoles, roles) &&
		meta.IsStatusConditionTrue(g.Status.Conditions, "Ready") &&
		!resyncDue(g.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}
	action, err := r.write(ctx, g, o2, org, roles)
	if b, ok := enterpriseBlocked(err).(*blocked); ok {
		return identityBlocked(ctx, r.Client, g, b)
	}
	if err != nil {
		return ctrl.Result{}, identityFail(ctx, r.Client, g, o2operator.ReasonSyncFailed, err)
	}
	g.Status.ObservedGeneration = g.Generation
	g.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&g.Status.Conditions, g.Generation, metav1.ConditionTrue, action, fmt.Sprintf("group %q synced", g.Spec.Name))
	if err := r.Status().Update(ctx, g); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Group synced", "name", g.Spec.Name, "action", action)
	return resyncResult(r.ResyncInterval), nil
}

// resolveRoles returns spec.roles plus the role names spec.roleRefs point to, sorted and without duplicates.
func (r *GroupReconciler) resolveRoles(ctx context.Context, g *o2operator.OpenObserveGroup, org string) ([]string, error) {
	out := slices.Clone(g.Spec.Roles)
	for _, name := range g.Spec.RoleRefs {
		role := &o2operator.OpenObserveRole{}
		if err := r.Get(ctx, types.NamespacedName{Namespace: g.Namespace, Name: name}, role); err != nil {
			if errors.IsNotFound(err) {
				return nil, &refNotReady{fmt.Sprintf("OpenObserveRole %s does not exist in namespace %s", name, g.Namespace)}
			}
			return nil, err
		}
		if err := referenceBlocked("OpenObserveRole "+name, role.Status.Conditions); err != nil {
			return nil, err
		}
		if role.Status.Organization == "" || !role.DeletionTimestamp.IsZero() {
			return nil, &refNotReady{fmt.Sprintf("OpenObserveRole %s is not synced to OpenObserve yet", name)}
		}
		if role.Status.Organization != org {
			return nil, fmt.Errorf("OpenObserveRole %s is in organization %s, not %s", name, role.Status.Organization, org)
		}
		out = append(out, role.Spec.Name)
	}
	sort.Strings(out)
	return slices.Compact(out), nil
}

// write creates or adopts the group, created empty as OpenObserve needs, then sends one delta of users and roles.
func (r *GroupReconciler) write(ctx context.Context, g *o2operator.OpenObserveGroup, o2 *openobserve.Client, org string, roles []string) (string, error) {
	s := g.Spec
	current, err := o2.GetFGAGroup(ctx, org, s.Name)
	if err != nil {
		return "", err
	}
	action := o2operator.ReasonUpdated
	switch {
	case current != nil && g.Status.Organization == "" && !s.Adopt:
		return "", &blocked{o2operator.ReasonGroupExists, fmt.Sprintf("a group named %q already exists; set spec.adopt: true to manage it", s.Name)}
	case current != nil && g.Status.Organization == "":
		action = o2operator.ReasonAdopted
	case current == nil:
		if err := o2.CreateFGAGroup(ctx, org, s.Name); err != nil {
			return "", err
		}
		action, current = o2operator.ReasonCreated, &openobserve.FGAGroup{Name: s.Name}
	}
	g.Status.Organization = org
	var u openobserve.FGAGroupUpdate
	if s.Users != nil {
		u.AddUsers, u.RemoveUsers = openobserve.DiffFGAEmails(current.Users, *s.Users)
	}
	u.AddRoles, u.RemoveRoles = openobserve.DiffFGANames(current.Roles, roles)
	if !u.Empty() {
		if err := o2.UpdateFGAGroup(ctx, org, s.Name, u); err != nil {
			return "", err
		}
	}
	g.Status.ResolvedRoles = roles
	return action, nil
}

// finalize deletes the group.
func (r *GroupReconciler) finalize(ctx context.Context, g *o2operator.OpenObserveGroup) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(g, groupFinalizer) {
		return ctrl.Result{}, nil
	}
	if g.Status.Organization != "" {
		reason, err := remoteDelete(ctx, r.Client, g.Spec.ConfigRef, g, g.Spec.Org, "group", func(o2 *openobserve.Client) error {
			return o2.DeleteFGAGroup(ctx, g.Status.Organization, g.Spec.Name)
		})
		if err != nil {
			return keptResult(reason, err, enterpriseRetry), identityFail(ctx, r.Client, g, reason, err)
		}
	}
	controllerutil.RemoveFinalizer(g, groupFinalizer)
	return ctrl.Result{}, client.IgnoreNotFound(r.Update(ctx, g))
}

// groupsReferencing maps a changed OpenObserveRole to the groups that name it in roleRefs.
func (r *GroupReconciler) groupsReferencing(ctx context.Context, obj client.Object) []reconcile.Request {
	list := &o2operator.OpenObserveGroupList{}
	err := r.List(ctx, list, client.InNamespace(obj.GetNamespace()))
	var names []types.NamespacedName
	for _, g := range list.Items {
		if slices.Contains(g.Spec.RoleRefs, obj.GetName()) {
			names = append(names, types.NamespacedName{Namespace: g.Namespace, Name: g.Name})
		}
	}
	return requestsFor(ctx, err, names)
}

// SetupWithManager sets up the controller with the Manager; one reconcile at a time, as for every identity kind.
func (r *GroupReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveGroup{}).
		Watches(&o2operator.OpenObserveRole{}, handler.EnqueueRequestsFromMapFunc(r.groupsReferencing)).
		WithOptions(controller.Options{MaxConcurrentReconciles: 1}).
		Complete(r)
}
