package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const syntheticFinalizer = "openobserve.ai/synthetic-finalizer"

// syntheticRetry is how long a check waits for its Secrets, or before retrying a delete.
const syntheticRetry = 30 * time.Second

// SyntheticReconciler reconciles an OpenObserveSynthetic object
type SyntheticReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	Concurrency    int
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=synthetics,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=synthetics/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=synthetics/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

// Reconcile creates, updates and deletes the synthetic check a Synthetic resource declares.
func (r *SyntheticReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	syn := &o2operator.OpenObserveSynthetic{}
	if err := r.Get(ctx, req.NamespacedName, syn); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, syn, syntheticFinalizer, r.dryRunKind(syn)); handled {
		return result, err
	}
	if !syn.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, syn)
	}
	if !controllerutil.ContainsFinalizer(syn, syntheticFinalizer) {
		controllerutil.AddFinalizer(syn, syntheticFinalizer)
		if err := r.Update(ctx, syn); err != nil {
			return ctrl.Result{}, err
		}
	}
	if b := unresolvedCredentials(openobserve.PlaceholderPaths(syn.Spec)); b != nil {
		readyCondition(&syn.Status.Conditions, syn.Generation, metav1.ConditionFalse, b.reason, b.msg)
		if err := r.Status().Update(ctx, syn); err != nil && !errors.IsConflict(err) {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	o2, org, reason, err := connectOrg(ctx, r.Client, syn.Spec.ConfigRef, syn.Namespace, syn.Spec.Org)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, syn, reason, err)
	}
	if syn.Status.SyntheticID != "" && syn.Status.ObservedGeneration == syn.Generation && !resyncDue(syn.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}
	body, sources, err := r.check(ctx, syn)
	if err != nil {
		return ctrl.Result{RequeueAfter: syntheticRetry}, r.fail(ctx, syn, o2operator.ReasonSecretError, err)
	}
	// The spec check above cannot see Secret values, so the resolved body is checked before anything is created, moved or written.
	if b := unresolvedOutbound(body, sources); b != nil {
		readyCondition(&syn.Status.Conditions, syn.Generation, metav1.ConditionFalse, b.reason, b.msg)
		if err := r.Status().Update(ctx, syn); err != nil && !errors.IsConflict(err) {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: syntheticRetry}, nil
	}
	folderID, err := resolveFolderID(o2, org, "synthetics", syn.Spec.FolderName, syn.Spec.FolderID)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, syn, syntheticReason(err, o2operator.ReasonFolderError), err)
	}

	id, action, err := r.write(ctx, syn, o2, org, folderID, body)
	if b, ok := err.(*blocked); ok {
		readyCondition(&syn.Status.Conditions, syn.Generation, metav1.ConditionFalse, b.reason, b.msg)
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, r.Status().Update(ctx, syn)
	}
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, syn, syntheticReason(err, o2operator.ReasonSyncFailed), err)
	}
	syn.Status.SyntheticID, syn.Status.Organization, syn.Status.FolderID = id, org, folderID
	syn.Status.ObservedGeneration = syn.Generation
	syn.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&syn.Status.Conditions, syn.Generation, metav1.ConditionTrue, action, fmt.Sprintf("synthetic %q synced as %s", syn.Spec.Name, id))
	if err := r.Status().Update(ctx, syn); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Synthetic synced", "name", syn.Spec.Name, "syntheticID", id, "action", action)
	return resyncResult(r.ResyncInterval), nil
}

