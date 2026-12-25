package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/plan"
)

const (
	// orgConsentAnnotation on a Config lists the org-wide kind families its credential owner allows; org kinds need "org".
	orgConsentAnnotation = "openobserve.ai/org-wide-kinds"
	orgConsentToken      = "org"
	orgPolicyObserve     = "Observe"
)

// OrgKindNames are the kinds O2_ENABLE_ORG_KINDS can name.
var OrgKindNames = []string{"OrgSettings", "AlertCalibrationConfig", "FleetSettings", "OncallRoutingConfig", "FleetConfig", "Fleet", "FleetToken"}

// orgObject is any org kind: the gate reports on its conditions.
type orgObject interface {
	client.Object
	OrgConditions() *[]metav1.Condition
}

// orgSingleton is an org kind of which an organization has exactly one.
type orgSingleton interface {
	orgObject
	SingletonRef() (o2operator.ConfigReference, string, string)
	SingletonStatus() *o2operator.OrgSingletonStatus
}

// orgSingletonHandler is what differs between the singleton kinds.
type orgSingletonHandler interface {
	kind() string
	finalizer() string
	newObject() orgSingleton
	newList() client.ObjectList
	// read returns the managed fields the spec wants and the server's values of them, keyed by spec field name.
	read(ctx context.Context, c client.Client, o2 *openobserve.Client, org string, obj orgSingleton) (want, have map[string]interface{}, err error)
	write(ctx context.Context, c client.Client, o2 *openobserve.Client, org string, obj orgSingleton) error
	// release runs on delete of an object that wrote; nil changes nothing.
	release(ctx context.Context, o2 *openobserve.Client, org string, obj orgSingleton) error
}

// OrgSingletonReconciler reconciles one organization singleton kind.
type OrgSingletonReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	ResyncInterval time.Duration
	// ObserveOnly forces Observe mode whatever spec.managementPolicy says (O2_ORG_KINDS_OBSERVE_ONLY).
	ObserveOnly bool
	handler     orgSingletonHandler
}

