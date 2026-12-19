package webhook

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// FunctionValidator validates OpenObserveFunction resources
type FunctionValidator struct {
	Client  client.Client
	decoder admission.Decoder
}

// Handle validates the OpenObserveFunction
func (v *FunctionValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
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
		// For DELETE operations, check for dependencies
		oldFunction := &o2operator.OpenObserveFunction{}
		if err := v.decoder.DecodeRaw(req.OldObject, oldFunction); err != nil {
			log.Error(err, "Failed to decode old function for deletion")
			// Allow deletion if we can't decode (better to clean up)
			return admission.Allowed("")
		}

		// Check for dependencies before allowing deletion
		if err := v.validateDeletion(ctx, oldFunction); err != nil {
			return admission.Denied(fmt.Sprintf("Cannot delete function: %v", err))
		}
		return admission.Allowed("")

	case "CONNECT":
		// Skip validation for CONNECT (used by kubectl proxy)
		return admission.Allowed("")

	case "UPDATE":
		// For UPDATE operations, check if only status is being updated
		oldFunction := &o2operator.OpenObserveFunction{}
		newFunction := &o2operator.OpenObserveFunction{}

		if err := v.decoder.DecodeRaw(req.OldObject, oldFunction); err == nil {
			if err := v.decoder.Decode(req, newFunction); err == nil {
				// If only status or metadata changed, skip validation
				if oldFunction.Spec.Name == newFunction.Spec.Name &&
					oldFunction.Spec.Function == newFunction.Spec.Function &&
					oldFunction.Spec.Org == newFunction.Spec.Org &&
					oldFunction.Spec.ConfigRef == newFunction.Spec.ConfigRef {
					// Specs are the same, likely just a status update
					log.V(1).Info("Skipping validation for status/metadata update",
						"function", newFunction.Name)
					return admission.Allowed("")
				}
			}
		}
		// Fall through to full validation for actual spec changes
	}

	// For CREATE and UPDATE operations, decode the function
	function := &o2operator.OpenObserveFunction{}
	err := v.decoder.Decode(req, function)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}

	// Skip validation if the resource is being deleted (finalizer removal)
	if !function.DeletionTimestamp.IsZero() {
		log.Info("Skipping validation for resource being deleted",
			"function", function.Name,
			"deletionTimestamp", function.DeletionTimestamp)
		return admission.Allowed("")
	}

	// Perform comprehensive validation
	log.Info("Starting comprehensive function validation",
		"function", function.Name,
		"operation", req.Operation,
		"testEnabled", function.Spec.Test != nil && function.Spec.Test.Enabled)

	// If test is enabled, inform that function must pass test
	if function.Spec.Test != nil && function.Spec.Test.Enabled {
		log.Info("Test validation is REQUIRED - function must pass all tests to be created/updated",
			"function", function.Name)
	}

	// Resolve the OpenObserveConfig
	config, err := v.resolveConfig(ctx, function)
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

	// Get organization from function spec or config
	org := function.Spec.Org
	if org == "" {
		org = config.Spec.Organization
	}
	if org == "" {
		org = "default"
	}

	// Perform all validations
	var warnings []string
	validationErrors := v.performComprehensiveValidation(ctx, function, o2Client, org, &warnings)

	if len(validationErrors) > 0 {
		errMsg := fmt.Sprintf("Validation failed:\n%s", strings.Join(validationErrors, "\n"))
		log.Info("Denying function due to validation errors",
			"function", function.Name,
			"errors", validationErrors)
		return admission.Denied(errMsg).WithWarnings(warnings...)
	}

	log.Info("All validations passed successfully", "function", function.Name)
	return admission.Allowed("").WithWarnings(warnings...)
}

