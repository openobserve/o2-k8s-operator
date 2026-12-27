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

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

var timeRangeOffsetPattern = regexp.MustCompile(`^[0-9]+(m|h|d)$`)

// legacyConditionKeys mark the old UI conditions shape, which matches no shape the server accepts.
var legacyConditionKeys = []string{"label", "items", "groupId"}

// AlertValidator validates OpenObserveAlert resources
type AlertValidator struct {
	Client  client.Client
	decoder admission.Decoder
}

// Handle validates the OpenObserveAlert
func (v *AlertValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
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
		// For DELETE operations, we don't need to decode the object
		// since DELETE requests don't have a body
		// Just allow the deletion
		return admission.Allowed("")

	case "CONNECT":
		// Skip validation for CONNECT (used by kubectl proxy)
		return admission.Allowed("")
	}

	// For CREATE and UPDATE operations, decode the alert
	alert := &o2operator.OpenObserveAlert{}
	err := v.decoder.Decode(req, alert)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}

	// Skip validation if the resource is being deleted (finalizer removal)
	if !alert.DeletionTimestamp.IsZero() {
		log.Info("Skipping validation for resource being deleted",
			"alert", alert.Name,
			"deletionTimestamp", alert.DeletionTimestamp)
		return admission.Allowed("")
	}

	// Perform comprehensive validation
	log.Info("Starting comprehensive alert validation",
		"alert", alert.Name,
		"operation", req.Operation)

	// Resolve the OpenObserveConfig
	config, err := v.resolveConfig(ctx, alert)
	if err != nil {
		log.Error(err, "Failed to resolve OpenObserveConfig")
		// Deny if config cannot be resolved
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}

	// Create OpenObserve client
	o2Client, err := v.createClientFromConfig(ctx, config)
	if err != nil {
		log.Error(err, "Failed to create OpenObserve client")
		return admission.Denied(fmt.Sprintf("Failed to connect to OpenObserve: %v", err))
	}
	// Calls that take no context then end with the review's budget instead of the 30s HTTP timeout.
	o2Client = o2Client.WithContext(ctx)

	// Get organization from alert spec or config
	org := alert.Spec.Org
	if org == "" {
		org = config.Spec.Organization
	}
	if org == "" {
		org = "default"
	}

	var old *o2operator.OpenObserveAlert
	if req.Operation == "UPDATE" {
		old = &o2operator.OpenObserveAlert{}
		if err := v.decoder.DecodeRaw(req.OldObject, old); err != nil {
			old = nil
		}
	}

	// Perform all validations
	warnings := alertWarnings(alert)
	validationErrors := v.performComprehensiveValidation(ctx, alert, old, o2Client, org, &warnings)

	if len(validationErrors) > 0 {
		errMsg := fmt.Sprintf("Validation failed:\n%s", strings.Join(validationErrors, "\n"))
		log.Info("Denying alert due to validation errors",
			"alert", alert.Name,
			"errors", validationErrors)
		return admission.Denied(errMsg).WithWarnings(warnings...)
	}

	log.Info("All validations passed successfully", "alert", alert.Name)
	return admission.Allowed("").WithWarnings(warnings...)
}

// alertWarnings lists deprecated or ignored settings that the operator still accepts
func alertWarnings(alert *o2operator.OpenObserveAlert) []string {
	var warnings []string
	if alert.Spec.Deduplication != nil {
		warnings = append(warnings, "spec.deduplication is deprecated: OpenObserve ignores per-alert deduplication; "+
			"use the organization's alert deduplication (semantic groups) in OpenObserve instead")
	}
	if alert.Spec.RowTemplateType == "json" {
		warnings = append(warnings, `spec.rowTemplateType "json" is deprecated; it is sent as "Json"`)
	}
	qc := alert.Spec.QueryCondition
	ruleMode := qc.PromQLRuleMode != nil && *qc.PromQLRuleMode
	if qc.Type == "promql" && qc.PromQLCondition == nil && !ruleMode {
		warnings = append(warnings, "spec.queryCondition.promqlCondition is not set: triggerCondition.operator and "+
			"threshold are sent as the PromQL value comparison; set promqlCondition to make this explicit")
	}
	return append(warnings, TriggerScheduleWarnings("spec.triggerCondition", &alert.Spec.TriggerCondition)...)
}

func (v *AlertValidator) resolveConfig(ctx context.Context, alert *o2operator.OpenObserveAlert) (*o2operator.OpenObserveConfig, error) {
	return configref.Get(ctx, v.Client, alert.Spec.ConfigRef, alert.Namespace)
}

