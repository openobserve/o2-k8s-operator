package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/tools/record"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/promrule"
)

const (
	maxStatusFailures = 20
	maxTagLength      = 200
	// unsupportedRetry is how long a refused server is left alone before it is probed again, e.g. after an upgrade.
	unsupportedRetry = 10 * time.Minute
)

var (
	// PrometheusRuleGVK is the prometheus-operator PrometheusRule kind; it is read, never written.
	PrometheusRuleGVK = schema.GroupVersionKind{Group: "monitoring.coreos.com", Version: "v1", Kind: "PrometheusRule"}

	errServerUnsupported = stderrors.New("OpenObserve server does not support PrometheusRuleBinding")
	// errCrossNamespace marks a namespaceSelector reaching beyond the binding's namespace without a grant.
	errCrossNamespace = stderrors.New("cross-namespace PrometheusRule selection is not allowed for this binding")
)

// EnvCrossNamespaceBindings lists the namespaces whose bindings may read rules from other namespaces ("*" for all).
const EnvCrossNamespaceBindings = "O2_PROMRULE_CROSS_NAMESPACE_BINDINGS"

// PrometheusRuleBindingReconciler syncs the PrometheusRules a binding selects into OpenObserve alerts.
type PrometheusRuleBindingReconciler struct {
	client.Client
	// APIReader lists PrometheusRules uncached, so a missing CRD is a status, not a failed informer.
	APIReader            client.Reader
	Scheme               *runtime.Scheme
	Recorder             record.EventRecorder
	Discovery            discovery.DiscoveryInterface
	Concurrency          int
	ReconcileInterval    time.Duration
	WatchPrometheusRules bool
	// ClusterID scopes ownership tags so two clusters binding the same org never prune each other.
	ClusterID string
	// verified records the endpoint and org pairs whose alert storage has been checked.
	verified  sync.Map
	refusedAt sync.Map
}

