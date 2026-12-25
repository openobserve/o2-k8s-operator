package controller

import (
	"context"
	"fmt"
	"reflect"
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

const ownershipRuleFinalizer = "openobserve.ai/oncallownershiprule-finalizer"

// OncallOwnershipRuleReconciler reconciles an OpenObserveOncallOwnershipRule object
type OncallOwnershipRuleReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	Concurrency    int
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=oncallownershiprules,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=oncallownershiprules/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=oncallownershiprules/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=oncallteams,verbs=get;list;watch
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

// Reconcile creates, updates and deletes the ownership rule an OncallOwnershipRule resource declares.
func (r *OncallOwnershipRuleReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	rule := &o2operator.OpenObserveOncallOwnershipRule{}
	if err := r.Get(ctx, req.NamespacedName, rule); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, rule, ownershipRuleFinalizer, r.dryRunKind(rule)); handled {
		return result, err
	}
	if !rule.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, rule)
	}
	if !controllerutil.ContainsFinalizer(rule, ownershipRuleFinalizer) {
		controllerutil.AddFinalizer(rule, ownershipRuleFinalizer)
		if err := r.Update(ctx, rule); err != nil {
			return ctrl.Result{}, err
		}
	}

	o2, org, reason, err := connectOrg(ctx, r.Client, rule.Spec.ConfigRef, rule.Namespace, rule.Spec.Org)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, rule, reason, err)
	}
	teamID, err := r.teamID(ctx, rule, org)
	if b, ok := err.(*blocked); ok {
		readyCondition(&rule.Status.Conditions, rule.Generation, metav1.ConditionFalse, b.reason, b.msg)
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, r.Status().Update(ctx, rule)
	}
	if err != nil {
		return ctrl.Result{RequeueAfter: enterpriseRetry}, r.fail(ctx, rule, o2operator.ReasonTeamNotReady, err)
	}
	if rule.Status.RuleID != "" && rule.Status.TeamID == teamID && rule.Status.ObservedGeneration == rule.Generation &&
		!resyncDue(rule.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}

	id, action, err := r.write(ctx, rule, o2, org, teamID)
	if b, ok := enterpriseBlocked(err).(*blocked); ok {
		readyCondition(&rule.Status.Conditions, rule.Generation, metav1.ConditionFalse, b.reason, b.msg)
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, r.Status().Update(ctx, rule)
	}
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, rule, o2operator.ReasonSyncFailed, err)
	}
	rule.Status.RuleID, rule.Status.TeamID, rule.Status.Organization = id, teamID, org
	rule.Status.ObservedGeneration = rule.Generation
	rule.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&rule.Status.Conditions, rule.Generation, metav1.ConditionTrue, action, fmt.Sprintf("ownership rule synced as %s for team %s", id, teamID))
	if err := r.Status().Update(ctx, rule); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("On-call ownership rule synced", "ruleID", id, "teamID", teamID, "action", action)
	return resyncResult(r.ResyncInterval), nil
}

// teamID resolves teamRef to the OncallTeam's ID, or returns teamId.
func (r *OncallOwnershipRuleReconciler) teamID(ctx context.Context, rule *o2operator.OpenObserveOncallOwnershipRule, org string) (string, error) {
	if rule.Spec.TeamRef == "" {
		return rule.Spec.TeamID, nil
	}
	team := &o2operator.OpenObserveOncallTeam{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: rule.Namespace, Name: rule.Spec.TeamRef}, team); err != nil {
		if errors.IsNotFound(err) {
			return "", &refNotReady{fmt.Sprintf("OncallTeam %s does not exist in namespace %s", rule.Spec.TeamRef, rule.Namespace)}
		}
		return "", err
	}
	if err := referenceBlocked("OncallTeam "+rule.Spec.TeamRef, team.Status.Conditions); err != nil && team.Status.TeamID == "" {
		return "", err
	}
	if team.Status.TeamID == "" || !team.DeletionTimestamp.IsZero() {
		return "", &refNotReady{fmt.Sprintf("OncallTeam %s is not synced to OpenObserve yet", rule.Spec.TeamRef)}
	}
	if team.Status.Organization != "" && team.Status.Organization != org {
		return "", fmt.Errorf("OncallTeam %s is in organization %s, not %s", rule.Spec.TeamRef, team.Status.Organization, org)
	}
	return team.Status.TeamID, nil
}