// write creates, adopts, moves or updates the check and returns its ID and the action taken.
func (r *SyntheticReconciler) write(ctx context.Context, syn *o2operator.OpenObserveSynthetic, o2 *openobserve.Client, org, folderID string, body *openobserve.Synthetic) (string, string, error) {
	id, action := syn.Status.SyntheticID, o2operator.ReasonUpdated
	if id == "" {
		existing, err := o2.FindSynthetics(ctx, org, body.Name)
		if err != nil {
			return "", "", err
		}
		switch {
		case len(existing) > 0 && !syn.Spec.Adopt:
			return "", "", &blocked{o2operator.ReasonSyntheticExists,
				fmt.Sprintf("a synthetic named %q already exists; set spec.adopt: true to manage it", body.Name)}
		case len(existing) > 1:
			return "", "", fmt.Errorf("%d synthetics are named %q; adopt needs exactly one", len(existing), body.Name)
		case len(existing) == 1:
			id, action = existing[0].ID, o2operator.ReasonAdopted
		}
	}
	if id != "" {
		current, err := o2.GetSynthetic(ctx, org, id)
		if err != nil {
			return "", "", err
		}
		if current == nil {
			id = ""
		} else if !sameFolder(current.FolderID, folderID) {
			if err := o2.MoveSynthetic(ctx, org, id, current.FolderID, folderID); err != nil {
				return "", "", err
			}
		}
	}
	if id == "" {
		created, err := o2.CreateSynthetic(ctx, org, folderID, body)
		return created, o2operator.ReasonCreated, err
	}
	return id, action, o2.UpdateSynthetic(ctx, org, id, folderID, body)
}

// check builds the API body, reading every credential from the Secrets the spec names in its own namespace, and records where each came from.
func (r *SyntheticReconciler) check(ctx context.Context, syn *o2operator.OpenObserveSynthetic) (*openobserve.Synthetic, secretSources, error) {
	s := syn.Spec
	secrets := map[string]*corev1.Secret{}
	var sources secretSources
	value := func(field, name, key string) (string, error) {
		sec, ok := secrets[name]
		if !ok {
			sec = &corev1.Secret{}
			// The manager's client reads Secrets uncached, by name only.
			if err := r.Get(ctx, types.NamespacedName{Namespace: syn.Namespace, Name: name}, sec); err != nil {
				return "", fmt.Errorf("%s: Secret %s: %w", field, name, err)
			}
			secrets[name] = sec
		}
		v, ok := sec.Data[key]
		if !ok {
			return "", fmt.Errorf("%s: Secret %s has no key %q", field, name, key)
		}
		text, err := secretText(field, name, key, v)
		if err != nil {
			return "", err
		}
		sources.add(field, name, key, text)
		return text, nil
	}
	out := &openobserve.Synthetic{
		TzOffset: s.TzOffset, Name: s.Name, Description: s.Description, Tags: nonNil(s.Tags), Type: s.Type, Target: s.Target,
		Config: json.RawMessage(`{}`), Locations: s.Locations, Enabled: s.Enabled, Destinations: nonNil(s.Destinations),
		Template: s.Template, Retries: s.Retries, WaitBeforeRetrySecs: 5, AlertIfFails: 1, CooldownMins: s.CooldownMins,
		CollectRUMData: s.CollectRUMData, SessionReplay: s.SessionReplay, Variables: []openobserve.SyntheticVariable{},
		Frequency: openobserve.SyntheticFrequency{Type: s.Frequency.Type, Interval: s.Frequency.Interval, Cron: s.Frequency.Cron, Timezone: s.Frequency.Timezone},
	}
	if out.Frequency.Type == "" {
		out.Frequency.Type = "minutes"
	}
	if out.Frequency.Interval == 0 && out.Frequency.Type != "cron" {
		out.Frequency.Interval = 5
	}
	if s.Config != nil && len(s.Config.Raw) > 0 {
		out.Config = s.Config.Raw
	}
	if s.WaitBeforeRetrySecs != nil {
		out.WaitBeforeRetrySecs = *s.WaitBeforeRetrySecs
	}
	if s.AlertIfFails != nil {
		out.AlertIfFails = *s.AlertIfFails
	}
	if a := s.Auth; a != nil {
		out.Auth = &openobserve.SyntheticAuth{Type: a.Type, SecretName: a.SecretName}
		var err error
		switch {
		case a.Type == "basic" && a.SecretRef != nil:
			if out.Auth.Username, err = value("spec.auth", a.SecretRef.Name, orDefault(a.SecretRef.UsernameKey, "username")); err != nil {
				return nil, nil, err
			}
			if out.Auth.Password, err = value("spec.auth", a.SecretRef.Name, orDefault(a.SecretRef.PasswordKey, "password")); err != nil {
				return nil, nil, err
			}
		case a.Type == "bearer" && a.SecretRef != nil:
			if out.Auth.Token, err = value("spec.auth", a.SecretRef.Name, orDefault(a.SecretRef.TokenKey, "token")); err != nil {
				return nil, nil, err
			}
		}
	}
	for i, c := range s.Cookies {
		v, err := value(fmt.Sprintf("spec.cookies[%d]", i), c.ValueFrom.Name, c.ValueFrom.Key)
		if err != nil {
			return nil, nil, err
		}
		out.Cookies = append(out.Cookies, openobserve.SyntheticCookie{Name: c.Name, Value: v, Domain: c.Domain,
			Path: orDefault(c.Path, "/"), HTTPOnly: c.HTTPOnly, Secure: c.Secure})
	}
	for i, v := range s.Variables {
		val := v.Value
		if v.ValueFrom != nil {
			var err error
			if val, err = value(fmt.Sprintf("spec.variables[%d]", i), v.ValueFrom.Name, v.ValueFrom.Key); err != nil {
				return nil, nil, err
			}
		}
		out.Variables = append(out.Variables, openobserve.SyntheticVariable{Name: v.Name, Value: val, Secure: v.Secure, Example: v.Example})
	}
	return out, sources, nil
}

