package controller

import (
	"context"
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

const (
	fleetTokenFinalizer = "openobserve.ai/fleettoken-finalizer"
	// fleetTokenIDAnnotation on the token Secret names the token it holds.
	fleetTokenIDAnnotation = "openobserve.ai/fleet-token-id"
)

// FleetTokenReconciler reconciles an OpenObserveFleetToken; the token is shown once, so it lives only in its Secret.
type FleetTokenReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	ResyncInterval time.Duration
	ObserveOnly    bool
}

// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;create;update

// Reconcile issues the token into its Secret, rotates it when asked and revokes it on delete.
func (r *FleetTokenReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	ft := &o2operator.OpenObserveFleetToken{}
	if err := r.Get(ctx, req.NamespacedName, ft); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if r.ObserveOnly {
		clearPlanOutsideDryRun(ft)
		return orgObserveOnlyStop(ctx, r.Client, ft, "FleetToken")
	}
	if handled, result, err := dryRunGate(ctx, r.Client, ft, fleetTokenFinalizer, r.dryRunKind(ft)); handled {
		return result, err
	}
	if !ft.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, ft)
	}
	if !controllerutil.ContainsFinalizer(ft, fleetTokenFinalizer) {
		controllerutil.AddFinalizer(ft, fleetTokenFinalizer)
		if err := r.Update(ctx, ft); err != nil {
			return ctrl.Result{}, err
		}
	}
	config, reason, err := orgConfig(ctx, r.Client, ft.Spec.ConfigRef, ft.Namespace)
	if err != nil {
		return orgFail(ctx, r.Client, ft, reason, err)
	}
	key := orDefault(ft.Spec.TokenSecretRef.TokenKey, "token")
	if err := orgTokenSecretCheck(ctx, r.Client, ft, ft.Spec.TokenSecretRef.Name, key, "FleetToken"); err != nil {
		return orgFail(ctx, r.Client, ft, o2operator.ReasonSecretCheckFailed, err)
	}
	if ft.Status.TokenID != "" && ft.Status.ObservedGeneration == ft.Generation && ft.Spec.RotateToken <= ft.Status.TokenRotation &&
		!resyncDue(ft.Status.LastSyncTime, r.ResyncInterval) &&
		orgTokenSecretHolds(ctx, r.Client, ft, ft.Spec.TokenSecretRef.Name, key, fleetTokenIDAnnotation, ft.Status.TokenID) {
		return resyncResult(r.ResyncInterval), nil
	}
	o2, org, reason, err := orgConnect(ctx, r.Client, config, ft.Spec.Org, false)
	if err != nil {
		return orgFail(ctx, r.Client, ft, reason, err)
	}
	fleetID, err := r.fleetID(ctx, ft, org)
	if err != nil {
		return orgFail(ctx, r.Client, ft, o2operator.ReasonReferenceNotReady, err)
	}
	action, err := r.write(ctx, ft, o2, org, fleetID, key)
	if err != nil {
		return orgFail(ctx, r.Client, ft, o2operator.ReasonSyncFailed, err)
	}
	ft.Status.ObservedGeneration = ft.Generation
	ft.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&ft.Status.Conditions, ft.Generation, metav1.ConditionTrue, action,
		fmt.Sprintf("enrollment token %s (%s) for fleet %s is in Secret %s", ft.Status.TokenName, ft.Status.Prefix, ft.Status.FleetID, ft.Status.TokenSecret))
	if err := writeStatusRetrying(ctx, r.Client, ft, func(fresh client.Object) {
		fresh.(*o2operator.OpenObserveFleetToken).Status = ft.Status
	}); err != nil {
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Enrollment token synced", "tokenID", ft.Status.TokenID, "action", action)
	return resyncResult(r.ResyncInterval), nil
}

