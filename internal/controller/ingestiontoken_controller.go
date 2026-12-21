package controller

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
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
	if it.Status.Organization != "" && it.Status.ObservedGeneration == it.Generation && !resyncDue(it.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}
	action, err := r.write(ctx, it, o2, org)
	if b, ok := err.(*blocked); ok {
		return identityBlocked(ctx, r.Client, it, b)
	}
	if err != nil {
		return ctrl.Result{}, identityFail(ctx, r.Client, it, "SyncFailed", err)
	}
	it.Status.ObservedGeneration = it.Generation
	it.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&it.Status.Conditions, it.Generation, metav1.ConditionTrue, action, fmt.Sprintf("ingestion token %q synced", it.Spec.Name))
	if err := r.Status().Update(ctx, it); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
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
	action, token := "Updated", ""
	switch {
	case existing != nil && it.Status.Organization == "" && existing.IsDefault && !s.Adopt:
		return "", &blocked{"DefaultToken", fmt.Sprintf("%q is the organization's default ingestion token; set spec.adopt: true to manage it", s.Name)}
	case existing != nil && it.Status.Organization == "" && !s.Adopt:
		return "", &blocked{"IngestionTokenExists", fmt.Sprintf("an ingestion token named %q already exists (OpenObserve never deletes a token, so a "+
			"disabled one keeps its name); set spec.adopt: true to manage it, or pick a new name", s.Name)}
	case existing != nil && it.Status.Organization == "":
		action, token = "Adopted", existing.Token
	case existing == nil:
		created, err := o2.CreateIngestionToken(ctx, org, s.Name, s.Description)
		if openobserve.IsIngestionTokenExists(err) {
			return "", &blocked{"IngestionTokenExists", fmt.Sprintf("an ingestion token named %q already exists; set spec.adopt: true to manage it", s.Name)}
		}
		if err != nil {
			return "", err
		}
		existing, action, token = created, "Created", created.Token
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

// finalize disables the token, the closest thing to a delete OpenObserve offers; the token Secret goes with its owner.
func (r *IngestionTokenReconciler) finalize(ctx context.Context, it *o2operator.OpenObserveIngestionToken) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(it, ingestionTokenFinalizer) {
		return ctrl.Result{}, nil
	}
	if it.Status.Organization != "" {
		reached := false
		reason, err := remoteRevoke(ctx, r.Client, it.Spec.ConfigRef, it.Namespace, it.Spec.Org, "ingestion token", func(o2 *openobserve.Client, _ string) error {
			reached = true
			tok, err := o2.GetIngestionToken(ctx, it.Status.Organization, it.Spec.Name)
			if err != nil || tok == nil || !tok.Enabled {
				return err
			}
			return o2.SetIngestionTokenEnabled(ctx, it.Status.Organization, it.Spec.Name, false)
		})
		if err != nil {
			return ctrl.Result{RequeueAfter: enterpriseRetry}, identityFail(ctx, r.Client, it, reason, err)
		}
		msg := fmt.Sprintf("ingestion token %q %s; its name stays taken", it.Spec.Name, ingestionTokenNoDelete)
		eventType, eventReason, condReason := "Normal", "TokenDisabled", "Disabled"
		if !reached {
			msg = fmt.Sprintf("ingestion token %q was not disabled: its Config or credentials Secret is gone; disable it in OpenObserve", it.Spec.Name)
			eventType, eventReason, condReason = "Warning", "TokenNotDisabled", "NotDisabled"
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
