package webhook

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// AlertTemplateValidator validates OpenObserveAlertTemplate resources
type AlertTemplateValidator struct {
	Client  client.Client
	decoder admission.Decoder
}

// Handle validates the OpenObserveAlertTemplate
func (v *AlertTemplateValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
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
		// For DELETE operations, decode the old template
		oldTemplate := &o2operator.OpenObserveAlertTemplate{}
		if err := v.decoder.DecodeRaw(req.OldObject, oldTemplate); err != nil {
			log.Error(err, "Failed to decode old alert template for deletion")
			// Allow deletion if we can't decode (better to clean up)
			return admission.Allowed("")
		}

		// Check if the template is in use by any destinations
		destinationList := &o2operator.OpenObserveDestinationList{}
		if err := v.Client.List(ctx, destinationList); err != nil {
			log.Error(err, "Failed to list destinations while checking template usage")
			// If we can't check, deny deletion for safety
			return admission.Denied("Failed to verify if template is in use: unable to list destinations")
		}

		// Check each destination to see if it uses this template
		for _, destination := range destinationList.Items {
			// A destination that is itself being deleted (kubectl delete -f dir/, namespace
			// teardown) no longer holds the template
			if destination.DeletionTimestamp != nil {
				continue
			}
			if destination.Spec.Template == oldTemplate.Spec.Name {
				// Check if they're in the same organization
				destOrg := destination.Spec.Org
				if destOrg == "" {
					// Resolve destination's org from its config
					destConfig := &o2operator.OpenObserveConfig{}
					destConfigNamespace := destination.Spec.ConfigRef.Namespace
					if destConfigNamespace == "" {
						destConfigNamespace = destination.Namespace
					}
					if err := v.Client.Get(ctx, types.NamespacedName{
						Name:      destination.Spec.ConfigRef.Name,
						Namespace: destConfigNamespace,
					}, destConfig); err == nil {
						destOrg = destConfig.Spec.Organization
					}
				}
				if destOrg == "" {
					destOrg = "default"
				}

				// Check template's org
				templateOrg := oldTemplate.Spec.Org
				if templateOrg == "" {
					// Resolve template's org from its config
					templateConfig := &o2operator.OpenObserveConfig{}
					templateConfigNamespace := oldTemplate.Spec.ConfigRef.Namespace
					if templateConfigNamespace == "" {
						templateConfigNamespace = oldTemplate.Namespace
					}
					if err := v.Client.Get(ctx, types.NamespacedName{
						Name:      oldTemplate.Spec.ConfigRef.Name,
						Namespace: templateConfigNamespace,
					}, templateConfig); err == nil {
						templateOrg = templateConfig.Spec.Organization
					}
				}
				if templateOrg == "" {
					templateOrg = "default"
				}

				// If they're in the same org, the template is in use
				if destOrg == templateOrg {
					return admission.Denied(fmt.Sprintf("Template is in use by destination '%s' in namespace '%s'",
						destination.Name, destination.Namespace))
				}
			}
		}

		// Template is not in use, allow deletion
		return admission.Allowed("")

	case "CONNECT":
		// Skip validation for CONNECT (used by kubectl proxy)
		return admission.Allowed("")

	case "UPDATE":
		// For UPDATE operations, check if only status is being updated
		oldTemplate := &o2operator.OpenObserveAlertTemplate{}
		newTemplate := &o2operator.OpenObserveAlertTemplate{}

		if err := v.decoder.DecodeRaw(req.OldObject, oldTemplate); err == nil {
			if err := v.decoder.Decode(req, newTemplate); err == nil {
				// If only status or metadata changed, skip validation
				if oldTemplate.Spec.Name == newTemplate.Spec.Name &&
					oldTemplate.Spec.Title == newTemplate.Spec.Title &&
					oldTemplate.Spec.Body == newTemplate.Spec.Body &&
					oldTemplate.Spec.Type == newTemplate.Spec.Type &&
					oldTemplate.Spec.Org == newTemplate.Spec.Org &&
					oldTemplate.Spec.ConfigRef == newTemplate.Spec.ConfigRef {
					// Specs are the same, likely just a status update
					log.V(1).Info("Skipping validation for status/metadata update",
						"alertTemplate", newTemplate.Name)
					return admission.Allowed("")
				}
			}
		}
		// Fall through to full validation for actual spec changes
	}

	// For CREATE and UPDATE operations, decode the alert template
	alertTemplate := &o2operator.OpenObserveAlertTemplate{}
	err := v.decoder.Decode(req, alertTemplate)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}

	// Skip validation if the resource is being deleted (finalizer removal)
	if !alertTemplate.DeletionTimestamp.IsZero() {
		log.Info("Skipping validation for resource being deleted",
			"alertTemplate", alertTemplate.Name,
			"deletionTimestamp", alertTemplate.DeletionTimestamp)
		return admission.Allowed("")
	}

	// Perform comprehensive validation
	log.Info("Starting comprehensive alert template validation",
		"alertTemplate", alertTemplate.Name,
		"operation", req.Operation)

	// Resolve the OpenObserveConfig
	config, err := v.resolveConfig(ctx, alertTemplate)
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

	// Get organization from alert template spec or config
	org := alertTemplate.Spec.Org
	if org == "" {
		org = config.Spec.Organization
	}
	if org == "" {
		org = "default"
	}

	// Perform all validations
	validationErrors := v.performComprehensiveValidation(ctx, alertTemplate, o2Client, org)

	if len(validationErrors) > 0 {
		errMsg := fmt.Sprintf("Validation failed:\n%s", strings.Join(validationErrors, "\n"))
		log.Info("Denying alert template due to validation errors",
			"alertTemplate", alertTemplate.Name,
			"errors", validationErrors)
		return admission.Denied(errMsg)
	}

	log.Info("All validations passed successfully", "alertTemplate", alertTemplate.Name)
	return admission.Allowed("")
}

