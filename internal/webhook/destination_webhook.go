package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// DestinationValidator validates OpenObserveDestination resources
type DestinationValidator struct {
	Client  client.Client
	decoder admission.Decoder
}

// Handle validates the OpenObserveDestination
func (v *DestinationValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	ctx, cancel := context.WithTimeout(ctx, admissionBudget)
	defer cancel()
	log := log.FromContext(ctx)

	// Initialize decoder if not set
	if v.decoder == nil {
		return admission.Errored(http.StatusInternalServerError, fmt.Errorf("decoder not initialized"))
	}

	// Handle different operations
	switch req.Operation {
	case "DELETE":
		// For DELETE operations, decode the old destination
		oldDestination := &o2operator.OpenObserveDestination{}
		if err := v.decoder.DecodeRaw(req.OldObject, oldDestination); err != nil {
			log.Error(err, "Failed to decode old destination for deletion")
			// Allow deletion if we can't decode (better to clean up)
			return admission.Allowed("")
		}

		// Validate deletion is allowed (could check if destination is in use)
		return v.validateDeletion(ctx, oldDestination)

	case "CONNECT":
		// Skip validation for CONNECT (used by kubectl proxy)
		return admission.Allowed("")

	case "UPDATE":
		// For UPDATE operations, check if only status is being updated
		oldDestination := &o2operator.OpenObserveDestination{}
		newDestination := &o2operator.OpenObserveDestination{}

		if err := v.decoder.DecodeRaw(req.OldObject, oldDestination); err == nil {
			if err := v.decoder.Decode(req, newDestination); err == nil {
				// If only status or metadata changed, skip validation
				if equality.Semantic.DeepEqual(oldDestination.Spec, newDestination.Spec) {
					// Specs are the same, likely just a status update
					log.V(1).Info("Skipping validation for status/metadata update",
						"destination", newDestination.Name)
					return admission.Allowed("")
				}
			}
		}
		// Fall through to full validation for actual spec changes
	}

	// For CREATE and UPDATE operations, decode the destination
	destination := &o2operator.OpenObserveDestination{}
	err := v.decoder.Decode(req, destination)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}

	// Skip validation if the resource is being deleted (finalizer removal)
	if !destination.DeletionTimestamp.IsZero() {
		log.Info("Skipping validation for resource being deleted",
			"destination", destination.Name,
			"deletionTimestamp", destination.DeletionTimestamp)
		return admission.Allowed("")
	}
	if errs := placeholderErrors(openobserve.PlaceholderPaths(destination.Spec)); len(errs) > 0 {
		return admission.Denied("Validation failed:\n" + strings.Join(errs, "\n"))
	}

	// Perform comprehensive validation
	log.Info("Starting comprehensive destination validation",
		"destination", destination.Name,
		"operation", req.Operation)

	// Resolve the OpenObserveConfig
	config, err := v.resolveConfig(ctx, destination)
	if err != nil {
		log.Error(err, "Failed to resolve OpenObserveConfig")
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}

	// Create OpenObserve client
	o2Client, err := v.createClientFromConfig(ctx, config)
	if err != nil {
		log.Error(err, "Failed to create OpenObserve client")
		return admission.Denied(fmt.Sprintf("Failed to connect to OpenObserve: %v", err))
	}

	// Get organization from destination spec or config
	org := destination.Spec.Org
	if org == "" {
		org = config.Spec.Organization
	}
	if org == "" {
		org = "default"
	}

	// Resolve organization name to identifier (org_id)
	var orgIdentifier string
	if o2Client != nil {
		orgCheckCtx, orgCancel := context.WithTimeout(ctx, 10*time.Second)
		defer orgCancel()
		log.Info("Validating and resolving organization", "orgName", org)
		resolvedOrg, err := o2Client.ResolveOrgIdentifier(orgCheckCtx, org)
		if err != nil {
			err = replyFor(destination, err)
			log.Error(err, "Could not resolve organization", "orgName", org)
			// Organization doesn't exist or couldn't be resolved
			errMsg := fmt.Sprintf("Organization '%s' does not exist or cannot be accessed: %v", org, err)
			return admission.Denied(errMsg)
		}
		orgIdentifier = resolvedOrg
		log.Info("Organization resolved", "orgName", org, "orgIdentifier", orgIdentifier)
	}

	// Perform all validations with resolved org identifier
	validationErrors := v.performComprehensiveValidation(ctx, destination, o2Client, org, orgIdentifier)

	if len(validationErrors) > 0 {
		errMsg := fmt.Sprintf("Validation failed:\n%s", strings.Join(validationErrors, "\n"))
		log.Info("Denying destination due to validation errors",
			"destination", destination.Name,
			"errors", validationErrors)
		return admission.Denied(errMsg)
	}

	log.Info("All validations passed successfully", "destination", destination.Name)
	return admission.Allowed("")
}