// write creates the token, or checks it and rotates it when rotateToken was raised.
func (r *FleetTokenReconciler) write(ctx context.Context, ft *o2operator.OpenObserveFleetToken, o2 *openobserve.Client, org, fleetID, key string) (string, error) {
	if err := r.recoverIssued(ctx, ft, o2, org, fleetID, key); err != nil {
		return "", err
	}
	if ft.Status.TokenID == "" {
		return o2operator.ReasonCreated, r.issue(ctx, ft, o2, org, fleetID, key)
	}
	tok, err := o2.FindFleetToken(ctx, org, ft.Status.TokenID)
	if err != nil {
		return "", err
	}
	if ft.Spec.RotateToken > ft.Status.TokenRotation {
		if tok != nil && !tok.Revoked {
			if err := o2.RevokeFleetToken(ctx, org, ft.Status.TokenID); err != nil {
				return "", err
			}
		}
		return o2operator.ReasonTokenRotated, r.issue(ctx, ft, o2, org, fleetID, key)
	}
	if tok == nil || tok.Revoked {
		return "", &blocked{o2operator.ReasonTokenRevoked, fmt.Sprintf("enrollment token %s was revoked or removed outside Kubernetes; raise spec.rotateToken to issue a new one", ft.Status.TokenName)}
	}
	if !orgTokenSecretHolds(ctx, r.Client, ft, ft.Spec.TokenSecretRef.Name, key, fleetTokenIDAnnotation, ft.Status.TokenID) {
		return "", &blocked{o2operator.ReasonTokenLost, fmt.Sprintf("Secret %s no longer holds enrollment token %s and OpenObserve shows a token only once; raise spec.rotateToken to revoke it and issue a new one",
			ft.Spec.TokenSecretRef.Name, ft.Status.TokenName)}
	}
	return o2operator.ReasonSynced, nil
}

// issue creates a token and writes it to the Secret; the status keeps its ID even when the Secret write fails, so it is not lost.
func (r *FleetTokenReconciler) issue(ctx context.Context, ft *o2operator.OpenObserveFleetToken, o2 *openobserve.Client, org, fleetID, key string) error {
	name := fleetTokenName(ft.Spec.Name, ft.Spec.RotateToken)
	tok, err := o2.CreateFleetToken(ctx, org, openobserve.FleetTokenRequest{Name: name, ExpiresInDays: ft.Spec.ExpiresInDays, MaxUses: ft.Spec.MaxUses, Fleet: fleetID})
	if openobserve.IsFleetConflict(err) {
		return &blocked{o2operator.ReasonTokenNameTaken, fmt.Sprintf("an enrollment token named %q exists; a revoked token keeps its name until its fleet is deleted, so change spec.name or raise spec.rotateToken", name)}
	}
	if err != nil {
		return err
	}
	ft.Status.TokenID, ft.Status.TokenName, ft.Status.Prefix, ft.Status.FleetID, ft.Status.Organization = tok.ID, name, tok.Prefix, fleetID, org
	ft.Status.TokenRotation, ft.Status.TokenSecret, ft.Status.ExpiresAt = ft.Spec.RotateToken, "", ""
	if tok.ExpiresAt != nil {
		ft.Status.ExpiresAt = time.UnixMilli(*tok.ExpiresAt).UTC().Format(time.RFC3339)
	}
	if err := writeOwnedSecret(ctx, r.Client, r.Scheme, ft, ft.Spec.TokenSecretRef.Name, map[string]string{fleetTokenIDAnnotation: tok.ID},
		map[string][]byte{key: []byte(tok.Token)}); err != nil {
		return err
	}
	ft.Status.TokenSecret = ft.Spec.TokenSecretRef.Name
	return nil
}

// recoverIssued takes back a token whose status write was lost: the owned Secret holds it and its name is this rotation's.
func (r *FleetTokenReconciler) recoverIssued(ctx context.Context, ft *o2operator.OpenObserveFleetToken, o2 *openobserve.Client, org, fleetID, key string) error {
	if ft.Status.TokenID != "" && ft.Spec.RotateToken <= ft.Status.TokenRotation {
		return nil
	}
	id := r.secretTokenID(ctx, ft)
	if id == "" || id == ft.Status.TokenID || !orgTokenSecretHolds(ctx, r.Client, ft, ft.Spec.TokenSecretRef.Name, key, fleetTokenIDAnnotation, id) {
		return nil
	}
	tok, err := o2.FindFleetToken(ctx, org, id)
	name := fleetTokenName(ft.Spec.Name, ft.Spec.RotateToken)
	if err != nil || tok == nil || tok.Revoked || tok.Name != name {
		return err
	}
	ft.Status.TokenID, ft.Status.TokenName, ft.Status.Prefix, ft.Status.FleetID, ft.Status.Organization = tok.ID, name, tok.Prefix, firstNonEmpty(tok.Fleet.ID, fleetID), org
	ft.Status.TokenRotation, ft.Status.TokenSecret, ft.Status.ExpiresAt = ft.Spec.RotateToken, ft.Spec.TokenSecretRef.Name, ""
	if tok.ExpiresAt != nil {
		ft.Status.ExpiresAt = time.UnixMilli(*tok.ExpiresAt).UTC().Format(time.RFC3339)
	}
	return nil
}

