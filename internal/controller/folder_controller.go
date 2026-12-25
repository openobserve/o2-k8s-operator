package controller

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const folderFinalizer = "openobserve.ai/folder-finalizer"

// folderRetry is how long a folder that cannot be created or deleted yet waits before the next attempt.
const folderRetry = time.Minute

// FolderReconciler reconciles an OpenObserveFolder object
type FolderReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	Concurrency    int
	ResyncInterval time.Duration
}

// folderTarget is the server, organization and folder type a Folder resource points at.
type folderTarget struct {
	client *openobserve.Client
	org    string
}

// Reconcile creates, updates and deletes the OpenObserve folder a Folder resource declares.
func (r *FolderReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	folder := &o2operator.OpenObserveFolder{}
	if err := r.Get(ctx, req.NamespacedName, folder); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if handled, result, err := dryRunGate(ctx, r.Client, folder, folderFinalizer, r.dryRunKind(folder)); handled {
		return result, err
	}
	if !folder.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, folder)
	}
	if !controllerutil.ContainsFinalizer(folder, folderFinalizer) {
		controllerutil.AddFinalizer(folder, folderFinalizer)
		if err := r.Update(ctx, folder); err != nil {
			return ctrl.Result{}, err
		}
	}

	target, reason, err := r.connect(ctx, folder)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, folder, reason, err)
	}
	needsSync := folder.Status.FolderID == "" || folder.Status.ObservedGeneration != folder.Generation ||
		!meta.IsStatusConditionTrue(folder.Status.Conditions, "Ready") || resyncDue(folder.Status.LastSyncTime, r.ResyncInterval)
	if !needsSync {
		return resyncResult(r.ResyncInterval), nil
	}

	s := folder.Spec
	folderID := folder.Status.FolderID
	if folderID == "" {
		existing, err := target.client.GetFolderByName(ctx, target.org, s.Type, s.Name)
		if err != nil {
			return ctrl.Result{}, r.fail(ctx, folder, o2operator.ReasonLookupFailed, err)
		}
		if existing != nil {
			if !s.Adopt {
				msg := fmt.Sprintf("a %s folder named %q already exists in OpenObserve; set spec.adopt: true to manage it", s.Type, s.Name)
				r.setCondition(folder, "Ready", metav1.ConditionFalse, o2operator.ReasonFolderExists, msg)
				return ctrl.Result{RequeueAfter: 5 * folderRetry}, r.Status().Update(ctx, folder)
			}
			folderID = existing.FolderID
		}
	}
	saved, err := target.client.SaveFolder(ctx, target.org, s.Type, folderID, s.Name, s.Description, s.Icon)
	if err != nil && folderID != "" && openobserve.IsNotFoundError(err) {
		// Deleted outside the operator; create it again under the same name.
		saved, err = target.client.SaveFolder(ctx, target.org, s.Type, "", s.Name, s.Description, s.Icon)
	}
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, folder, o2operator.ReasonSyncFailed, err)
	}

	folder.Status.FolderID = saved.FolderID
	folder.Status.Organization = target.org
	folder.Status.ObservedGeneration = folder.Generation
	folder.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	r.setCondition(folder, "Ready", metav1.ConditionTrue, o2operator.ReasonSynced, fmt.Sprintf("%s folder %q synced as %s", s.Type, s.Name, saved.FolderID))
	// A lost write of a just-created folder's ID would make the next pass see it as foreign.
	if err := writeStatusRetrying(ctx, r.Client, folder, func(fresh client.Object) {
		fresh.(*o2operator.OpenObserveFolder).Status = folder.Status
	}); err != nil {
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Folder synced", "type", s.Type, "name", s.Name, "folderID", saved.FolderID)
	return resyncResult(r.ResyncInterval), nil
}

// finalize deletes the OpenObserve folder, refusing while it still holds anything.
func (r *FolderReconciler) finalize(ctx context.Context, folder *o2operator.OpenObserveFolder) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(folder, folderFinalizer) {
		return ctrl.Result{}, nil
	}
	if folder.Status.FolderID != "" {
		target, _, err := r.connect(ctx, folder)
		switch {
		case err != nil && keepFinalizer(ctx, r.Client, folder, fmt.Sprintf("folder %s", folder.Status.FolderID), err):
			return keptResult(deleteReason(err), err, folderRetry), r.fail(ctx, folder, deleteReason(err), err)
		case err != nil:
			// keepFinalizer announced what is left in OpenObserve.
		default:
			// The folder is deleted where it was written, whatever the Config or spec names now.
			if folder.Status.Organization != "" {
				target.org = folder.Status.Organization
			}
			if result, blocked, err := r.deleteFolder(ctx, folder, target); blocked || err != nil {
				return result, err
			}
		}
	}
	controllerutil.RemoveFinalizer(folder, folderFinalizer)
	return ctrl.Result{}, r.Update(ctx, folder)
}