func (v *DestinationValidator) performComprehensiveValidation(ctx context.Context, destination *o2operator.OpenObserveDestination, o2Client *openobserve.Client, org string, orgIdentifier string) []string {
	var errors []string
	log := log.FromContext(ctx)

	// Determine destination category
	category := destination.GetCategory()

	// 1. Validate destination name
	if destination.Spec.Name == "" {
		errors = append(errors, "Destination name cannot be empty")
	} else if len(destination.Spec.Name) > 255 {
		errors = append(errors, "Destination name cannot exceed 255 characters")
	} else if !isValidDestinationName(destination.Spec.Name) {
		errors = append(errors, "Destination name must contain only alphanumeric characters, hyphens, and underscores")
	}

	// 2. Validate destination type
	validTypes := []string{"http", "email", "sns"}
	if destination.Spec.Type == "" {
		errors = append(errors, "Destination type cannot be empty")
	} else if !containsString(validTypes, destination.Spec.Type) {
		errors = append(errors, fmt.Sprintf("Invalid destination type '%s'. Must be one of: %v",
			destination.Spec.Type, validTypes))
	}

	errors = append(errors, openobserve.HeadersFromErrors(destination.Spec)...)

	// 3. Type-specific validations
	switch destination.Spec.Type {
	case "email":
		// Validate email destination
		if len(destination.Spec.Emails) == 0 {
			errors = append(errors, "Email destination requires at least one email address")
		} else {
			// Validate each email address format
			for _, email := range destination.Spec.Emails {
				if _, err := mail.ParseAddress(email); err != nil {
					errors = append(errors, fmt.Sprintf("Invalid email address format: %s", email))
				}
			}

			// Recipients and SMTP are checked by OpenObserve when the operator creates the destination: admission must not write to the server.
		}
		// Email destinations must be alert destinations
		if category != "alert" {
			errors = append(errors, "Email destinations must be alert destinations (no destinationTypeName)")
		}

	case "sns":
		// Validate SNS destination
		if destination.Spec.ActionID == "" {
			errors = append(errors, "SNS destination requires actionId")
		}
		if destination.Spec.AWSRegion == "" {
			errors = append(errors, "SNS destination requires awsRegion")
		} else if !isValidAWSRegion(destination.Spec.AWSRegion) {
			errors = append(errors, fmt.Sprintf("Invalid AWS region: %s", destination.Spec.AWSRegion))
		}
		if destination.Spec.SNSTopicArn == "" {
			errors = append(errors, "SNS destination requires snsTopicArn")
		} else if !isValidSNSArn(destination.Spec.SNSTopicArn) {
			errors = append(errors, fmt.Sprintf("Invalid SNS Topic ARN format: %s", destination.Spec.SNSTopicArn))
		}
		// SNS destinations must be alert destinations
		if category != "alert" {
			errors = append(errors, "SNS destinations must be alert destinations")
		}

	case "http":
		// Validate HTTP destination
		if destination.Spec.URL == "" {
			errors = append(errors, "HTTP destination requires url")
		} else {
			// Validate URL format
			if _, err := url.Parse(destination.Spec.URL); err != nil {
				errors = append(errors, fmt.Sprintf("Invalid URL format: %s", err.Error()))
			}
		}

		// Validate method
		validMethods := []string{"post", "put", "get", ""}
		if !containsString(validMethods, destination.Spec.Method) {
			errors = append(errors, fmt.Sprintf("Invalid HTTP method '%s'. Must be one of: post, put, get",
				destination.Spec.Method))
		}

		// Check if it's a pipeline destination
		if destination.IsPipelineDestination() {
			// Validate destination type name for pipeline destinations
			validDestTypes := []string{"custom", "openobserve", "splunk", "newrelic",
				"elasticsearch", "dynatrace", "datadog"}
			if !containsString(validDestTypes, destination.Spec.DestinationTypeName) {
				errors = append(errors, fmt.Sprintf("Invalid destinationTypeName '%s'. Must be one of: %v",
					destination.Spec.DestinationTypeName, validDestTypes))
			}

			// Pipeline destinations should not have templates
			if destination.Spec.Template != "" {
				errors = append(errors, "Pipeline destinations cannot have a template")
			}

			// Validate specific destination type requirements
			errors = append(errors, v.validatePipelineDestinationType(destination)...)
		}
	}

	// 4. Validate alert destination template
	if destination.IsAlertDestination() {
		// Alert destinations MUST have a template
		if destination.Spec.Template == "" {
			errors = append(errors, "Alert destinations require a template to be specified")
		} else {
			// Check if template exists if we have a client connection
			if o2Client != nil && orgIdentifier != "" {
				// Check if template exists using the already resolved orgIdentifier
				log.Info("Checking template existence", "template", destination.Spec.Template, "orgName", org, "orgIdentifier", orgIdentifier)
				exists, err := o2Client.CheckAlertTemplateExists(ctx, orgIdentifier, destination.Spec.Template)
				if err != nil {
					err = replyFor(destination, err)
					log.Error(err, "Failed to check template existence", "template", destination.Spec.Template, "org", orgIdentifier)
					errors = append(errors, fmt.Sprintf("Failed to verify template '%s': %v",
						destination.Spec.Template, err))
				} else if !exists {
					log.Info("Template not found", "template", destination.Spec.Template, "orgName", org, "orgIdentifier", orgIdentifier)
					errors = append(errors, fmt.Sprintf("Alert template '%s' does not exist in organization '%s'. Please create the template first using OpenObserveAlertTemplate resource",
						destination.Spec.Template, org))
				} else {
					log.Info("Template found", "template", destination.Spec.Template, "orgName", org, "orgIdentifier", orgIdentifier)
				}
			} else if o2Client == nil {
				// If we can't connect to validate, at least warn the user
				log.V(1).Info("Cannot verify template existence without OpenObserve connection",
					"template", destination.Spec.Template)
			}
		}
	}

	// 5. Check for duplicate destination names
	if o2Client != nil && orgIdentifier != "" {
		log.V(1).Info("Checking for duplicate destinations", "org", org, "identifier", orgIdentifier)

		// Check for duplicate destination names
		existingDestinations, err := o2Client.ListDestinationsWithContext(ctx, orgIdentifier)
		if err != nil {
			err = replyFor(destination, err)
			log.Error(err, "Failed to list existing destinations", "org", orgIdentifier)
			// Don't fail validation if we can't check duplicates
		} else {
			for _, existing := range existingDestinations {
				if existing.Name == destination.Spec.Name {
					// Check if this is an update to the same resource
					if destination.Status.ObservedGeneration == 0 {
						// This is a create operation, so it's a duplicate
						errors = append(errors, fmt.Sprintf("Destination with name '%s' already exists in organization '%s'",
							destination.Spec.Name, org))
						break
					}
					// For updates, allow the same name
				}
			}
		}
	}

	return errors
}

