package controller

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const downtimeFinalizer = "openobserve.ai/downtime-finalizer"

// downtimeFolderTypes is the folder type each target module's folders are.
var downtimeFolderTypes = map[string]string{"alerts": "alerts", "anomaly_detections": "alerts", "slos": "alerts", "synthetics": "synthetics"}

// DowntimeReconciler reconciles an OpenObserveDowntime object
type DowntimeReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	Recorder       record.EventRecorder
	Concurrency    int
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=downtimes,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=downtimes/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=downtimes/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=alerts,verbs=get;list;watch
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// Reconcile creates, updates and deletes the downtime a Downtime resource declares.
func (r *DowntimeReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	d := &o2operator.OpenObserveDowntime{}
	if err := r.Get(ctx, req.NamespacedName, d); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, d, downtimeFinalizer, r.dryRunKind(d)); handled {
		return result, err
	}
	if !d.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, d)
	}
	if !controllerutil.ContainsFinalizer(d, downtimeFinalizer) {
		controllerutil.AddFinalizer(d, downtimeFinalizer)
		if err := r.Update(ctx, d); err != nil {
			return ctrl.Result{}, err
		}
	}

	o2, org, reason, err := connectOrg(ctx, r.Client, d.Spec.ConfigRef, d.Namespace, d.Spec.Org)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, d, reason, err)
	}
	if d.Status.DowntimeID != "" && d.Status.ObservedGeneration == d.Generation && !resyncDue(d.Status.LastSyncTime, r.ResyncInterval) &&
		r.alertRefsCurrent(ctx, d, o2, org) {
		return resyncResult(r.ResyncInterval), nil
	}
	// A first sync checks the feature before targets and folder, which would otherwise be looked up or created where it is missing.
	if d.Status.DowntimeID == "" {
		if _, err := o2.ListDowntimes(ctx, org); err != nil {
			if b, ok := enterpriseBlocked(err).(*blocked); ok {
				readyCondition(&d.Status.Conditions, d.Generation, metav1.ConditionFalse, b.reason, b.msg)
				return ctrl.Result{RequeueAfter: 5 * time.Minute}, r.Status().Update(ctx, d)
			}
			return ctrl.Result{}, r.fail(ctx, d, o2operator.ReasonSyncFailed, err)
		}
	}
	targets, err := r.targets(ctx, d, o2, org)
	if err != nil {
		return ctrl.Result{RequeueAfter: enterpriseRetry}, r.fail(ctx, d, o2operator.ReasonTargetNotReady, err)
	}
	folderID, err := resolveFolderID(o2, org, "downtimes", d.Spec.FolderName, d.Spec.FolderID)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, d, o2operator.ReasonFolderError, err)
	}
	body, err := openobserve.DowntimeFromSpec(&d.Spec, folderID, targets)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, d, o2operator.ReasonInvalidSpec, err)
	}

	id, action, state, err := r.write(ctx, d, o2, org, body)
	if b, ok := enterpriseBlocked(err).(*blocked); ok {
		readyCondition(&d.Status.Conditions, d.Generation, metav1.ConditionFalse, b.reason, b.msg)
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, r.Status().Update(ctx, d)
	}
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, d, o2operator.ReasonSyncFailed, err)
	}
	d.Status.DowntimeID, d.Status.Organization, d.Status.FolderID, d.Status.State = id, org, folderID, state
	d.Status.ObservedGeneration = d.Generation
	d.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	readyCondition(&d.Status.Conditions, d.Generation, metav1.ConditionTrue, action, fmt.Sprintf("downtime %q synced as %s (%s)", d.Spec.Name, id, state))
	if err := r.Status().Update(ctx, d); err != nil {
		if errors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Downtime synced", "name", d.Spec.Name, "downtimeID", id, "action", action, "state", state)
	return resyncResult(r.ResyncInterval), nil
}

