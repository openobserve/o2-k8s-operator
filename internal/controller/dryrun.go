package controller

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/plan"
)

// dryRunRecheck is how often a DryRun resource's plan is computed again, since the server may change under it.
const dryRunRecheck = 5 * time.Minute

// planFailedRetry is how soon a plan that could not be computed is tried again.
const planFailedRetry = time.Minute

// dryRunObject is a resource with spec.managementPolicy and status.plannedChanges.
type dryRunObject interface {
	client.Object
	o2operator.PlannedObject
}

// dryRunKind is what a DryRun reconcile of one resource needs from its kind.
type dryRunKind struct {
	ref     o2operator.ConfigReference
	specOrg string
	// left names what a delete leaves in OpenObserve when an earlier Enforce wrote it; "" when nothing was written
	left string
	// connect, when set, replaces the default Config, client and organization resolution, for kinds with consent rules
	connect func(ctx context.Context) (dryRunEnv, error)
	plan    func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error)
}

// dryRunEnv is the read-only client, the organization identifier and the Config a plan reads with.
type dryRunEnv struct {
	ro     *openobserve.Client
	org    string
	config *o2operator.OpenObserveConfig
}

// dryRunPlan is a kind's comparison of its spec with the server.
type dryRunPlan struct {
	exists bool
	diffs  []plan.Diff
	// extra are changes outside the spec, such as a folder Enforce creates first, built from names and IDs and never classified
	extra []o2operator.PlannedChange
	// unknown is true when the action cannot be told, such as when Enforce would stop before writing
	unknown bool
	notes   []string
}

// note adds a sentence to the plan's message.
func (p *dryRunPlan) note(format string, args ...interface{}) {
	p.notes = append(p.notes, fmt.Sprintf(format, args...))
}

// unknownPlan is a plan whose action cannot be told, for the reason given.
func unknownPlan(format string, args ...interface{}) *dryRunPlan {
	p := &dryRunPlan{unknown: true}
	p.note(format, args...)
	return p
}