func (v *DestinationValidator) validatePipelineDestinationType(destination *o2operator.OpenObserveDestination) []string {
	var errors []string

	// Validate output format based on destination type
	var expectedFormat string
	var allowedFormats []string

	switch destination.Spec.DestinationTypeName {
	case "elasticsearch":
		expectedFormat = "esbulk"
		// Validate Elasticsearch specific requirements
		if destination.Spec.OutputFormat == nil {
			errors = append(errors, "Elasticsearch destination requires outputFormat with 'esbulk' structure")
		}
		// For Elasticsearch, we accept either a string "esbulk" or an object with esbulk key
		// The API expects {"esbulk": {...}} format

	case "splunk":
		expectedFormat = "nestedevent"
		// Validate output format
		if destination.Spec.OutputFormat == nil {
			errors = append(errors, "Splunk destination requires outputFormat to be 'nestedevent'")
		} else if outputStr, ok := destination.Spec.OutputFormat.(string); ok {
			if outputStr != "nestedevent" {
				errors = append(errors, "Splunk destination outputFormat must be 'nestedevent'")
			}
		}
		// Validate Splunk specific requirements
		switch {
		case fromSecret(destination, "Authorization"):
			// Admission cannot see a headersFrom value; the operator checks its prefix after reading the Secret.
		case destination.Spec.Headers == nil || destination.Spec.Headers["Authorization"] == "":
			errors = append(errors, "Splunk destination requires Authorization header with HEC token")
		case !strings.HasPrefix(destination.Spec.Headers["Authorization"], "Splunk "):
			errors = append(errors, "Splunk Authorization header must start with 'Splunk '")
		}

	case "datadog":
		expectedFormat = "json"
		// Validate output format
		if destination.Spec.OutputFormat == nil {
			errors = append(errors, "Datadog destination requires outputFormat to be 'json'")
		} else if outputStr, ok := destination.Spec.OutputFormat.(string); ok {
			if outputStr != "json" {
				errors = append(errors, "Datadog destination outputFormat must be 'json'")
			}
		}
		// Validate Datadog specific requirements
		if !fromSecret(destination, "DD-API-KEY") && (destination.Spec.Headers == nil || destination.Spec.Headers["DD-API-KEY"] == "") {
			errors = append(errors, "Datadog destination requires DD-API-KEY header")
		}
		// Validate mandatory metadata fields for Datadog
		if destination.Spec.Metadata == nil {
			errors = append(errors, "Datadog destination requires metadata with 'ddsource' and 'ddtags' fields")
		} else {
			if destination.Spec.Metadata["ddsource"] == "" {
				errors = append(errors, "Datadog destination requires 'ddsource' in metadata (e.g., 'openobserve')")
			}
			if destination.Spec.Metadata["ddtags"] == "" {
				errors = append(errors, "Datadog destination requires 'ddtags' in metadata (e.g., 'env:production,service:logs')")
			}
		}

	case "dynatrace":
		expectedFormat = "json"
		// Validate output format
		if destination.Spec.OutputFormat == nil {
			errors = append(errors, "Dynatrace destination requires outputFormat to be 'json'")
		} else if outputStr, ok := destination.Spec.OutputFormat.(string); ok {
			if outputStr != "json" {
				errors = append(errors, "Dynatrace destination outputFormat must be 'json'")
			}
		}
		// Validate Dynatrace specific requirements
		switch {
		case fromSecret(destination, "Authorization"):
			// Admission cannot see a headersFrom value; the operator checks its prefix after reading the Secret.
		case destination.Spec.Headers == nil || destination.Spec.Headers["Authorization"] == "":
			errors = append(errors, "Dynatrace destination requires Authorization header with API token")
		case !strings.HasPrefix(destination.Spec.Headers["Authorization"], "Api-Token "):
			errors = append(errors, "Dynatrace Authorization header must start with 'Api-Token '")
		}

	case "newrelic":
		expectedFormat = "json"
		// Validate output format
		if destination.Spec.OutputFormat == nil {
			errors = append(errors, "New Relic destination requires outputFormat to be 'json'")
		} else if outputStr, ok := destination.Spec.OutputFormat.(string); ok {
			if outputStr != "json" {
				errors = append(errors, "New Relic destination outputFormat must be 'json'")
			}
		}
		// Validate New Relic specific requirements
		if !fromSecret(destination, "Api-Key") && (destination.Spec.Headers == nil || destination.Spec.Headers["Api-Key"] == "") {
			errors = append(errors, "New Relic destination requires Api-Key header")
		}

	case "openobserve":
		expectedFormat = "json"
		// Validate output format
		if destination.Spec.OutputFormat == nil {
			errors = append(errors, "OpenObserve destination requires outputFormat to be 'json'")
		} else if outputStr, ok := destination.Spec.OutputFormat.(string); ok {
			if outputStr != "json" {
				errors = append(errors, "OpenObserve destination outputFormat must be 'json'")
			}
		}
		// Validate OpenObserve specific requirements
		switch {
		case fromSecret(destination, "Authorization"):
			// Admission cannot see a headersFrom value; the operator checks its prefix after reading the Secret.
		case destination.Spec.Headers == nil || destination.Spec.Headers["Authorization"] == "":
			errors = append(errors, "OpenObserve destination requires Authorization header")
		case !strings.HasPrefix(destination.Spec.Headers["Authorization"], "Basic "):
			errors = append(errors, "OpenObserve Authorization header must start with 'Basic '")
		}

	case "custom":
		allowedFormats = []string{"json", "nestedevent"}
		// Validate output format - custom allows json or nestedevent
		if destination.Spec.OutputFormat == nil {
			errors = append(errors, "Custom destination requires outputFormat to be either 'json' or 'nestedevent'")
		} else if outputStr, ok := destination.Spec.OutputFormat.(string); ok {
			if outputStr != "json" && outputStr != "nestedevent" {
				errors = append(errors, fmt.Sprintf("Custom destination outputFormat must be either 'json' or 'nestedevent', got '%s'", outputStr))
			}
		}
	}

	// Remove unused variables warning
	_ = expectedFormat
	_ = allowedFormats

	return errors
}