// write creates, adopts or updates the rule and returns its ID and the action taken.
func (r *OncallOwnershipRuleReconciler) write(ctx context.Context, rule *o2operator.OpenObserveOncallOwnershipRule, o2 *openobserve.Client, org, teamID string) (string, string, error) {
	list, err := o2.ListOncallOwnershipRules(ctx, org)
	if err != nil {
		return "", "", err
	}
	want := &openobserve.OncallOwnershipRule{ID: rule.Status.RuleID, TeamID: teamID, Dimensions: rule.Spec.Dimensions}
	var current *openobserve.OncallOwnershipRule
	action := o2operator.ReasonUpdated
	for i := range list {
		switch {
		case want.ID != "" && list[i].ID == want.ID:
			current = &list[i]
		case want.ID == "" && reflect.DeepEqual(list[i].Dimensions, want.Dimensions):
			if !rule.Spec.Adopt {
				return "", "", &blocked{o2operator.ReasonOwnershipRuleExists, fmt.Sprintf("rule %s already claims these dimensions; set spec.adopt: true to manage it", list[i].ID)}
			}
			current, want.ID, action = &list[i], list[i].ID, o2operator.ReasonAdopted
		}
	}
	if current == nil {
		id, err := o2.CreateOncallOwnershipRule(ctx, org, want)
		return id, o2operator.ReasonCreated, ownershipRefusal(err)
	}
	if current.TeamID != want.TeamID || !reflect.DeepEqual(current.Dimensions, want.Dimensions) {
		if err := o2.UpdateOncallOwnershipRule(ctx, org, want); err != nil {
			return "", "", ownershipRefusal(err)
		}
	}
	return want.ID, action, nil
}

// ownershipRefusal reports a path another rule claims, or a dimension the server refuses, as a state rather than a failure.
func ownershipRefusal(err error) error {
	if code, _ := openobserve.APIStatus(err); code == 400 || code == 409 {
		return &blocked{o2operator.ReasonRefused, "OpenObserve refused the rule: " + openobserve.OncallMessage(err)}
	}
	return err
}

// finalize deletes the rule; deleting its team already took it along.
func (r *OncallOwnershipRuleReconciler) finalize(ctx context.Context, rule *o2operator.OpenObserveOncallOwnershipRule) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(rule, ownershipRuleFinalizer) {
		return ctrl.Result{}, nil
	}
	if rule.Status.RuleID != "" {
		reason, err := remoteDelete(ctx, r.Client, rule.Spec.ConfigRef, rule, rule.Spec.Org, "ownership rule", func(o2 *openobserve.Client) error {
			return o2.DeleteOncallOwnershipRule(ctx, rule.Status.Organization, rule.Status.RuleID)
		})
		if err != nil {
			return keptResult(reason, err, enterpriseRetry), r.fail(ctx, rule, reason, err)
		}
	}
	controllerutil.RemoveFinalizer(rule, ownershipRuleFinalizer)
	return ctrl.Result{}, r.Update(ctx, rule)
}

// fail records Ready=False and returns err for a retry, or nil when the reconcile retries on its own schedule.
func (r *OncallOwnershipRuleReconciler) fail(ctx context.Context, rule *o2operator.OpenObserveOncallOwnershipRule, reason string, err error) error {
	// A deleting object's same failure is not written again, so a kept finalizer does not rewrite it on each retry.
	if readyCondition(&rule.Status.Conditions, rule.Generation, metav1.ConditionFalse, reason, err.Error()) || rule.DeletionTimestamp.IsZero() {
		if updateErr := r.Status().Update(ctx, rule); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	if isRefNotReady(err) || deleteKept(reason) {
		return nil
	}
	return err
}

// rulesReferencing maps an OncallTeam to the rules in its namespace that name it by teamRef.
func (r *OncallOwnershipRuleReconciler) rulesReferencing(ctx context.Context, obj client.Object) []reconcile.Request {
	list := &o2operator.OpenObserveOncallOwnershipRuleList{}
	err := r.List(ctx, list, client.InNamespace(obj.GetNamespace()))
	var names []types.NamespacedName
	for _, rule := range list.Items {
		if rule.Spec.TeamRef == obj.GetName() {
			names = append(names, types.NamespacedName{Namespace: rule.Namespace, Name: rule.Name})
		}
	}
	return requestsFor(ctx, err, names)
}

// SetupWithManager sets up the controller with the Manager
func (r *OncallOwnershipRuleReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveOncallOwnershipRule{}).
		Watches(&o2operator.OpenObserveOncallTeam{}, handler.EnqueueRequestsFromMapFunc(r.rulesReferencing)).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency}).
		Complete(r)
}
