package controller

import (
	"context"
	"encoding/json"
	"fmt"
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

const incidentIntegrationFinalizer = "openobserve.ai/incidentintegration-finalizer"

// IncidentIntegrationReconciler reconciles an OpenObserveIncidentIntegration object
type IncidentIntegrationReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	Concurrency    int
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=incidentintegrations,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=incidentintegrations/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=incidentintegrations/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;create;update

// Reconcile creates, updates and deletes the incident integration an IncidentIntegration resource declares and keeps its token in a Secret.
func (r *IncidentIntegrationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	ii := &o2operator.OpenObserveIncidentIntegration{}
	if err := r.Get(ctx, req.NamespacedName, ii); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !ii.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, ii)
	}
	if !controllerutil.ContainsFinalizer(ii, incidentIntegrationFinalizer) {
		controllerutil.AddFinalizer(ii, incidentIntegrationFinalizer)
		if err := r.Update(ctx, ii); err != nil {
			return ctrl.Result{}, err
		}
	}

	o2, org, reason, err := connectOrg(ctx, r.Client, ii.Spec.ConfigRef, ii.Namespace, ii.Spec.Org)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, ii, reason, err)
	}
	if ii.Status.IntegrationID != "" && ii.Status.ObservedGeneration == ii.Generation && !resyncDue(ii.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}

	id, action, err := r.write(ctx, ii, o2, org)
	if id != "" {
		ii.Status.IntegrationID, ii.Status.Organization = id, org
	}
	if b, ok := enterpriseBlocked(err).(*blocked); ok {
		readyCondition(&ii.Status.Conditions, ii.Generation, metav1.ConditionFalse, b.reason, b.msg)
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, r.Status().Update(ctx, ii)
	}
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, ii, "SyncFailed", err)
	}
	ii.Status.ObservedGeneration = ii.Generation
	ii.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&ii.Status.Conditions, ii.Generation, metav1.ConditionTrue, action, fmt.Sprintf("incident integration %q synced as %s", ii.Spec.Name, id))
	if err := r.Status().Update(ctx, ii); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Incident integration synced", "name", ii.Spec.Name, "integrationID", id, "action", action)
	return resyncResult(r.ResyncInterval), nil
}

// write creates, adopts or updates the integration, rotates its token when asked and keeps the token Secret current.
func (r *IncidentIntegrationReconciler) write(ctx context.Context, ii *o2operator.OpenObserveIncidentIntegration, o2 *openobserve.Client, org string) (string, string, error) {
	s := ii.Spec
	enabled := s.Enabled == nil || *s.Enabled
	if err := r.checkSecret(ctx, ii); err != nil {
		return "", "", err
	}
	id, action := ii.Status.IntegrationID, "Updated"
	if id != "" {
		// The senders route reads the integration without the list's side effect of creating the org's default integration.
		exists, err := o2.IncidentIntegrationExists(ctx, org, id)
		if err != nil {
			return "", "", err
		}
		if !exists {
			id = ""
		}
	}
	token := ""
	if id == "" && s.Adopt {
		list, err := o2.ListIncidentIntegrations(ctx, org)
		if err != nil {
			return "", "", err
		}
		for _, in := range list {
			if in.Name == s.Name {
				id, action, token = in.ID, "Adopted", in.Token
			}
		}
	}
	if id == "" {
		var config json.RawMessage
		if s.Config != nil {
			config = s.Config.Raw
		}
		created, err := o2.CreateIncidentIntegration(ctx, org, s.Name, orDefault(s.SourceType, "auto"), config, s.Destinations)
		if openobserve.IsNameTaken(err) {
			return "", "", &blocked{"IncidentIntegrationExists",
				fmt.Sprintf("an incident integration named %q already exists; set spec.adopt: true to manage it", s.Name)}
		}
		if err != nil {
			return "", "", err
		}
		id, action, token = created.ID, "Created", created.Token
		ii.Status.TokenRotation = s.RotateToken
		if !enabled {
			if err := o2.SetIncidentIntegrationEnabled(ctx, org, id, false); err != nil {
				return id, "", err
			}
		}
	} else {
		if err := o2.UpdateIncidentIntegration(ctx, org, id, s.Name, s.Destinations); err != nil {
			if openobserve.IsNameTaken(err) {
				return id, "", &blocked{"NameTaken", fmt.Sprintf("another incident integration is named %q", s.Name)}
			}
			return id, "", err
		}
		if err := o2.SetIncidentIntegrationEnabled(ctx, org, id, enabled); err != nil {
			return id, "", err
		}
		if s.RotateToken > ii.Status.TokenRotation {
			rotated, err := o2.RotateIncidentIntegrationToken(ctx, org, id)
			if err != nil {
				return id, "", err
			}
			token, action = rotated, "TokenRotated"
			ii.Status.TokenRotation = s.RotateToken
		}
	}
	if token == "" && s.TokenSecretRef != nil && !r.secretCurrent(ctx, ii, id) {
		// The token is only readable from the list, which creates the org's default integration when it has none.
		list, err := o2.ListIncidentIntegrations(ctx, org)
		if err != nil {
			return id, "", err
		}
		for _, in := range list {
			if in.ID == id {
				token = in.Token
			}
		}
		if token == "" {
			return id, "", &blocked{"TokenUnavailable", "OpenObserve withholds the token from the Config's account; it needs permission to rotate the integration's token"}
		}
	}
	if token != "" {
		if err := r.writeSecret(ctx, ii, org, id, token); err != nil {
			return id, "", err
		}
	}
	return id, action, nil
}