// OrgDormantReconciler reports KindDisabled on objects of a kind O2_ENABLE_ORG_KINDS leaves off; it never contacts a server.
type OrgDormantReconciler struct {
	client.Client
	Kind      string
	NewObject func() client.Object
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=orgsettings;alertcalibrationconfigs;fleetsettings;oncallroutingconfigs;fleetconfigs;fleets;fleettokens,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=orgsettings/status;alertcalibrationconfigs/status;fleetsettings/status;oncallroutingconfigs/status;fleetconfigs/status;fleets/status;fleettokens/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=orgsettings/finalizers;alertcalibrationconfigs/finalizers;fleetsettings/finalizers;oncallroutingconfigs/finalizers;fleetconfigs/finalizers;fleets/finalizers;fleettokens/finalizers,verbs=update

// Reconcile reads or writes the organization's singleton, once per organization, after the opt-in and consent checks.
func (r *OrgSingletonReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	h := r.handler
	obj := h.newObject()
	if err := r.Get(ctx, req.NamespacedName, obj); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !obj.GetDeletionTimestamp().IsZero() {
		return r.finalize(ctx, obj)
	}
	if !controllerutil.ContainsFinalizer(obj, h.finalizer()) {
		controllerutil.AddFinalizer(obj, h.finalizer())
		if err := r.Update(ctx, obj); err != nil {
			return ctrl.Result{}, err
		}
	}
	ref, specOrg, policy := obj.SingletonRef()
	st := obj.SingletonStatus()
	// The status as read, so a DryRun recheck can tell whether anything, organization and endpoint included, changed.
	read := &o2operator.OrgSingletonStatus{}
	st.DeepCopyInto(read)
	// Cleared before any early stop, so a status written outside DryRun never keeps an old plan.
	dryRun := o2operator.IsDryRun(policy)
	if !dryRun {
		st.PlannedChanges = nil
	}
	config, reason, err := orgConfig(ctx, r.Client, ref, obj.GetNamespace())
	if err != nil {
		return r.stop(ctx, obj, reason, err)
	}
	endpoint := openobserve.CanonicalEndpoint(config.Spec.Endpoint)
	preOrg := firstNonEmpty(st.Organization, specOrg, config.Spec.Organization)
	if err := r.checkSingleton(ctx, obj, endpoint, preOrg); err != nil {
		return r.stop(ctx, obj, o2operator.ReasonDuplicateSingleton, err)
	}
	observe := r.ObserveOnly || policy == orgPolicyObserve || dryRun
	o2, org, reason, err := orgConnect(ctx, r.Client, config, specOrg, observe)
	if err != nil {
		return r.stop(ctx, obj, reason, err)
	}
	st.Organization, st.Endpoint = org, endpoint
	if !strings.EqualFold(org, preOrg) {
		if err := r.checkSingleton(ctx, obj, endpoint, org); err != nil {
			return r.stop(ctx, obj, o2operator.ReasonDuplicateSingleton, err)
		}
	}
	if !observe {
		ready := meta.FindStatusCondition(st.Conditions, "Ready")
		if ready != nil && ready.Status == metav1.ConditionTrue && ready.Reason == o2operator.ReasonApplied && st.ObservedGeneration == obj.GetGeneration() &&
			!resyncDue(st.LastSyncTime, r.ResyncInterval) {
			return resyncResult(r.ResyncInterval), nil
		}
	}
	want, have, err := h.read(ctx, r.Client, o2, org, obj)
	if err != nil {
		return r.stop(ctx, obj, o2operator.ReasonSyncFailed, err)
	}
	drifted := orgDrift(want, have)
	if !observe && len(drifted) > 0 {
		if err := h.write(ctx, r.Client, o2, org, obj); err != nil {
			return r.stop(ctx, obj, o2operator.ReasonSyncFailed, err)
		}
		st.AppliedGeneration = obj.GetGeneration()
		if want, have, err = h.read(ctx, r.Client, o2, org, obj); err != nil {
			return r.stop(ctx, obj, o2operator.ReasonSyncFailed, err)
		}
		drifted = orgDrift(want, have)
	}
	if !observe && st.AppliedGeneration == 0 {
		// Settings that already match are adopted as written, so delete releases them like any other.
		st.AppliedGeneration = obj.GetGeneration()
	}
	return r.report(ctx, obj, read, observe, want, have, drifted)
}

// report records what the server holds, the drift and Ready, and requeues for the next check.
func (r *OrgSingletonReconciler) report(ctx context.Context, obj orgSingleton, before *o2operator.OrgSingletonStatus, observe bool, want, have map[string]interface{},
	drifted []string) (ctrl.Result, error) {
	st := obj.SingletonStatus()
	raw, err := json.Marshal(have)
	if err != nil {
		return ctrl.Result{}, err
	}
	st.Observed = &runtime.RawExtension{Raw: raw}
	st.LastSyncTime = &metav1.Time{Time: time.Now()}
	st.ObservedGeneration = obj.GetGeneration()
	orgDriftCondition(&st.Conditions, obj.GetGeneration(), drifted)
	kind := r.handler.kind()
	_, _, policy := obj.SingletonRef()
	switch {
	case o2operator.IsDryRun(policy):
		next := singletonPlan(obj.GetGeneration(), want, have, drifted)
		if !samePlan(st.PlannedChanges, next) {
			next.ComputedAt = &metav1.Time{Time: time.Now()}
			st.PlannedChanges = next
		}
		readyCondition(&st.Conditions, obj.GetGeneration(), metav1.ConditionFalse, o2operator.ReasonDryRun, planSummary(st.PlannedChanges))
		// A recheck that finds the same plan writes nothing, as a status write would queue the object again at once.
		if sameSingletonStatus(before, st) {
			st.LastSyncTime = before.LastSyncTime
			return resyncResult(r.ResyncInterval), nil
		}
	case observe:
		msg := fmt.Sprintf("%s observed without writing; %d managed field(s) differ from the spec", kind, len(drifted))
		if r.ObserveOnly {
			msg += " (O2_ORG_KINDS_OBSERVE_ONLY forces Observe mode)"
		}
		readyCondition(&st.Conditions, obj.GetGeneration(), metav1.ConditionTrue, o2operator.ReasonObserved, msg)
	case len(drifted) > 0:
		readyCondition(&st.Conditions, obj.GetGeneration(), metav1.ConditionFalse, o2operator.ReasonFieldsNotKept,
			fmt.Sprintf("OpenObserve accepted the write but reads back other values for: %s; the server's edition or version may not support them", strings.Join(drifted, ", ")))
		if err := r.Status().Update(ctx, obj); err != nil && !errors.IsConflict(err) {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: enterpriseRetry}, nil
	default:
		readyCondition(&st.Conditions, obj.GetGeneration(), metav1.ConditionTrue, o2operator.ReasonApplied, fmt.Sprintf("%s of organization %s applied", kind, st.Organization))
	}
	if err := r.Status().Update(ctx, obj); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	return resyncResult(r.ResyncInterval), nil
}

// stop records Ready=False with reason and decides how the reconcile retries.
func (r *OrgSingletonReconciler) stop(ctx context.Context, obj orgSingleton, reason string, err error) (ctrl.Result, error) {
	if _, _, policy := obj.SingletonRef(); o2operator.IsDryRun(policy) {
		return r.planFailed(ctx, obj, err)
	}
	return orgFail(ctx, r.Client, obj, reason, err)
}

// planFailed records a DryRun singleton whose plan could not be computed; nothing was written.
func (r *OrgSingletonReconciler) planFailed(ctx context.Context, obj orgSingleton, err error) (ctrl.Result, error) {
	st := obj.SingletonStatus()
	msg := planFailure(err)
	next := &o2operator.PlannedChanges{Action: o2operator.PlanActionUnknown, Message: msg, ObservedGeneration: obj.GetGeneration()}
	if samePlan(st.PlannedChanges, next) && sameFailure(st.Conditions, obj.GetGeneration(), o2operator.ReasonPlanFailed, msg) {
		return ctrl.Result{RequeueAfter: planFailedRetry}, nil
	}
	next.ComputedAt = &metav1.Time{Time: time.Now()}
	st.PlannedChanges = next
	readyCondition(&st.Conditions, obj.GetGeneration(), metav1.ConditionFalse, o2operator.ReasonPlanFailed, msg)
	if updateErr := r.Status().Update(ctx, obj); updateErr != nil && !errors.IsConflict(updateErr) {
		return ctrl.Result{}, updateErr
	}
	return ctrl.Result{RequeueAfter: planFailedRetry}, nil
}

// sameSingletonStatus compares two singleton statuses without their sync time, the observed fields by value, not byte order.
func sameSingletonStatus(a, b *o2operator.OrgSingletonStatus) bool {
	x, y := *a, *b
	x.LastSyncTime, y.LastSyncTime = nil, nil
	if !equality.Semantic.DeepEqual(rawValue(x.Observed), rawValue(y.Observed)) {
		return false
	}
	x.Observed, y.Observed = nil, nil
	return equality.Semantic.DeepEqual(x, y)
}

// rawValue decodes a raw JSON field, nil for none or one that does not decode.
func rawValue(r *runtime.RawExtension) interface{} {
	var v interface{}
	if r == nil || json.Unmarshal(r.Raw, &v) != nil {
		return nil
	}
	return v
}

// singletonPlan is a DryRun singleton's plan: the fields orgDrift names, as the server holds them and as the spec sets them.
func singletonPlan(generation int64, want, have map[string]interface{}, drifted []string) *o2operator.PlannedChanges {
	diffs := make([]plan.Diff, 0, len(drifted))
	for _, k := range drifted {
		diffs = append(diffs, plan.Diff{Path: []string{k}, Server: orgNormalize(have[k]), File: orgNormalize(want[k])})
	}
	out := &o2operator.PlannedChanges{Action: plan.Action(true, diffs), ObservedGeneration: generation}
	out.Changes, out.Truncated = plan.Changes("spec", diffs)
	return out
}

// checkSingleton refuses obj when an older object of the kind already holds (endpoint, org).
func (r *OrgSingletonReconciler) checkSingleton(ctx context.Context, obj orgSingleton, endpoint, org string) error {
	holder, err := orgSingletonHolder(ctx, r.Client, r.handler.newList(), obj, endpoint, org, true)
	if err != nil {
		return err
	}
	if holder != nil {
		return &blocked{o2operator.ReasonDuplicateSingleton, fmt.Sprintf("%s %s/%s already manages organization %s on %s and is older; an organization has one %s, so this one writes nothing",
			r.handler.kind(), holder.GetNamespace(), holder.GetName(), org, endpoint, r.handler.kind())}
	}
	return nil
}

// finalize releases what the object wrote, unless it only observed, then removes the finalizer.
func (r *OrgSingletonReconciler) finalize(ctx context.Context, obj orgSingleton) (ctrl.Result, error) {
	h := r.handler
	if !controllerutil.ContainsFinalizer(obj, h.finalizer()) {
		return ctrl.Result{}, nil
	}
	ref, specOrg, policy := obj.SingletonRef()
	st := obj.SingletonStatus()
	ready := meta.FindStatusCondition(st.Conditions, "Ready")
	wrote := st.AppliedGeneration > 0 && st.Organization != "" && (ready == nil || ready.Reason != o2operator.ReasonDuplicateSingleton)
	// A singleton has no ID to leave behind, so DryRun releases it silently, as Observe does.
	if wrote && !r.ObserveOnly && policy != orgPolicyObserve && !o2operator.IsDryRun(policy) {
		reason, err := remoteDelete(ctx, r.Client, ref, obj, specOrg, h.kind(), func(o2 *openobserve.Client) error {
			return h.release(ctx, o2, st.Organization, obj)
		})
		if err != nil {
			readyCondition(&st.Conditions, obj.GetGeneration(), metav1.ConditionFalse, reason, err.Error())
			if updateErr := r.Status().Update(ctx, obj); updateErr != nil && !errors.IsConflict(updateErr) {
				log.FromContext(ctx).Error(updateErr, "Failed to update status")
			}
			return keptResult(reason, err, enterpriseRetry), nil
		}
	}
	controllerutil.RemoveFinalizer(obj, h.finalizer())
	return ctrl.Result{}, r.Update(ctx, obj)
}

// SetupWithManager sets up the controller with the Manager; one worker, so two objects never race for an organization.
func (r *OrgSingletonReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(r.handler.newObject()).
		WithOptions(controller.Options{MaxConcurrentReconciles: 1}).
		Complete(r)
}

// Reconcile sets Ready=False KindDisabled and leaves the finalizer and the server alone.
func (r *OrgDormantReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	obj := r.NewObject()
	if err := r.Get(ctx, req.NamespacedName, obj); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	o, ok := obj.(orgObject)
	if !ok {
		return ctrl.Result{}, fmt.Errorf("%T is not an org kind", obj)
	}
	conds := o.OrgConditions()
	if c := meta.FindStatusCondition(*conds, "Ready"); c != nil && c.Reason == o2operator.ReasonKindDisabled && c.ObservedGeneration == obj.GetGeneration() {
		return ctrl.Result{}, nil
	}
	readyCondition(conds, obj.GetGeneration(), metav1.ConditionFalse, o2operator.ReasonKindDisabled, orgDisabledMessage(r.Kind)+
		"; nothing is read or written. Re-enable the kind to manage or delete the object, or remove its finalizer by hand and OpenObserve keeps its state")
	if err := r.Status().Update(ctx, obj); err != nil && !errors.IsConflict(err) {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// SetupWithManager sets up the dormant controller with the Manager.
func (r *OrgDormantReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(r.NewObject()).
		Named("dormant-" + strings.ToLower(r.Kind)).
		WithOptions(controller.Options{MaxConcurrentReconciles: 1}).
		Complete(r)
}

// orgFail records Ready=False on an org kind; a blocked state or a reference that is not ready is rechecked later.
func orgFail(ctx context.Context, c client.Client, obj orgObject, reason string, err error) (ctrl.Result, error) {
	if b, ok := enterpriseBlocked(err).(*blocked); ok {
		reason, err = b.reason, b
	}
	if isRefNotReady(err) {
		reason = o2operator.ReasonReferenceNotReady
	}
	readyCondition(obj.OrgConditions(), obj.GetGeneration(), metav1.ConditionFalse, reason, err.Error())
	if updateErr := c.Status().Update(ctx, obj); updateErr != nil && !errors.IsConflict(updateErr) {
		log.FromContext(ctx).Error(updateErr, "Failed to update status")
	}
	switch err.(type) {
	case *blocked, *refNotReady:
		return ctrl.Result{RequeueAfter: enterpriseRetry}, nil
	}
	if deleteKept(reason) {
		return keptResult(reason, err, enterpriseRetry), nil
	}
	return ctrl.Result{}, err
}

// orgObserveOnlyStop reports that a fleet kind, which has no Observe mode, writes nothing while observe-only is forced.
func orgObserveOnlyStop(ctx context.Context, c client.Client, obj orgObject, kind string) (ctrl.Result, error) {
	return orgFail(ctx, c, obj, o2operator.ReasonObserveOnly, &blocked{o2operator.ReasonObserveOnly, fmt.Sprintf(
		"O2_ORG_KINDS_OBSERVE_ONLY is true and %s has no Observe mode, so nothing is read or written (deletion included); turn it off to manage this object", kind)})
}

// ParseOrgKinds reads O2_ENABLE_ORG_KINDS: empty for none, "all", or a comma list of kind names.
func ParseOrgKinds(v string) (map[string]bool, error) {
	out := map[string]bool{}
	v = strings.TrimSpace(v)
	if v == "" {
		return out, nil
	}
	if v == "all" {
		for _, k := range OrgKindNames {
			out[k] = true
		}
		return out, nil
	}
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		known := false
		for _, k := range OrgKindNames {
			if part == k {
				out[k], known = true, true
			}
		}
		if !known {
			return nil, fmt.Errorf("O2_ENABLE_ORG_KINDS: %q is not \"all\" or one of %s", part, strings.Join(OrgKindNames, ", "))
		}
	}
	return out, nil
}

// ParseOrgObserveOnly reads O2_ORG_KINDS_OBSERVE_ONLY: empty or "false" is off, "true" is on.
func ParseOrgObserveOnly(v string) (bool, error) {
	switch strings.TrimSpace(v) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	}
	return false, fmt.Errorf("O2_ORG_KINDS_OBSERVE_ONLY: %q is not true or false", v)
}

// orgDisabledMessage is what a disabled kind's webhook and dormant controller say.
func orgDisabledMessage(kind string) string {
	return fmt.Sprintf("%s is an org-wide kind and is off in this operator; a cluster admin enables it with O2_ENABLE_ORG_KINDS (Helm: config.orgKinds)", kind)
}

// orgConsented reports whether the Config's credential owner allows org-wide kinds.
func orgConsented(config *o2operator.OpenObserveConfig) bool {
	for _, t := range strings.Split(config.Annotations[orgConsentAnnotation], ",") {
		if strings.TrimSpace(t) == orgConsentToken {
			return true
		}
	}
	return false
}

// orgConfig loads the Config of an org kind and checks its consent without contacting the server.
func orgConfig(ctx context.Context, c client.Reader, ref o2operator.ConfigReference, ns string) (*o2operator.OpenObserveConfig, string, error) {
	config, err := configref.Get(ctx, c, ref, ns)
	if err != nil {
		return nil, configErrorReason(err), err
	}
	if !orgConsented(config) {
		return nil, o2operator.ReasonOrgWideNotAllowed, &blocked{o2operator.ReasonOrgWideNotAllowed, fmt.Sprintf("Config %s/%s does not allow org-wide kinds: the owner of its credentials adds %q to its annotation %s",
			config.Namespace, config.Name, orgConsentToken, orgConsentAnnotation)}
	}
	return config, "", nil
}

// orgConnect builds the Config's client, read-only in Observe mode, and resolves the organization identifier.
func orgConnect(ctx context.Context, c client.Reader, config *o2operator.OpenObserveConfig, specOrg string, readOnly bool) (*openobserve.Client, string, string, error) {
	if err := checkConfigReady(config); err != nil {
		return nil, "", o2operator.ReasonConfigError, err
	}
	o2, err := newClientFromConfig(ctx, c, config)
	if err != nil {
		return nil, "", credentialsReason(err, o2operator.ReasonClientError), err
	}
	if readOnly {
		o2 = o2.ReadOnly()
	}
	org, err := o2.ResolveOrgIdentifier(ctx, firstNonEmpty(specOrg, config.Spec.Organization))
	if err != nil {
		return nil, "", o2operator.ReasonOrgResolveFailed, err
	}
	return o2, org, "", nil
}

// orgSingletonKey is the (endpoint, organization) an object manages; ok is false when its Config cannot be read.
func orgSingletonKey(ctx context.Context, c client.Reader, obj orgSingleton) (string, string, bool) {
	ref, specOrg, _ := obj.SingletonRef()
	st := obj.SingletonStatus()
	endpoint, org := st.Endpoint, st.Organization
	if endpoint == "" || org == "" {
		ns := ref.Namespace
		if ns == "" {
			ns = obj.GetNamespace()
		}
		config := &o2operator.OpenObserveConfig{}
		if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: ref.Name}, config); err == nil {
			endpoint = firstNonEmpty(endpoint, openobserve.CanonicalEndpoint(config.Spec.Endpoint))
			org = firstNonEmpty(org, specOrg, config.Spec.Organization)
		}
	}
	org = firstNonEmpty(org, specOrg)
	if endpoint == "" || org == "" {
		return "", "", false
	}
	return openobserve.CanonicalEndpoint(endpoint), strings.ToLower(org), true
}