// bindingSync carries one reconcile's working state.
type bindingSync struct {
	binding  *o2operator.PrometheusRuleBinding
	o2       *openobserve.Client
	org      string
	folderID string
	desired  map[string]*promrule.DesiredAlert
	// live holds the key of every alerting rule that still exists, translated or not; only other keys are pruned.
	live      map[string]bool
	failures  []promrule.Issue
	selected  int
	alerting  int
	recording int
	managed   int
	// pruneFailed counts the failures that are alerts of removed rules left undeleted.
	pruneFailed int
	// pruneSafe is false when any selected object could not be read, so absence proves nothing.
	pruneSafe bool
	// planOnly resolves the folder without creating it, for a DryRun plan; folderMissing names a folder Enforce would create
	planOnly      bool
	folderMissing string
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=prometheusrulebindings,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=openobserve.ai,resources=prometheusrulebindings/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=openobserve.ai,resources=prometheusrulebindings/finalizers,verbs=update
// +kubebuilder:rbac:groups=monitoring.coreos.com,resources=prometheusrules,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=list
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// Reconcile drives one binding to its desired set of alerts.
func (r *PrometheusRuleBindingReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	binding := &o2operator.PrometheusRuleBinding{}
	if err := r.Get(ctx, req.NamespacedName, binding); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, binding, alertFinalizer, r.dryRunKind(binding)); handled {
		return result, err
	}

	if !binding.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, binding)
	}
	if !controllerutil.ContainsFinalizer(binding, alertFinalizer) {
		controllerutil.AddFinalizer(binding, alertFinalizer)
		if err := r.Update(ctx, binding); err != nil {
			return ctrl.Result{}, err
		}
	}

	previousOrg := binding.Status.Organization
	s, err := r.connect(ctx, binding)
	if err != nil {
		r.setReady(binding, metav1.ConditionFalse, credentialsReason(err, o2operator.ReasonConnectFailed), err.Error())
		return r.finish(ctx, binding, nil, err)
	}
	served, err := PrometheusRulesServed(r.Discovery)
	if err != nil {
		r.setReady(binding, metav1.ConditionFalse, o2operator.ReasonDiscoveryFailed, err.Error())
		return r.finish(ctx, binding, nil, err)
	}
	if !served {
		r.setReady(binding, metav1.ConditionFalse, o2operator.ReasonPrometheusRuleCRDMissing,
			"the PrometheusRule CRD (monitoring.coreos.com/v1) is not installed; nothing is changed in OpenObserve")
		return r.finish(ctx, binding, nil, nil)
	}
	opts, err := promrule.OptionsFromBinding(&binding.Spec)
	if err != nil {
		r.setReady(binding, metav1.ConditionFalse, o2operator.ReasonInvalidSpec, err.Error())
		return r.finish(ctx, binding, nil, nil)
	}
	if err := r.collectDesired(ctx, s, opts); err != nil {
		if stderrors.Is(err, errCrossNamespace) {
			// Nothing is applied, so alerts already created from other namespaces are kept, not pruned.
			r.setReady(binding, metav1.ConditionFalse, o2operator.ReasonCrossNamespaceNotAllowed, err.Error())
			return r.finish(ctx, binding, nil, nil)
		}
		r.setReady(binding, metav1.ConditionFalse, o2operator.ReasonRulesUnavailable, err.Error())
		return r.finish(ctx, binding, nil, err)
	}
	// The old organization's alerts go only once the new one's desired set is known, so a failed read changes nothing.
	if previousOrg != "" && previousOrg != s.org {
		if !s.pruneSafe || len(s.failures) > 0 {
			// A zero selection or an untranslated rule would lose its alert, so the move waits and the old organization stays.
			r.setReady(binding, metav1.ConditionFalse, o2operator.ReasonOrgChangeWaiting, fmt.Sprintf("the organization changed from %s to %s, "+
				"but %d PrometheusRule objects are selected and %d rules failed to translate for %s; the alerts in %s are kept "+
				"until the selection is non-empty and every rule translates", previousOrg, s.org, s.selected, len(s.failures), s.org, previousOrg))
			return r.finish(ctx, binding, nil, nil)
		}
		if err := r.deleteOwned(ctx, s.o2, previousOrg, binding); err != nil {
			r.setReady(binding, metav1.ConditionFalse, o2operator.ReasonOrgChangeFailed, err.Error())
			return r.finish(ctx, binding, nil, err)
		}
	}
	binding.Status.Organization = s.org
	if err := r.apply(ctx, s); err != nil {
		if stderrors.Is(err, errServerUnsupported) {
			r.setReady(binding, metav1.ConditionFalse, o2operator.ReasonServerUnsupported, err.Error())
			return r.finish(ctx, binding, s, nil)
		}
		r.setReady(binding, metav1.ConditionFalse, o2operator.ReasonApplyFailed, err.Error())
		return r.finish(ctx, binding, s, err)
	}
	if len(s.failures) > 0 {
		msg := fmt.Sprintf("%d of %d alerting rules could not be applied", len(s.failures)-s.pruneFailed, s.alerting)
		if s.pruneFailed > 0 {
			msg += fmt.Sprintf("; %d alerts of removed rules could not be deleted", s.pruneFailed)
		}
		r.setReady(binding, metav1.ConditionFalse, o2operator.ReasonPartiallySynced, msg)
	} else {
		r.setReady(binding, metav1.ConditionTrue, o2operator.ReasonSynced, fmt.Sprintf("%d alerting rules synced", s.alerting))
	}
	return r.finish(ctx, binding, s, nil)
}

// SetupWithManager registers the controller, watching PrometheusRules only when their CRD exists.
func (r *PrometheusRuleBindingReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	// Status writes must not re-trigger a full sync; the periodic requeue covers everything else.
	b := ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.PrometheusRuleBinding{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency})
	if r.WatchPrometheusRules {
		rule := &unstructured.Unstructured{}
		rule.SetGroupVersionKind(PrometheusRuleGVK)
		// Label changes matter too: a rule leaving a selector must still trigger pruning.
		b = b.Watches(rule, handler.EnqueueRequestsFromMapFunc(r.allBindings),
			builder.WithPredicates(predicate.Or(predicate.GenerationChangedPredicate{}, predicate.LabelChangedPredicate{})))
	}
	return b.Complete(r)
}

