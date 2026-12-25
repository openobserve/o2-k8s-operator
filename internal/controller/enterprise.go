package controller

import (
	"context"
	"fmt"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// enterpriseRetry is how long an Enterprise kind waits before retrying a delete or a reference that is not ready.
const enterpriseRetry = 30 * time.Second

// enterpriseBlocked turns the answer of a server without the feature into a state the resource reports and rechecks.
func enterpriseBlocked(err error) error {
	switch {
	case openobserve.IsEnterpriseRequired(err):
		return &blocked{o2operator.ReasonEnterpriseRequired, err.Error()}
	case openobserve.IsFeatureDisabled(err):
		return &blocked{o2operator.ReasonFeatureDisabled, err.Error()}
	}
	return err
}

// referenceBlocked passes on a referenced resource's EnterpriseRequired or FeatureDisabled, so the referrer reports the cause.
func referenceBlocked(what string, conds []metav1.Condition) error {
	if c := meta.FindStatusCondition(conds, "Ready"); c != nil && (c.Reason == o2operator.ReasonEnterpriseRequired || c.Reason == o2operator.ReasonFeatureDisabled) {
		return &blocked{c.Reason, what + ": " + c.Message}
	}
	return nil
}

// remoteDelete runs del against the resource's server; a non-empty reason other than o2operator.ReasonLeftInOpenObserve keeps the finalizer.
func remoteDelete(ctx context.Context, c client.Client, ref o2operator.ConfigReference, obj client.Object, specOrg, what string,
	del func(*openobserve.Client) error) (string, error) {
	return remoteCleanup(ctx, c, ref, obj, specOrg, what, func(o2 *openobserve.Client, _ string) error { return del(o2) })
}

// remoteRevoke is remoteDelete for a credential, given the resolved org.
func remoteRevoke(ctx context.Context, c client.Client, ref o2operator.ConfigReference, obj client.Object, specOrg, what string,
	del func(*openobserve.Client, string) error) (string, error) {
	return remoteCleanup(ctx, c, ref, obj, specOrg, what, del)
}

// remoteCleanup connects and runs del. A failure keeps the finalizer unless keepFinalizer releases it, and then the reason
// is o2operator.ReasonLeftInOpenObserve with no error.
func remoteCleanup(ctx context.Context, c client.Client, ref o2operator.ConfigReference, obj client.Object, specOrg, what string,
	del func(*openobserve.Client, string) error) (string, error) {
	left := fmt.Sprintf("the %s of %s/%s", what, obj.GetNamespace(), obj.GetName())
	o2, org, _, err := connectOrg(ctx, c, ref, obj.GetNamespace(), specOrg)
	if err == nil {
		err = del(o2, org)
		// A server without the feature cannot hold the object.
		if openobserve.IsEnterpriseRequired(err) {
			err = nil
		}
	}
	switch {
	case err == nil:
		return "", nil
	case keepFinalizer(ctx, c, obj, left, err):
		return deleteReason(err), err
	}
	return o2operator.ReasonLeftInOpenObserve, nil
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
	return secretText(field, name, key, v)
}

// secretText is v as text; bytes that are not UTF-8 are refused, naming field, Secret and key but never the value,
// because JSON encoding would silently replace them and OpenObserve would store another value than the Secret's.
func secretText(field, name, key string, v []byte) (string, error) {
	if !utf8.Valid(v) {
		return "", fmt.Errorf("%s: key %q of Secret %s is not UTF-8 text, so it is not sent", field, key, name)
	}
	return string(v), nil
}
