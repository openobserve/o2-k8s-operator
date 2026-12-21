package controller

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// enterpriseRetry is how long an Enterprise kind waits before retrying a delete or a reference that is not ready.
const enterpriseRetry = 30 * time.Second

// enterpriseBlocked turns the answer of a server without the feature into a state the resource reports and rechecks.
func enterpriseBlocked(err error) error {
	switch {
	case openobserve.IsEnterpriseRequired(err):
		return &blocked{"EnterpriseRequired", err.Error()}
	case openobserve.IsFeatureDisabled(err):
		return &blocked{"FeatureDisabled", err.Error()}
	}
	return err
}

// referenceBlocked passes on a referenced resource's EnterpriseRequired or FeatureDisabled, so the referrer reports the cause.
func referenceBlocked(what string, conds []metav1.Condition) error {
	if c := meta.FindStatusCondition(conds, "Ready"); c != nil && (c.Reason == "EnterpriseRequired" || c.Reason == "FeatureDisabled") {
		return &blocked{c.Reason, what + ": " + c.Message}
	}
	return nil
}

// remoteDelete runs del against the resource's server; a non-empty reason means the resource keeps its finalizer.
func remoteDelete(ctx context.Context, c client.Client, ref o2operator.ConfigReference, ns, specOrg, what string, del func(*openobserve.Client) error) (string, error) {
	return remoteCleanup(ctx, c, ref, ns, specOrg, what, false, func(o2 *openobserve.Client, _ string) error { return del(o2) })
}

// remoteRevoke is remoteDelete for a credential, given the resolved org: only a deleted Config or Secret releases the finalizer without running del.
func remoteRevoke(ctx context.Context, c client.Client, ref o2operator.ConfigReference, ns, specOrg, what string, del func(*openobserve.Client, string) error) (string, error) {
	return remoteCleanup(ctx, c, ref, ns, specOrg, what, true, del)
}

func remoteCleanup(ctx context.Context, c client.Client, ref o2operator.ConfigReference, ns, specOrg, what string, credential bool,
	del func(*openobserve.Client, string) error) (string, error) {
	o2, org, reason, err := connectOrg(ctx, c, ref, ns, specOrg)
	switch {
	case err != nil && keepForDelete(err, reason):
		// Without the grant or the organization the object cannot be deleted, so the resource is kept rather than orphaning it.
		return reason, err
	case err != nil && credential && !apierrors.IsNotFound(err):
		// A Config that is only unready may recover; releasing now would leave the credential working.
		return reason, err
	case err != nil:
		log.FromContext(ctx).Info("Config unavailable; removing the finalizer without deleting the "+what, "error", err.Error())
		return "", nil
	}
	// A server without the feature cannot hold the object.
	if err := del(o2, org); err != nil && !openobserve.IsEnterpriseRequired(err) {
		return "DeleteFailed", err
	}
	return "", nil
}

// secretValue reads one key of a Secret in ns; the manager's client reads Secrets uncached, by name only.
func secretValue(ctx context.Context, c client.Client, ns, field, name, key string) (string, error) {
	sec := &corev1.Secret{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, sec); err != nil {
		return "", &refNotReady{fmt.Sprintf("%s: Secret %s: %v", field, name, err)}
	}
	v, ok := sec.Data[key]
	if !ok || len(v) == 0 {
		return "", &refNotReady{fmt.Sprintf("%s: Secret %s has no key %q", field, name, key)}
	}
	return string(v), nil
}