// allBindings enqueues every binding: a rule that stops matching a selector must still trigger pruning.
func (r *PrometheusRuleBindingReconciler) allBindings(ctx context.Context, _ client.Object) []reconcile.Request {
	var list o2operator.PrometheusRuleBindingList
	if err := r.List(ctx, &list); err != nil {
		log.FromContext(ctx).Error(err, "Failed to list PrometheusRuleBindings")
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for _, b := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: b.Namespace, Name: b.Name}})
	}
	return reqs
}

func (r *PrometheusRuleBindingReconciler) connect(ctx context.Context, binding *o2operator.PrometheusRuleBinding) (*bindingSync, error) {
	config, err := resolveConfigRef(ctx, r.Client, binding.Spec.ConfigRef, binding.Namespace)
	if err != nil {
		return nil, err
	}
	o2, err := newClientFromConfig(ctx, r.Client, config)
	if err != nil {
		return nil, err
	}
	orgName := binding.Spec.Org
	if orgName == "" {
		orgName = config.Spec.Organization
	}
	if orgName == "" {
		orgName = "default"
	}
	org, err := o2.ResolveOrgIdentifier(ctx, orgName)
	if err != nil {
		return nil, fmt.Errorf("resolve organization %q: %w", orgName, err)
	}
	return &bindingSync{
		binding:   binding,
		o2:        o2,
		org:       org,
		desired:   map[string]*promrule.DesiredAlert{},
		live:      map[string]bool{},
		pruneSafe: true,
	}, nil
}

// verifyServer reads back the first alert created on an endpoint and org, and
// refuses servers that silently dropped the ownership tags or the pending period.
// Version strings are not used: builds from main carry stale version numbers.
func (r *PrometheusRuleBindingReconciler) verifyServer(ctx context.Context, s *bindingSync, alertID string) error {
	key := serverKey(s)
	if v, ok := r.verified.Load(key); ok && v.(bool) {
		return nil
	}
	stored, err := s.o2.GetAlertRaw(ctx, s.org, alertID)
	if err != nil {
		return fmt.Errorf("read back alert %s: %w", alertID, err)
	}
	if missing := missingCapabilities(stored); missing != "" {
		r.verified.Store(key, false)
		r.refusedAt.Store(key, time.Now())
		if err := s.o2.DeleteAlertWithFolder(ctx, s.org, alertID, s.folderID); err != nil {
			return fmt.Errorf("%w (%s), and removing the test alert failed: %v", errServerUnsupported, missing, err)
		}
		return fmt.Errorf("%w: the server dropped %s", errServerUnsupported, missing)
	}
	r.verified.Store(key, true)
	return nil
}

// recentlyRefused reports whether this endpoint and org failed verification within unsupportedRetry.
func (r *PrometheusRuleBindingReconciler) recentlyRefused(s *bindingSync) bool {
	at, ok := r.refusedAt.Load(serverKey(s))
	return ok && time.Since(at.(time.Time)) < unsupportedRetry
}

func serverKey(s *bindingSync) string {
	return s.o2.BaseURL + "|" + s.org
}

func missingCapabilities(stored map[string]interface{}) string {
	tags, _ := stored["tags"].([]interface{})
	hasManaged := false
	for _, t := range tags {
		if fmt.Sprint(t) == promrule.TagManagedBy {
			hasManaged = true
		}
	}
	switch {
	case !hasManaged:
		return "alert tags"
	case stored["pending_period_sec"] == nil:
		return "pending_period_sec"
	}
	return ""
}