func (v *DestinationValidator) validateDeletion(ctx context.Context, destination *o2operator.OpenObserveDestination) admission.Response {
	log := log.FromContext(ctx)

	// Resolve config and create client
	config, err := v.resolveConfig(ctx, destination)
	if err != nil {
		// If config is not found during deletion, allow it
		log.Info("OpenObserveConfig not found during deletion validation, allowing deletion")
		return admission.Allowed("")
	}

	o2Client, err := v.createClientFromConfig(ctx, config)
	if err != nil {
		log.Error(err, "Failed to create OpenObserve client during deletion validation")
		// Allow deletion if we can't connect
		return admission.Allowed("")
	}

	// The finalizer deletes from the server and organization last written, so those are the ones checked for users.
	if destination.Status.ObservedGeneration == 0 || (destination.Status.Endpoint != "" && !sameServer(destination.Status.Endpoint, config.Spec.Endpoint)) {
		return admission.Allowed("")
	}
	orgIdentifier := destination.Status.Organization
	if orgIdentifier == "" {
		org := destination.Spec.Org
		if org == "" {
			org = config.Spec.Organization
		}
		if org == "" {
			org = "default"
		}
		if orgIdentifier, err = o2Client.ResolveOrgIdentifier(ctx, org); err != nil {
			err = replyFor(destination, err)
			log.Error(err, "Failed to resolve organization during deletion", "org", org)
			// Allow deletion if we can't resolve org
			return admission.Allowed("")
		}
	}

	// A 404 from anything between here and OpenObserve proves nothing, so the resources that use the destination are always checked.
	// Both kinds of user are checked: the server's category may differ from the spec's while an edit is not synced yet.
	alertList := &o2operator.OpenObserveAlertList{}
	if err := v.Client.List(ctx, alertList); err != nil {
		log.Error(err, "Failed to list alerts while checking destination usage")
		// If we can't check, deny deletion for safety
		return admission.Denied("Failed to verify if destination is in use: unable to list alerts")
	}

	// Check each alert to see if it uses this destination
	for i := range alertList.Items {
		alert := &alertList.Items[i]
		// An alert that is itself being deleted no longer holds the destination
		if alert.DeletionTimestamp != nil || !alertUsesDestination(alert, destination.Spec.Name) {
			continue
		}
		if recordedUse(alert.Status.OpenObserveID, alert.Status.Endpoint, alert.Status.Organization, config.Spec.Endpoint, orgIdentifier) {
			return admission.Denied(fmt.Sprintf("Destination is in use by alert '%s' in namespace '%s' where it was last written",
				alert.Name, alert.Namespace))
		}
		alertEndpoint, alertOrg := v.alertServer(ctx, alert)
		if alertEndpoint != "" && !sameServer(alertEndpoint, config.Spec.Endpoint) {
			continue
		}
		if same, err := sameOrg(ctx, o2Client, orgIdentifier, alertOrg); err != nil || same {
			err = replyFor(destination, err)
			return admission.Denied(fmt.Sprintf("Destination is in use by alert '%s' in namespace '%s'%s",
				alert.Name, alert.Namespace, orgDoubt(err)))
		}
	}
	if resp, used := v.pipelineUse(ctx, destination.Spec.Name, orgIdentifier, config.Spec.Endpoint); used {
		return resp
	}

	log.V(1).Info("Destination is not in use, deletion allowed", "destination", destination.Spec.Name)
	return admission.Allowed("")
}

