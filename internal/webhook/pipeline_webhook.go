package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// PipelineValidator validates OpenObservePipeline resources
type PipelineValidator struct {
	Client  client.Client
	decoder admission.Decoder
}

// pipelineTarget is where a pipeline syncs: its Config (namespace/name), that Config's endpoint and the effective organization.
type pipelineTarget struct {
	config, endpoint, org string
}

// sameAs reports whether both targets reach one organization: the same Config, or Configs on one canonical endpoint.
func (t pipelineTarget) sameAs(o pipelineTarget) bool {
	if t.org != o.org {
		return false
	}
	return t.config == o.config || (t.endpoint != "" && t.endpoint == o.endpoint)
}

// InjectDecoder injects the decoder
func (v *PipelineValidator) InjectDecoder(d admission.Decoder) error {
	v.decoder = d
	return nil
}

// Handle handles admission requests
func (v *PipelineValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	ctx, cancel := context.WithTimeout(ctx, admissionBudget)
	defer cancel()
	ctrl.Log.WithName("webhook").WithName("pipeline").Info("Pipeline webhook called",
		"operation", req.Operation,
		"name", req.Name,
		"namespace", req.Namespace)

	// Initialize decoder if not set
	if v.decoder == nil {
		return admission.Errored(http.StatusInternalServerError, fmt.Errorf("decoder not initialized"))
	}

	// Handle different operations
	switch req.Operation {
	case "DELETE":
		// For DELETE operations, allow deletion
		return admission.Allowed("")
	case "CONNECT":
		// Skip validation for CONNECT
		return admission.Allowed("")
	}

	// For CREATE and UPDATE operations, decode the pipeline
	pipeline := &v1.OpenObservePipeline{}
	err := v.decoder.Decode(req, pipeline)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}

	// Skip validation if the resource is being deleted (finalizer removal)
	if !pipeline.DeletionTimestamp.IsZero() {
		ctrl.Log.WithName("webhook").WithName("pipeline").Info("Skipping validation for resource being deleted",
			"pipeline", pipeline.Name,
			"deletionTimestamp", pipeline.DeletionTimestamp)
		return admission.Allowed("")
	}

	ctrl.Log.WithName("webhook").WithName("pipeline").Info("Decoded pipeline",
		"pipelineName", pipeline.Spec.Name,
		"sourceStream", pipeline.Spec.Source.StreamName,
		"sourceType", pipeline.Spec.Source.SourceType)

	// Call appropriate validation based on operation
	var warnings admission.Warnings
	switch req.Operation {
	case "CREATE":
		warnings, err = v.ValidateCreate(ctx, pipeline)
	case "UPDATE":
		// For UPDATE, we need the old object too
		oldPipeline := &v1.OpenObservePipeline{}
		if err := v.decoder.DecodeRaw(req.OldObject, oldPipeline); err != nil {
			return admission.Errored(http.StatusBadRequest, err)
		}
		warnings, err = v.ValidateUpdate(ctx, oldPipeline, pipeline)
	default:
		return admission.Allowed("")
	}

	if err != nil {
		return admission.Denied(err.Error()).WithWarnings(warnings...)
	}

	return admission.Allowed("").WithWarnings(warnings...)
}

// ValidateCreate validates an OpenObservePipeline on creation
func (v *PipelineValidator) ValidateCreate(ctx context.Context, obj runtime.Object) (warnings admission.Warnings, err error) {
	pipeline := obj.(*v1.OpenObservePipeline)
	ctrl.Log.WithName("webhook").WithName("pipeline").Info("Validating create", "name", pipeline.Name)

	warnings = TriggerScheduleWarnings("spec.source.triggerCondition", pipeline.Spec.Source.TriggerCondition)
	errs := v.performValidation(ctx, pipeline)
	if len(errs) > 0 {
		return warnings, fmt.Errorf("validation failed: %s", strings.Join(errs, "; "))
	}
	return warnings, nil
}