// orgSingletonHolder returns another object of the kind holding (endpoint, org): the oldest one older than self when
// olderOnly is set, else any; objects being deleted still hold until they are gone.
func orgSingletonHolder(ctx context.Context, c client.Reader, list client.ObjectList, self orgSingleton, endpoint, org string, olderOnly bool) (client.Object, error) {
	if err := c.List(ctx, list); err != nil {
		return nil, fmt.Errorf("failed to list the objects of the kind: %w", err)
	}
	items, err := meta.ExtractList(list)
	if err != nil {
		return nil, err
	}
	var holder orgSingleton
	for _, item := range items {
		o, ok := item.(orgSingleton)
		if !ok || (o.GetNamespace() == self.GetNamespace() && o.GetName() == self.GetName()) {
			continue
		}
		e, g, ok := orgSingletonKey(ctx, c, o)
		if !ok || e != openobserve.CanonicalEndpoint(endpoint) || g != strings.ToLower(org) {
			continue
		}
		if olderOnly && !orgOlder(o, self) {
			continue
		}
		if holder == nil || orgOlder(o, holder) {
			holder = o
		}
	}
	if holder == nil {
		return nil, nil
	}
	return holder, nil
}

// orgOlder orders by creation time, then namespace/name, so every reconcile picks the same winner.
func orgOlder(a, b client.Object) bool {
	ta, tb := a.GetCreationTimestamp(), b.GetCreationTimestamp()
	if !ta.Equal(&tb) {
		if ta.IsZero() {
			return false
		}
		if tb.IsZero() {
			return true
		}
		return ta.Before(&tb)
	}
	return a.GetNamespace()+"/"+a.GetName() < b.GetNamespace()+"/"+b.GetName()
}

