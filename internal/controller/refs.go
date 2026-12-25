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
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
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

// syntheticTarget is the check a Synthetic resource synced and what must identify it on a page's server: the check name,
// and the folder when the spec pins one.
type syntheticTarget struct{ resource, id, name, folder string }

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
	return &blocked{o2operator.ReasonUnresolvedCredentials, fmt.Sprintf("%s still holds %s from o2 export: put the real credential there, or name the Secret "+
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
		return nil, "", credentialsReason(err, o2operator.ReasonClientError), err
	}
	orgName := specOrg
	if orgName == "" {
		orgName = config.Spec.Organization
	}
	org, err := o2.ResolveOrgIdentifier(ctx, orgName)
	if err != nil {
		return nil, "", o2operator.ReasonOrgResolveFailed, err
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

// syntheticRefID is the check of the Synthetic resource name in ns: its current spec must be synced, and its Config must
// name server and resolve, through o2, to org. A Synthetic whose Config was re-pointed but not yet re-synced is not ready.
func syntheticRefID(ctx context.Context, c client.Client, o2 *openobserve.Client, ns, name, org, server string) (syntheticTarget, error) {
	syn := &o2operator.OpenObserveSynthetic{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, syn); err != nil {
		if errors.IsNotFound(err) {
			return syntheticTarget{}, &refNotReady{fmt.Sprintf("Synthetic %s does not exist in namespace %s", name, ns)}
		}
		return syntheticTarget{}, err
	}
	if !syn.DeletionTimestamp.IsZero() {
		return syntheticTarget{}, &refNotReady{fmt.Sprintf("Synthetic %s is being deleted", name)}
	}
	// A check ID kept from an earlier generation shows the earlier settings, so only a current, successful sync counts.
	if syn.Status.SyntheticID == "" || syn.Status.ObservedGeneration != syn.Generation || !syncedAt(syn.Status.Conditions, syn.Generation) {
		if b := blockedReference("Synthetic "+name, syn.Status.Conditions); b != nil {
			return syntheticTarget{}, b
		}
		return syntheticTarget{}, &refNotReady{fmt.Sprintf("Synthetic %s has not synced its current spec to OpenObserve", name)}
	}
	config, err := configref.Get(ctx, c, syn.Spec.ConfigRef, ns)
	if transientRead(err) {
		return syntheticTarget{}, fmt.Errorf("synthetic %s: reading its Config: %w", name, err)
	}
	if err != nil {
		return syntheticTarget{}, &refNotReady{fmt.Sprintf("Synthetic %s: its Config cannot be read: %v", name, err)}
	}
	if serverOf(config) != openobserve.CanonicalEndpoint(server) {
		return syntheticTarget{}, fmt.Errorf("synthetic %s uses Config %s on %s, not the page's server %s", name, config.Name, serverOf(config), server)
	}
	want, err := o2.ResolveOrgIdentifier(ctx, orDefault(syn.Spec.Org, config.Spec.Organization))
	if err != nil {
		return syntheticTarget{}, fmt.Errorf("synthetic %s: resolving its organization: %w", name, err)
	}
	if want != org {
		return syntheticTarget{}, fmt.Errorf("synthetic %s is in organization %s, not the page's %s", name, want, org)
	}
	if syn.Status.Organization != org {
		return syntheticTarget{}, &refNotReady{fmt.Sprintf("Synthetic %s is synced into organization %s; it is used once it has synced into %s", name, syn.Status.Organization, org)}
	}
	t := syntheticTarget{resource: name, id: syn.Status.SyntheticID, name: syn.Spec.Name}
	if syn.Spec.FolderName != "" || syn.Spec.FolderID != "" {
		t.folder = orDefault(syn.Status.FolderID, syn.Spec.FolderID)
	}
	return t, nil
}

// statusPageRefID is the page ID of the StatusPage resource name in ns, which must be on server in org, and whether its last sync succeeded.
func statusPageRefID(ctx context.Context, c client.Client, ns, name, org, server string) (string, bool, error) {
	page := &o2operator.OpenObserveStatusPage{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, page); err != nil {
		if errors.IsNotFound(err) {
			return "", false, &refNotReady{fmt.Sprintf("StatusPage %s does not exist in namespace %s", name, ns)}
		}
		return "", false, err
	}
	if page.Status.StatusPageID == "" {
		if b := blockedReference("StatusPage "+name, page.Status.Conditions); b != nil {
			return "", false, b
		}
	}
	if page.Status.StatusPageID == "" || !page.DeletionTimestamp.IsZero() {
		return "", false, &refNotReady{fmt.Sprintf("StatusPage %s is not synced to OpenObserve yet", name)}
	}
	if page.Status.Organization != "" && page.Status.Organization != org {
		return "", false, fmt.Errorf("StatusPage %s is in organization %s, not %s", name, page.Status.Organization, org)
	}
	if !sameServer(page.Status.Endpoint, server) {
		return "", false, fmt.Errorf("StatusPage %s is on %s, not %s", name, openobserve.CanonicalEndpoint(page.Status.Endpoint), server)
	}
	return page.Status.StatusPageID, syncedAt(page.Status.Conditions, page.Generation), nil
}

// blockedReference passes on a referenced resource that is blocked because the server lacks synthetics or an Enterprise feature.
func blockedReference(what string, conds []metav1.Condition) *blocked {
	c := meta.FindStatusCondition(conds, "Ready")
	if c == nil || c.Status == metav1.ConditionTrue {
		return nil
	}
	switch c.Reason {
	case o2operator.ReasonSyntheticsDisabled, o2operator.ReasonEnterpriseRequired, o2operator.ReasonFeatureDisabled:
		return &blocked{c.Reason, what + ": " + c.Message}
	}
	return nil
}

// readyCondition sets Ready and Synced, which report whether the last sync of the generation succeeded, and reports a change.
func readyCondition(conds *[]metav1.Condition, generation int64, status metav1.ConditionStatus, reason, message string) bool {
	changed := false
	for _, t := range []string{"Ready", "Synced"} {
		if meta.SetStatusCondition(conds, metav1.Condition{Type: t, Status: status, ObservedGeneration: generation,
			LastTransitionTime: metav1.Now(), Reason: reason, Message: strings.TrimSpace(message)}) {
			changed = true
		}
	}
	return changed
}

// syncedAt reports whether the last reconcile of this generation ended in a successful sync; fail and block set Synced to False.
func syncedAt(conds []metav1.Condition, generation int64) bool {
	c := meta.FindStatusCondition(conds, "Synced")
	return c != nil && c.Status == metav1.ConditionTrue && c.ObservedGeneration == generation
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