// ValidateUpdate validates an OpenObservePipeline on update
func (v *PipelineValidator) ValidateUpdate(ctx context.Context, oldObj, newObj runtime.Object) (warnings admission.Warnings, err error) {
	pipeline := newObj.(*v1.OpenObservePipeline)
	ctrl.Log.WithName("webhook").WithName("pipeline").Info("Validating update", "name", pipeline.Name)

	// The controller finds its OpenObserve pipeline by spec.name, so renaming a synced realtime
	// pipeline would leave the old one holding the source stream and the new one failing to create
	if oldPipeline, ok := oldObj.(*v1.OpenObservePipeline); ok && oldPipeline.Status.OpenObservePipelineID != "" &&
		oldPipeline.Spec.Name != pipeline.Spec.Name && oldPipeline.Spec.Source.SourceType != "scheduled" {
		return nil, fmt.Errorf("validation failed: renaming a realtime pipeline (spec.name %q -> %q) is not supported; delete this resource and create a new one with the new name",
			oldPipeline.Spec.Name, pipeline.Spec.Name)
	}

	warnings = TriggerScheduleWarnings("spec.source.triggerCondition", pipeline.Spec.Source.TriggerCondition)
	errs := v.performValidation(ctx, pipeline)
	if len(errs) > 0 {
		return warnings, fmt.Errorf("validation failed: %s", strings.Join(errs, "; "))
	}
	return warnings, nil
}

// ValidateDelete validates an OpenObservePipeline on deletion
func (v *PipelineValidator) ValidateDelete(ctx context.Context, obj runtime.Object) (warnings admission.Warnings, err error) {
	// For DELETE operations, obj might be nil since there's no body
	// Just allow deletion
	if obj == nil {
		return nil, nil
	}

	pipeline := obj.(*v1.OpenObservePipeline)
	ctrl.Log.WithName("webhook").WithName("pipeline").Info("Validating delete", "name", pipeline.Name)

	// No special validation for delete - pipelines can be deleted anytime
	return nil, nil
}

// performValidation performs comprehensive validation on the OpenObservePipeline
func (v *PipelineValidator) performValidation(ctx context.Context, pipeline *v1.OpenObservePipeline) []string {
	var errs []string

	ctrl.Log.WithName("webhook").WithName("pipeline").Info("Starting performValidation",
		"pipelineName", pipeline.Spec.Name)

	// Validate that the pipeline will produce a valid API payload
	apiValidator := &APIValidator{}
	if err := apiValidator.ValidatePipelineAPIPayload(pipeline); err != nil {
		ctrl.Log.WithName("webhook").WithName("pipeline").Info("API payload validation failed",
			"error", err.Error())
		errs = append(errs, err.Error())
		// Return early if API payload is invalid
		return errs
	}

	ctrl.Log.WithName("webhook").WithName("pipeline").Info("API payload validation passed")

	// Validate basic fields
	if pipeline.Spec.Name == "" {
		errs = append(errs, "pipeline name cannot be empty")
	} else if !isValidName(pipeline.Spec.Name) {
		errs = append(errs, fmt.Sprintf("pipeline name '%s' contains invalid characters (use alphanumeric, dash, underscore only)", pipeline.Spec.Name))
	}

	// Validate config reference
	if pipeline.Spec.ConfigRef.Name == "" {
		errs = append(errs, "configRef.name cannot be empty")
	} else {
		// Check if config exists and get OpenObserve client
		ctrl.Log.WithName("webhook").WithName("pipeline").Info("Getting OpenObserve client")
		o2Client, configErrs := v.getOpenObserveClient(ctx, pipeline)
		if len(configErrs) > 0 {
			ctrl.Log.WithName("webhook").WithName("pipeline").Info("Failed to get OpenObserve client",
				"errors", configErrs)
			errs = append(errs, configErrs...)
		} else if o2Client != nil {
			// Perform OpenObserve-specific validations
			ctrl.Log.WithName("webhook").WithName("pipeline").Info("Starting OpenObserve validation")
			o2Errs := v.performOpenObserveValidation(ctx, pipeline, o2Client)
			if len(o2Errs) > 0 {
				ctrl.Log.WithName("webhook").WithName("pipeline").Info("OpenObserve validation found errors",
					"errors", o2Errs)
			}
			errs = append(errs, o2Errs...)
		}
	}

	// Validate source
	sourceErrs := v.validateSource(pipeline.Spec.Source)
	errs = append(errs, sourceErrs...)

	// Validate nodes
	nodeErrs := v.validateNodes(pipeline.Spec.Nodes)
	errs = append(errs, nodeErrs...)

	// Validate edges if present
	if len(pipeline.Spec.Edges) > 0 {
		edgeErrs := v.validateEdges(pipeline.Spec.Nodes, pipeline.Spec.Edges)
		errs = append(errs, edgeErrs...)
	}

	return errs
}

