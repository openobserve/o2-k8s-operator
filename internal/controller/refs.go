package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// refNotReady is a reference to another resource that cannot be used yet; the reconcile waits instead of failing.
type refNotReady struct{ msg string }

func (e *refNotReady) Error() string { return e.msg }

// isRefNotReady reports whether err is a reference that is not ready yet.
func isRefNotReady(err error) bool {
	_, ok := err.(*refNotReady)
	return ok
}

// blocked is a state the resource reports and rechecks every few minutes, such as a name taken without spec.adopt.
type blocked struct{ reason, msg string }

func (e *blocked) Error() string { return e.msg }

// jsonRaw marshals v for a request that takes a raw JSON value.
func jsonRaw(v interface{}) (json.RawMessage, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}
	return raw, nil
}

// unresolvedCredentials refuses a spec that still holds an export's placeholder, so the operator never sends one as a credential.
func unresolvedCredentials(paths []string) *blocked {
	if len(paths) == 0 {
		return nil
	}
	return &blocked{"UnresolvedCredentials", fmt.Sprintf("%s still holds %s from o2 export: put the real credential there, or name the Secret "+
		"that holds it; nothing is sent to OpenObserve until then", strings.Join(paths, ", "), openobserve.SecretPlaceholder)}
}

// connectOrg resolves a Ready Config, its client and the organization identifier; reason names what failed.
func connectOrg(ctx context.Context, c client.Client, ref o2operator.ConfigReference, ns, specOrg string) (*openobserve.Client, string, string, error) {
	config, err := resolveReadyConfig(ctx, c, ref, ns)
	if err != nil {
		return nil, "", configErrorReason(err), err
	}
	o2, err := newClientFromConfig(ctx, c, config)
	if err != nil {
		return nil, "", credentialsReason(err, "ClientError"), err
	}
	orgName := specOrg
	if orgName == "" {
		orgName = config.Spec.Organization
	}
	org, err := o2.ResolveOrgIdentifier(ctx, orgName)
	if err != nil {
		return nil, "", "OrgResolveFailed", err
	}
	return o2, org, "", nil
}

// resolveFolderID is the ID of the folder a spec targets: folderName (created when missing), else folderId, else default.
func resolveFolderID(o2 *openobserve.Client, org, folderType, folderName, folderID string) (string, error) {
	if folderName != "" && folderName != "default" {
		id, err := o2.GetOrCreateFolder(org, folderType, folderName)
		if err != nil {
			return "", fmt.Errorf("failed to get or create %s folder %q: %w", folderType, folderName, err)
		}
		return id, nil
	}
	if folderID != "" {
		return folderID, nil
	}
	return "default", nil
}

// sameFolder compares folder IDs, where an empty one is the default folder.
func sameFolder(a, b string) bool {
	if a == "" {
		a = "default"
	}
	if b == "" {
		b = "default"
	}
	return a == b
}

// alertRefID is the OpenObserve ID of the Alert resource name in ns, which must be synced into org.
func alertRefID(ctx context.Context, c client.Client, ns, name, org string) (string, error) {
	alert := &o2operator.OpenObserveAlert{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, alert); err != nil {
		if errors.IsNotFound(err) {
			return "", &refNotReady{fmt.Sprintf("Alert %s does not exist in namespace %s", name, ns)}
		}
		return "", err
	}
	if alert.Status.OpenObserveID == "" || !alert.DeletionTimestamp.IsZero() {
		return "", &refNotReady{fmt.Sprintf("Alert %s is not synced to OpenObserve yet", name)}
	}
	if alert.Status.Organization != "" && alert.Status.Organization != org {
		return "", fmt.Errorf("alert %s is in organization %s, not %s", name, alert.Status.Organization, org)
	}
	return alert.Status.OpenObserveID, nil
}

// sloRefID is the OpenObserve ID of the SLO resource name in ns, which must be synced into org.
func sloRefID(ctx context.Context, c client.Client, ns, name, org string) (string, error) {
	slo := &o2operator.OpenObserveSLO{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, slo); err != nil {
		if errors.IsNotFound(err) {
			return "", &refNotReady{fmt.Sprintf("SLO %s does not exist in namespace %s", name, ns)}
		}
		return "", err
	}
	if slo.Status.SloID == "" || !slo.DeletionTimestamp.IsZero() {
		return "", &refNotReady{fmt.Sprintf("SLO %s is not synced to OpenObserve yet", name)}
	}
	if slo.Status.Organization != "" && slo.Status.Organization != org {
		return "", fmt.Errorf("SLO %s is in organization %s, not %s", name, slo.Status.Organization, org)
	}
	return slo.Status.SloID, nil
}

// readyCondition sets Ready and Synced, which report whether the last sync of the generation succeeded.
func readyCondition(conds *[]metav1.Condition, generation int64, status metav1.ConditionStatus, reason, message string) {
	for _, t := range []string{"Ready", "Synced"} {
		meta.SetStatusCondition(conds, metav1.Condition{Type: t, Status: status, ObservedGeneration: generation,
			LastTransitionTime: metav1.Now(), Reason: reason, Message: strings.TrimSpace(message)})
	}
}

// writeStatusRetrying writes a status that records a remote write, copying it onto a fresh read when a concurrent edit conflicts.
func writeStatusRetrying(ctx context.Context, c client.Client, obj client.Object, copyStatus func(fresh client.Object)) error {
	err := c.Status().Update(ctx, obj)
	if !errors.IsConflict(err) {
		return err
	}
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		fresh := obj.DeepCopyObject().(client.Object)
		if err := c.Get(ctx, client.ObjectKeyFromObject(obj), fresh); err != nil {
			return err
		}
		if fresh.GetUID() != obj.GetUID() {
			return fmt.Errorf("%s was replaced while its status was written", obj.GetName())
		}
		copyStatus(fresh)
		return c.Status().Update(ctx, fresh)
	})
}

// requestsFor maps referencing objects to reconcile requests, logging a failed list instead of dropping it silently.
func requestsFor(ctx context.Context, err error, names []types.NamespacedName) []reconcile.Request {
	if err != nil {
		log.FromContext(ctx).Error(err, "Failed to list the resources that reference a changed object")
		return nil
	}
	out := make([]reconcile.Request, 0, len(names))
	for _, n := range names {
		out = append(out, reconcile.Request{NamespacedName: n})
	}
	return out
}
