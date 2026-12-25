package controller

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const (
	ingestionTokenFinalizer = "openobserve.ai/ingestiontoken-finalizer"
	ingestionTokenSecretAnn = "openobserve.ai/ingestion-token"
	ingestionTokenNoDelete  = "disabled, not deleted: OpenObserve has no delete API"
)

// IngestionTokenReconciler reconciles an OpenObserveIngestionToken object
type IngestionTokenReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	Recorder       record.EventRecorder
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=ingestiontokens,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=ingestiontokens/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=ingestiontokens/finalizers,verbs=update

// Reconcile creates, enables and disables the ingestion token an IngestionToken resource declares and keeps its value in a Secret.
func (r *IngestionTokenReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	it := &o2operator.OpenObserveIngestionToken{}
	if err := r.Get(ctx, req.NamespacedName, it); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, it, ingestionTokenFinalizer, r.dryRunKind(it)); handled {
		return result, err
	}
	if !it.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, it)
	}
	if err := identityEnsureFinalizer(ctx, r.Client, it, ingestionTokenFinalizer); err != nil {
		return ctrl.Result{}, err
	}
	if _, reason, err := identityConsent(ctx, r.Client, it.Spec.ConfigRef, it.Namespace); err != nil {
		if b, ok := err.(*blocked); ok {
			return identityBlocked(ctx, r.Client, it, b)
		}
		return ctrl.Result{}, identityFail(ctx, r.Client, it, reason, err)
	}
	o2, org, reason, err := connectOrg(ctx, r.Client, it.Spec.ConfigRef, it.Namespace, it.Spec.Org)
	if err != nil {
		return ctrl.Result{}, identityFail(ctx, r.Client, it, reason, err)
	}
	if it.Status.Organization == org && it.Status.ObservedGeneration == it.Generation && meta.IsStatusConditionTrue(it.Status.Conditions, "Ready") &&
		!resyncDue(it.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}
	action, err := r.write(ctx, it, o2, org)
	if b, ok := err.(*blocked); ok {
		return identityBlocked(ctx, r.Client, it, b)
	}
	if err != nil {
		return ctrl.Result{}, identityFail(ctx, r.Client, it, o2operator.ReasonSyncFailed, err)
	}
	it.Status.ObservedGeneration = it.Generation
	it.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&it.Status.Conditions, it.Generation, metav1.ConditionTrue, action, fmt.Sprintf("ingestion token %q synced", it.Spec.Name))
	if err := writeStatusRetrying(ctx, r.Client, it, func(fresh client.Object) {
		fresh.(*o2operator.OpenObserveIngestionToken).Status = it.Status
	}); err != nil {
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Ingestion token synced", "name", it.Spec.Name, "action", action)
	return resyncResult(r.ResyncInterval), nil
}

// write creates or adopts the token, sets whether it is enabled and keeps the token Secret current; it never logs a token.
func (r *IngestionTokenReconciler) write(ctx context.Context, it *o2operator.OpenObserveIngestionToken, o2 *openobserve.Client, org string) (string, error) {
	s := it.Spec
	enabled := s.Enabled == nil || *s.Enabled
	if s.TokenSecretRef != nil {
		if err := identityCheckSecret(ctx, r.Client, it, "IngestionToken", s.TokenSecretRef.Name); err != nil {
			return "", err
		}
	}
	existing, err := o2.GetIngestionToken(ctx, org, s.Name)
	if err != nil {
		return "", err
	}
	// A token is ours only in the organization the status records, or when our own Secret holds its value after a lost status write.
	owned := it.Status.Organization == org || (existing != nil && existing.Token != "" && r.secretToken(ctx, it) == existing.Token)
	action, token := o2operator.ReasonUpdated, ""
	switch {
	case existing != nil && !owned && existing.IsDefault && !s.Adopt:
		return "", &blocked{o2operator.ReasonDefaultToken, fmt.Sprintf("%q is the organization's default ingestion token; set spec.adopt: true to manage it", s.Name)}
	case existing != nil && !owned && !s.Adopt:
		return "", &blocked{o2operator.ReasonIngestionTokenExists, fmt.Sprintf("an ingestion token named %q already exists (OpenObserve never deletes a token, so a "+
			"disabled one keeps its name); set spec.adopt: true to manage it, or pick a new name", s.Name)}
	case existing != nil && !owned:
		action, token = o2operator.ReasonAdopted, existing.Token
	case existing == nil:
		created, err := o2.CreateIngestionToken(ctx, org, s.Name, s.Description)
		if openobserve.IsIngestionTokenExists(err) {
			return "", &blocked{o2operator.ReasonIngestionTokenExists, fmt.Sprintf("an ingestion token named %q already exists; set spec.adopt: true to manage it", s.Name)}
		}
		if err != nil {
			return "", err
		}
		existing, action, token = created, o2operator.ReasonCreated, created.Token
		existing.Enabled = true
	}
	it.Status.Organization, it.Status.IsDefault = org, existing.IsDefault
	if existing.Enabled != enabled {
		if err := o2.SetIngestionTokenEnabled(ctx, org, s.Name, enabled); err != nil {
			return "", err
		}
	}
	ref := s.TokenSecretRef
	if ref == nil {
		return action, nil
	}
	key := orDefault(ref.TokenKey, "token")
	if token == "" && !identitySecretCurrent(ctx, r.Client, it, ref.Name, ingestionTokenSecretAnn, s.Name, key) {
		token = existing.Token
	}
	if token == "" {
		return action, nil
	}
	if err := writeOwnedSecret(ctx, r.Client, r.Scheme, it, ref.Name, map[string]string{ingestionTokenSecretAnn: s.Name}, map[string][]byte{key: []byte(token)}); err != nil {
		return "", err
	}
	it.Status.TokenSecret = ref.Name
	return action, nil
}