// validateSource validates the pipeline source configuration
func (v *PipelineValidator) validateSource(source v1.PipelineSource) []string {
	var errs []string

	// StreamName is only required for realtime sources
	// For scheduled sources with query conditions, streamName can be empty
	if source.SourceType != "scheduled" && source.StreamName == "" {
		errs = append(errs, "source.streamName cannot be empty for realtime sources")
	}

	// Stream type is validated by kubebuilder enum
	validStreamTypes := []string{"logs", "metrics", "traces"}
	if !contains(validStreamTypes, source.StreamType) {
		errs = append(errs, fmt.Sprintf("source.streamType must be one of: %s (got: %s)", strings.Join(validStreamTypes, ", "), source.StreamType))
	}

	// Source type is validated by kubebuilder enum
	if source.SourceType != "" {
		validSourceTypes := []string{"realtime", "scheduled"}
		if !contains(validSourceTypes, source.SourceType) {
			errs = append(errs, fmt.Sprintf("source.sourceType must be one of: %s (got: %s)", strings.Join(validSourceTypes, ", "), source.SourceType))
		}
	}

	// Validate scheduled pipeline trigger condition
	if source.SourceType == "scheduled" {
		if source.TriggerCondition != nil {
			// For scheduled pipelines, frequency and period must be the same
			if source.TriggerCondition.Frequency != source.TriggerCondition.Period {
				errs = append(errs, fmt.Sprintf("For scheduled pipelines, frequency (%d) and period (%d) must be the same. Both should have the same value to ensure proper scheduling.",
					source.TriggerCondition.Frequency, source.TriggerCondition.Period))
			}

			// Additional validations for trigger condition
			if source.TriggerCondition.Frequency <= 0 {
				errs = append(errs, "Trigger condition frequency must be greater than 0")
			}

			if source.TriggerCondition.Period <= 0 {
				errs = append(errs, "Trigger condition period must be greater than 0")
			}

			if source.TriggerCondition.FrequencyType != "" {
				if err := (&ValidationUtils{}).ValidateFrequencyType(source.TriggerCondition.FrequencyType); err != nil {
					errs = append(errs, "Trigger condition "+err.Error())
				}
			}
			errs = append(errs, TriggerScheduleErrors("spec.source.triggerCondition", source.TriggerCondition)...)
		} else if source.QueryCondition != nil {
			// If there's a query condition but no trigger condition for scheduled pipeline
			errs = append(errs, "Scheduled pipelines with query conditions must have a trigger condition defined")
		}
	}

	return errs
}

// validateNodes validates the pipeline nodes
func (v *PipelineValidator) validateNodes(nodes []v1.PipelineNode) []string {
	var errs []string

	if len(nodes) == 0 {
		errs = append(errs, "pipeline must have at least one node")
		return errs
	}

	// Check for unique IDs
	idMap := make(map[string]bool)
	for _, node := range nodes {
		if node.ID == "" {
			errs = append(errs, "node ID cannot be empty")
		} else if idMap[node.ID] {
			errs = append(errs, fmt.Sprintf("duplicate node ID: %s", node.ID))
		} else {
			idMap[node.ID] = true
		}

		if node.Type == "" {
			errs = append(errs, fmt.Sprintf("node %s: type cannot be empty", node.ID))
		}

		if node.Name == "" {
			errs = append(errs, fmt.Sprintf("node %s: name cannot be empty", node.ID))
		}

		// Validate node type
		validNodeTypes := []string{"filter", "function", "enrich", "transform", "route", "aggregate", "join", "custom", "lua", "vrl"}
		if !contains(validNodeTypes, strings.ToLower(node.Type)) {
			// This is a warning, not an error - custom node types are allowed
			ctrl.Log.WithName("webhook").WithName("pipeline").Info("Unknown node type", "nodeID", node.ID, "type", node.Type)
		}
	}

	return errs
}

