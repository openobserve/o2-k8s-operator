package controller

import (
	"context"
	"fmt"
	"slices"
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
)

const (
	// identityConsentAnnotation on a Config lists the org-wide kind groups its credential owner allows; identity kinds need "identity".
	identityConsentAnnotation = "openobserve.ai/org-wide-kinds"
	identityConsentToken      = "identity"
	// identityConsentRetry is how often a resource refused for missing consent looks again, since a Config change does not requeue it.
	identityConsentRetry = time.Minute
)

// Identity kind names, as O2_ENABLE_IDENTITY_KINDS lists them.
const (
	IdentityKindIngestionToken = "IngestionToken"
	IdentityKindServiceAccount = "OpenObserveServiceAccount"
	IdentityKindRole           = "OpenObserveRole"
	IdentityKindGroup          = "OpenObserveGroup"
)

// IdentityKinds are the kinds O2_ENABLE_IDENTITY_KINDS switches on.
var IdentityKinds = []string{IdentityKindIngestionToken, IdentityKindServiceAccount, IdentityKindRole, IdentityKindGroup}

// ParseIdentityKinds reads O2_ENABLE_IDENTITY_KINDS: "" is none, "all" is every kind, else a comma list of kind names.
func ParseIdentityKinds(value string) (map[string]bool, error) {
	enabled := map[string]bool{}
	value = strings.TrimSpace(value)
	if value == "" {
		return enabled, nil
	}
	for _, part := range strings.Split(value, ",") {
		name := strings.TrimSpace(part)
		switch {
		case strings.EqualFold(name, "all"):
			for _, k := range IdentityKinds {
				enabled[k] = true
			}
		case slices.Contains(IdentityKinds, name):
			enabled[name] = true
		default:
			return nil, fmt.Errorf("O2_ENABLE_IDENTITY_KINDS=%q: %q is not all or one of %s", value, name, strings.Join(IdentityKinds, ", "))
		}
	}
	return enabled, nil
}

// IdentityKindDisabledMessage is what a disabled kind's webhook and dormant controller report.
func IdentityKindDisabledMessage(kind string) string {
	return kind + " is an org-wide kind and is off in this operator; a cluster admin enables it with O2_ENABLE_IDENTITY_KINDS (Helm: config.identityKinds)"
}

// IdentityDormantReconciler reports a disabled identity kind on its objects; it never contacts OpenObserve and never removes finalizers.
type IdentityDormantReconciler struct {
	client.Client
	Kind string
	// NewObject returns an empty object of the kind.
	NewObject func() client.Object
}

