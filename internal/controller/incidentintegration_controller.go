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
	"k8s.io/client-go/tools/record"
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
	Recorder       record.EventRecorder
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
	if handled, result, err := dryRunGate(ctx, r.Client, ii, incidentIntegrationFinalizer, r.dryRunKind(ii)); handled {
		return result, err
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
		return ctrl.Result{}, r.fail(ctx, ii, o2operator.ReasonSyncFailed, err)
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
	if ref := s.TokenSecretRef; ref != nil && orDefault(ref.TokenKey, "token") == orDefault(ref.URLKey, "url") {
		return "", "", &blocked{o2operator.ReasonInvalidSpec, "spec.tokenSecretRef: tokenKey and urlKey must differ, or the events path overwrites the token"}
	}
	if err := r.checkSecret(ctx, ii); err != nil {
		return "", "", err
	}
	id, action := ii.Status.IntegrationID, o2operator.ReasonUpdated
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
				id, action, token = in.ID, o2operator.ReasonAdopted, in.Token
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
			return "", "", &blocked{o2operator.ReasonIncidentIntegrationExists,
				fmt.Sprintf("an incident integration named %q already exists; set spec.adopt: true to manage it", s.Name)}
		}
		if err != nil {
			return "", "", err
		}
		id, action, token = created.ID, o2operator.ReasonCreated, created.Token
		ii.Status.TokenRotation = s.RotateToken
		if !enabled {
			if err := o2.SetIncidentIntegrationEnabled(ctx, org, id, false); err != nil {
				return id, "", err
			}
		}
	} else {
		if err := o2.UpdateIncidentIntegration(ctx, org, id, s.Name, s.Destinations); err != nil {
			if openobserve.IsNameTaken(err) {
				return id, "", &blocked{o2operator.ReasonNameTaken, fmt.Sprintf("another incident integration is named %q", s.Name)}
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
			token, action = rotated, o2operator.ReasonTokenRotated
		}
	}
	if token == "" && s.TokenSecretRef != nil {
		stored, current := r.storedToken(ctx, ii, org, id)
		if current {
			return id, action, nil
		}
		token = stored
	}
	if token == "" && s.TokenSecretRef != nil {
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
			return id, "", &blocked{o2operator.ReasonTokenUnavailable, "OpenObserve withholds the token from the Config's account; it needs permission to rotate the integration's token"}
		}
	}
	if token != "" {
		if err := r.writeSecret(ctx, ii, org, id, token); err != nil {
			return id, "", err
		}
	}
	// Recorded only once the Secret holds the new token and URL, so a failed write rotates again instead of keeping the revoked ones.
	if action == o2operator.ReasonTokenRotated {
		ii.Status.TokenRotation = s.RotateToken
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
		return &blocked{o2operator.ReasonSecretNotOwned, fmt.Sprintf("Secret %s exists and was not created for this IncidentIntegration; the operator writes tokens only to Secrets it owns", ref.Name)}
	}
	if err := secretImmutableError(sec); err != nil {
		return err
	}
	// The probe changes the data, so admission that guards Secret contents answers as it would for the real write.
	probe := sec.DeepCopy()
	probe.Data = map[string][]byte{orDefault(ref.TokenKey, "token"): []byte("probe")}
	return secretWriteError(ref.Name, r.Update(ctx, probe, client.DryRunAll))
}

// secretImmutableError refuses an immutable token Secret, before a token is issued or rotated that could not be stored.
func secretImmutableError(sec *corev1.Secret) error {
	if sec.Immutable != nil && *sec.Immutable {
		return &blocked{o2operator.ReasonSecretImmutable, fmt.Sprintf("Secret %s is immutable, so no token is issued or rotated until it can be stored; delete the Secret to let the operator recreate it", sec.Name)}
	}
	return nil
}