func (v *FunctionValidator) performComprehensiveValidation(ctx context.Context, function *o2operator.OpenObserveFunction, o2Client *openobserve.Client, org string, warnings *[]string) []string {
	var errors []string
	log := log.FromContext(ctx)
	var orgIdentifier string // Initialize to empty string

	// 1. Validate function name
	if function.Spec.Name == "" {
		errors = append(errors, "Function name cannot be empty")
	} else if len(function.Spec.Name) > 255 {
		errors = append(errors, "Function name cannot exceed 255 characters")
	}

	// 2. Validate function code
	if function.Spec.Function == "" {
		errors = append(errors, "Function code cannot be empty")
	}

	// 3. Validate VRL syntax (basic check)
	if err := v.validateVRLSyntax(function.Spec.Function); err != nil {
		errors = append(errors, fmt.Sprintf("Invalid VRL syntax: %v", err))
	}

	// 4. Validate organization exists and resolve its identifier
	orgCheckCtx, orgCancel := context.WithTimeout(ctx, 5*time.Second)
	defer orgCancel()
	log.Info("Validating and resolving organization", "orgName", org)
	resolvedOrg, err := o2Client.ResolveOrgIdentifier(orgCheckCtx, org)
	if err != nil {
		// Check if it's a timeout or connection error
		if strings.Contains(err.Error(), "context deadline exceeded") ||
			strings.Contains(err.Error(), "connection refused") ||
			strings.Contains(err.Error(), "no such host") {
			log.Error(err, "Failed to connect to OpenObserve, skipping org validation", "org", org)
			// Use the org name as identifier fallback
			orgIdentifier = org
		} else {
			errors = append(errors, fmt.Sprintf("Organization '%s' not found or inaccessible: %v", org, err))
		}
	} else {
		orgIdentifier = resolvedOrg
	}

	// 6. Validate test configuration if enabled
	if function.Spec.Test != nil && function.Spec.Test.Enabled {
		if len(function.Spec.Test.Events) == 0 {
			errors = append(errors, "Test is enabled but no test events provided")
		} else {
			// Validate test events are valid JSON
			for i, rawEvent := range function.Spec.Test.Events {
				var event interface{}
				// RawExtension.Raw contains the JSON bytes
				if err := json.Unmarshal(rawEvent.Raw, &event); err != nil {
					// Try to parse as a JSON string if direct unmarshal fails
					var jsonStr string
					if strErr := json.Unmarshal(rawEvent.Raw, &jsonStr); strErr == nil {
						// It's a JSON string, try to parse the string content
						if err := json.Unmarshal([]byte(jsonStr), &event); err != nil {
							errors = append(errors, fmt.Sprintf("Test event at index %d contains invalid JSON string: %v", i, err))
						}
					} else {
						errors = append(errors, fmt.Sprintf("Test event at index %d is not valid JSON: %v", i, err))
					}
				}
			}

			// Actually test the function if no errors so far (including org resolution)
			// and if we have a valid orgIdentifier
			if len(errors) == 0 && orgIdentifier != "" {
				log.Info("Testing function before allowing creation", "functionName", function.Spec.Name, "numEvents", len(function.Spec.Test.Events))
				var testEvents []interface{}
				for _, rawEvent := range function.Spec.Test.Events {
					var event interface{}
					if err := json.Unmarshal(rawEvent.Raw, &event); err != nil {
						// Try as JSON string
						var jsonStr string
						if strErr := json.Unmarshal(rawEvent.Raw, &jsonStr); strErr == nil {
							_ = json.Unmarshal([]byte(jsonStr), &event)
						} else {
							log.Error(err, "Failed to unmarshal test event during test execution")
							continue
						}
					}
					testEvents = append(testEvents, event)
				}

				testResult, err := o2Client.TestFunctionWithType(ctx, orgIdentifier, function.Spec.Function, function.Spec.TransType, testEvents)
				if stderrors.Is(err, openobserve.ErrFunctionTestUnavailable) {
					// OpenObserve Cloud blocks the test API; the function is still stored, just untested.
					*warnings = append(*warnings, fmt.Sprintf("spec.test was not run: the OpenObserve server does not allow function test runs (%v)", err))
				} else if err != nil {
					// Don't fail on test errors if it's a connectivity issue
					if strings.Contains(err.Error(), "context deadline exceeded") ||
						strings.Contains(err.Error(), "connection refused") {
						log.Error(err, "Skipping function test due to connectivity issues")
					} else {
						// Test failed - provide detailed error message
						errors = append(errors, fmt.Sprintf("\n==== FUNCTION TEST FAILED ====\n"+
							"Function '%s' failed validation test.\n"+
							"Error: %v\n"+
							"The function must pass all tests before it can be created.\n"+
							"Please fix the function code and try again.\n"+
							"=============================", function.Spec.Name, err))
					}
				} else {
					// Test passed - log success
					log.Info("Function test passed successfully",
						"functionName", function.Spec.Name,
						"result", testResult)
				}
			} else if len(errors) == 0 && orgIdentifier == "" {
				errors = append(errors, "Cannot test function: organization identifier could not be resolved")
			}
		}
	}

	// 6. Validate parameters
	if function.Spec.NumArgs < 0 {
		errors = append(errors, "Number of arguments cannot be negative")
	}

	// 7. Validate transType
	if function.Spec.TransType < 0 {
		errors = append(errors, "Transformation type cannot be negative")
	}

	return errors
}