// validateEdges validates the pipeline edges (connections between nodes)
func (v *PipelineValidator) validateEdges(nodes []v1.PipelineNode, edges []v1.PipelineEdge) []string {
	var errs []string

	// Build node ID map
	nodeIDs := make(map[string]bool)
	for _, node := range nodes {
		nodeIDs[node.ID] = true
	}

	// Validate edges
	for i, edge := range edges {
		if edge.Source == "" {
			errs = append(errs, fmt.Sprintf("edge %d: source cannot be empty", i))
		} else if !nodeIDs[edge.Source] {
			errs = append(errs, fmt.Sprintf("edge %d: source node '%s' does not exist", i, edge.Source))
		}

		if edge.Target == "" {
			errs = append(errs, fmt.Sprintf("edge %d: target cannot be empty", i))
		} else if !nodeIDs[edge.Target] {
			errs = append(errs, fmt.Sprintf("edge %d: target node '%s' does not exist", i, edge.Target))
		}

		if edge.Source == edge.Target {
			errs = append(errs, fmt.Sprintf("edge %d: source and target cannot be the same node (%s)", i, edge.Source))
		}
	}

	// Check for cycles (simple check - not comprehensive)
	if hasCycles(edges) {
		errs = append(errs, "pipeline contains cycles which are not allowed")
	}

	return errs
}

// getOpenObserveClient gets the OpenObserve client from the referenced config
func (v *PipelineValidator) getOpenObserveClient(ctx context.Context, pipeline *v1.OpenObservePipeline) (*openobserve.Client, []string) {
	config, err := configref.Get(ctx, v.Client, pipeline.Spec.ConfigRef, pipeline.Namespace)
	if err != nil {
		return nil, []string{err.Error()}
	}
	o2Client, err := configref.NewClient(ctx, v.Client, config)
	if err != nil {
		return nil, []string{err.Error()}
	}
	return o2Client, nil
}

