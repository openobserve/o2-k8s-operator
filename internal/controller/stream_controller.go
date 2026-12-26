package controller

import (
	"context"
	"fmt"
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

const streamFinalizer = "openobserve.ai/stream-finalizer"

// streamRetry is how long a stream that cannot be managed or deleted yet waits before the next attempt.
const streamRetry = time.Minute

// StreamReconciler reconciles an OpenObserveStream object
type StreamReconciler struct {
	client.Client
	Scheme         *runtime.Scheme
	Concurrency    int
	ResyncInterval time.Duration
	// Readback reads the stream's size and freshness into status after a successful sync; nil reads nothing
	Readback *Readback
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=streams,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=openobserve.ai,resources=streams/status,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=streams/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

// Reconcile creates a stream when absent and keeps every setting its spec sets; deletion follows spec.deletionPolicy.
func (r *StreamReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	stream := &o2operator.OpenObserveStream{}
	if err := r.Get(ctx, req.NamespacedName, stream); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if failed, result, err := r.Readback.clearStopped(ctx, r.Client, stream, streamLive(r.Readback, stream, stream.Status.Organization)); failed {
		return result, err
	}
	if handled, result, err := dryRunGate(ctx, r.Client, stream, streamFinalizer, r.dryRunKind(stream)); handled {
		return result, err
	}
	if !stream.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, stream)
	}
	if !controllerutil.ContainsFinalizer(stream, streamFinalizer) {
		controllerutil.AddFinalizer(stream, streamFinalizer)
		if err := r.Update(ctx, stream); err != nil {
			return ctrl.Result{}, err
		}
	}

	c, org, server, reason, err := r.connect(ctx, stream)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, stream, reason, err)
	}
	s := stream.Spec
	// Ownership is the server, organization and name the operator recorded; a changed target is another stream until adopted.
	managed := stream.Status.EffectiveName == s.Name && stream.Status.Organization == org && sameServer(stream.Status.Endpoint, server)
	// A status from before endpoints were recorded is synced once so its server is recorded.
	if managed && stream.Status.Endpoint != "" && meta.IsStatusConditionTrue(stream.Status.Conditions, "Ready") &&
		stream.Status.ObservedGeneration == stream.Generation && !resyncDue(stream.Status.LastSyncTime, r.ResyncInterval) {
		return r.Readback.readBack(ctx, r.Client, stream, c, streamLive(r.Readback, stream, org), resyncFrom(stream.Status.LastSyncTime, r.ResyncInterval))
	}

	current, err := c.GetStreamDetails(ctx, org, s.StreamType, s.Name)
	if err != nil {
		return ctrl.Result{}, r.fail(ctx, stream, o2operator.ReasonLookupFailed, err)
	}
	if current != nil && !managed && !s.Adopt {
		msg := fmt.Sprintf("a %s stream named %q already exists in OpenObserve; set spec.adopt: true to manage its settings", s.StreamType, s.Name)
		r.setCondition(stream, metav1.ConditionFalse, o2operator.ReasonStreamExists, msg)
		return ctrl.Result{RequeueAfter: 5 * streamRetry}, r.Status().Update(ctx, stream)
	}
	// The status keeps naming the previous target until this one is taken, so its finalizer never reaches another stream.
	adopted := (managed && stream.Status.Adopted) || (current != nil && !managed)
	if current == nil {
		// OpenObserve creates a stream on its first ingest; the settings API needs it to exist, so create it empty first.
		err := c.CreateEmptyStream(ctx, org, s.StreamType, s.Name)
		switch {
		case err == nil:
		case !openobserve.IsStreamExistsError(err):
			return ctrl.Result{}, r.fail(ctx, stream, o2operator.ReasonCreateFailed, err)
		case !managed && !s.Adopt:
			msg := fmt.Sprintf("a %s stream named %q appeared in OpenObserve before the operator created it; set spec.adopt: true to manage its settings", s.StreamType, s.Name)
			r.setCondition(stream, metav1.ConditionFalse, o2operator.ReasonStreamExists, msg)
			return ctrl.Result{RequeueAfter: 5 * streamRetry}, r.Status().Update(ctx, stream)
		case !managed:
			adopted = true
		}
		if err == nil {
			// Recorded at once so a failure below cannot make the operator's own stream look like a foreign one.
			stream.Status.EffectiveName, stream.Status.Organization, stream.Status.Endpoint, stream.Status.Adopted = s.Name, org, server, adopted
			r.Readback.streamCreated(stream)
		}
		if current, err = c.GetStreamDetails(ctx, org, s.StreamType, s.Name); err != nil || current == nil {
			if err == nil {
				err = fmt.Errorf("stream %s was created but cannot be read back yet", s.Name)
			}
			return ctrl.Result{}, r.fail(ctx, stream, o2operator.ReasonLookupFailed, err)
		}
	}
	update, changed := openobserve.StreamSettingsDelta(&stream.Spec, &current.Settings)
	if len(changed) > 0 {
		if err := c.UpdateStreamSettings(ctx, org, s.StreamType, s.Name, update); err != nil {
			return ctrl.Result{}, r.fail(ctx, stream, o2operator.ReasonSettingsFailed, err)
		}
	}
	// An adopted stream becomes this resource's only once its settings write is accepted.
	stream.Status.EffectiveName, stream.Status.Organization, stream.Status.Endpoint, stream.Status.Adopted = current.Name, org, server, adopted

	stream.Status.ObservedGeneration = stream.Generation
	stream.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	msg := fmt.Sprintf("%s stream %q in sync", s.StreamType, current.Name)
	if len(changed) > 0 {
		msg = fmt.Sprintf("%s stream %q synced; updated %s", s.StreamType, current.Name, strings.Join(changed, ", "))
	}
	r.setCondition(stream, metav1.ConditionTrue, o2operator.ReasonSynced, msg)
	if err := writeStatusRetrying(ctx, r.Client, stream, func(fresh client.Object) {
		fresh.(*o2operator.OpenObserveStream).Status = stream.Status
	}); err != nil {
		return ctrl.Result{}, err
	}
	log.FromContext(ctx).Info("Stream synced", "type", s.StreamType, "name", current.Name, "changed", changed)
	return r.Readback.readBack(ctx, r.Client, stream, c, streamLive(r.Readback, stream, org), resyncResult(r.ResyncInterval))
}