// bindingID is the ownership value for one binding: cluster, namespace and name, hashed if too long for a tag.
func (r *PrometheusRuleBindingReconciler) bindingID(b *o2operator.PrometheusRuleBinding) string {
	id := promrule.NormalizeTag(r.ClusterID + "/" + b.Namespace + "/" + b.Name)
	if len(promrule.TagBindingPrefix)+len(id) <= maxTagLength {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}

// collectDesired lists the selected rules and translates them into payloads.
func (r *PrometheusRuleBindingReconciler) collectDesired(ctx context.Context, s *bindingSync, opts promrule.Options) error {
	rules, err := r.selectRules(ctx, s.binding)
	if err != nil {
		return err
	}
	s.selected = len(rules)
	if s.selected == 0 {
		// A selector typo must not delete every alert; deleting the binding is the way to remove them all.
		s.pruneSafe = false
		r.Recorder.Event(s.binding, corev1.EventTypeWarning, o2operator.ReasonNoRulesSelected,
			"ruleSelector matches no PrometheusRule; existing alerts are kept. Delete the binding to remove them")
	}

	folder := s.binding.Spec.Folder
	if folder == "" {
		folder = "default"
	}
	if s.planOnly {
		if err := s.planFolder(ctx, folder); err != nil {
			return err
		}
	} else if s.folderID, err = s.o2.GetOrCreateFolder(s.org, "alerts", folder); err != nil {
		return fmt.Errorf("resolve folder %q: %w", folder, err)
	}
	streams, err := s.o2.ListMetricStreamNames(ctx, s.org)
	if err != nil {
		return fmt.Errorf("list metrics streams: %w", err)
	}

	for i := range rules {
		r.translateObject(&rules[i], s, opts, streams)
	}
	return nil
}

func (r *PrometheusRuleBindingReconciler) translateObject(obj *unstructured.Unstructured, s *bindingSync, opts promrule.Options, streams []string) {
	src := promrule.Source{Namespace: obj.GetNamespace(), Name: obj.GetName()}
	groups, err := promrule.GroupsFromUnstructured(obj)
	if err != nil {
		issue := promrule.Issue{Source: src, Message: err.Error()}
		s.failures = append(s.failures, issue)
		s.pruneSafe = false
		r.Recorder.Event(obj, corev1.EventTypeWarning, o2operator.ReasonTranslationFailed, issue.String())
		return
	}
	res := promrule.Translate(src, groups, opts)
	s.recording += res.RecordingRules
	s.alerting += len(res.RuleKeys)
	for _, k := range res.RuleKeys {
		s.live[k] = true
	}
	for _, w := range res.Warnings {
		r.Recorder.Event(obj, corev1.EventTypeWarning, o2operator.ReasonTranslationWarning, w.String())
	}
	for _, f := range res.Failures {
		s.failures = append(s.failures, f)
		r.Recorder.Event(obj, corev1.EventTypeWarning, o2operator.ReasonTranslationFailed, f.String())
	}
	for i := range res.Alerts {
		d := res.Alerts[i]
		stream := promrule.ResolveStream(d.MetricCandidates, streams)
		if stream == "" {
			issue := promrule.Issue{Source: src, Group: d.Group, Alert: d.Alert, Key: d.Key,
				Message: fmt.Sprintf("no metrics stream exists in org %s yet; retrying", s.org)}
			s.failures = append(s.failures, issue)
			continue
		}
		d.Finalize(stream, r.bindingID(s.binding))
		s.desired[d.Key] = &d
	}
}

// selectRules returns the PrometheusRule objects in scope that match the binding's selector.
func (r *PrometheusRuleBindingReconciler) selectRules(ctx context.Context, binding *o2operator.PrometheusRuleBinding) ([]unstructured.Unstructured, error) {
	selector, err := metav1.LabelSelectorAsSelector(&binding.Spec.RuleSelector)
	if err != nil {
		return nil, fmt.Errorf("ruleSelector: %w", err)
	}
	namespaces, err := r.namespacesInScope(ctx, binding)
	if err != nil {
		return nil, err
	}
	var out []unstructured.Unstructured
	for _, ns := range namespaces {
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(PrometheusRuleGVK.GroupVersion().WithKind(PrometheusRuleGVK.Kind + "List"))
		err := r.APIReader.List(ctx, list, client.InNamespace(ns), client.MatchingLabelsSelector{Selector: selector})
		if err != nil {
			return nil, fmt.Errorf("list PrometheusRules in %q: %w", ns, err)
		}
		out = append(out, list.Items...)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].GetNamespace() != out[j].GetNamespace() {
			return out[i].GetNamespace() < out[j].GetNamespace()
		}
		return out[i].GetName() < out[j].GetName()
	})
	return out, nil
}