// performOpenObserveValidation performs validation against OpenObserve API
func (v *PipelineValidator) performOpenObserveValidation(ctx context.Context, pipeline *v1.OpenObservePipeline, o2Client *openobserve.Client) []string {
	var errs []string

	// Skip OpenObserve API validations if SKIP_API_VALIDATION env var is set
	skipAPIValidation := os.Getenv("SKIP_API_VALIDATION") == "true"
	if skipAPIValidation {
		ctrl.Log.WithName("webhook").WithName("pipeline").Info("Skipping API validation due to SKIP_API_VALIDATION=true")
		// Still check for duplicate streams in Kubernetes resources
		return v.checkDuplicateStreamsInCluster(ctx, pipeline)
	}

	// Create a context with timeout for API calls to prevent hanging
	apiCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// The config read is only a reachability probe: an unreachable server falls back to cluster checks.
	versionCheckDone := make(chan struct{})
	var versionErr error

	go func() {
		_, versionErr = o2Client.GetConfigInfoForOrg(apiCtx, pipeline.Spec.Org)
		close(versionCheckDone)
	}()

	select {
	case <-versionCheckDone:
		if versionErr != nil {
			ctrl.Log.WithName("webhook").WithName("pipeline").Info("OpenObserve unreachable, continuing with cluster validation only", "error", versionErr)
			return v.checkDuplicateStreamsInCluster(ctx, pipeline)
		}
	case <-apiCtx.Done():
		ctrl.Log.WithName("webhook").WithName("pipeline").Info("OpenObserve check timed out, continuing with cluster validation only")
		return v.checkDuplicateStreamsInCluster(ctx, pipeline)
	}

	// Get organization from pipeline spec or config
	org := pipeline.Spec.Org
	if org == "" {
		// Get config to check default org
		if config, err := configref.Get(ctx, v.Client, pipeline.Spec.ConfigRef, pipeline.Namespace); err == nil {
			org = config.Spec.Organization
		}
	}
	if org == "" {
		org = "default"
	}

	// Validate and resolve the organization to its identifier
	orgCheckCtx, orgCancel := context.WithTimeout(ctx, 3*time.Second)
	defer orgCancel()

	ctrl.Log.WithName("webhook").WithName("pipeline").Info("Validating and resolving organization", "orgName", org)

	orgIdentifier, err := o2Client.ResolveOrgIdentifier(orgCheckCtx, org)
	if err != nil {
		ctrl.Log.WithName("webhook").WithName("pipeline").Info("Could not resolve organization", "error", err)
		// Organization doesn't exist or couldn't be resolved
		errs = append(errs, fmt.Sprintf("Organization error: %v", err))
		// Return early if org doesn't exist - no point checking other resources
		return errs
	}

	ctrl.Log.WithName("webhook").WithName("pipeline").Info("Organization resolved", "orgName", org, "orgIdentifier", orgIdentifier)
	// Use the resolved identifier for subsequent API calls
	org = orgIdentifier

	// Validate source stream exists (only for realtime sources or scheduled sources with streamName)
	streamType := pipeline.Spec.Source.StreamType
	if streamType == "" {
		streamType = "logs"
	}

	sourceType := pipeline.Spec.Source.SourceType
	if sourceType == "" {
		sourceType = "realtime"
	}

	// Check for duplicate streams in Kubernetes cluster (fast local check)
	duplicateErrs := v.checkDuplicateStreamsInCluster(ctx, pipeline)
	errs = append(errs, duplicateErrs...)

	// If no local duplicates and it's a realtime pipeline, check OpenObserve for streams in use
	if len(duplicateErrs) == 0 && sourceType == "realtime" && pipeline.Spec.Source.StreamName != "" {
		// Create a short timeout context for the API check
		checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()

		ctrl.Log.WithName("webhook").WithName("pipeline").Info("Checking streams in use in OpenObserve",
			"stream", pipeline.Spec.Source.StreamName,
			"streamType", streamType)

		// Check if the stream is already used by another realtime pipeline.
		// Pipelines are matched by name (as the controller does), so once this resource has
		// synced its own copy in OpenObserve is not a conflict. Before that, a same-named
		// pipeline there is someone else's and is reported.
		pipelines, err := o2Client.ListPipelines(checkCtx, org)
		if err != nil {
			ctrl.Log.WithName("webhook").WithName("pipeline").Info("Could not check streams in use", "error", err)
			// Don't block on API errors, let the controller handle it
		} else {
			for _, p := range pipelines.List {
				ownCopy := p.Name == pipeline.Spec.Name && pipeline.Status.OpenObservePipelineID != ""
				if ownCopy || p.Source == nil || p.Source.SourceType != "realtime" {
					continue
				}
				if p.Source.StreamName == pipeline.Spec.Source.StreamName &&
					p.Source.StreamType == streamType &&
					p.Source.OrgID == org {
					errs = append(errs, fmt.Sprintf("Stream '%s' of type '%s' is already in use by pipeline '%s' in OpenObserve. Only one realtime pipeline can use a specific stream. Please delete the existing pipeline or use a different stream.",
						pipeline.Spec.Source.StreamName, streamType, p.Name))
					break
				}
			}
		}
	}

	// Check if functions used in function nodes exist in OpenObserve
	functionErrs := v.validateFunctionsInNodes(ctx, pipeline, o2Client, org)
	errs = append(errs, functionErrs...)

	// Check if destinations used in remote_stream nodes exist in OpenObserve
	destinationErrs := v.validateDestinationsInNodes(ctx, pipeline, o2Client, org)
	errs = append(errs, destinationErrs...)

	return errs
}