// finalize deletes the stream and its data only with deletionPolicy Delete; Retain leaves it in OpenObserve.
func (r *StreamReconciler) finalize(ctx context.Context, stream *o2operator.OpenObserveStream) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(stream, streamFinalizer) {
		return ctrl.Result{}, nil
	}
	if stream.Spec.DeletionPolicy == "Delete" && stream.Status.EffectiveName != "" {
		c, org, server, _, err := r.connect(ctx, stream)
		switch {
		case err != nil && keepFinalizer(ctx, r.Client, stream, fmt.Sprintf("stream %s in organization %s", stream.Status.EffectiveName, stream.Status.Organization), err):
			return keptResult(deleteReason(err), err, streamRetry), r.fail(ctx, stream, deleteReason(err), err)
		case err != nil:
			// keepFinalizer announced what is left in OpenObserve.
		case !sameServer(stream.Status.Endpoint, server):
			log.FromContext(ctx).Info("The stream was written to another server than the Config's; removing the finalizer without deleting it",
				"endpoint", openobserve.CanonicalEndpoint(stream.Status.Endpoint))
		default:
			if stream.Status.Organization != "" {
				org = stream.Status.Organization
			}
			err := c.DeleteStreamAndData(ctx, org, stream.Spec.StreamType, stream.Status.EffectiveName)
			if err != nil && keepFinalizer(ctx, r.Client, stream, "stream "+stream.Status.EffectiveName, err) {
				return keptResult(deleteReason(err), err, streamRetry), r.fail(ctx, stream, deleteReason(err), err)
			}
			if err == nil {
				log.FromContext(ctx).Info("Stream deleted", "type", stream.Spec.StreamType, "name", stream.Status.EffectiveName)
			}
		}
	}
	controllerutil.RemoveFinalizer(stream, streamFinalizer)
	return ctrl.Result{}, r.Update(ctx, stream)
}

// connect resolves the Config, client, organization and server; the reason names what failed.
func (r *StreamReconciler) connect(ctx context.Context, stream *o2operator.OpenObserveStream) (*openobserve.Client, string, string, string, error) {
	config, err := resolveReadyConfig(ctx, r.Client, stream.Spec.ConfigRef, stream.Namespace)
	if err != nil {
		return nil, "", "", configErrorReason(err), err
	}
	c, err := newClientFromConfig(ctx, r.Client, config)
	if err != nil {
		return nil, "", "", credentialsReason(err, o2operator.ReasonClientError), err
	}
	orgName := stream.Spec.Org
	if orgName == "" {
		orgName = config.Spec.Organization
	}
	org, err := c.ResolveOrgIdentifier(ctx, orgName)
	if err != nil {
		return nil, "", "", o2operator.ReasonOrgResolveFailed, err
	}
	return c, org, serverOf(config), "", nil
}

// fail records a Ready=False condition and returns err for a retry.
func (r *StreamReconciler) fail(ctx context.Context, stream *o2operator.OpenObserveStream, reason string, err error) error {
	msg := strings.TrimSpace(err.Error())
	// A deleting object's same failure is not written again, so a kept finalizer does not rewrite it on each retry.
	same := !stream.DeletionTimestamp.IsZero() && sameFailure(stream.Status.Conditions, stream.Generation, reason, msg)
	r.setCondition(stream, metav1.ConditionFalse, reason, msg)
	if !same {
		if updateErr := r.Status().Update(ctx, stream); updateErr != nil && !errors.IsConflict(updateErr) {
			log.FromContext(ctx).Error(updateErr, "Failed to update status")
		}
	}
	if deleteKept(reason) {
		return nil
	}
	return err
}

func (r *StreamReconciler) setCondition(stream *o2operator.OpenObserveStream, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&stream.Status.Conditions, metav1.Condition{
		Type: "Ready", Status: status, ObservedGeneration: stream.Generation,
		LastTransitionTime: metav1.Now(), Reason: reason, Message: message,
	})
}

// SetupWithManager sets up the controller with the Manager
func (r *StreamReconciler) SetupWithManager(mgr ctrl.Manager) error {
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObserveStream{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: concurrency}).
		Complete(r)
}