// finalize deletes the check from OpenObserve before the resource goes.
func (r *SyntheticReconciler) finalize(ctx context.Context, syn *o2operator.OpenObserveSynthetic) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(syn, syntheticFinalizer) {
		return ctrl.Result{}, nil
	}
	if syn.Status.SyntheticID != "" {
		o2, _, _, err := connectOrg(ctx, r.Client, syn.Spec.ConfigRef, syn.Namespace, syn.Spec.Org)
		switch {
		case err != nil && keepFinalizer(ctx, r.Client, syn, fmt.Sprintf("synthetic check %s in organization %s", syn.Status.SyntheticID, syn.Status.Organization), err):
			return keptResult(deleteReason(err), err, syntheticRetry), r.fail(ctx, syn, deleteReason(err), err)
		case err != nil:
			// keepFinalizer announced what is left in OpenObserve.
		default:
			if err := o2.DeleteSynthetic(ctx, syn.Status.Organization, syn.Status.SyntheticID, syn.Status.FolderID); err != nil &&
				keepFinalizer(ctx, r.Client, syn, "synthetic check "+syn.Status.SyntheticID, err) {
				return keptResult(syntheticReason(err, deleteReason(err)), err, syntheticRetry), r.fail(ctx, syn, syntheticReason(err, deleteReason(err)), err)
			}
		}
	}
	controllerutil.RemoveFinalizer(syn, syntheticFinalizer)
	return ctrl.Result{}, r.Update(ctx, syn)
}

// fail records Ready=False and returns err for a retry, or nil when the reconcile retries on its own schedule.
func (r *SyntheticReconciler) fail(ctx context.Context, syn *o2operator.OpenObserveSynthetic, reason string, err error) error {
	// A deleting object's same failure is not written again, so a kept finalizer does not rewrite it on each retry.
	if readyCondition(&syn.Status.Conditions, syn.Generation, metav1.ConditionFalse, reason, err.Error()) || syn.DeletionTimestamp.IsZero() {
		if updateErr := r.Status().Update(ctx, syn); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	if reason == o2operator.ReasonSecretError || deleteKept(reason) || reason == o2operator.ReasonSyntheticsDisabled {
		return nil
	}
	return err
}

// SetupWithManager sets up the controller with the Manager
func (r *SyntheticReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveSynthetic{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency}).
		Complete(r)
}

// syntheticReason is SyntheticsDisabled when the server has synthetics switched off, else fallback.
func syntheticReason(err error, fallback string) string {
	if openobserve.IsSyntheticsDisabled(err) || strings.Contains(err.Error(), "no locations are registered") {
		return o2operator.ReasonSyntheticsDisabled
	}
	return fallback
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