func (v *FunctionValidator) validateVRLSyntax(functionCode string) error {
	// Basic VRL syntax validation
	// Check for common VRL syntax patterns and errors

	// Check for balanced braces
	braceCount := 0
	for _, char := range functionCode {
		switch char {
		case '{':
			braceCount++
		case '}':
			braceCount--
		}
		if braceCount < 0 {
			return fmt.Errorf("unbalanced braces")
		}
	}
	if braceCount != 0 {
		return fmt.Errorf("unbalanced braces")
	}

	// Check for balanced parentheses
	parenCount := 0
	for _, char := range functionCode {
		switch char {
		case '(':
			parenCount++
		case ')':
			parenCount--
		}
		if parenCount < 0 {
			return fmt.Errorf("unbalanced parentheses")
		}
	}
	if parenCount != 0 {
		return fmt.Errorf("unbalanced parentheses")
	}

	// Check that function ends with a return value (usually ".")
	trimmed := strings.TrimSpace(functionCode)
	if trimmed == "" {
		return fmt.Errorf("function code cannot be empty")
	}

	// VRL functions should typically end with "." to return the modified event
	// or with a specific field assignment
	if !strings.HasSuffix(trimmed, ".") && !strings.Contains(trimmed, "=") {
		return fmt.Errorf("function should return a value (typically ends with '.')")
	}

	return nil
}

func (v *FunctionValidator) validateDeletion(ctx context.Context, function *o2operator.OpenObserveFunction) error {
	log := log.FromContext(ctx)

	// Never synced: nothing of ours exists in OpenObserve (the controller skips the external
	// delete too), and a same-named function there is not this resource's to protect
	if function.Status.OpenObserveFunctionID == "" {
		log.Info("Function was never synced to OpenObserve, allowing deletion", "function", function.Name)
		return nil
	}

	// Resolve config and create client
	config, err := v.resolveConfig(ctx, function)
	if err != nil {
		// If we can't resolve config during deletion, allow it
		// (better to clean up the resource)
		log.Error(err, "Failed to resolve config during deletion check, allowing deletion")
		return nil
	}

	o2Client, err := v.createClientFromConfig(ctx, config)
	if err != nil {
		log.Error(err, "Failed to create client during deletion check, allowing deletion")
		return nil
	}

	// Get organization
	org := function.Spec.Org
	if org == "" {
		org = config.Spec.Organization
	}
	if org == "" {
		org = "default"
	}

	// Resolve organization identifier with shorter timeout for deletion
	orgCheckCtx, orgCancel := context.WithTimeout(ctx, 2*time.Second)
	defer orgCancel()
	orgIdentifier, err := o2Client.ResolveOrgIdentifier(orgCheckCtx, org)
	if err != nil {
		// If we can't resolve org during deletion, allow it (better to clean up resources)
		if strings.Contains(err.Error(), "context deadline exceeded") ||
			strings.Contains(err.Error(), "connection refused") {
			log.V(1).Info("OpenObserve unreachable during deletion check, allowing deletion", "org", org, "error", err.Error())
		} else {
			log.Info("Failed to resolve org during deletion check, allowing deletion anyway", "org", org, "error", err.Error())
		}
		return nil
	}

	// Check for dependencies (other resources using this function), staying inside the
	// webhook's 10s timeout
	depCtx, depCancel := context.WithTimeout(ctx, 6*time.Second)
	defer depCancel()
	deps, err := o2Client.GetFunctionDependencies(depCtx, orgIdentifier, function.Spec.Name)
	if err != nil {
		// If we can't check dependencies, check if function exists in OpenObserve
		_, getErr := o2Client.GetFunctionByName(depCtx, orgIdentifier, function.Spec.Name)
		if getErr != nil {
			if strings.Contains(getErr.Error(), "not found") {
				// Function doesn't exist in OpenObserve, allow deletion
				log.Info("Function not found in OpenObserve, allowing deletion", "function", function.Spec.Name)
				return nil
			}
			// Can't determine state, be conservative and block deletion
			return fmt.Errorf("cannot verify function state in OpenObserve: %v. Please check OpenObserve directly", err)
		}
		// Function exists but we can't check dependencies, warn but allow
		log.Error(err, "Failed to check dependencies but function exists, proceeding with caution")
	}

	if len(deps) > 0 {
		depNames := make([]string, len(deps))
		for i, dep := range deps {
			depNames[i] = dep.Name
		}
		return fmt.Errorf("cannot delete function: it is currently used by %d dependencies: %v", len(deps), depNames)
	}

	// Log that validation passed
	log.Info("Function deletion validation passed", "function", function.Spec.Name, "org", org, "orgIdentifier", orgIdentifier)
	return nil
}

func (v *FunctionValidator) resolveConfig(ctx context.Context, function *o2operator.OpenObserveFunction) (*o2operator.OpenObserveConfig, error) {
	return configref.Get(ctx, v.Client, function.Spec.ConfigRef, function.Namespace)
}

func (v *FunctionValidator) createClientFromConfig(ctx context.Context, config *o2operator.OpenObserveConfig) (*openobserve.Client, error) {
	return configref.NewClient(ctx, v.Client, config)
}

// InjectDecoder injects the decoder
func (v *FunctionValidator) InjectDecoder(d admission.Decoder) error {
	v.decoder = d
	return nil
}
