package controller

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const pipelineFinalizer = "openobserve.ai/pipeline-finalizer"

// PipelineReconciler reconciles a Pipeline object
type PipelineReconciler struct {
	client.Client
	Scheme      *runtime.Scheme
	Recorder    record.EventRecorder
	Concurrency int // Maximum number of concurrent reconciles
	// ResyncInterval is how often a synced object is written again to correct drift; 0 turns it off
	ResyncInterval time.Duration
}

// +kubebuilder:rbac:groups=openobserve.ai,resources=pipelines,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=openobserve.ai,resources=pipelines/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=openobserve.ai,resources=pipelines/finalizers,verbs=update
// +kubebuilder:rbac:groups=openobserve.ai,resources=configs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

func (r *PipelineReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	// Fetch the OpenObservePipeline instance
	pipeline := &o2operator.OpenObservePipeline{}
	err := r.Get(ctx, req.NamespacedName, pipeline)
	if err != nil {
		if errors.IsNotFound(err) {
			log.Info("Pipeline resource not found. Ignoring since object must be deleted")
			return ctrl.Result{}, nil
		}
		log.Error(err, "Failed to get Pipeline")
		return ctrl.Result{}, err
	}

	// Handle deletion
	if !pipeline.DeletionTimestamp.IsZero() {
		if controllerutil.ContainsFinalizer(pipeline, pipelineFinalizer) {
			// Delete the pipeline from OpenObserve
			if err := r.deleteExternalPipeline(ctx, pipeline); err != nil {
				// Check if the pipeline is in use (conflict error)
				if openobserve.IsConflictError(err) {
					// Pipeline is in use, update status and don't retry
					log.Info("Pipeline cannot be deleted - it is in use",
						"pipeline", pipeline.Name,
						"error", err.Error())

					// Update status to indicate the pipeline is in use
					r.setCondition(pipeline, "Ready", metav1.ConditionFalse, "PipelineInUse",
						"Pipeline cannot be deleted from OpenObserve: "+err.Error())
					if updateErr := r.Status().Update(ctx, pipeline); updateErr != nil {
						log.Error(updateErr, "Failed to update status")
					}

					// Don't return error to prevent continuous retries
					// The resource will remain in Kubernetes with the finalizer
					// User must remove references to this pipeline first
					return ctrl.Result{}, nil
				}

				// For other errors, check retry count
				pipeline.Status.DeletionRetryCount++
				if pipeline.Status.DeletionRetryCount >= 3 {
					// Max retries exceeded, stop retrying
					log.Error(err, "Failed to delete external pipeline after max retries",
						"pipeline", pipeline.Name,
						"retryCount", pipeline.Status.DeletionRetryCount)

					// Update status to indicate deletion failed
					r.setCondition(pipeline, "Ready", metav1.ConditionFalse, "DeletionFailed",
						fmt.Sprintf("Failed to delete from OpenObserve after %d attempts: %v", pipeline.Status.DeletionRetryCount, err))
					if updateErr := r.Status().Update(ctx, pipeline); updateErr != nil {
						log.Error(updateErr, "Failed to update status")
					}

					// Don't return error to stop retries
					return ctrl.Result{}, nil
				}

				// Update retry count in status
				if updateErr := r.Status().Update(ctx, pipeline); updateErr != nil {
					log.Error(updateErr, "Failed to update retry count")
				}

				// Other errors should be retried (up to max)
				log.Error(err, "Failed to delete external pipeline, will retry",
					"pipeline", pipeline.Name,
					"retryCount", pipeline.Status.DeletionRetryCount)
				return ctrl.Result{}, err
			}

			// Deletion successful, remove finalizer
			controllerutil.RemoveFinalizer(pipeline, pipelineFinalizer)
			if err := r.Update(ctx, pipeline); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}

	// Add finalizer if it doesn't exist
	if !controllerutil.ContainsFinalizer(pipeline, pipelineFinalizer) {
		controllerutil.AddFinalizer(pipeline, pipelineFinalizer)
		if err := r.Update(ctx, pipeline); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Resolve the OpenObserveConfig
	config, err := r.resolveConfig(ctx, pipeline)
	if err != nil {
		log.Error(err, "Failed to resolve OpenObserveConfig")
		r.setCondition(pipeline, "ConfigResolved", metav1.ConditionFalse, "ConfigNotFound", err.Error())
		r.setCondition(pipeline, "Ready", metav1.ConditionFalse, configErrorReason(err), "Failed to resolve OpenObserveConfig: "+err.Error())
		if updateErr := r.Status().Update(ctx, pipeline); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	r.setCondition(pipeline, "ConfigResolved", metav1.ConditionTrue, "ConfigFound", fmt.Sprintf("OpenObserveConfig '%s' resolved", config.Name))

	// Get credentials from the config's secret
	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		log.Error(err, "Failed to create OpenObserve client")
		r.setCondition(pipeline, "Ready", metav1.ConditionFalse, credentialsReason(err, "ClientError"), err.Error())
		if updateErr := r.Status().Update(ctx, pipeline); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	// Determine the organization to use
	// Use pipeline's org if specified, otherwise use config's organization
	orgName := pipeline.Spec.Org
	if orgName == "" {
		orgName = config.Spec.Organization
	}
	if orgName == "" {
		orgName = "default" // Final fallback
	}

	// Resolve organization name to identifier
	org, err := o2Client.ResolveOrgIdentifier(ctx, orgName)
	if err != nil {
		log.Error(err, "Failed to resolve organization", "orgName", orgName)
		r.setCondition(pipeline, "Ready", metav1.ConditionFalse, "OrgResolveFailed", err.Error())
		pipeline.Status.LastError = err.Error()
		if updateErr := r.Status().Update(ctx, pipeline); updateErr != nil {
			log.Error(updateErr, "Failed to update status")
		}
		return ctrl.Result{}, err
	}

	log.Info("Resolved organization", "orgName", orgName, "orgIdentifier", org)

	server := serverOf(config)
	if pipeline.Status.OpenObservePipelineID != "" && !sameServer(pipeline.Status.Endpoint, server) {
		// The recorded pipeline is on another server, which this client cannot reach; it is left there, not moved or deleted.
		log.Info("Config points at another server; the pipeline is synced there as a new one", "previousEndpoint", openobserve.CanonicalEndpoint(pipeline.Status.Endpoint))
		pipeline.Status.OpenObservePipelineID, pipeline.Status.Endpoint = "", ""
	}

	// Check if organization has changed
	orgChanged := pipeline.Status.Organization != "" && pipeline.Status.Organization != org
	if orgChanged {
		log.Info("Organization changed, need to recreate pipeline",
			"oldOrg", pipeline.Status.Organization,
			"newOrg", org)
		// Delete from old organization if pipeline exists
		if pipeline.Status.OpenObservePipelineID != "" {
			oldClient := o2Client
			log.Info("Deleting pipeline from old organization",
				"org", pipeline.Status.Organization,
				"pipelineID", pipeline.Status.OpenObservePipelineID)
			if err := oldClient.DeletePipeline(ctx, pipeline.Status.Organization, pipeline.Status.OpenObservePipelineID); err != nil {
				if !openobserve.IsNotFoundError(err) {
					log.Error(err, "Failed to delete pipeline from old organization", "org", pipeline.Status.Organization)
					// Continue with creation in new org even if deletion fails
				}
			}
		}
		// Clear the pipeline ID so it will be recreated
		pipeline.Status.OpenObservePipelineID = ""
		pipeline.Status.Organization = org
	}

	// Update organization in status if not set
	if pipeline.Status.Organization == "" {
		pipeline.Status.Organization = org
		log.Info("Setting initial organization in status", "org", org)
		// Save the status immediately so it persists for next reconciliation
		if err := r.Status().Update(ctx, pipeline); err != nil {
			log.Error(err, "Failed to update status with initial organization")
			return ctrl.Result{}, err
		}
	}

	// Check if pipeline needs to be synced (created or updated)
	needsSync := pipeline.Status.OpenObservePipelineID == "" || pipeline.Status.Endpoint == "" || pipeline.Status.ObservedGeneration != pipeline.Generation ||
		resyncDue(pipeline.Status.LastSyncTime, r.ResyncInterval)

	if needsSync {
		// Check if pipeline already exists in OpenObserve by listing and comparing names
		listResp, err := o2Client.ListPipelines(ctx, org)
		if err != nil {
			log.Error(err, "Failed to list pipelines from OpenObserve")
			r.setCondition(pipeline, "Ready", metav1.ConditionFalse, "ListFailed", err.Error())
			pipeline.Status.LastError = err.Error()
			if updateErr := r.Status().Update(ctx, pipeline); updateErr != nil {
				log.Error(updateErr, "Failed to update status")
			}
			return ctrl.Result{}, err
		}

		existing, ambiguous := pipelineToSync(listResp.List, pipeline.Status.OpenObservePipelineID, pipeline.Spec.Name)
		if ambiguous > 0 {
			msg := fmt.Sprintf("%d pipelines in OpenObserve are named %q and none is recorded as this resource's; delete or rename all but one", ambiguous, pipeline.Spec.Name)
			r.setCondition(pipeline, "Ready", metav1.ConditionFalse, "AmbiguousName", msg)
			if updateErr := r.Status().Update(ctx, pipeline); updateErr != nil && !errors.IsConflict(updateErr) {
				log.Error(updateErr, "Failed to update status")
			}
			return ctrl.Result{RequeueAfter: 5 * time.Minute}, nil
		}
		existingPipelineID := ""
		var existingVersion *int64
		if existing != nil {
			existingPipelineID, existingVersion = pipelineServerID(*existing), existing.Version
		}

		var resp *openobserve.PipelineResponse

		if existingPipelineID != "" {
			// Pipeline already exists in OpenObserve - UPDATE it (or sync our status)
			log.Info("Pipeline already exists in OpenObserve", "pipeline", pipeline.Spec.Name, "pipelineID", existingPipelineID, "version", existingVersion)

			// An adopted pipeline's ID is recorded only once the update is accepted, so deleting the resource meanwhile leaves it alone.
			err = o2Client.UpdatePipeline(ctx, org, existingPipelineID, existingVersion, pipeline)
			if err != nil {
				log.Error(err, "Failed to update pipeline in OpenObserve")
				r.Recorder.Event(pipeline, corev1.EventTypeWarning, "UpdateFailed", fmt.Sprintf("Failed to update pipeline: %v", err))
				r.setCondition(pipeline, "Ready", metav1.ConditionFalse, "UpdateFailed", err.Error())
				pipeline.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
				pipeline.Status.LastError = err.Error()

				// Fetch fresh resource before updating status
				fresh := &o2operator.OpenObservePipeline{}
				if fetchErr := r.Get(ctx, types.NamespacedName{Name: pipeline.Name, Namespace: pipeline.Namespace}, fresh); fetchErr == nil {
					fresh.Status = pipeline.Status
					if updateErr := r.Status().Update(ctx, fresh); updateErr != nil && !errors.IsConflict(updateErr) {
						log.Error(updateErr, "Failed to update status")
					}
				}
				return ctrl.Result{}, err
			}
			resp = &openobserve.PipelineResponse{Message: "Pipeline updated successfully"}
		} else {
			// Pipeline doesn't exist OR we haven't synced before - CREATE it
			log.Info("Creating pipeline in OpenObserve", "pipeline", pipeline.Name, "organization", org)
			resp, err = o2Client.CreatePipeline(ctx, org, pipeline)
			if err != nil {
				log.Error(err, "Failed to create pipeline in OpenObserve")
				r.Recorder.Event(pipeline, corev1.EventTypeWarning, "CreateFailed", fmt.Sprintf("Failed to create pipeline: %v", err))
				r.setCondition(pipeline, "Ready", metav1.ConditionFalse, "CreateFailed", err.Error())
				pipeline.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
				pipeline.Status.LastError = err.Error()

				// Fetch fresh resource before updating status
				fresh := &o2operator.OpenObservePipeline{}
				if fetchErr := r.Get(ctx, types.NamespacedName{Name: pipeline.Name, Namespace: pipeline.Namespace}, fresh); fetchErr == nil {
					fresh.Status = pipeline.Status
					if updateErr := r.Status().Update(ctx, fresh); updateErr != nil && !errors.IsConflict(updateErr) {
						log.Error(updateErr, "Failed to update status")
					}
				}
				return ctrl.Result{}, err
			}
		}

		// Mark as synced
		// Use the existing pipeline ID if we found one, or the response ID if provided,
		// otherwise fall back to the pipeline name
		if existingPipelineID != "" {
			pipeline.Status.OpenObservePipelineID = existingPipelineID
		} else if resp != nil && resp.ID != "" {
			pipeline.Status.OpenObservePipelineID = resp.ID
		} else {
			pipeline.Status.OpenObservePipelineID = pipeline.Spec.Name
		}

		pipeline.Status.Endpoint = server
		pipeline.Status.LastSyncTime = &metav1.Time{Time: metav1.Now().Time}
		pipeline.Status.ObservedGeneration = pipeline.Generation
		pipeline.Status.LastError = ""

		if resp != nil && resp.Version != nil {
			pipeline.Status.Version = resp.Version
		}

		// Set event and conditions based on whether we updated or created
		if existingPipelineID != "" {
			r.Recorder.Event(pipeline, corev1.EventTypeNormal, "Updated", fmt.Sprintf("Pipeline '%s' updated successfully", pipeline.Spec.Name))
			r.setCondition(pipeline, "Ready", metav1.ConditionTrue, "Updated", "Pipeline updated successfully in OpenObserve")
			r.setCondition(pipeline, "Synced", metav1.ConditionTrue, "Updated", fmt.Sprintf("Pipeline '%s' updated", pipeline.Spec.Name))
		} else {
			r.Recorder.Event(pipeline, corev1.EventTypeNormal, "Created", fmt.Sprintf("Pipeline '%s' created successfully", pipeline.Spec.Name))
			r.setCondition(pipeline, "Ready", metav1.ConditionTrue, "Created", "Pipeline created successfully in OpenObserve")
			r.setCondition(pipeline, "Synced", metav1.ConditionTrue, "Created", fmt.Sprintf("Pipeline '%s' created", pipeline.Spec.Name))
		}

		// Fetch fresh resource before updating status to avoid conflicts
		fresh := &o2operator.OpenObservePipeline{}
		if err := r.Get(ctx, types.NamespacedName{Name: pipeline.Name, Namespace: pipeline.Namespace}, fresh); err != nil {
			log.Error(err, "Failed to fetch fresh resource")
			return ctrl.Result{}, err
		}

		// Update status on fresh resource
		fresh.Status = pipeline.Status
		if err := r.Status().Update(ctx, fresh); err != nil {
			if errors.IsConflict(err) {
				log.Info("Conflict updating status, will retry")
				return ctrl.Result{RequeueAfter: time.Second}, nil
			}
			log.Error(err, "Failed to update status")
			return ctrl.Result{}, err
		}
		log.Info("Pipeline synced successfully")
	}

	return resyncResult(r.ResyncInterval), nil
}

func (r *PipelineReconciler) resolveConfig(ctx context.Context, pipeline *o2operator.OpenObservePipeline) (*o2operator.OpenObserveConfig, error) {
	return resolveReadyConfig(ctx, r.Client, pipeline.Spec.ConfigRef, pipeline.Namespace)
}

func (r *PipelineReconciler) createClientFromConfig(ctx context.Context, config *o2operator.OpenObserveConfig) (*openobserve.Client, error) {
	return newClientFromConfig(ctx, r.Client, config)
}

// pipelineServerID is the ID a pipeline is updated and deleted by: pipeline_id, else id.
func pipelineServerID(p openobserve.PipelineListItem) string {
	if p.PipelineID != "" {
		return p.PipelineID
	}
	return p.ID
}

// pipelineToSync finds the pipeline to update: the recorded ID first, else the only one with the name; ambiguous counts same-name pipelines.
func pipelineToSync(list []openobserve.PipelineListItem, statusID, name string) (found *openobserve.PipelineListItem, ambiguous int) {
	var named []int
	for i, p := range list {
		if statusID != "" && (p.PipelineID == statusID || p.ID == statusID) {
			return &list[i], 0
		}
		if p.Name == name {
			named = append(named, i)
		}
	}
	switch len(named) {
	case 0:
		return nil, 0
	case 1:
		return &list[named[0]], 0
	}
	return nil, len(named)
}

// pipelineIDToDelete returns the server ID of this resource's pipeline, or "" when it cannot be told apart
func pipelineIDToDelete(list []openobserve.PipelineListItem, statusID, name string) string {
	for _, p := range list {
		if statusID != "" && (p.PipelineID == statusID || p.ID == statusID) {
			return pipelineServerID(p)
		}
	}
	// Older releases stored the name when create returned no ID; names are not unique, so only a single match counts.
	if statusID != name {
		return ""
	}
	var found []string
	for _, p := range list {
		if p.Name == name {
			found = append(found, pipelineServerID(p))
		}
	}
	if len(found) == 1 {
		return found[0]
	}
	return ""
}

func (r *PipelineReconciler) deleteExternalPipeline(ctx context.Context, pipeline *o2operator.OpenObservePipeline) error {
	log := log.FromContext(ctx)

	if pipeline.Status.OpenObservePipelineID == "" {
		log.Info("Pipeline was never created in OpenObserve, nothing to delete", "pipeline", pipeline.Name)
		return nil
	}

	// Resolve config
	config, err := r.resolveConfig(ctx, pipeline)
	if err != nil {
		// A synced resource is only deleted with its namespace still granted; otherwise the finalizer stays.
		if configref.IsNotPermitted(err) {
			return err
		}
		log.Error(err, "Failed to resolve config for deletion, skipping")
		// Don't block deletion if config is gone
		return nil
	}

	// Create client
	o2Client, err := r.createClientFromConfig(ctx, config)
	if err != nil {
		log.Error(err, "Failed to create client for deletion, skipping")
		// Don't block deletion if we can't create client
		return nil
	}
	if !sameServer(pipeline.Status.Endpoint, serverOf(config)) {
		log.Info("The pipeline was written to another server than the Config's, skipping deletion", "endpoint", openobserve.CanonicalEndpoint(pipeline.Status.Endpoint))
		return nil
	}

	// Determine and resolve the organization
	orgName := pipeline.Spec.Org
	if orgName == "" {
		orgName = config.Spec.Organization
	}
	if orgName == "" {
		orgName = "default"
	}

	org := pipeline.Status.Organization
	if org == "" {
		org, err = o2Client.ResolveOrgIdentifier(ctx, orgName)
		if err != nil {
			log.Error(err, "Failed to resolve organization for deletion, using name as-is", "orgName", orgName)
			org = orgName
		}
	}

	listResp, err := o2Client.ListPipelines(ctx, org)
	if err != nil {
		// Only a successful list proves the pipeline is gone; until then the finalizer stays.
		return fmt.Errorf("failed to list pipelines to find the one to delete: %w", err)
	}

	pipelineID := pipelineIDToDelete(listResp.List, pipeline.Status.OpenObservePipelineID, pipeline.Spec.Name)
	if pipelineID == "" {
		log.Info("Pipeline not found in OpenObserve, skipping deletion", "pipeline", pipeline.Spec.Name)
		return nil
	}

	log.Info("Deleting pipeline from OpenObserve", "pipeline", pipeline.Name, "pipelineID", pipelineID, "org", org)
	err = o2Client.DeletePipeline(ctx, org, pipelineID)
	if err != nil {
		log.Error(err, "Failed to delete pipeline from OpenObserve")
		return err
	}

	log.Info("Pipeline deleted from OpenObserve successfully")
	return nil
}

func (r *PipelineReconciler) setCondition(pipeline *o2operator.OpenObservePipeline, conditionType string, status metav1.ConditionStatus, reason, message string) {
	condition := metav1.Condition{
		Type:               conditionType,
		Status:             status,
		ObservedGeneration: pipeline.Generation,
		LastTransitionTime: metav1.Now(),
		Reason:             reason,
		Message:            message,
	}

	meta.SetStatusCondition(&pipeline.Status.Conditions, condition)
}

// SetupWithManager sets up the controller with the Manager
func (r *PipelineReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Use configured concurrency or default to 1
	concurrency := r.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&o2operator.OpenObservePipeline{}).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: concurrency,
		}).
		Complete(r)
}