// orgDrift names the wanted fields the server holds with another value.
func orgDrift(want, have map[string]interface{}) []string {
	var out []string
	for k, w := range want {
		if !reflect.DeepEqual(orgNormalize(w), orgNormalize(have[k])) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// orgNormalize round-trips v through JSON, so typed and decoded values compare equal.
func orgNormalize(v interface{}) interface{} {
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out interface{}
	if json.Unmarshal(raw, &out) != nil {
		return v
	}
	return out
}

// orgDriftCondition sets Drifted, listing the fields that differ from the spec.
func orgDriftCondition(conds *[]metav1.Condition, generation int64, drifted []string) {
	c := metav1.Condition{Type: "Drifted", Status: metav1.ConditionFalse, ObservedGeneration: generation, Reason: o2operator.ReasonInSync,
		Message: "the server holds every managed field as the spec sets it"}
	if len(drifted) > 0 {
		c.Status, c.Reason, c.Message = metav1.ConditionTrue, o2operator.ReasonDrifted, "fields that differ from the spec: "+strings.Join(drifted, ", ")
	}
	meta.SetStatusCondition(conds, c)
}

// orgTokenSecretCheck refuses a Secret the operator did not create or cannot change, probing a data write by dry run before a token is issued.
func orgTokenSecretCheck(ctx context.Context, c client.Client, owner metav1.Object, name, key, kind string) error {
	sec := &corev1.Secret{}
	err := c.Get(ctx, types.NamespacedName{Namespace: owner.GetNamespace(), Name: name}, sec)
	if errors.IsNotFound(err) {
		probe := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: owner.GetNamespace()}, Type: corev1.SecretTypeOpaque}
		return secretWriteError(name, c.Create(ctx, probe, client.DryRunAll))
	}
	if err != nil {
		return err
	}
	if !metav1.IsControlledBy(sec, owner) {
		return &blocked{o2operator.ReasonSecretNotOwned, fmt.Sprintf("Secret %s exists and was not created for this %s; the operator writes tokens only to Secrets it owns", name, kind)}
	}
	if err := secretImmutableError(sec); err != nil {
		return err
	}
	// An unchanged update passes checks that refuse new data, so the probe carries a changed value.
	probe := sec.DeepCopy()
	probe.Data = map[string][]byte{key: []byte("probe")}
	return secretWriteError(name, c.Update(ctx, probe, client.DryRunAll))
}

// orgTokenSecretHolds reports whether the owned Secret holds a token for the token ID under the annotation.
func orgTokenSecretHolds(ctx context.Context, c client.Reader, owner metav1.Object, name, key, annotation, id string) bool {
	sec := &corev1.Secret{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: owner.GetNamespace(), Name: name}, sec); err != nil {
		return false
	}
	return metav1.IsControlledBy(sec, owner) && sec.Annotations[annotation] == id && len(sec.Data[key]) > 0
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}