// Reconcile sets Ready=False KindDisabled on an object of a disabled kind.
func (r *IdentityDormantReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	obj := r.NewObject()
	if err := r.Get(ctx, req.NamespacedName, obj); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	conds := identityConditions(obj)
	if conds == nil {
		return ctrl.Result{}, fmt.Errorf("%T is not an identity kind", obj)
	}
	msg := IdentityKindDisabledMessage(r.Kind) + ". Nothing is sent to OpenObserve while it is off; to delete the object, enable the kind again so " +
		"the operator cleans up, or remove its finalizer by hand and the OpenObserve object stays"
	if c := meta.FindStatusCondition(*conds, "Ready"); c != nil && c.Reason == o2operator.ReasonKindDisabled && c.ObservedGeneration == obj.GetGeneration() {
		return ctrl.Result{}, nil
	}
	readyCondition(conds, obj.GetGeneration(), metav1.ConditionFalse, o2operator.ReasonKindDisabled, msg)
	if err := r.Status().Update(ctx, obj); err != nil && !errors.IsConflict(err) {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// SetupWithManager registers the dormant controller under its own name, so it never clashes with the real one.
func (r *IdentityDormantReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named(strings.ToLower(r.Kind) + "-dormant").
		For(r.NewObject()).
		WithOptions(controller.Options{MaxConcurrentReconciles: 1}).
		Complete(r)
}

// identityConditions returns the condition list of an identity object, or nil for another kind.
func identityConditions(obj client.Object) *[]metav1.Condition {
	switch o := obj.(type) {
	case *o2operator.OpenObserveIngestionToken:
		return &o.Status.Conditions
	case *o2operator.OpenObserveServiceAccount:
		return &o.Status.Conditions
	case *o2operator.OpenObserveRole:
		return &o.Status.Conditions
	case *o2operator.OpenObserveGroup:
		return &o.Status.Conditions
	}
	return nil
}

// identityConsentGiven reports whether a Config's annotation lists the identity token.
func identityConsentGiven(config *o2operator.OpenObserveConfig) bool {
	for _, part := range strings.Split(config.Annotations[identityConsentAnnotation], ",") {
		if strings.EqualFold(strings.TrimSpace(part), identityConsentToken) {
			return true
		}
	}
	return false
}

// identityConsent loads the Config without contacting OpenObserve and refuses it with OrgWideNotAllowed unless its owner consented.
func identityConsent(ctx context.Context, c client.Client, ref o2operator.ConfigReference, ns string) (*o2operator.OpenObserveConfig, string, error) {
	config, err := configref.Get(ctx, c, ref, ns)
	if err != nil {
		return nil, configErrorReason(err), err
	}
	if !identityConsentGiven(config) {
		return nil, o2operator.ReasonOrgWideNotAllowed, &blocked{o2operator.ReasonOrgWideNotAllowed, fmt.Sprintf("Config %s/%s does not allow org-wide identity kinds: "+
			"its owner adds %q to the annotation %s to allow them", config.Namespace, config.Name, identityConsentToken, identityConsentAnnotation)}
	}
	return config, "", nil
}

// identityCheckSecret refuses a token Secret the owner did not create and asks the API server, by dry run, whether it may be written.
func identityCheckSecret(ctx context.Context, c client.Client, owner client.Object, kind, name string) error {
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
	return secretWriteError(name, c.Update(ctx, sec, client.DryRunAll))
}

// identitySecretCurrent reports whether the owned Secret already holds a token for the object the annotation names.
func identitySecretCurrent(ctx context.Context, c client.Client, owner client.Object, name, annotation, value, key string) bool {
	sec := &corev1.Secret{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: owner.GetNamespace(), Name: name}, sec); err != nil {
		return false
	}
	return metav1.IsControlledBy(sec, owner) && sec.Annotations[annotation] == value && len(sec.Data[key]) > 0
}

// writeOwnedSecret stores data in the Secret, creating it owned by the object so it is deleted with it; it never writes a Secret it does not own.
func writeOwnedSecret(ctx context.Context, c client.Client, scheme *runtime.Scheme, owner client.Object, name string, annotations map[string]string, data map[string][]byte) error {
	sec := &corev1.Secret{}
	err := c.Get(ctx, types.NamespacedName{Namespace: owner.GetNamespace(), Name: name}, sec)
	create := errors.IsNotFound(err)
	if err != nil && !create {
		return err
	}
	// The Secret may have been replaced since the earlier check; the update below carries this read's resourceVersion.
	if !create && !metav1.IsControlledBy(sec, owner) {
		return &blocked{o2operator.ReasonSecretNotOwned, fmt.Sprintf("Secret %s is not owned by this resource; the operator writes tokens only to Secrets it owns", name)}
	}
	if create {
		sec = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: owner.GetNamespace(),
			Labels: map[string]string{"app.kubernetes.io/managed-by": "o2-k8s-operator"}}, Type: corev1.SecretTypeOpaque}
		if err := controllerutil.SetControllerReference(owner, sec, scheme); err != nil {
			return err
		}
	}
	if sec.Annotations == nil {
		sec.Annotations = map[string]string{}
	}
	for k, v := range annotations {
		sec.Annotations[k] = v
	}
	sec.Data = data
	if create {
		err = c.Create(ctx, sec)
	} else {
		err = c.Update(ctx, sec)
	}
	if err = secretWriteError(name, err); err != nil {
		if _, ok := err.(*blocked); ok {
			return err
		}
		return fmt.Errorf("failed to write the token to Secret %s: %w", name, err)
	}
	return nil
}

// identityFail records Ready=False and returns err for a retry, or nil when the reconcile retries on its own schedule.
func identityFail(ctx context.Context, c client.Client, obj client.Object, reason string, err error) error {
	readyCondition(identityConditions(obj), obj.GetGeneration(), metav1.ConditionFalse, reason, err.Error())
	if updateErr := c.Status().Update(ctx, obj); updateErr != nil && !errors.IsConflict(updateErr) {
		log.FromContext(ctx).Error(updateErr, "Failed to update status")
	}
	if deleteKept(reason) {
		return nil
	}
	return err
}

// identityBlocked records a blocked state and rechecks it later; OrgWideNotAllowed rechecks sooner because consent can be added any time.
func identityBlocked(ctx context.Context, c client.Client, obj client.Object, b *blocked) (ctrl.Result, error) {
	readyCondition(identityConditions(obj), obj.GetGeneration(), metav1.ConditionFalse, b.reason, b.msg)
	after := 5 * time.Minute
	if b.reason == o2operator.ReasonOrgWideNotAllowed || b.reason == o2operator.ReasonSecretWriteForbidden {
		after = identityConsentRetry
	}
	if err := c.Status().Update(ctx, obj); err != nil && !errors.IsConflict(err) {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: after}, nil
}

// identityEnsureFinalizer adds the finalizer before anything is written to OpenObserve.
func identityEnsureFinalizer(ctx context.Context, c client.Client, obj client.Object, finalizer string) error {
	if controllerutil.ContainsFinalizer(obj, finalizer) {
		return nil
	}
	controllerutil.AddFinalizer(obj, finalizer)
	return c.Update(ctx, obj)
}