// targets resolves folder names and Alert references into the IDs the server takes.
func (r *DowntimeReconciler) targets(ctx context.Context, d *o2operator.OpenObserveDowntime, o2 *openobserve.Client, org string) ([]openobserve.DowntimeTarget, error) {
	out := make([]openobserve.DowntimeTarget, 0, len(d.Spec.Targets))
	for i, t := range d.Spec.Targets {
		target := openobserve.DowntimeTarget{Module: t.Module, Folders: openobserve.DowntimeTargetFolders{Kind: "all"},
			Tags: t.Tags, IDs: append([]string(nil), t.IDs...), SloMode: t.SloMode, IncidentMode: t.IncidentMode}
		folders := append([]string(nil), t.FolderIDs...)
		for _, name := range t.FolderNames {
			f, err := o2.GetFolderByName(ctx, org, downtimeFolderTypes[t.Module], name)
			if err != nil {
				return nil, err
			}
			if f == nil {
				return nil, &refNotReady{fmt.Sprintf("spec.targets[%d].folderNames: %s folder %q does not exist", i, downtimeFolderTypes[t.Module], name)}
			}
			folders = append(folders, f.FolderID)
		}
		for _, ref := range t.AlertRefs {
			id, err := alertRefID(ctx, r.Client, d.Namespace, ref, org)
			if err != nil {
				return nil, err
			}
			target.IDs = append(target.IDs, id)
		}
		if len(folders) > 0 {
			target.Folders = openobserve.DowntimeTargetFolders{Kind: "some", FolderIDs: folders}
		}
		out = append(out, target)
	}
	return out, nil
}

// alertRefsCurrent reports whether the stored downtime still covers the IDs its alertRefs resolve to; a replaced Alert gets a new ID.
func (r *DowntimeReconciler) alertRefsCurrent(ctx context.Context, d *o2operator.OpenObserveDowntime, o2 *openobserve.Client, org string) bool {
	var want []string
	for _, t := range d.Spec.Targets {
		for _, ref := range t.AlertRefs {
			id, err := alertRefID(ctx, r.Client, d.Namespace, ref, org)
			if err != nil {
				return false
			}
			want = append(want, id)
		}
	}
	if len(want) == 0 {
		return true
	}
	current, err := o2.GetDowntime(ctx, org, d.Status.DowntimeID)
	if err != nil || current == nil {
		return false
	}
	var stored []string
	for _, t := range current.Targets {
		stored = append(stored, t.IDs...)
	}
	for _, id := range want {
		if !containsString(stored, id) {
			return false
		}
	}
	return true
}

// write creates, adopts, moves or updates the downtime and returns its ID, the action taken and the server's status.
func (r *DowntimeReconciler) write(ctx context.Context, d *o2operator.OpenObserveDowntime, o2 *openobserve.Client, org string, body *openobserve.Downtime) (string, string, string, error) {
	id, action := d.Status.DowntimeID, o2operator.ReasonUpdated
	if id == "" {
		existing, err := o2.FindDowntimes(ctx, org, body.FolderID, body.Name)
		if err != nil {
			return "", "", "", err
		}
		switch {
		case len(existing) > 0 && !d.Spec.Adopt:
			return "", "", "", &blocked{o2operator.ReasonDowntimeExists,
				fmt.Sprintf("a downtime named %q already exists in the folder; set spec.adopt: true to manage it", body.Name)}
		case len(existing) > 1:
			return "", "", "", fmt.Errorf("%d downtimes are named %q in the folder; adopt needs exactly one", len(existing), body.Name)
		case len(existing) == 1:
			id, action = existing[0].ID, o2operator.ReasonAdopted
		}
	}
	var current *openobserve.Downtime
	if id != "" {
		var err error
		if current, err = o2.GetDowntime(ctx, org, id); err != nil {
			return "", "", "", err
		}
		// The server deletes ended downtimes after its retention; creating one again would bring a finished window back.
		if current == nil && openobserve.DowntimeFinished(d.Status.State) {
			return id, o2operator.ReasonFinished, d.Status.State, nil
		}
	}
	if current == nil {
		created, err := o2.CreateDowntime(ctx, org, body)
		if err != nil {
			return "", "", "", err
		}
		state := "scheduled"
		if got, err := o2.GetDowntime(ctx, org, created); err == nil && got != nil {
			state = got.Status
		}
		return created, o2operator.ReasonCreated, state, nil
	}
	// An ended or cancelled downtime is history; the server keeps it unchanged.
	if openobserve.DowntimeFinished(current.Status) {
		return id, o2operator.ReasonFinished, current.Status, nil
	}
	if err := o2.UpdateDowntime(ctx, org, current, body); err != nil {
		if openobserve.IsDowntimeStarted(err) {
			return "", "", "", &blocked{o2operator.ReasonDowntimeStarted, "the downtime has started, so OpenObserve lets only its end change; " +
				"delete and recreate the resource to change anything else: " + err.Error()}
		}
		return "", "", "", err
	}
	if !sameFolder(current.FolderID, body.FolderID) {
		if err := o2.MoveDowntime(ctx, org, id, body.FolderID); err != nil {
			return "", "", "", err
		}
	}
	return id, action, current.Status, nil
}