// pipelineUse denies the delete while Pipelines last written to the destination's server and organization send to it from
// a remote_stream node; it names only how many, since they may be in namespaces the requester cannot see.
func (v *DestinationValidator) pipelineUse(ctx context.Context, name, orgIdentifier, endpoint string) (admission.Response, bool) {
	pipelines := &o2operator.OpenObservePipelineList{}
	if err := v.Client.List(ctx, pipelines); err != nil {
		log.FromContext(ctx).Error(err, "Failed to list pipelines while checking destination usage")
		return admission.Denied("Failed to verify if destination is in use: unable to list pipelines"), true
	}
	count := 0
	for i := range pipelines.Items {
		p := &pipelines.Items[i]
		if p.DeletionTimestamp == nil && pipelineUsesDestination(p, name) &&
			recordedUse(p.Status.OpenObservePipelineID, p.Status.Endpoint, p.Status.Organization, endpoint, orgIdentifier) {
			count++
		}
	}
	if count == 0 {
		return admission.Response{}, false
	}
	return admission.Denied(fmt.Sprintf("Destination is in use by %d pipeline(s) last written to its server and organization; "+
		"remove it from their remote_stream nodes first", count)), true
}

// alertServer returns the endpoint and organization an alert syncs to; the endpoint is empty when its Config cannot be read.
func (v *DestinationValidator) alertServer(ctx context.Context, alert *o2operator.OpenObserveAlert) (string, string) {
	return v.serverOf(ctx, alert.Spec.ConfigRef, alert.Namespace, alert.Spec.Org)
}

