package controller

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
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
)

const (
	serviceAccountFinalizer = "openobserve.ai/serviceaccount-finalizer"
	serviceAccountSecretAnn = "openobserve.ai/service-account"
)

// ServiceAccountReconciler reconciles an OpenObserveServiceAccount object
type ServiceAccountReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=openobserveserviceaccounts,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=openobserveserviceaccounts/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=openobserveserviceaccounts/finalizers,verbs=update

// Reconcile creates, updates and deletes the service account an OpenObserveServiceAccount declares and keeps its token in a Secret.
func (r *ServiceAccountReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	sa := &o2operator.OpenObserveServiceAccount{}
	if err := r.Get(ctx, req.NamespacedName, sa); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, sa, serviceAccountFinalizer, r.dryRunKind(sa)); handled {
		return result, err
	}
	if !sa.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, sa)
	}
	if err := identityEnsureFinalizer(ctx, r.Client, sa, serviceAccountFinalizer); err != nil {
		return ctrl.Result{}, err
	}
	config, reason, err := identityConsent(ctx, r.Client, sa.Spec.ConfigRef, sa.Namespace)
	if err == nil {
		err = r.checkSelf(ctx, sa, config)
	}
	if b, ok := err.(*blocked); ok {
		return identityBlocked(ctx, r.Client, sa, b)
	}
	if err != nil {
		return ctrl.Result{}, identityFail(ctx, r.Client, sa, orDefault(reason, credentialsReason(err, o2operator.ReasonConfigError)), err)
	}
	o2, org, reason, err := connectOrg(ctx, r.Client, sa.Spec.ConfigRef, sa.Namespace, sa.Spec.Org)
	if err != nil {
		return ctrl.Result{}, identityFail(ctx, r.Client, sa, reason, err)
	}
	if sa.Status.Organization != "" && sa.Status.ObservedGeneration == sa.Generation && meta.IsStatusConditionTrue(sa.Status.Conditions, "Ready") &&
		!resyncDue(sa.Status.LastSyncTime, r.ResyncInterval) {
		return resyncResult(r.ResyncInterval), nil
	}
	action, err := r.write(ctx, sa, o2, org)
	if b, ok := enterpriseBlocked(err).(*blocked); ok {
		return identityBlocked(ctx, r.Client, sa, b)
	}
	if err != nil {
		return ctrl.Result{}, identityFail(ctx, r.Client, sa, o2operator.ReasonSyncFailed, err)
	}
	sa.Status.ObservedGeneration = sa.Generation
	sa.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&sa.Status.Conditions, sa.Generation, metav1.ConditionTrue, action, fmt.Sprintf("service account %s synced", strings.ToLower(sa.Spec.Email)))
	if err := r.Status().Update(ctx, sa); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Service account synced", "email", strings.ToLower(sa.Spec.Email), "action", action)
	return resyncResult(r.ResyncInterval), nil
}

// checkSelf refuses the Config's own account: managing it would let the operator rotate or delete the credential it runs on.
func (r *ServiceAccountReconciler) checkSelf(ctx context.Context, sa *o2operator.OpenObserveServiceAccount, config *o2operator.OpenObserveConfig) error {
	creds, err := configref.ReadCredentials(ctx, r.Client, config)
	if err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(creds.Username), strings.TrimSpace(sa.Spec.Email)) {
		return &blocked{o2operator.ReasonSelfReference, fmt.Sprintf("%s is the account of Config %s; the operator never manages the account it signs in with", sa.Spec.Email, config.Name)}
	}
	return nil
}

// write creates or adopts the account, applies names, roles and rotation and keeps the token Secret current; it never logs a token.
func (r *ServiceAccountReconciler) write(ctx context.Context, sa *o2operator.OpenObserveServiceAccount, o2 *openobserve.Client, org string) (string, error) {
	s := sa.Spec
	email := strings.ToLower(strings.TrimSpace(s.Email))
	if s.TokenSecretRef != nil {
		if err := identityCheckSecret(ctx, r.Client, sa, "OpenObserveServiceAccount", s.TokenSecretRef.Name); err != nil {
			return "", err
		}
	}
	if len(s.CustomRoles) > 0 {
		// Checked before anything is created, so a server without custom roles gets no account.
		if _, err := o2.ListFGARoles(ctx, org); err != nil {
			return "", err
		}
	}
	acct, err := o2.GetServiceAccount(ctx, org, email)
	if err != nil {
		return "", err
	}
	action, token := o2operator.ReasonUpdated, ""
	switch {
	case acct != nil && acct.IsSystem:
		return "", &blocked{o2operator.ReasonSystemAccount, fmt.Sprintf("%s is a system service account, which OpenObserve does not let anyone change", email)}
	case acct != nil && sa.Status.Organization == "" && !s.Adopt:
		return "", &blocked{o2operator.ReasonServiceAccountExists, fmt.Sprintf("a service account %s already exists; set spec.adopt: true to manage it", email)}
	case acct != nil && sa.Status.Organization == "":
		action, token = o2operator.ReasonAdopted, acct.Token
	case acct == nil:
		created, err := o2.CreateServiceAccount(ctx, org, email, s.FirstName, s.LastName)
		if openobserve.IsServiceAccountExists(err) {
			return "", &blocked{o2operator.ReasonServiceAccountExists, fmt.Sprintf("%s already exists in OpenObserve as a user or service account", email)}
		}
		if err != nil {
			return "", err
		}
		action, token = o2operator.ReasonCreated, created.Token
		acct = &openobserve.ServiceAccount{Email: email, FirstName: s.FirstName, LastName: s.LastName}
		sa.Status.TokenRotation = s.RotateToken
	}
	sa.Status.Organization = org
	if acct.FirstName != s.FirstName || acct.LastName != s.LastName {
		if err := o2.UpdateServiceAccount(ctx, org, email, s.FirstName, s.LastName); err != nil {
			return "", err
		}
	}
	if err := r.applyRoles(ctx, o2, org, email, s.CustomRoles); err != nil {
		return "", err
	}
	if token == "" && s.RotateToken > sa.Status.TokenRotation {
		rotated, err := o2.RotateServiceAccountToken(ctx, org, email)
		if err != nil {
			return "", err
		}
		action, token = o2operator.ReasonTokenRotated, rotated.Token
	}
	if err := r.storeToken(ctx, sa, email, token, acct.Token); err != nil {
		return "", err
	}
	// Recorded only once the Secret holds the new token, so a failed write rotates again instead of keeping the revoked one.
	if action == o2operator.ReasonTokenRotated {
		sa.Status.TokenRotation = s.RotateToken
	}
	return action, nil
}

