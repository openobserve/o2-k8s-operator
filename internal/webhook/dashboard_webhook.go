package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
)

// DashboardValidator validates OpenObserveDashboard resources
type DashboardValidator struct {
	Client  client.Client
	decoder admission.Decoder
}

// Handle validates the OpenObserveDashboard
func (v *DashboardValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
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
		// For DELETE operations, allow deletion
		return admission.Allowed("")

	case "CONNECT":
		// Skip validation for CONNECT (used by kubectl proxy)
		return admission.Allowed("")

	case "UPDATE":
		// For UPDATE operations, check if only status is being updated
		oldDashboard := &o2operator.OpenObserveDashboard{}
		newDashboard := &o2operator.OpenObserveDashboard{}

		if err := v.decoder.DecodeRaw(req.OldObject, oldDashboard); err == nil {
			if err := v.decoder.Decode(req, newDashboard); err == nil {
				// If only status or metadata changed, skip validation
				if dashboardSpecsEqual(oldDashboard, newDashboard) {
					// Specs are the same, likely just a status update
					log.V(1).Info("Skipping validation for status/metadata update",
						"dashboard", newDashboard.Name)
					return admission.Allowed("")
				}
			}
		}
		// Fall through to full validation for actual spec changes
	}

	// For CREATE and UPDATE operations, decode the dashboard
	dashboard := &o2operator.OpenObserveDashboard{}
	err := v.decoder.Decode(req, dashboard)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}

	// Skip validation if the resource is being deleted (finalizer removal)
	if !dashboard.DeletionTimestamp.IsZero() {
		log.Info("Skipping validation for resource being deleted",
			"dashboard", dashboard.Name,
			"deletionTimestamp", dashboard.DeletionTimestamp)
		return admission.Allowed("")
	}

	// Perform comprehensive validation
	log.Info("Starting comprehensive dashboard validation",
		"dashboard", dashboard.Name,
		"operation", req.Operation)

	// Validate the dashboard
	if err := v.validateDashboard(ctx, dashboard); err != nil {
		log.Error(err, "Dashboard validation failed", "dashboard", dashboard.Name)
		return admission.Denied(err.Error())
	}

	return admission.Allowed("")
}