// serverOf returns the endpoint and organization a resource syncs to; the endpoint is empty when its Config cannot be read.
func (v *DestinationValidator) serverOf(ctx context.Context, ref o2operator.ConfigReference, ns, specOrg string) (string, string) {
	var endpoint, org string
	configNamespace := ref.Namespace
	if configNamespace == "" {
		configNamespace = ns
	}
	config := &o2operator.OpenObserveConfig{}
	if err := v.Client.Get(ctx, types.NamespacedName{Name: ref.Name, Namespace: configNamespace}, config); err == nil {
		endpoint, org = config.Spec.Endpoint, config.Spec.Organization
	}
	if specOrg != "" {
		org = specOrg
	}
	if org == "" {
		org = "default"
	}
	return endpoint, org
}

// InjectDecoder injects the decoder
func (v *DestinationValidator) InjectDecoder(d admission.Decoder) error {
	v.decoder = d
	return nil
}

func (v *DestinationValidator) resolveConfig(ctx context.Context, destination *o2operator.OpenObserveDestination) (*o2operator.OpenObserveConfig, error) {
	return configref.Get(ctx, v.Client, destination.Spec.ConfigRef, destination.Namespace)
}

func (v *DestinationValidator) createClientFromConfig(ctx context.Context, config *o2operator.OpenObserveConfig) (*openobserve.Client, error) {
	return configref.NewClient(ctx, v.Client, config)
}

// replyFor drops the reply text of an OpenObserve error for a destination with headersFrom, whose stored headers a reply may
// echo; other destinations keep it, as on main.
func replyFor(destination *o2operator.OpenObserveDestination, err error) error {
	if err == nil || len(destination.Spec.HeadersFrom) == 0 {
		return err
	}
	return openobserve.DropReply(err)
}