// secretTokenID is the token ID the owned token Secret is annotated with, or "" when there is no such Secret.
func (r *FleetTokenReconciler) secretTokenID(ctx context.Context, ft *o2operator.OpenObserveFleetToken) string {
	sec := &corev1.Secret{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: ft.Namespace, Name: ft.Spec.TokenSecretRef.Name}, sec); err != nil || !metav1.IsControlledBy(sec, ft) {
		return ""
	}
	return sec.Annotations[fleetTokenIDAnnotation]
}

// fleetID resolves the fleet the token enrolls into: a Fleet's status, the ID itself, or the built-in default fleet.
func (r *FleetTokenReconciler) fleetID(ctx context.Context, ft *o2operator.OpenObserveFleetToken, org string) (string, error) {
	switch {
	case ft.Status.FleetID != "":
		// A token cannot move, so the fleet it was issued for stays its fleet.
		return ft.Status.FleetID, nil
	case ft.Spec.FleetRef != "":
		fl := &o2operator.OpenObserveFleet{}
		if err := r.Get(ctx, types.NamespacedName{Namespace: ft.Namespace, Name: ft.Spec.FleetRef}, fl); err != nil {
			if errors.IsNotFound(err) {
				return "", &refNotReady{fmt.Sprintf("Fleet %s does not exist in namespace %s", ft.Spec.FleetRef, ft.Namespace)}
			}
			return "", err
		}
		if err := referenceBlocked("Fleet "+ft.Spec.FleetRef, fl.Status.Conditions); err != nil {
			return "", err
		}
		if fl.Status.FleetID == "" || !fl.DeletionTimestamp.IsZero() {
			return "", &refNotReady{fmt.Sprintf("Fleet %s is not synced to OpenObserve yet", ft.Spec.FleetRef)}
		}
		if fl.Status.Organization != "" && fl.Status.Organization != org {
			return "", &blocked{o2operator.ReasonReferenceInOtherOrg, fmt.Sprintf("Fleet %s is in organization %s, not %s", ft.Spec.FleetRef, fl.Status.Organization, org)}
		}
		return fl.Status.FleetID, nil
	case ft.Spec.FleetID != "":
		return ft.Spec.FleetID, nil
	}
	return openobserve.FleetDefaultID, nil
}

// finalize revokes the token: the server has no delete, so it stays listed as revoked until its fleet is deleted.
func (r *FleetTokenReconciler) finalize(ctx context.Context, ft *o2operator.OpenObserveFleetToken) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(ft, fleetTokenFinalizer) {
		return ctrl.Result{}, nil
	}
	ids := []string{}
	if ft.Status.TokenID != "" {
		ids = append(ids, ft.Status.TokenID)
	}
	// A token issued just before its status write was lost is known only by the owned Secret.
	if id := r.secretTokenID(ctx, ft); id != "" && id != ft.Status.TokenID {
		ids = append(ids, id)
	}
	if len(ids) > 0 {
		reason, err := remoteRevoke(ctx, r.Client, ft.Spec.ConfigRef, ft, ft.Spec.Org, "enrollment token", func(o2 *openobserve.Client, org string) error {
			for _, id := range ids {
				if err := o2.RevokeFleetToken(ctx, firstNonEmpty(ft.Status.Organization, org), id); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return orgFail(ctx, r.Client, ft, reason, err)
		}
	}
	controllerutil.RemoveFinalizer(ft, fleetTokenFinalizer)
	return ctrl.Result{}, r.Update(ctx, ft)
}

// SetupWithManager sets up the controller with the Manager
func (r *FleetTokenReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveFleetToken{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: 1}).
		Complete(r)
}

// fleetTokenName is the server name of a token issued at a rotation; revoked tokens keep their names, so each rotation needs a new one.
func fleetTokenName(name string, rotation int64) string {
	if rotation == 0 {
		return name
	}
	return fmt.Sprintf("%s-r%d", name, rotation)
}