func (r *PrometheusRuleBindingReconciler) namespacesInScope(ctx context.Context, binding *o2operator.PrometheusRuleBinding) ([]string, error) {
	if binding.Spec.NamespaceSelector == nil {
		return []string{binding.Namespace}, nil
	}
	selector, err := metav1.LabelSelectorAsSelector(binding.Spec.NamespaceSelector)
	if err != nil {
		return nil, fmt.Errorf("namespaceSelector: %w", err)
	}
	granted := crossNamespaceGranted(binding.Namespace)
	if selector.Empty() {
		if !granted {
			return nil, fmt.Errorf("%w: an empty namespaceSelector selects every namespace; list namespace %q in %s "+
				"on the operator, or remove namespaceSelector to read only this namespace", errCrossNamespace, binding.Namespace,
				EnvCrossNamespaceBindings)
		}
		return []string{metav1.NamespaceAll}, nil
	}
	var list corev1.NamespaceList
	if err := r.APIReader.List(ctx, &list, client.MatchingLabelsSelector{Selector: selector}); err != nil {
		return nil, fmt.Errorf("list namespaces: %w", err)
	}
	out := make([]string, 0, len(list.Items))
	for _, ns := range list.Items {
		if ns.Name != binding.Namespace && !granted {
			return nil, fmt.Errorf("%w: namespaceSelector matches namespace %q; list namespace %q in %s on the operator",
				errCrossNamespace, ns.Name, binding.Namespace, EnvCrossNamespaceBindings)
		}
		out = append(out, ns.Name)
	}
	return out, nil
}

// crossNamespaceGranted reports whether bindings in ns may read PrometheusRules from other namespaces
func crossNamespaceGranted(ns string) bool {
	for _, entry := range strings.Split(os.Getenv(EnvCrossNamespaceBindings), ",") {
		if entry = strings.TrimSpace(entry); entry == "*" || entry == ns {
			return true
		}
	}
	return false
}

// apply diffs the desired alerts against the ones this binding owns and converges them.
func (r *PrometheusRuleBindingReconciler) apply(ctx context.Context, s *bindingSync) error {
	if r.recentlyRefused(s) {
		return fmt.Errorf("%w: it dropped alert tags or pending_period_sec on an earlier probe; retrying after %s", errServerUnsupported, unsupportedRetry)
	}
	owned, err := r.ownedAlerts(ctx, s.o2, s.org, s.binding)
	if err != nil {
		return err
	}
	byKey := map[string][]openobserve.TaggedAlert{}
	for _, a := range owned {
		key := promrule.TagValue(a.Tags, promrule.TagRulePrefix)
		byKey[key] = append(byKey[key], a)
	}

	keys := make([]string, 0, len(s.desired))
	for k := range s.desired {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		d := s.desired[key]
		candidates := byKey[key]
		delete(byKey, key)
		if len(candidates) > 1 {
			r.reportDuplicates(s, d, candidates)
			continue
		}
		var current *openobserve.TaggedAlert
		if len(candidates) == 1 {
			current = &candidates[0]
		}
		if err := r.converge(ctx, s, d, current); err != nil {
			if stderrors.Is(err, errServerUnsupported) {
				return err
			}
			s.failures = append(s.failures, promrule.Issue{Source: d.Source, Group: d.Group, Alert: d.Alert, Key: key, Message: err.Error()})
			if current != nil {
				s.managed++
			}
			continue
		}
		s.managed++
	}
	r.prune(ctx, s, byKey)
	return nil
}