// isValidName checks if a name contains only valid characters
func isValidName(name string) bool {
	// Allow alphanumeric, dash, underscore
	validName := regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	return validName.MatchString(name)
}

// contains checks if a string is in a slice
func contains(slice []string, item string) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}

// hasCycles performs a simple cycle detection (not comprehensive)
func hasCycles(edges []v1.PipelineEdge) bool {
	// Build adjacency list
	graph := make(map[string][]string)
	for _, edge := range edges {
		graph[edge.Source] = append(graph[edge.Source], edge.Target)
	}

	// Simple DFS cycle detection
	visited := make(map[string]bool)
	recStack := make(map[string]bool)

	var hasCycleDFS func(node string) bool
	hasCycleDFS = func(node string) bool {
		visited[node] = true
		recStack[node] = true

		for _, neighbor := range graph[node] {
			if !visited[neighbor] {
				if hasCycleDFS(neighbor) {
					return true
				}
			} else if recStack[neighbor] {
				return true
			}
		}

		recStack[node] = false
		return false
	}

	for node := range graph {
		if !visited[node] {
			if hasCycleDFS(node) {
				return true
			}
		}
	}

	return false
}

// validateDestinationsInNodes validates that all destinations referenced in remote_stream nodes exist in OpenObserve
func (v *PipelineValidator) validateDestinationsInNodes(ctx context.Context, pipeline *v1.OpenObservePipeline, o2Client *openobserve.Client, org string) []string {
	var errs []string

	// Collect all destination names used in remote_stream nodes
	var destinationNames []string
	for _, node := range pipeline.Spec.Nodes {
		if node.Type == "remote_stream" && node.Config != nil && node.Config.Raw != nil {
			// Extract destination_name from config
			var configMap map[string]interface{}
			if err := json.Unmarshal(node.Config.Raw, &configMap); err == nil {
				if destName, ok := configMap["destination_name"].(string); ok && destName != "" {
					destinationNames = append(destinationNames, destName)
				}
			}
		}
	}

	// If no destinations are used, return early
	if len(destinationNames) == 0 {
		return errs
	}

	// Create a short timeout context for the API check
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	ctrl.Log.WithName("webhook").WithName("pipeline").Info("Checking destinations existence in OpenObserve",
		"destinations", destinationNames)

	// Get list of available destinations from OpenObserve
	destinations, err := o2Client.ListPipelineDestinations(checkCtx, org)
	if err != nil {
		ctrl.Log.WithName("webhook").WithName("pipeline").Info("Could not check destinations", "error", err)
		// Don't block on API errors, let the controller handle it
		return errs
	}

	if destinations == nil {
		// If we can't get the destinations list, don't block
		return errs
	}

	// Build a map of available destinations for quick lookup
	availableDestinations := make(map[string]bool)
	for _, dest := range destinations {
		availableDestinations[dest.Name] = true
	}

	// Check if each required destination exists
	for _, destName := range destinationNames {
		if !availableDestinations[destName] {
			errs = append(errs, fmt.Sprintf("Destination '%s' does not exist in OpenObserve. Please create the destination first or use an existing destination.", destName))
		}
	}

	return errs
}