// secretWriteError reports a Secret write the operator's RBAC forbids, which is off unless the cluster opts in.
func secretWriteError(name string, err error) error {
	if errors.IsForbidden(err) {
		return &blocked{o2operator.ReasonSecretWriteForbidden, fmt.Sprintf("the operator may not write Secret %s, so no token is issued or rotated until it can be stored: "+
			"set rbac.secretsWrite=true in the Helm chart, or apply manifests/06-secrets-write.yaml (deploy.sh --enable-secret-write)", name)}
	}
	return err
}

// storedToken returns the token the owned Secret holds for integration id, and whether the Secret already has every key the spec names.
func (r *IncidentIntegrationReconciler) storedToken(ctx context.Context, ii *o2operator.OpenObserveIncidentIntegration, org, id string) (string, bool) {
	ref := ii.Spec.TokenSecretRef
	sec := &corev1.Secret{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: ii.Namespace, Name: ref.Name}, sec); err != nil {
		return "", false
	}
	if ii.Status.TokenSecret != ref.Name || !metav1.IsControlledBy(sec, ii) || sec.Annotations["openobserve.ai/integration-id"] != id {
		return "", false
	}
	token := string(sec.Data[orDefault(ref.TokenKey, "token")])
	if token == "" {
		return "", false
	}
	return token, string(sec.Data[orDefault(ref.URLKey, "url")]) == openobserve.IncidentEventsPath(org, token)
}

// writeSecret stores the token and the events path in the Secret the spec names, creating it owned by the resource.
func (r *IncidentIntegrationReconciler) writeSecret(ctx context.Context, ii *o2operator.OpenObserveIncidentIntegration, org, id, token string) error {
	ref := ii.Spec.TokenSecretRef
	if ref == nil {
		return nil
	}
	data := map[string][]byte{
		orDefault(ref.TokenKey, "token"): []byte(token),
		orDefault(ref.URLKey, "url"):     []byte(openobserve.IncidentEventsPath(org, token)),
	}
	if err := writeOwnedSecret(ctx, r.Client, r.Scheme, ii, ref.Name, map[string]string{"openobserve.ai/integration-id": id}, data); err != nil {
		return err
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
		reached := false
		reason, err := remoteRevoke(ctx, r.Client, ii.Spec.ConfigRef, ii, ii.Spec.Org, "incident integration", func(o2 *openobserve.Client, _ string) error {
			reached = true
			return o2.DeleteIncidentIntegration(ctx, ii.Status.Organization, ii.Status.IntegrationID)
		})
		if err != nil {
			return keptResult(reason, err, enterpriseRetry), r.fail(ctx, ii, reason, err)
		}
		if !reached || reason == o2operator.ReasonLeftInOpenObserve {
			msg := fmt.Sprintf("incident integration %s was not deleted and its token still works: its Config or credentials Secret is gone, or its namespace is being deleted; delete it in OpenObserve",
				ii.Status.IntegrationID)
			if r.Recorder != nil {
				r.Recorder.Event(ii, "Warning", o2operator.ReasonIntegrationNotDeleted, msg)
			}
			readyCondition(&ii.Status.Conditions, ii.Generation, metav1.ConditionFalse, o2operator.ReasonNotDeleted, msg)
			if err := r.Status().Update(ctx, ii); err != nil && !errors.IsConflict(err) && !errors.IsNotFound(err) {
				return ctrl.Result{}, err
			}
		}
	}
	controllerutil.RemoveFinalizer(ii, incidentIntegrationFinalizer)
	return ctrl.Result{}, r.Update(ctx, ii)
}

// fail records Ready=False and returns err for a retry, or nil when the reconcile retries on its own schedule.
func (r *IncidentIntegrationReconciler) fail(ctx context.Context, ii *o2operator.OpenObserveIncidentIntegration, reason string, err error) error {
	// A deleting object's same failure is not written again, so a kept finalizer does not rewrite it on each retry.
	if readyCondition(&ii.Status.Conditions, ii.Generation, metav1.ConditionFalse, reason, err.Error()) || ii.DeletionTimestamp.IsZero() {
		if updateErr := r.Status().Update(ctx, ii); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	if deleteKept(reason) {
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