// dryRunGate handles obj when its policy is DryRun and reports whether it did; outside DryRun it clears an old plan.
func dryRunGate(ctx context.Context, c client.Client, obj dryRunObject, finalizer string, kind func() dryRunKind) (bool, ctrl.Result, error) {
	conds, planned := obj.PlanStatus()
	if !o2operator.IsDryRun(obj.ManagementPolicyOf()) {
		if *planned == nil {
			return false, ctrl.Result{}, nil
		}
		clearPlanOutsideDryRun(obj)
		if err := c.Status().Update(ctx, obj); err != nil {
			if apierrors.IsConflict(err) {
				return true, ctrl.Result{RequeueAfter: time.Second}, nil
			}
			return true, ctrl.Result{}, err
		}
		return false, ctrl.Result{}, nil
	}
	k := kind()
	if !obj.GetDeletionTimestamp().IsZero() {
		return true, ctrl.Result{}, releaseDryRun(ctx, c, obj, finalizer, k.left)
	}
	next, err := computePlan(ctx, c, obj, k)
	reason, retry := o2operator.ReasonDryRun, dryRunRecheck
	var msg string
	if err != nil {
		reason, msg, retry = o2operator.ReasonPlanFailed, planFailure(err), planFailedRetry
		next = &o2operator.PlannedChanges{Action: o2operator.PlanActionUnknown, Message: msg}
	} else {
		msg = planSummary(next)
	}
	next.ObservedGeneration = obj.GetGeneration()
	if samePlan(*planned, next) && sameFailure(*conds, obj.GetGeneration(), reason, msg) {
		return true, ctrl.Result{RequeueAfter: retry}, nil
	}
	next.ComputedAt = &metav1.Time{Time: time.Now()}
	*planned = next
	readyCondition(conds, obj.GetGeneration(), metav1.ConditionFalse, reason, msg)
	if err := c.Status().Update(ctx, obj); err != nil {
		if apierrors.IsConflict(err) {
			return true, ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return true, ctrl.Result{}, err
	}
	return true, ctrl.Result{RequeueAfter: retry}, nil
}

// clearPlanOutsideDryRun drops, in memory, the plan and DryRun's Synced condition of a resource whose policy left DryRun.
func clearPlanOutsideDryRun(obj dryRunObject) {
	if o2operator.IsDryRun(obj.ManagementPolicyOf()) {
		return
	}
	conds, planned := obj.PlanStatus()
	*planned = nil
	// Kinds that keep only Ready would otherwise carry DryRun's Synced=False forever.
	if s := meta.FindStatusCondition(*conds, "Synced"); s != nil && (s.Reason == o2operator.ReasonDryRun || s.Reason == o2operator.ReasonPlanFailed) {
		meta.RemoveStatusCondition(conds, "Synced")
	}
}

// computePlan connects read-only and runs the kind's comparison; no request but GET or HEAD can leave the process.
func computePlan(ctx context.Context, c client.Client, obj dryRunObject, k dryRunKind) (*o2operator.PlannedChanges, error) {
	var env dryRunEnv
	var err error
	if k.connect != nil {
		env, err = k.connect(ctx)
	} else {
		env, err = connectReadOnly(ctx, c, k.ref, obj.GetNamespace(), k.specOrg)
	}
	if err != nil {
		return nil, err
	}
	env.ro = env.ro.ReadOnly()
	p, err := k.plan(ctx, env)
	if err != nil {
		return nil, err
	}
	out := &o2operator.PlannedChanges{Action: planAction(p), Message: strings.Join(p.notes, "; ")}
	extra, cutExtra := boundedChanges(p.extra)
	spec, cut := plan.Changes("spec", p.diffs)
	out.Changes, out.Truncated = append(extra, spec...), cut || cutExtra
	if len(out.Changes) > o2operator.PlannedChangesLimit {
		out.Changes, out.Truncated = out.Changes[:o2operator.PlannedChangesLimit], true
	}
	return out, nil
}

// planAction is Unknown for an incomplete plan, Create for an object that does not exist, and Update when anything would change.
func planAction(p *dryRunPlan) string {
	switch {
	case p.unknown:
		return o2operator.PlanActionUnknown
	case !p.exists:
		return o2operator.PlanActionCreate
	case len(p.diffs) > 0 || len(p.extra) > 0:
		return o2operator.PlanActionUpdate
	}
	return o2operator.PlanActionNoChange
}

// connectReadOnly resolves a Ready Config and the organization through a client that refuses every write.
func connectReadOnly(ctx context.Context, c client.Client, ref o2operator.ConfigReference, ns, specOrg string) (dryRunEnv, error) {
	config, err := resolveReadyConfig(ctx, c, ref, ns)
	if err != nil {
		return dryRunEnv{}, fmt.Errorf("failed to resolve OpenObserveConfig: %w", err)
	}
	return connectConfigReadOnly(ctx, c, config, specOrg)
}

// connectConfigReadOnly builds a client that refuses every write from a resolved Config and resolves the organization.
func connectConfigReadOnly(ctx context.Context, c client.Client, config *o2operator.OpenObserveConfig, specOrg string) (dryRunEnv, error) {
	o2, err := newClientFromConfig(ctx, c, config)
	if err != nil {
		return dryRunEnv{}, err
	}
	ro := o2.ReadOnly()
	org, err := ro.ResolveOrgIdentifier(ctx, firstNonEmpty(specOrg, config.Spec.Organization, "default"))
	if err != nil {
		return dryRunEnv{}, fmt.Errorf("failed to resolve organization: %w", err)
	}
	return dryRunEnv{ro: ro, org: org, config: config}, nil
}

// releaseDryRun removes the kind's own finalizer, and no other, without any delete; left, when set, is announced as kept in OpenObserve.
func releaseDryRun(ctx context.Context, c client.Client, obj client.Object, finalizer, left string) error {
	if !controllerutil.ContainsFinalizer(obj, finalizer) {
		return nil
	}
	if left != "" {
		leftBehind(ctx, obj, left, "managementPolicy is DryRun, so the operator deletes nothing")
	} else {
		log.FromContext(ctx).V(1).Info("Releasing the finalizer of a DryRun resource that never wrote")
	}
	controllerutil.RemoveFinalizer(obj, finalizer)
	return c.Update(ctx, obj)
}

// planSummary is the Ready message of a computed plan.
func planSummary(p *o2operator.PlannedChanges) string {
	var what string
	switch p.Action {
	case o2operator.PlanActionCreate:
		what = "would create it"
	case o2operator.PlanActionUpdate:
		what = fmt.Sprintf("would update %d %s", len(p.Changes), plural(len(p.Changes), "field", "fields"))
	case o2operator.PlanActionNoChange:
		what = "OpenObserve already holds the spec"
	default:
		what = "the plan is incomplete"
	}
	if p.Message != "" {
		what += " (" + p.Message + ")"
	}
	return "managementPolicy is DryRun: " + what + "; nothing was written; see status.plannedChanges"
}

// planFailure is the Ready message of a plan that could not be computed; a refused write is a bug in the plan, never retried as a write.
func planFailure(err error) string {
	if openobserve.IsReadOnlyRefusal(err) {
		return "managementPolicy is DryRun and computing the plan tried to write, which was refused and is a bug in the operator: " + err.Error()
	}
	return "managementPolicy is DryRun and the plan could not be computed; nothing was written: " + withoutReply(err).Error()
}

// samePlan compares plans without their computation time, nil and empty lists alike, so an unchanged recheck writes nothing.
func samePlan(a, b *o2operator.PlannedChanges) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, y := *a, *b
	x.ComputedAt, y.ComputedAt = nil, nil
	return equality.Semantic.DeepEqual(x, y)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// withholdFields hides both sides of every diff under one of the given top-level spec fields, which hold values read from Secrets.
func withholdFields(diffs []plan.Diff, fields map[string]bool) {
	for i, d := range diffs {
		if len(d.Path) > 0 && fields[d.Path[0]] {
			diffs[i] = plan.Diff{Path: d.Path, Secret: true}
		}
	}
}

// tokenSecretPlan runs, read-only, the ownership checks Enforce makes on a token's output Secret before it issues or rotates
// a token: a Secret this resource does not control, or an immutable one, stops Enforce. Its dry-run write probe is not sent.
func tokenSecretPlan(ctx context.Context, c client.Reader, owner client.Object, name string) (*dryRunPlan, error) {
	sec := &corev1.Secret{}
	err := c.Get(ctx, types.NamespacedName{Namespace: owner.GetNamespace(), Name: name}, sec)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !metav1.IsControlledBy(sec, owner) {
		return unknownPlan("Secret %s exists and was not created for this resource, so Enforce stops with %s and issues no token", name,
			o2operator.ReasonSecretNotOwned), nil
	}
	if b, ok := secretImmutableError(sec).(*blocked); ok {
		return unknownPlan("Enforce stops with %s: %s", b.reason, b.msg), nil
	}
	return nil, nil
}

// unresolvedPlan is the plan of a spec that still holds an o2 export placeholder, which Enforce refuses to send.
func unresolvedPlan(b *blocked) *dryRunPlan {
	return unknownPlan("Enforce stops with %s and sends nothing: %s", o2operator.ReasonUnresolvedCredentials, b.msg)
}

// folderToCreate is the planned change of a folder Enforce would create first.
func folderToCreate(folderType, name string) o2operator.PlannedChange {
	return rawChange("folders."+folderType+"."+name, "(absent)", "created by Enforce")
}

// boundedChanges cuts every value of hand-built changes to PlannedValueLimit characters, the "..." included, as plan.Changes does.
func boundedChanges(in []o2operator.PlannedChange) ([]o2operator.PlannedChange, bool) {
	cut := false
	bound := func(v string) string {
		r := []rune(v)
		if len(r) <= o2operator.PlannedValueLimit {
			return v
		}
		cut = true
		return string(r[:o2operator.PlannedValueLimit-3]) + "..."
	}
	var out []o2operator.PlannedChange
	for _, c := range in {
		c.Server, c.Desired = bound(c.Server), bound(c.Desired)
		out = append(out, c)
	}
	return out, cut
}

// rawChange is a planned change whose path holds names and whose values hold no credential, shown as JSON strings like the rest.
func rawChange(path, server, desired string) o2operator.PlannedChange {
	return o2operator.PlannedChange{Path: path, Server: strconv.Quote(server), Desired: strconv.Quote(desired)}
}

// folderNameOf is the name of a folder ID, "default" for none; a folder that cannot be read keeps its ID.
func folderNameOf(ctx context.Context, ro *openobserve.Client, org, folderType, id string) string {
	if id == "" || id == "default" {
		return "default"
	}
	f, err := ro.GetFolderByID(ctx, org, folderType, id)
	if err != nil || f == nil {
		return id
	}
	return f.Name
}