// checkSecret refuses a token Secret the operator did not create, before anything could rotate a token it then cannot store.
func (r *IncidentIntegrationReconciler) checkSecret(ctx context.Context, ii *o2operator.OpenObserveIncidentIntegration) error {
	ref := ii.Spec.TokenSecretRef
	if ref == nil {
		return nil
	}
	sec := &corev1.Secret{}
	err := r.Get(ctx, types.NamespacedName{Namespace: ii.Namespace, Name: ref.Name}, sec)
	if errors.IsNotFound(err) {
		// A dry run asks the API server whether the write is allowed without storing anything.
		probe := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: ref.Name, Namespace: ii.Namespace}, Type: corev1.SecretTypeOpaque}
		return secretWriteError(ref.Name, r.Create(ctx, probe, client.DryRunAll))
	}
	if err != nil {
		return err
	}
	if !metav1.IsControlledBy(sec, ii) {
		return &blocked{"SecretNotOwned", fmt.Sprintf("Secret %s exists and was not created for this IncidentIntegration; the operator writes tokens only to Secrets it owns", ref.Name)}
	}
	return secretWriteError(ref.Name, r.Update(ctx, sec, client.DryRunAll))
}

// secretWriteError reports a Secret write the operator's RBAC forbids, which is off unless the cluster opts in.
func secretWriteError(name string, err error) error {
	if errors.IsForbidden(err) {
		return &blocked{"SecretWriteForbidden", fmt.Sprintf("the operator may not write Secret %s, so no token is issued or rotated until it can be stored: "+
			"set rbac.secretsWrite=true in the Helm chart, or apply manifests/06-secrets-write.yaml (deploy.sh --enable-secret-write)", name)}
	}
	return err
}

// secretCurrent reports whether the token Secret holds a token for integration id.
func (r *IncidentIntegrationReconciler) secretCurrent(ctx context.Context, ii *o2operator.OpenObserveIncidentIntegration, id string) bool {
	ref := ii.Spec.TokenSecretRef
	sec := &corev1.Secret{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: ii.Namespace, Name: ref.Name}, sec); err != nil {
		return false
	}
	return ii.Status.TokenSecret == ref.Name && sec.Annotations["openobserve.ai/integration-id"] == id &&
		len(sec.Data[orDefault(ref.TokenKey, "token")]) > 0
}

// writeSecret stores the token and the events path in the Secret the spec names, creating it owned by the resource.
func (r *IncidentIntegrationReconciler) writeSecret(ctx context.Context, ii *o2operator.OpenObserveIncidentIntegration, org, id, token string) error {
	ref := ii.Spec.TokenSecretRef
	if ref == nil {
		return nil
	}
	sec := &corev1.Secret{}
	key := types.NamespacedName{Namespace: ii.Namespace, Name: ref.Name}
	err := r.Get(ctx, key, sec)
	create := errors.IsNotFound(err)
	if err != nil && !create {
		return err
	}
	if create {
		sec = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: ref.Name, Namespace: ii.Namespace,
			Labels: map[string]string{"app.kubernetes.io/managed-by": "o2-k8s-operator"}}, Type: corev1.SecretTypeOpaque}
		if err := controllerutil.SetControllerReference(ii, sec, r.Scheme); err != nil {
			return err
		}
	}
	if sec.Annotations == nil {
		sec.Annotations = map[string]string{}
	}
	sec.Annotations["openobserve.ai/integration-id"] = id
	sec.Data = map[string][]byte{
		orDefault(ref.TokenKey, "token"): []byte(token),
		orDefault(ref.URLKey, "url"):     []byte(openobserve.IncidentEventsPath(org, token)),
	}
	if create {
		err = r.Create(ctx, sec)
	} else {
		err = r.Update(ctx, sec)
	}
	if err = secretWriteError(ref.Name, err); err != nil {
		if _, ok := err.(*blocked); ok {
			return err
		}
		return fmt.Errorf("failed to write the token to Secret %s: %w", ref.Name, err)
	}
	ii.Status.TokenSecret = ref.Name
	return nil
}

// finalize deletes the integration; the token Secret goes with the resource that owns it.
func (r *IncidentIntegrationReconciler) finalize(ctx context.Context, ii *o2operator.OpenObserveIncidentIntegration) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(ii, incidentIntegrationFinalizer) {
		return ctrl.Result{}, nil
	}
	if ii.Status.IntegrationID != "" {
		reason, err := remoteDelete(ctx, r.Client, ii.Spec.ConfigRef, ii.Namespace, ii.Spec.Org, "incident integration", func(o2 *openobserve.Client) error {
			return o2.DeleteIncidentIntegration(ctx, ii.Status.Organization, ii.Status.IntegrationID)
		})
		if err != nil {
			return ctrl.Result{RequeueAfter: enterpriseRetry}, r.fail(ctx, ii, reason, err)
		}
	}
	controllerutil.RemoveFinalizer(ii, incidentIntegrationFinalizer)
	return ctrl.Result{}, r.Update(ctx, ii)
}

// fail records Ready=False and returns err for a retry, or nil when the reconcile retries on its own schedule.
func (r *IncidentIntegrationReconciler) fail(ctx context.Context, ii *o2operator.OpenObserveIncidentIntegration, reason string, err error) error {
	readyCondition(&ii.Status.Conditions, ii.Generation, metav1.ConditionFalse, reason, err.Error())
	if updateErr := r.Status().Update(ctx, ii); updateErr != nil && !errors.IsConflict(updateErr) {
		log.FromContext(ctx).Error(updateErr, "Failed to update status")
	}
	if reason == "DeleteFailed" {
		return nil
	}
	return err
}

// SetupWithManager sets up the controller with the Manager
func (r *IncidentIntegrationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveIncidentIntegration{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency}).
		Complete(r)
}