func (v *AlertValidator) createClientFromConfig(ctx context.Context, config *o2operator.OpenObserveConfig) (*openobserve.Client, error) {
	return configref.NewClient(ctx, v.Client, config)
}

// performComprehensiveValidation validates the alert; old is the stored alert on an update, whose unchanged queries are not checked again
func (v *AlertValidator) performComprehensiveValidation(ctx context.Context, alert, old *o2operator.OpenObserveAlert, o2Client *openobserve.Client, org string, warnings *[]string) []string {
	var errors []string
	validator := &ValidationUtils{}
	apiValidator := &APIValidator{}

	// 0. Validate and resolve the organization to its identifier
	orgCheckCtx, orgCancel := context.WithTimeout(ctx, 3*time.Second)
	defer orgCancel()

	log.FromContext(ctx).Info("Validating and resolving organization", "orgName", org)

	orgIdentifier, err := o2Client.ResolveOrgIdentifier(orgCheckCtx, org)
	if err != nil {
		log.FromContext(ctx).Info("Could not resolve organization", "error", err)
		// Organization doesn't exist or couldn't be resolved
		errors = append(errors, fmt.Sprintf("Organization error: %v", err))
		// Return early if org doesn't exist - no point checking other resources
		return errors
	}

	log.FromContext(ctx).Info("Organization resolved", "orgName", org, "orgIdentifier", orgIdentifier)
	// Use the resolved identifier for subsequent API calls
	org = orgIdentifier

	// 1. Validate that the alert will produce a valid API payload
	// This catches structural issues that would cause API errors
	if err := apiValidator.ValidateAlertAPIPayload(alert); err != nil {
		errors = append(errors, err.Error())
		// Return early if API payload is invalid - no point continuing
		return errors
	}

	// 1a. Optional settings the server refuses in combination
	errors = append(errors, alertSettingsErrors(alert, alert.Status.OpenObserveID == "")...)

	// 2. Validate Alert Name
	if err := validator.ValidateAlertName(alert.Spec.Name); err != nil {
		errors = append(errors, fmt.Sprintf("Invalid alert name: %v", err))
	}

	// 3. Validate Description
	if err := validator.ValidateDescription(alert.Spec.Description); err != nil {
		errors = append(errors, fmt.Sprintf("Invalid description: %v", err))
	}

	// 4. Validate Stream Exists
	// Skip stream validation if SKIP_STREAM_VALIDATION env var is set
	skipStreamValidation := os.Getenv("SKIP_STREAM_VALIDATION") == "true"
	if !skipStreamValidation && alert.Spec.StreamName != "" {
		stream, err := o2Client.GetStream(org, alert.Spec.StreamName, alert.Spec.StreamType)
		if err != nil {
			// Log the error and treat as warning - API might have issues
			log.FromContext(ctx).Info("Warning: Failed to validate stream existence",
				"stream", alert.Spec.StreamName,
				"error", err)
			// Don't block on API errors, let the controller handle it
		} else if stream == nil {
			// Stream definitely doesn't exist - block creation
			errors = append(errors, fmt.Sprintf("Stream '%s' of type '%s' does not exist in OpenObserve",
				alert.Spec.StreamName, alert.Spec.StreamType))
		}
	}

	// 5. Validate Stream Type
	if err := validator.ValidateStreamType(alert.Spec.StreamType); err != nil {
		errors = append(errors, err.Error())
	}

	// 6. Validate Query Type
	if err := validator.ValidateQueryType(alert.Spec.QueryCondition.Type); err != nil {
		errors = append(errors, err.Error())
	}

	// 6a. Comprehensive validation for Real-time alerts
	if alert.Spec.IsRealTime {
		// Real-time alerts must use "custom" query type
		if alert.Spec.QueryCondition.Type != "custom" {
			errors = append(errors, fmt.Sprintf("Real-time alerts must use 'custom' query type, got '%s'", alert.Spec.QueryCondition.Type))
		}

		// Real-time alerts cannot have aggregation
		if alert.Spec.QueryCondition.Aggregation != nil {
			errors = append(errors, "Real-time alerts cannot have aggregation (must be null)")
		}

		// Real-time alerts cannot have SQL
		if alert.Spec.QueryCondition.SQL != "" {
			errors = append(errors, "Real-time alerts cannot have SQL query (must be null or empty)")
		}

		// Real-time alerts cannot have VRL function
		if alert.Spec.QueryCondition.VRLFunction != "" {
			errors = append(errors, "Real-time alerts cannot have VRL function (must be null or empty)")
		}

		// Real-time alerts cannot have PromQL
		if alert.Spec.QueryCondition.PromQL != "" {
			errors = append(errors, "Real-time alerts cannot have PromQL query (must be null or empty)")
		}

		// Real-time alerts cannot have promqlCondition
		if alert.Spec.QueryCondition.PromQLCondition != nil {
			errors = append(errors, "Real-time alerts cannot have promqlCondition (must be null)")
		}

		// Real-time alerts cannot have multiTimeRange
		if len(alert.Spec.QueryCondition.MultiTimeRange) > 0 {
			errors = append(errors, "Real-time alerts cannot have multiTimeRange (must be null or empty)")
		}

		// Real-time alerts: conditions can be null or have value (no validation needed)

		// Real-time alerts cannot have deduplication
		if alert.Spec.Deduplication != nil && alert.Spec.Deduplication.Enabled {
			errors = append(errors, "Real-time alerts cannot have deduplication enabled")
		}
	}

	// 6c. Validate Aggregation structure when present
	if alert.Spec.QueryCondition.Aggregation != nil && !alert.Spec.IsRealTime {
		agg := alert.Spec.QueryCondition.Aggregation

		// Validate aggregation function
		if agg.Function != "" {
			validFunctions := []string{"count", "sum", "avg", "min", "max"}
			isValid := false
			for _, f := range validFunctions {
				if agg.Function == f {
					isValid = true
					break
				}
			}
			if !isValid {
				errors = append(errors, fmt.Sprintf("Invalid aggregation function '%s'. Must be one of: count, sum, avg, min, max", agg.Function))
			}
		}

		// Recommend having clause for aggregation with function
		if agg.Function != "" && agg.Having == nil {
			// This is a warning, not an error - aggregation can work without having
			// But it's recommended to have it for filtering aggregated results
			log.FromContext(ctx).Info("Aggregation with function but no 'having' clause", "alert", alert.Name)
		}

		// Validate having clause if present
		if agg.Having != nil {
			if agg.Having.Column == "" {
				errors = append(errors, "Aggregation having clause must specify a column")
			}

			// For count function, column should typically be _count
			if agg.Function == "count" && agg.Having.Column != "_count" && agg.Having.Column != "count" {
				log.FromContext(ctx).Info("Count aggregation typically uses '_count' as the having column",
					"alert", alert.Name,
					"column", agg.Having.Column)
			}

			// Validate operator
			validOps := []string{"=", "!=", ">", ">=", "<", "<="}
			isValidOp := false
			for _, op := range validOps {
				if agg.Having.Operator == op {
					isValidOp = true
					break
				}
			}
			if !isValidOp && agg.Having.Operator != "" {
				errors = append(errors, fmt.Sprintf("Invalid having operator '%s'. Must be one of: =, !=, >, >=, <, <=", agg.Having.Operator))
			}
		}
	}

	// 7. Validate SQL Query syntax (if SQL is provided and type is sql)
	if alert.Spec.QueryCondition.Type == "sql" && alert.Spec.QueryCondition.SQL != "" {
		if err := validator.ValidateSQL(alert.Spec.QueryCondition.SQL); err != nil {
			errors = append(errors, fmt.Sprintf("Invalid SQL query: %v", err))
		}
	}

	// 8. Validate PromQL Query syntax (if PromQL is provided and type is promql)
	if alert.Spec.QueryCondition.Type == "promql" && alert.Spec.QueryCondition.PromQL != "" {
		if err := validator.ValidatePromQL(alert.Spec.QueryCondition.PromQL); err != nil {
			errors = append(errors, fmt.Sprintf("Invalid PromQL expression: %v", err))
		}
	}

	// 8a. Comprehensive validation based on query type (skip if real-time as it has its own validation)
	// Real-time alerts have already been validated above, but we still check for consistency
	switch alert.Spec.QueryCondition.Type {
	case "custom":
		// For custom type (non-realtime):
		// - aggregation, conditions, and multiTimeRange are allowed
		// - sql should be null or ""
		// - vrlFunction should be null or ""
		// - promql should be null or ""
		// - promqlCondition should be null or ""

		// Skip these checks for real-time alerts as they have their own stricter validation
		if !alert.Spec.IsRealTime {
			if alert.Spec.QueryCondition.SQL != "" {
				errors = append(errors, "For custom query type, 'sql' field must be empty")
			}
			if alert.Spec.QueryCondition.VRLFunction != "" {
				errors = append(errors, "For custom query type, 'vrlFunction' field must be empty")
			}
			if alert.Spec.QueryCondition.PromQL != "" {
				errors = append(errors, "For custom query type, 'promql' field must be empty")
			}

			// Custom type should not have promqlCondition
			if alert.Spec.QueryCondition.PromQLCondition != nil {
				errors = append(errors, "For custom query type, 'promqlCondition' field must be null")
			}
		}

		// Custom type can have aggregation and conditions (they're allowed)
		// Mandatory conditions validation is commented out as requested
		/*
			if alert.Spec.QueryCondition.Conditions == nil {
				// Check if multiTimeRange is also not specified
				if alert.Spec.QueryCondition.MultiTimeRange == nil || len(alert.Spec.QueryCondition.MultiTimeRange) == 0 {
					errors = append(errors, "Custom alerts must have 'conditions' field defined (or multiTimeRange for multi-time comparisons)")
				}
			}
		*/

	case "sql":
		// For SQL type:
		// - aggregation and conditions should be null or ""
		// - sql cannot be null or ""
		// - vrlFunction can have value or be null/""
		// - promql should be null or ""
		// - promqlCondition should be null or ""

		if strings.TrimSpace(alert.Spec.QueryCondition.SQL) == "" {
			errors = append(errors, "For SQL query type, 'sql' field cannot be empty")
		}
		if alert.Spec.QueryCondition.PromQL != "" {
			errors = append(errors, "For SQL query type, 'promql' field must be empty")
		}

		// SQL type should not have conditions
		if alert.Spec.QueryCondition.Conditions != nil {
			var conditionsData interface{}
			if err := json.Unmarshal(alert.Spec.QueryCondition.Conditions.Raw, &conditionsData); err == nil {
				if conditionsData != nil {
					if condMap, ok := conditionsData.(map[string]interface{}); ok && len(condMap) > 0 {
						errors = append(errors, "For SQL query type, 'conditions' field must be null or empty")
					}
				}
			}
		}

		// SQL type should not have aggregation
		if alert.Spec.QueryCondition.Aggregation != nil {
			errors = append(errors, "For SQL query type, 'aggregation' field must be null")
		}

		// SQL type should not have promqlCondition
		if alert.Spec.QueryCondition.PromQLCondition != nil {
			errors = append(errors, "For SQL query type, 'promqlCondition' field must be null")
		}

		// SQL type can now have multiTimeRange (null, [], or values with offsets)
		// This allows SQL queries to compare results across different time ranges
		// Examples: null, [], or [{offset: "30m"}, {offset: "1h"}, {offset: "1d"}]
		// Commented out restriction - multiTimeRange is now allowed for SQL type
		// if len(alert.Spec.QueryCondition.MultiTimeRange) > 0 {
		// 	errors = append(errors, "For SQL query type, 'multiTimeRange' field must be null or empty")
		// }

		// vrlFunction is allowed for SQL type (can be null or have value)

	case "promql":
		// For PromQL type:
		// - aggregation and conditions should be null or ""
		// - sql should be null or ""
		// - vrlFunction should be null or ""
		// - promql cannot be null or ""
		// - promqlCondition can have value (for threshold conditions)

		if strings.TrimSpace(alert.Spec.QueryCondition.PromQL) == "" {
			errors = append(errors, "For PromQL query type, 'promql' field cannot be empty")
		}
		if alert.Spec.QueryCondition.SQL != "" {
			errors = append(errors, "For PromQL query type, 'sql' field must be empty")
		}
		if alert.Spec.QueryCondition.VRLFunction != "" {
			errors = append(errors, "For PromQL query type, 'vrlFunction' field must be empty")
		}

		// PromQL type should not have conditions
		if alert.Spec.QueryCondition.Conditions != nil {
			var conditionsData interface{}
			if err := json.Unmarshal(alert.Spec.QueryCondition.Conditions.Raw, &conditionsData); err == nil {
				if conditionsData != nil {
					if condMap, ok := conditionsData.(map[string]interface{}); ok && len(condMap) > 0 {
						errors = append(errors, "For PromQL query type, 'conditions' field must be null or empty")
					}
				}
			}
		}

		// PromQL type should not have aggregation
		if alert.Spec.QueryCondition.Aggregation != nil {
			errors = append(errors, "For PromQL query type, 'aggregation' field must be null")
		}

		// PromQL type should not have multiTimeRange
		if len(alert.Spec.QueryCondition.MultiTimeRange) > 0 {
			errors = append(errors, "For PromQL query type, 'multiTimeRange' field must be null or empty")
		}

		// Validate promqlCondition structure if provided
		if alert.Spec.QueryCondition.PromQLCondition != nil {
			var promqlCond map[string]interface{}
			if err := json.Unmarshal(alert.Spec.QueryCondition.PromQLCondition.Raw, &promqlCond); err == nil {
				// Validate required fields
				if _, hasColumn := promqlCond["column"]; !hasColumn {
					errors = append(errors, "For PromQL query type, 'promqlCondition.column' is required")
				}
				if _, hasOperator := promqlCond["operator"]; !hasOperator {
					errors = append(errors, "For PromQL query type, 'promqlCondition.operator' is required")
				}
				if _, hasValue := promqlCond["value"]; !hasValue {
					errors = append(errors, "For PromQL query type, 'promqlCondition.value' is required")
				}
			}
		}

		// PromQL is only valid for metrics stream type
		if alert.Spec.StreamType != "metrics" {
			errors = append(errors, "PromQL query type is only available for metrics stream type")
		}
	}

	// 8c. Reject the old {label, items} UI conditions shape for custom type
	if alert.Spec.QueryCondition.Conditions != nil && alert.Spec.QueryCondition.Type == "custom" {
		var conditionsData map[string]interface{}
		if err := json.Unmarshal(alert.Spec.QueryCondition.Conditions.Raw, &conditionsData); err == nil {
			for _, key := range legacyConditionKeys {
				if _, ok := conditionsData[key]; ok {
					errors = append(errors, "Conditions use the old {label, items} shape, which OpenObserve rejects; "+
						"use a v1 tree such as {and: [{column, operator, value}]} or v2 {version: 2, conditions: {...}}")
					break
				}
			}
		}
	}

	// 8d. Validate multiTimeRange and conditions mutual exclusivity
	if len(alert.Spec.QueryCondition.MultiTimeRange) > 0 {
		// When multiTimeRange is specified, conditions should be null
		if alert.Spec.QueryCondition.Conditions != nil {
			var conditionsData interface{}
			if err := json.Unmarshal(alert.Spec.QueryCondition.Conditions.Raw, &conditionsData); err == nil {
				// Check if conditions is not null and not an empty object
				if conditionsData != nil {
					if condMap, ok := conditionsData.(map[string]interface{}); !ok || len(condMap) > 0 {
						errors = append(errors, "When multiTimeRange is specified, conditions must be null or empty")
					}
				}
			}
		}

		// Validate each multiTimeRange entry
		for i, tr := range alert.Spec.QueryCondition.MultiTimeRange {
			if tr.Offset == "" {
				errors = append(errors, fmt.Sprintf("MultiTimeRange[%d] offset cannot be empty", i))
			} else {
				// Validate offset format (should be like "30m", "1h", "1d")
				if !timeRangeOffsetPattern.MatchString(tr.Offset) {
					errors = append(errors, fmt.Sprintf("MultiTimeRange[%d] offset '%s' invalid format. Must be like '30m', '1h', or '1d'", i, tr.Offset))
				}
			}
		}
	}

	// 9. Validate Trigger Conditions
	tc := alert.Spec.TriggerCondition

	// Validate frequency
	if tc.Frequency < 1 || tc.Frequency > 1440 {
		errors = append(errors, fmt.Sprintf("Frequency must be between 1 and 1440, got %d", tc.Frequency))
	}

	// Validate frequency type
	if tc.FrequencyType != "" {
		if err := validator.ValidateFrequencyType(tc.FrequencyType); err != nil {
			errors = append(errors, err.Error())
		}
	}
	errors = append(errors, TriggerScheduleErrors("spec.triggerCondition", &tc)...)

	// Validate operator; an slo alert compares in sloCondition and has none here
	if alert.Spec.QueryCondition.Type != "slo" {
		if err := validator.ValidateOperator(tc.Operator); err != nil {
			errors = append(errors, err.Error())
		}
	}

	// Validate silence period
	if tc.Silence > 10080 { // 1 week in minutes
		errors = append(errors, fmt.Sprintf("Silence period cannot exceed 10080 minutes (1 week), got %d", tc.Silence))
	}

	// Validate timezone
	if tc.Timezone != "" && !validator.IsValidTimezone(tc.Timezone) {
		errors = append(errors, fmt.Sprintf("Invalid timezone: %s", tc.Timezone))
	}

	// Validate cron expression
	if tc.Cron != "" {
		if err := validator.ValidateCron(tc.Cron); err != nil {
			errors = append(errors, fmt.Sprintf("Invalid cron expression: %v", err))
		}
	}

	// 10. Validate Destinations (Critical)
	if len(alert.Spec.Destinations) == 0 {
		errors = append(errors, "At least one destination is required")
	} else if len(alert.Spec.Destinations) > 10 {
		errors = append(errors, fmt.Sprintf("Maximum 10 destinations allowed, got %d", len(alert.Spec.Destinations)))
	} else {
		// Check if destinations exist
		missingDestinations, err := o2Client.ValidateDestinations(org, alert.Spec.Destinations)
		if err != nil {
			errors = append(errors, fmt.Sprintf("Failed to validate destinations: %v", err))
		} else if len(missingDestinations) > 0 {
			errors = append(errors, fmt.Sprintf("Destinations do not exist in OpenObserve: %v", missingDestinations))
		}
	}

	// 11. Validate Row Template
	if alert.Spec.RowTemplate != "" {
		fields := validator.ExtractTemplateFields(alert.Spec.RowTemplate)
		if len(fields) > 0 {
			// For complex validation, we'd need to parse the query to get result fields
			// For now, just check template syntax
			if strings.Count(alert.Spec.RowTemplate, "{") != strings.Count(alert.Spec.RowTemplate, "}") {
				errors = append(errors, "Invalid row template: unbalanced curly braces")
			}
		}
	}

	// 12. Validate Context Attributes
	if alert.Spec.ContextAttributes != nil {
		for i, attr := range alert.Spec.ContextAttributes {
			if attr.Name == "" {
				errors = append(errors, fmt.Sprintf("Context attribute [%d] name cannot be empty", i))
			}
			if attr.Value == "" {
				errors = append(errors, fmt.Sprintf("Context attribute [%d] value cannot be empty", i))
			}
			if attr.Key == "" {
				errors = append(errors, fmt.Sprintf("Context attribute [%d] key cannot be empty", i))
			}
		}
	}

	// 12a. Validate Deduplication
	if alert.Spec.Deduplication != nil {
		if alert.Spec.Deduplication.Enabled {
			if len(alert.Spec.Deduplication.FingerprintFields) == 0 {
				errors = append(errors, "Deduplication requires at least one fingerprint field when enabled")
			}
			// If time window is not provided, it will use the alert period
			if alert.Spec.Deduplication.TimeWindowMinutes != nil && *alert.Spec.Deduplication.TimeWindowMinutes <= 0 {
				errors = append(errors, "Deduplication time window must be greater than 0")
			}
		}
	}

	// 13. Validate Folder (if specified)
	// Note: Folder validation is skipped at webhook level since the operator
	// now handles folder creation automatically when folderName is specified

	// Check if period makes sense with frequency
	if tc.Period > 0 && tc.Period > 1440 { // More than 24 hours
		errors = append(errors, fmt.Sprintf("Period cannot exceed 1440 minutes (24 hours), got %d", tc.Period))
	}

	// 14. Ask the server whether the query is valid, only once everything else is; it parses and runs no search
	if len(errors) == 0 {
		var baseline []serverQuery
		if old != nil {
			baseline = queryBaseline(alertQueries(old), old.Spec.ConfigRef, alert.Spec.ConfigRef, old.Spec.Org, alert.Spec.Org)
		}
		queryErrs, queryWarnings := checkQueries(ctx, o2Client, org, alertQueries(alert), baseline)
		errors = append(errors, queryErrs...)
		*warnings = append(*warnings, queryWarnings...)
	}

	// 15. Check for duplicate alert names (optional - can be slow)
	/*
		existingAlerts, err := o2Client.ListAlerts(org)
		if err == nil && existingAlerts != nil {
			for _, existing := range existingAlerts.List {
				if existing.Name == alert.Spec.Name && existing.AlertID != alert.Status.OpenObserveID {
					errors = append(errors, fmt.Sprintf("Alert with name '%s' already exists in OpenObserve", alert.Spec.Name))
					break
				}
			}
		}
	*/

	return errors
}

// InjectDecoder injects the decoder
func (v *AlertValidator) InjectDecoder(d admission.Decoder) error {
	v.decoder = d
	return nil
}