// validateFunctionsInNodes validates that all functions referenced in function nodes exist in OpenObserve
func (v *PipelineValidator) validateFunctionsInNodes(ctx context.Context, pipeline *v1.OpenObservePipeline, o2Client *openobserve.Client, org string) []string {
	var errs []string

	// Collect all function names used in function nodes
	var functionNames []string
	for _, node := range pipeline.Spec.Nodes {
		if node.Type == "function" && node.Config != nil && node.Config.Raw != nil {
			// Extract function name from config
			var configMap map[string]interface{}
			if err := json.Unmarshal(node.Config.Raw, &configMap); err == nil {
				if funcName, ok := configMap["function"].(string); ok && funcName != "" {
					functionNames = append(functionNames, funcName)
				}
			}
		}
	}

	// If no functions are used, return early
	if len(functionNames) == 0 {
		return errs
	}

	// Create a short timeout context for the API check
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	ctrl.Log.WithName("webhook").WithName("pipeline").Info("Checking functions existence in OpenObserve",
		"functions", functionNames)

	// Get list of available functions from OpenObserve
	functionsResp, err := o2Client.ListFunctions(checkCtx, org)
	if err != nil {
		ctrl.Log.WithName("webhook").WithName("pipeline").Info("Could not check functions", "error", err)
		// Don't block on API errors, let the controller handle it
		return errs
	}

	if functionsResp == nil || functionsResp.List == nil {
		// If we can't get the functions list, don't block
		return errs
	}

	// Build a map of available functions for quick lookup
	availableFunctions := make(map[string]bool)
	for _, fn := range functionsResp.List {
		availableFunctions[fn.Name] = true
	}

	// Check if each required function exists
	for _, funcName := range functionNames {
		if !availableFunctions[funcName] {
			errs = append(errs, fmt.Sprintf("Function '%s' does not exist in OpenObserve. Please create the function first or use an existing function.", funcName))
		}
	}

	return errs
}

// pipelineTarget resolves the pipeline's Config in its own namespace when configRef.namespace is empty, and its organization as reconciliation does.
func (v *PipelineValidator) pipelineTarget(ctx context.Context, p *v1.OpenObservePipeline) pipelineTarget {
	ns := p.Spec.ConfigRef.Namespace
	if ns == "" {
		ns = p.Namespace
	}
	t := pipelineTarget{config: ns + "/" + p.Spec.ConfigRef.Name, org: p.Spec.Org}
	config := &v1.OpenObserveConfig{}
	if err := v.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: p.Spec.ConfigRef.Name}, config); err == nil {
		t.endpoint = openobserve.CanonicalEndpoint(config.Spec.Endpoint)
		if t.org == "" {
			t.org = config.Spec.Organization
		}
	}
	if t.org == "" {
		t.org = "default"
	}
	return t
}

// checkDuplicateStreamsInCluster checks for duplicate stream usage only within Kubernetes resources
// This is a fast, local check that doesn't require OpenObserve API calls
func (v *PipelineValidator) checkDuplicateStreamsInCluster(ctx context.Context, pipeline *v1.OpenObservePipeline) []string {
	var errs []string

	sourceType := pipeline.Spec.Source.SourceType
	if sourceType == "" {
		sourceType = "realtime"
	}

	streamType := pipeline.Spec.Source.StreamType
	if streamType == "" {
		streamType = "logs"
	}

	// Only check for realtime pipelines
	if sourceType != "realtime" {
		return errs
	}

	// List all OpenObservePipeline resources in the cluster
	pipelineList := &v1.OpenObservePipelineList{}
	if err := v.Client.List(ctx, pipelineList); err != nil {
		ctrl.Log.WithName("webhook").WithName("pipeline").Error(err, "Failed to list OpenObservePipeline resources")
		// Continue validation even if we can't check duplicates
		return errs
	}

	target := v.pipelineTarget(ctx, pipeline)
	for i := range pipelineList.Items {
		existing := &pipelineList.Items[i]
		// Skip if it's the same pipeline (by name and namespace)
		if existing.Name == pipeline.Name && existing.Namespace == pipeline.Namespace {
			continue
		}
		existingSourceType := existing.Spec.Source.SourceType
		if existingSourceType == "" {
			existingSourceType = "realtime"
		}
		existingStreamType := existing.Spec.Source.StreamType
		if existingStreamType == "" {
			existingStreamType = "logs"
		}
		if existingSourceType != "realtime" || existing.Spec.Source.StreamName != pipeline.Spec.Source.StreamName ||
			existingStreamType != streamType {
			continue
		}
		if other := v.pipelineTarget(ctx, existing); target.sameAs(other) {
			errs = append(errs, fmt.Sprintf("a realtime pipeline '%s' in namespace '%s' already uses source stream '%s' of type '%s' in organization '%s'. Only one realtime pipeline can use a specific stream",
				existing.Name, existing.Namespace, pipeline.Spec.Source.StreamName, streamType, target.org))
			break
		}
	}

	return errs
}