func (v *AlertTemplateValidator) performComprehensiveValidation(ctx context.Context, alertTemplate *o2operator.OpenObserveAlertTemplate, o2Client *openobserve.Client, org string) []string {
	var errors []string
	log := log.FromContext(ctx)

	// 1. Validate template name
	if alertTemplate.Spec.Name == "" {
		errors = append(errors, "Alert template name cannot be empty")
	} else if len(alertTemplate.Spec.Name) > 255 {
		errors = append(errors, "Alert template name cannot exceed 255 characters")
	} else if !isValidName(alertTemplate.Spec.Name) {
		errors = append(errors, "Alert template name must contain only alphanumeric characters, hyphens, and underscores")
	}

	// 2. Validate template title
	if alertTemplate.Spec.Title == "" {
		errors = append(errors, "Alert template title cannot be empty")
	} else if len(alertTemplate.Spec.Title) > 500 {
		errors = append(errors, "Alert template title cannot exceed 500 characters")
	}

	// 3. Validate template body
	if alertTemplate.Spec.Body == "" {
		errors = append(errors, "Alert template body cannot be empty")
	}

	// 4. Validate template type
	validTypes := []string{"http", "email"}
	if alertTemplate.Spec.Type == "" {
		errors = append(errors, "Alert template type cannot be empty")
	} else if !contains(validTypes, alertTemplate.Spec.Type) {
		errors = append(errors, fmt.Sprintf("Invalid alert template type '%s'. Must be one of: %v",
			alertTemplate.Spec.Type, validTypes))
	}

	// 5. Validate organization connectivity and access
	if o2Client != nil {
		log.Info("Validating organization access", "org", org)
		orgIdentifier, err := o2Client.ResolveOrgIdentifier(ctx, org)
		if err != nil {
			log.Error(err, "Failed to resolve organization - no access or doesn't exist", "org", org)
			if strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "Unauthorized") {
				errors = append(errors, fmt.Sprintf("No access to organization '%s': Unauthorized. Please check credentials have access to this organization", org))
			} else if strings.Contains(err.Error(), "404") || strings.Contains(err.Error(), "not found") {
				errors = append(errors, fmt.Sprintf("Organization '%s' not found", org))
			} else {
				errors = append(errors, fmt.Sprintf("Failed to access organization '%s': %v", org, err))
			}
		} else {
			log.Info("Organization access validated successfully", "org", org, "identifier", orgIdentifier)

			// 6. Check for duplicate template names
			existingTemplates, err := o2Client.ListAlertTemplates(ctx, orgIdentifier)
			if err != nil {
				log.Error(err, "Failed to list existing alert templates", "org", orgIdentifier)
				// Don't fail validation if we can't check duplicates
			} else {
				for _, existing := range existingTemplates {
					if existing.Name == alertTemplate.Spec.Name {
						// Check if this is an update to the same resource
						if alertTemplate.Status.ObservedGeneration == 0 {
							// This is a create operation, so it's a duplicate
							errors = append(errors, fmt.Sprintf("Alert template with name '%s' already exists in organization '%s'",
								alertTemplate.Spec.Name, org))
							break
						}
						// For updates, allow the same name
					}
				}
			}
		}
	}

	return errors
}

// InjectDecoder injects the decoder
func (v *AlertTemplateValidator) InjectDecoder(d admission.Decoder) error {
	v.decoder = d
	return nil
}

func (v *AlertTemplateValidator) resolveConfig(ctx context.Context, alertTemplate *o2operator.OpenObserveAlertTemplate) (*o2operator.OpenObserveConfig, error) {
	return configref.Get(ctx, v.Client, alertTemplate.Spec.ConfigRef, alertTemplate.Namespace)
}

func (v *AlertTemplateValidator) createClientFromConfig(ctx context.Context, config *o2operator.OpenObserveConfig) (*openobserve.Client, error) {
	return configref.NewClient(ctx, v.Client, config)
}