// secretToken is the token value in the owned Secret annotated with this token's name, or "" when there is none.
func (r *IngestionTokenReconciler) secretToken(ctx context.Context, it *o2operator.OpenObserveIngestionToken) string {
	ref := it.Spec.TokenSecretRef
	if ref == nil {
		return ""
	}
	sec := &corev1.Secret{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: it.Namespace, Name: ref.Name}, sec); err != nil ||
		!metav1.IsControlledBy(sec, it) || sec.Annotations[ingestionTokenSecretAnn] != it.Spec.Name {
		return ""
	}
	return string(sec.Data[orDefault(ref.TokenKey, "token")])
}

// finalize disables the token, the closest thing to a delete OpenObserve offers; the token Secret goes with its owner.
func (r *IngestionTokenReconciler) finalize(ctx context.Context, it *o2operator.OpenObserveIngestionToken) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(it, ingestionTokenFinalizer) {
		return ctrl.Result{}, nil
	}
	// A token issued just before its status write was lost is known only by the value in the owned Secret.
	secretToken := ""
	if it.Status.Organization == "" {
		secretToken = r.secretToken(ctx, it)
	}
	if it.Status.Organization != "" || secretToken != "" {
		reached, foreign := false, false
		reason, err := remoteRevoke(ctx, r.Client, it.Spec.ConfigRef, it, it.Spec.Org, "ingestion token", func(o2 *openobserve.Client, resolved string) error {
			reached = true
			org := firstNonEmpty(it.Status.Organization, resolved)
			tok, err := o2.GetIngestionToken(ctx, org, it.Spec.Name)
			foreign = err == nil && secretToken != "" && (tok == nil || tok.Token != secretToken)
			if err != nil || foreign || tok == nil || !tok.Enabled {
				return err
			}
			return o2.SetIngestionTokenEnabled(ctx, org, it.Spec.Name, false)
		})
		if err != nil {
			return keptResult(reason, err, enterpriseRetry), identityFail(ctx, r.Client, it, reason, err)
		}
		if foreign {
			controllerutil.RemoveFinalizer(it, ingestionTokenFinalizer)
			return ctrl.Result{}, client.IgnoreNotFound(r.Update(ctx, it))
		}
		msg := fmt.Sprintf("ingestion token %q %s; its name stays taken", it.Spec.Name, ingestionTokenNoDelete)
		eventType, eventReason, condReason := "Normal", o2operator.ReasonTokenDisabled, o2operator.ReasonDisabled
		if !reached || reason == o2operator.ReasonLeftInOpenObserve {
			msg = fmt.Sprintf("ingestion token %q was not disabled: its Config or credentials Secret is gone, or its namespace is being deleted; disable it in OpenObserve", it.Spec.Name)
			eventType, eventReason, condReason = "Warning", o2operator.ReasonTokenNotDisabled, o2operator.ReasonNotDisabled
		}
		if r.Recorder != nil {
			r.Recorder.Event(it, eventType, eventReason, msg)
		}
		readyCondition(&it.Status.Conditions, it.Generation, metav1.ConditionFalse, condReason, msg)
		if err := r.Status().Update(ctx, it); err != nil && !errors.IsConflict(err) && !errors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
	}
	controllerutil.RemoveFinalizer(it, ingestionTokenFinalizer)
	return ctrl.Result{}, client.IgnoreNotFound(r.Update(ctx, it))
}

// SetupWithManager sets up the controller with the Manager; one reconcile at a time, as for every identity kind.
func (r *IngestionTokenReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveIngestionToken{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: 1}).
		Complete(r)
}