// ownedAlerts lists the alerts this binding owns in org. Tags alone do not prove
// ownership: a UI clone copies them but is owned by whoever cloned it.
func (r *PrometheusRuleBindingReconciler) ownedAlerts(ctx context.Context, o2 *openobserve.Client, org string, b *o2operator.PrometheusRuleBinding) ([]openobserve.TaggedAlert, error) {
	tagged, err := o2.ListAlertsWithTags(ctx, org, r.ownerTags(b))
	if err != nil {
		return nil, fmt.Errorf("list managed alerts: %w", err)
	}
	owned := make([]openobserve.TaggedAlert, 0, len(tagged))
	for _, a := range tagged {
		if strings.EqualFold(a.Owner, o2.Username) && promrule.IsManagedCopy(a.Name, a.Tags) {
			owned = append(owned, a)
			continue
		}
		why := fmt.Sprintf("is owned by %q, not %q", a.Owner, o2.Username)
		if !promrule.IsManagedCopy(a.Name, a.Tags) {
			why = "was renamed or cloned"
		}
		r.Recorder.Eventf(b, corev1.EventTypeWarning, o2operator.ReasonCloneIgnored,
			"Alert %q carries this binding's tags but %s; it is left untouched. Remove its %s tag to detach it",
			a.Name, why, promrule.TagManagedBy)
	}
	return owned, nil
}

// deleteOwned removes every alert this binding owns in org.
func (r *PrometheusRuleBindingReconciler) deleteOwned(ctx context.Context, o2 *openobserve.Client, org string, b *o2operator.PrometheusRuleBinding) error {
	owned, err := r.ownedAlerts(ctx, o2, org, b)
	if err != nil {
		return err
	}
	perKey := map[string]int{}
	for _, a := range owned {
		perKey[promrule.TagValue(a.Tags, promrule.TagRulePrefix)]++
	}
	for _, a := range owned {
		if perKey[promrule.TagValue(a.Tags, promrule.TagRulePrefix)] > 1 {
			r.Recorder.Eventf(b, corev1.EventTypeWarning, o2operator.ReasonDuplicateIgnored, "Alert %s (%q) has a same-name copy and is left in place", a.AlertID, a.Name)
			continue
		}
		if err := o2.DeleteAlertWithFolder(ctx, org, a.AlertID, a.FolderID); err != nil {
			return fmt.Errorf("delete alert %q in org %s: %w", a.Name, org, err)
		}
	}
	return nil
}

// prune deletes alerts whose rule no longer exists in any selected object.
func (r *PrometheusRuleBindingReconciler) prune(ctx context.Context, s *bindingSync, byKey map[string][]openobserve.TaggedAlert) {
	for key, alerts := range byKey {
		if !s.pruneSafe || s.live[key] || len(alerts) > 1 {
			s.managed += len(alerts)
			continue
		}
		for _, a := range r.deleteAlerts(ctx, s, alerts, "rule removed") {
			s.failures = append(s.failures, promrule.Issue{Source: promrule.Source{Name: "(removed rule)"}, Alert: a.Name, Key: key,
				Message: fmt.Sprintf("its rule was removed but deleting alert %s failed; retrying", a.AlertID)})
			s.pruneFailed++
		}
	}
}