// deleteFolder deletes the folder unless it holds anything; blocked is true while the folder must stay. Contents are an
// in-use refusal, so a namespace being deleted waits namespaceDeleteGrace for them and then leaves the folder.
func (r *FolderReconciler) deleteFolder(ctx context.Context, folder *o2operator.OpenObserveFolder, target *folderTarget) (ctrl.Result, bool, error) {
	s := folder.Spec
	left := fmt.Sprintf("folder %s", folder.Status.FolderID)
	count, known, err := target.client.FolderItemCount(ctx, target.org, s.Type, folder.Status.FolderID)
	if err == nil && known && count > 0 {
		err = &inUseError{fmt.Sprintf("the %s folder %q still holds %d %s; move or delete them first", s.Type, s.Name, count, s.Type)}
	}
	if err == nil {
		err = target.client.DeleteFolder(ctx, target.org, s.Type, folder.Status.FolderID)
		// The server refuses to delete a folder that is not empty with a 400 or 409, the only check for the other types.
		if code := openobserve.HTTPStatus(err); code == http.StatusBadRequest || code == http.StatusConflict {
			err = &inUseError{fmt.Sprintf("OpenObserve refused to delete the %s folder %q, usually because it is not empty: %v", s.Type, s.Name, err)}
		}
	}
	if err == nil || !keepFinalizer(ctx, r.Client, folder, left, err) {
		return ctrl.Result{}, false, nil
	}
	reason, msg := deleteReason(err), strings.TrimSpace(err.Error())
	if inUse(err) {
		reason = o2operator.ReasonFolderNotEmpty
	}
	same := sameFailure(folder.Status.Conditions, folder.Generation, reason, msg)
	r.setCondition(folder, "Ready", metav1.ConditionFalse, reason, msg)
	if !same {
		if updateErr := r.Status().Update(ctx, folder); updateErr != nil && !errors.IsConflict(updateErr) {
			return ctrl.Result{}, true, updateErr
		}
	}
	return keptResult(reason, err, folderRetry), true, nil
}

// connect resolves the Config, client and organization; the reason names what failed.
func (r *FolderReconciler) connect(ctx context.Context, folder *o2operator.OpenObserveFolder) (*folderTarget, string, error) {
	config, err := resolveReadyConfig(ctx, r.Client, folder.Spec.ConfigRef, folder.Namespace)
	if err != nil {
		return nil, configErrorReason(err), err
	}
	c, err := newClientFromConfig(ctx, r.Client, config)
	if err != nil {
		return nil, credentialsReason(err, o2operator.ReasonClientError), err
	}
	orgName := folder.Spec.Org
	if orgName == "" {
		orgName = config.Spec.Organization
	}
	org, err := c.ResolveOrgIdentifier(ctx, orgName)
	if err != nil {
		return nil, o2operator.ReasonOrgResolveFailed, err
	}
	return &folderTarget{client: c, org: org}, "", nil
}

// fail records a Ready=False condition and returns err for a retry.
func (r *FolderReconciler) fail(ctx context.Context, folder *o2operator.OpenObserveFolder, reason string, err error) error {
	msg := strings.TrimSpace(err.Error())
	// A deleting object's same failure is not written again, so a kept finalizer does not rewrite it on each retry.
	same := !folder.DeletionTimestamp.IsZero() && sameFailure(folder.Status.Conditions, folder.Generation, reason, msg)
	r.setCondition(folder, "Ready", metav1.ConditionFalse, reason, msg)
	if !same {
		if updateErr := r.Status().Update(ctx, folder); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	if deleteKept(reason) {
		return nil
	}
	return err
}

func (r *FolderReconciler) setCondition(folder *o2operator.OpenObserveFolder, conditionType string, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&folder.Status.Conditions, metav1.Condition{
		Type: conditionType, Status: status, ObservedGeneration: folder.Generation,
		LastTransitionTime: metav1.Now(), Reason: reason, Message: message,
	})
}

// SetupWithManager sets up the controller with the Manager
func (r *FolderReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveFolder{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency}).
		Complete(r)
}