// validateDashboard performs comprehensive validation of the dashboard
func (v *DashboardValidator) validateDashboard(ctx context.Context, dashboard *o2operator.OpenObserveDashboard) error {
	// Validate required fields
	if dashboard.Spec.Title == "" {
		return fmt.Errorf("dashboard title is required")
	}

	// Validate dashboard JSON structure
	if len(dashboard.Spec.Dashboard.Raw) == 0 {
		return fmt.Errorf("dashboard definition is required")
	}

	// Validate that the dashboard JSON is valid
	var dashboardData map[string]interface{}
	if err := json.Unmarshal(dashboard.Spec.Dashboard.Raw, &dashboardData); err != nil {
		return fmt.Errorf("dashboard definition must be valid JSON: %w", err)
	}

	// Validate variables if present
	if variables, ok := dashboardData["variables"]; ok {
		varsMap, ok := variables.(map[string]interface{})
		if !ok {
			return fmt.Errorf("variables must be an object")
		}

		// Check if variables.list exists
		if varList, hasList := varsMap["list"]; hasList {
			varArray, ok := varList.([]interface{})
			if !ok {
				return fmt.Errorf("variables.list must be an array")
			}

			// Validate each variable
			for i, v := range varArray {
				varMap, ok := v.(map[string]interface{})
				if !ok {
					return fmt.Errorf("variable %d must be an object", i)
				}

				// Check required fields
				varType, hasType := varMap["type"].(string)
				if !hasType {
					return fmt.Errorf("variable %d missing required field 'type'", i)
				}

				if _, hasName := varMap["name"]; !hasName {
					return fmt.Errorf("variable %d missing required field 'name'", i)
				}

				// For query_values type, validate query_data exists and has required fields
				if varType == "query_values" {
					queryData, hasQueryData := varMap["query_data"]
					if !hasQueryData || queryData == nil {
						return fmt.Errorf("variable %d (type: query_values) missing required 'query_data' - query_values variables must specify stream, field, and stream_type", i)
					}

					qd, ok := queryData.(map[string]interface{})
					if !ok {
						return fmt.Errorf("variable %d: query_data must be an object", i)
					}

					// Validate required query_data fields
					requiredQDFields := []string{"stream", "field", "stream_type"}
					for _, field := range requiredQDFields {
						if _, hasField := qd[field]; !hasField {
							return fmt.Errorf("variable %d: query_data missing required field '%s' - query_values variables need stream, field, and stream_type", i, field)
						}
					}
				}
			}
		}
	}

	// Validate that at least one tab exists
	if tabs, ok := dashboardData["tabs"]; ok && tabs != nil {
		tabsArray, ok := tabs.([]interface{})
		if !ok {
			return fmt.Errorf("dashboard tabs must be an array")
		}
		if len(tabsArray) == 0 {
			return fmt.Errorf("dashboard must have at least one tab")
		}

		// Validate each tab has required fields
		for i, tab := range tabsArray {
			tabMap, ok := tab.(map[string]interface{})
			if !ok {
				return fmt.Errorf("tab %d must be an object", i)
			}
			if _, hasTabId := tabMap["tabId"]; !hasTabId {
				return fmt.Errorf("tab %d missing required field 'tabId'", i)
			}
			if _, hasName := tabMap["name"]; !hasName {
				return fmt.Errorf("tab %d missing required field 'name'", i)
			}

			// Validate panels in each tab
			if panels, hasPanels := tabMap["panels"]; hasPanels {
				panelsArray, ok := panels.([]interface{})
				if !ok {
					return fmt.Errorf("tab %d: panels must be an array", i)
				}

				// Validate each panel
				for j, panel := range panelsArray {
					panelMap, ok := panel.(map[string]interface{})
					if !ok {
						return fmt.Errorf("tab %d, panel %d must be an object", i, j)
					}

					// Validate required panel fields
					requiredPanelFields := []string{"id", "type", "title", "description", "config", "queryType", "queries", "layout", "htmlContent", "markdownContent", "customChartContent"}
					for _, field := range requiredPanelFields {
						if _, hasField := panelMap[field]; !hasField {
							return fmt.Errorf("tab %d, panel %d missing required field '%s' - all panels must have: id, type, title, description, config, queryType, queries, layout, htmlContent, markdownContent, customChartContent", i, j, field)
						}
					}

					// Validate queries field
					if queries, hasQueries := panelMap["queries"]; hasQueries {
						queriesArray, ok := queries.([]interface{})
						if !ok {
							return fmt.Errorf("tab %d, panel %d: queries must be an array", i, j)
						}

						// Validate each query
						for k, query := range queriesArray {
							queryMap, ok := query.(map[string]interface{})
							if !ok {
								return fmt.Errorf("tab %d, panel %d, query %d must be an object", i, j, k)
							}

							// Validate required query-level fields
							requiredQueryTopFields := []string{"fields", "config", "joins"}
							for _, field := range requiredQueryTopFields {
								if _, hasField := queryMap[field]; !hasField {
									return fmt.Errorf("tab %d, panel %d, query %d missing required field '%s' - each query must have: fields, config, joins", i, j, k, field)
								}
							}

							// Validate fields structure
							fields, ok := queryMap["fields"].(map[string]interface{})
							if !ok {
								return fmt.Errorf("tab %d, panel %d, query %d: 'fields' must be an object", i, j, k)
							}

							// Validate required fields in fields object
							requiredFieldsInFields := []string{"stream", "stream_type", "x", "y", "z", "breakdown", "filter"}
							for _, field := range requiredFieldsInFields {
								if _, hasField := fields[field]; !hasField {
									return fmt.Errorf("tab %d, panel %d, query %d: fields object missing required field '%s'", i, j, k, field)
								}
							}
						}
					}
				}
			}
		}
	} else {
		return fmt.Errorf("dashboard must have at least one tab")
	}

	// Resolve and validate the OpenObserveConfig
	config, err := v.resolveConfig(ctx, dashboard)
	if err != nil {
		return fmt.Errorf("failed to resolve OpenObserveConfig: %w", err)
	}

	// Check if config is ready
	readyCondition := meta.FindStatusCondition(config.Status.Conditions, "Ready")
	if readyCondition == nil || readyCondition.Status != metav1.ConditionTrue {
		return fmt.Errorf("OpenObserveConfig '%s' is not ready - ensure the config is validated and ready before creating dashboards", config.Name)
	}

	return nil
}

// resolveConfig resolves the OpenObserveConfig referenced by the dashboard
func (v *DashboardValidator) resolveConfig(ctx context.Context, dashboard *o2operator.OpenObserveDashboard) (*o2operator.OpenObserveConfig, error) {
	config, err := configref.Get(ctx, v.Client, dashboard.Spec.ConfigRef, dashboard.Namespace)
	if err != nil {
		return nil, err
	}
	if _, err := configref.ReadCredentials(ctx, v.Client, config); err != nil {
		return nil, err
	}
	return config, nil
}

// dashboardSpecsEqual compares two dashboard specs for equality
func dashboardSpecsEqual(old, new *o2operator.OpenObserveDashboard) bool {
	// Compare basic fields
	if old.Spec.Title != new.Spec.Title {
		return false
	}
	if old.Spec.Description != new.Spec.Description {
		return false
	}
	if old.Spec.Org != new.Spec.Org {
		return false
	}
	if old.Spec.FolderName != new.Spec.FolderName {
		return false
	}
	// A flip to Enforce is validated again, as the server may have changed while the dashboard was a DryRun plan.
	if old.Spec.ManagementPolicy != new.Spec.ManagementPolicy {
		return false
	}

	// Compare configRef
	if old.Spec.ConfigRef.Name != new.Spec.ConfigRef.Name {
		return false
	}
	if old.Spec.ConfigRef.Namespace != new.Spec.ConfigRef.Namespace {
		return false
	}

	// Compare dashboard JSON (raw bytes)
	if !bytesEqual(old.Spec.Dashboard.Raw, new.Spec.Dashboard.Raw) {
		return false
	}

	return true
}

// bytesEqual compares two byte slices for equality
func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// InjectDecoder injects the decoder
func (v *DashboardValidator) InjectDecoder(d admission.Decoder) error {
	v.decoder = d
	return nil
}