// converge creates, moves or updates one alert so it matches the desired payload.
func (r *PrometheusRuleBindingReconciler) converge(ctx context.Context, s *bindingSync, d *promrule.DesiredAlert, current *openobserve.TaggedAlert) error {
	if current == nil {
		body, err := json.Marshal(d.Payload)
		if err != nil {
			return err
		}
		resp, err := s.o2.CreateAlertRaw(ctx, s.org, s.folderID, body)
		if err != nil {
			return fmt.Errorf("create: %w", err)
		}
		if err := r.verifyServer(ctx, s, resp.ID); err != nil {
			return err
		}
		r.Recorder.Eventf(s.binding, corev1.EventTypeNormal, o2operator.ReasonAlertCreated, "Created alert %q from %s", d.Payload.Name, d.Source)
		return nil
	}

	if current.FolderID != s.folderID {
		if err := r.move(ctx, s, current); err != nil {
			return err
		}
	}

	if promrule.TagValue(current.Tags, promrule.TagHashPrefix) == d.Hash() {
		return nil
	}
	payload := d.Payload
	payload.Enabled = current.Enabled
	if d.EnabledOverride != nil {
		payload.Enabled = *d.EnabledOverride
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if err := s.o2.UpdateAlertRaw(ctx, s.org, current.AlertID, s.folderID, body); err != nil {
		return fmt.Errorf("update: %w", err)
	}
	r.Recorder.Eventf(s.binding, corev1.EventTypeNormal, o2operator.ReasonAlertUpdated, "Updated alert %q from %s", d.Payload.Name, d.Source)
	return nil
}

// move relocates an alert to the binding's folder, keeping its id and history.
func (r *PrometheusRuleBindingReconciler) move(ctx context.Context, s *bindingSync, current *openobserve.TaggedAlert) error {
	if err := s.o2.MoveAlerts(ctx, s.org, current.FolderID, s.folderID, []string{current.AlertID}); err != nil {
		return fmt.Errorf("move to folder %s: %w", s.folderID, err)
	}
	current.FolderID = s.folderID
	return nil
}

// reportDuplicates leaves every copy of a rule's alert untouched: a same-name UI clone is
// indistinguishable from a crash duplicate, so only a person can pick the one to keep.
func (r *PrometheusRuleBindingReconciler) reportDuplicates(s *bindingSync, d *promrule.DesiredAlert, copies []openobserve.TaggedAlert) {
	ids := make([]string, 0, len(copies))
	for _, a := range copies {
		ids = append(ids, a.AlertID)
	}
	msg := fmt.Sprintf("%d alerts carry this rule's ownership tags (%s); none is changed until all but one are deleted or have their %s tag removed",
		len(copies), strings.Join(ids, ", "), promrule.TagManagedBy)
	r.Recorder.Event(s.binding, corev1.EventTypeWarning, o2operator.ReasonDuplicateIgnored, msg)
	s.failures = append(s.failures, promrule.Issue{Source: d.Source, Group: d.Group, Alert: d.Alert, Key: d.Key, Message: msg})
	s.managed += len(copies)
}

// deleteAlerts deletes alerts and returns the ones it could not delete.
func (r *PrometheusRuleBindingReconciler) deleteAlerts(ctx context.Context, s *bindingSync, alerts []openobserve.TaggedAlert, why string) []openobserve.TaggedAlert {
	var failed []openobserve.TaggedAlert
	for _, a := range alerts {
		if err := s.o2.DeleteAlertWithFolder(ctx, s.org, a.AlertID, a.FolderID); err != nil {
			s.managed++
			failed = append(failed, a)
			r.Recorder.Eventf(s.binding, corev1.EventTypeWarning, o2operator.ReasonDeleteFailed, "Failed to delete alert %q (%s): %v", a.Name, why, err)
			continue
		}
		r.Recorder.Eventf(s.binding, corev1.EventTypeNormal, o2operator.ReasonAlertDeleted, "Deleted alert %q (%s)", a.Name, why)
	}
	return failed
}

// finalize deletes every alert this binding owns, then releases the binding.
func (r *PrometheusRuleBindingReconciler) finalize(ctx context.Context, binding *o2operator.PrometheusRuleBinding) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(binding, alertFinalizer) {
		return ctrl.Result{}, nil
	}
	s, err := r.connect(ctx, binding)
	if err == nil {
		// The alerts live where they were last applied, which a changed Config org does not move.
		err = r.deleteOwned(ctx, s.o2, firstNonEmpty(binding.Status.Organization, s.org), binding)
	}
	left := fmt.Sprintf("the alerts of PrometheusRuleBinding %s/%s", binding.Namespace, binding.Name)
	if err != nil && keepFinalizer(ctx, r.Client, binding, left, err) {
		err = fmt.Errorf("clean up alerts of deleted binding: %w", err)
		log.FromContext(ctx).Info("Failed to clean up the alerts of a deleted binding, will retry", "binding", binding.Name, "error", err.Error())
		if _, changed := deleteFailure(&binding.Status.Conditions, binding.Generation, err); changed {
			if updateErr := r.Status().Update(ctx, binding); updateErr != nil && !errors.IsConflict(updateErr) {
				log.FromContext(ctx).Error(updateErr, "Failed to update status")
			}
		}
		return deleteRetry(err)
	}
	forgetBindingMetrics(binding)
	controllerutil.RemoveFinalizer(binding, alertFinalizer)
	return ctrl.Result{}, r.Update(ctx, binding)
}