// finalize cancels the downtime when it is active or scheduled, which the server requires, then deletes it.
func (r *DowntimeReconciler) finalize(ctx context.Context, d *o2operator.OpenObserveDowntime) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(d, downtimeFinalizer) {
		return ctrl.Result{}, nil
	}
	if d.Status.DowntimeID != "" {
		reason, err := remoteDelete(ctx, r.Client, d.Spec.ConfigRef, d, d.Spec.Org, "downtime", func(o2 *openobserve.Client) error {
			return r.deleteDowntime(ctx, o2, d)
		})
		if err != nil {
			return keptResult(reason, err, enterpriseRetry), r.fail(ctx, d, reason, err)
		}
	}
	controllerutil.RemoveFinalizer(d, downtimeFinalizer)
	return ctrl.Result{}, r.Update(ctx, d)
}

func (r *DowntimeReconciler) deleteDowntime(ctx context.Context, o2 *openobserve.Client, d *o2operator.OpenObserveDowntime) error {
	org, id := d.Status.Organization, d.Status.DowntimeID
	current, err := o2.GetDowntime(ctx, org, id)
	if err != nil || current == nil {
		return err
	}
	if current.Status == "active" || current.Status == "scheduled" {
		if err := o2.CancelDowntime(ctx, org, id); err != nil {
			return err
		}
	}
	err = o2.DeleteDowntime(ctx, org, id)
	if !openobserve.IsDowntimeKept(err) {
		return err
	}
	// The server keeps a downtime that corrected SLO slices until its retention; out of its folder it no longer blocks that folder.
	msg := fmt.Sprintf("downtime %s corrected SLO slices, so OpenObserve keeps it, inactive, until its retention removes it", id)
	if !sameFolder(current.FolderID, "default") {
		if moveErr := o2.MoveDowntime(ctx, org, id, "default"); moveErr == nil {
			msg += "; it was moved to the default folder"
		}
	}
	if r.Recorder != nil {
		r.Recorder.Event(d, "Warning", o2operator.ReasonDowntimeKept, msg)
	}
	log.FromContext(ctx).Info(msg)
	return nil
}

// fail records Ready=False and returns err for a retry, or nil when the reconcile retries on its own schedule.
func (r *DowntimeReconciler) fail(ctx context.Context, d *o2operator.OpenObserveDowntime, reason string, err error) error {
	// A deleting object's same failure is not written again, so a kept finalizer does not rewrite it on each retry.
	if readyCondition(&d.Status.Conditions, d.Generation, metav1.ConditionFalse, reason, err.Error()) || d.DeletionTimestamp.IsZero() {
		if updateErr := r.Status().Update(ctx, d); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	if isRefNotReady(err) || deleteKept(reason) {
		return nil
	}
	return err
}

// downtimesReferencing maps an Alert to the Downtimes in its namespace that cover it by alertRefs.
func (r *DowntimeReconciler) downtimesReferencing(ctx context.Context, obj client.Object) []reconcile.Request {
	list := &o2operator.OpenObserveDowntimeList{}
	err := r.List(ctx, list, client.InNamespace(obj.GetNamespace()))
	var names []types.NamespacedName
	for _, d := range list.Items {
		for _, t := range d.Spec.Targets {
			if containsString(t.AlertRefs, obj.GetName()) {
				names = append(names, types.NamespacedName{Namespace: d.Namespace, Name: d.Name})
				break
			}
		}
	}
	return requestsFor(ctx, err, names)
}

// SetupWithManager sets up the controller with the Manager
func (r *DowntimeReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveDowntime{}).
		Watches(&o2operator.OpenObserveAlert{}, handler.EnqueueRequestsFromMapFunc(r.downtimesReferencing)).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency}).
		Complete(r)
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