// applyRoles replaces the account's custom roles when spec.customRoles is set and differs; unset never touches them.
func (r *ServiceAccountReconciler) applyRoles(ctx context.Context, o2 *openobserve.Client, org, email string, want []string) error {
	if len(want) == 0 {
		return nil
	}
	have, err := o2.ServiceAccountCustomRoles(ctx, org, email)
	if err != nil {
		return err
	}
	sorted := slices.Clone(want)
	sort.Strings(sorted)
	if slices.Equal(have, slices.Compact(sorted)) {
		return nil
	}
	return o2.SetServiceAccountCustomRoles(ctx, org, email, slices.Compact(sorted))
}

// storeToken writes the email and token to the owned Secret; listed is the token the list returned, used when the Secret is stale.
func (r *ServiceAccountReconciler) storeToken(ctx context.Context, sa *o2operator.OpenObserveServiceAccount, email, token, listed string) error {
	ref := sa.Spec.TokenSecretRef
	if ref == nil {
		return nil
	}
	key, userKey := orDefault(ref.TokenKey, "token"), orDefault(ref.UsernameKey, "username")
	if token == "" {
		stored, current := r.storedToken(ctx, sa, email, key, userKey)
		if current {
			return nil
		}
		token = stored
	}
	if token == "" {
		token = listed
	}
	if token == "" {
		return &blocked{o2operator.ReasonTokenUnavailable, fmt.Sprintf("OpenObserve did not return the token of service account %s, so Secret %s was not written; "+
			"raise spec.rotateToken to issue a new token (the current one stops working)", email, ref.Name)}
	}
	data := map[string][]byte{key: []byte(token), userKey: []byte(email)}
	if err := writeOwnedSecret(ctx, r.Client, r.Scheme, sa, ref.Name, map[string]string{serviceAccountSecretAnn: email}, data); err != nil {
		return err
	}
	sa.Status.TokenSecret = ref.Name
	return nil
}

// storedToken returns the token the owned Secret holds for email, and whether the Secret already has both keys the spec names.
func (r *ServiceAccountReconciler) storedToken(ctx context.Context, sa *o2operator.OpenObserveServiceAccount, email, key, userKey string) (string, bool) {
	sec := &corev1.Secret{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: sa.Namespace, Name: sa.Spec.TokenSecretRef.Name}, sec); err != nil {
		return "", false
	}
	if !metav1.IsControlledBy(sec, sa) || sec.Annotations[serviceAccountSecretAnn] != email || len(sec.Data[key]) == 0 {
		return "", false
	}
	return string(sec.Data[key]), string(sec.Data[userKey]) == email
}

// finalize deletes the account, which revokes its token; the token Secret goes with its owner.
func (r *ServiceAccountReconciler) finalize(ctx context.Context, sa *o2operator.OpenObserveServiceAccount) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(sa, serviceAccountFinalizer) {
		return ctrl.Result{}, nil
	}
	if sa.Status.Organization != "" {
		email := strings.ToLower(strings.TrimSpace(sa.Spec.Email))
		reason, err := remoteRevoke(ctx, r.Client, sa.Spec.ConfigRef, sa, sa.Spec.Org, "service account", func(o2 *openobserve.Client, _ string) error {
			// The Config may have been switched to this account since it was synced; deleting it would cut the operator off.
			if strings.EqualFold(strings.TrimSpace(o2.Username), email) {
				return &blocked{o2operator.ReasonSelfReference, fmt.Sprintf("%s is now the account of the Config; it is not deleted while the operator signs in with it. "+
					"Point the Config at another account, or remove the finalizer to leave it in OpenObserve", email)}
			}
			return o2.DeleteServiceAccount(ctx, sa.Status.Organization, email)
		})
		if b, ok := err.(*blocked); ok {
			return identityBlocked(ctx, r.Client, sa, b)
		}
		if err != nil {
			return keptResult(reason, err, enterpriseRetry), identityFail(ctx, r.Client, sa, reason, err)
		}
	}
	controllerutil.RemoveFinalizer(sa, serviceAccountFinalizer)
	return ctrl.Result{}, client.IgnoreNotFound(r.Update(ctx, sa))
}

// SetupWithManager sets up the controller with the Manager; one reconcile at a time, as for every identity kind.
func (r *ServiceAccountReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveServiceAccount{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: 1}).
		Complete(r)
}