// finish writes status and metrics, then schedules the next pass.
func (r *PrometheusRuleBindingReconciler) finish(ctx context.Context, binding *o2operator.PrometheusRuleBinding, s *bindingSync, reconcileErr error) (ctrl.Result, error) {
	now := metav1.Now()
	st := &binding.Status
	st.ObservedGeneration = binding.Generation
	st.LastSyncTime = &now
	if s != nil {
		st.SelectedRules = s.selected
		st.AlertingRules = s.alerting
		st.RecordingRulesSkipped = s.recording
		st.ManagedAlerts = s.managed
		st.FailedRules = len(s.failures)
		st.Failures = statusFailures(s.failures)
	}
	recordBindingMetrics(binding, s, reconcileErr)

	// The cached copy lags our own finalizer update, so read through the API and retry on conflict.
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		fresh := &o2operator.PrometheusRuleBinding{}
		if err := r.APIReader.Get(ctx, types.NamespacedName{Namespace: binding.Namespace, Name: binding.Name}, fresh); err != nil {
			return err
		}
		fresh.Status = binding.Status
		return r.Status().Update(ctx, fresh)
	})
	if err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if reconcileErr != nil {
		r.Recorder.Event(binding, corev1.EventTypeWarning, o2operator.ReasonSyncFailed, reconcileErr.Error())
	}
	interval := r.ReconcileInterval
	if interval <= 0 {
		interval = time.Minute
	}
	return ctrl.Result{RequeueAfter: interval}, nil
}

func (r *PrometheusRuleBindingReconciler) setReady(binding *o2operator.PrometheusRuleBinding, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&binding.Status.Conditions, metav1.Condition{
		Type:               "Ready",
		Status:             status,
		ObservedGeneration: binding.Generation,
		Reason:             reason,
		Message:            message,
	})
}

// PrometheusRulesServed reports whether the cluster serves the PrometheusRule kind.
func PrometheusRulesServed(dc discovery.DiscoveryInterface) (bool, error) {
	resources, err := dc.ServerResourcesForGroupVersion(PrometheusRuleGVK.GroupVersion().String())
	if errors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, res := range resources.APIResources {
		if res.Kind == PrometheusRuleGVK.Kind {
			return true, nil
		}
	}
	return false, nil
}

// resolveConfigRef loads a Config that grants defaultNamespace and requires it to be Ready.
func resolveConfigRef(ctx context.Context, c client.Reader, ref o2operator.ConfigReference, defaultNamespace string) (*o2operator.OpenObserveConfig, error) {
	return resolveReadyConfig(ctx, c, ref, defaultNamespace)
}

func (r *PrometheusRuleBindingReconciler) ownerTags(b *o2operator.PrometheusRuleBinding) []string {
	return []string{promrule.TagManagedBy, promrule.TagBindingPrefix + r.bindingID(b)}
}

func statusFailures(issues []promrule.Issue) []o2operator.PrometheusRuleFailure {
	if len(issues) > maxStatusFailures {
		issues = issues[len(issues)-maxStatusFailures:]
	}
	out := make([]o2operator.PrometheusRuleFailure, 0, len(issues))
	for _, i := range issues {
		out = append(out, o2operator.PrometheusRuleFailure{
			Rule:   i.Source.String(),
			Group:  i.Group,
			Alert:  i.Alert,
			Reason: i.Message,
		})
	}
	return out
}