// fromSecret reports whether headersFrom supplies the required header name, whose value admission cannot see.
func fromSecret(destination *o2operator.OpenObserveDestination, name string) bool {
	return openobserve.HasHeaderFrom(destination.Spec, name)
}

// Helper functions
func isValidDestinationName(name string) bool {
	// Allow alphanumeric, dash, underscore
	validName := regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	return validName.MatchString(name)
}

func containsString(slice []string, item string) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}

func isValidAWSRegion(region string) bool {
	// Basic validation for AWS region format
	validRegion := regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-\d+$`)
	return validRegion.MatchString(region)
}

func isValidSNSArn(arn string) bool {
	// Basic validation for SNS ARN format
	validArn := regexp.MustCompile(`^arn:aws:sns:[a-z0-9-]+:\d{12}:[a-zA-Z0-9_-]+$`)
	return validArn.MatchString(arn)
}

// alertUsesDestination reports whether any of the alert's primary, recovery or warning destinations is name.
func alertUsesDestination(alert *o2operator.OpenObserveAlert, name string) bool {
	if containsString(alert.Spec.Destinations, name) {
		return true
	}
	for _, refs := range []*[]string{alert.Spec.RecoveryDestinations, alert.Spec.WarningDestinations} {
		if refs != nil && containsString(*refs, name) {
			return true
		}
	}
	return false
}

// sameOrg reports whether org, a name or an identifier on the destination's server, resolves to orgIdentifier.
func sameOrg(ctx context.Context, o2Client *openobserve.Client, orgIdentifier, org string) (bool, error) {
	// The controller resolves a name before an identifier, so a name equal to another organization's identifier is that other one.
	if id, err := o2Client.ResolveOrgIdentifier(ctx, org); err == nil {
		return id == orgIdentifier, nil
	}
	// An unknown name is another organization, and an ambiguous one is the same if any of its matches is.
	orgs, err := o2Client.ListOrganizations(ctx)
	if err != nil {
		return false, err
	}
	for _, o := range orgs.Data {
		if (o.Name == org || o.Identifier == org) && o.Identifier == orgIdentifier {
			return true, nil
		}
	}
	return false, nil
}

// recordedUse reports whether a user with a live remote object was last written to the destination's server and organization;
// its Config may since point elsewhere, but until it syncs there the object on this server still uses the destination.
func recordedUse(remoteID, recordedEndpoint, recordedOrg, endpoint, orgIdentifier string) bool {
	return remoteID != "" && recordedOrg == orgIdentifier && sameServer(recordedEndpoint, endpoint)
}

// orgDoubt explains a refusal made because a user's organization could not be resolved.
func orgDoubt(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf(" (its organization could not be resolved, so it may be the same one: %v)", err)
}

// pipelineUsesDestination reports whether a remote_stream node of the pipeline sends to name; the operator sends "openobserve" for a node that names none.
func pipelineUsesDestination(p *o2operator.OpenObservePipeline, name string) bool {
	for _, node := range p.Spec.Nodes {
		if node.Type != "remote_stream" {
			continue
		}
		raw := node.Config
		if raw == nil || raw.Raw == nil {
			raw = node.Data
		}
		var data struct {
			DestinationName string `json:"destination_name"`
		}
		if raw != nil && raw.Raw != nil {
			_ = json.Unmarshal(raw.Raw, &data)
		}
		if orDefault(data.DestinationName, "openobserve") == name {
			return true
		}
	}
	return false
}

// sameServer reports whether two Config endpoints address the same OpenObserve server.
func sameServer(a, b string) bool {
	ua, errA := url.Parse(strings.TrimSpace(a))
	ub, errB := url.Parse(strings.TrimSpace(b))
	if errA != nil || errB != nil {
		return strings.EqualFold(strings.TrimRight(a, "/"), strings.TrimRight(b, "/"))
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && endpointHostPort(ua) == endpointHostPort(ub) &&
		strings.TrimRight(ua.Path, "/") == strings.TrimRight(ub.Path, "/")
}

// endpointHostPort is the lower-cased host with the scheme's default port filled in.
func endpointHostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[strings.ToLower(u.Scheme)]
	}
	return strings.ToLower(u.Hostname()) + ":" + port
}
