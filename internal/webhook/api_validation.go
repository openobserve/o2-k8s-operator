package webhook

import (
	"encoding/json"
	"fmt"

	o2v1alpha1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// APIValidator validates that resources will produce valid API payloads
type APIValidator struct{}

// ValidateAlertAPIPayload validates the alert will produce a valid OpenObserve API payload
func (v *APIValidator) ValidateAlertAPIPayload(alert *o2v1alpha1.OpenObserveAlert) error {
	// Build the same payload structure that the controller will create
	payload := buildAlertPayload(alert)

	// Validate the payload against OpenObserve API schema
	if err := validateAlertPayloadSchema(payload); err != nil {
		return fmt.Errorf("alert would produce invalid API payload: %v", err)
	}

	return nil
}

// buildAlertPayload builds the same payload structure as pkg/openobserve/client.go
func buildAlertPayload(alert *o2v1alpha1.OpenObserveAlert) map[string]interface{} {
	payload := map[string]interface{}{
		"name":               alert.Spec.Name,
		"stream_name":        alert.Spec.StreamName,
		"stream_type":        alert.Spec.StreamType,
		"is_real_time":       fmt.Sprintf("%t", alert.Spec.IsRealTime),
		"enabled":            alert.Spec.Enabled,
		"description":        alert.Spec.Description,
		"destinations":       alert.Spec.Destinations,
		"context_attributes": []interface{}{},
		"folder_id":          alert.Spec.FolderID,
	}

	// Build query_condition based on type
	queryCondition := map[string]interface{}{
		"type":              alert.Spec.QueryCondition.Type,
		"sql":               "",
		"promql":            "",
		"vrl_function":      "",
		"aggregation":       nil,
		"search_event_type": nil,
	}

	// Handle multi_time_range
	if len(alert.Spec.QueryCondition.MultiTimeRange) > 0 {
		multiTimeRange := []map[string]string{}
		for _, tr := range alert.Spec.QueryCondition.MultiTimeRange {
			multiTimeRange = append(multiTimeRange, map[string]string{
				"offset": tr.Offset,
			})
		}
		queryCondition["multi_time_range"] = multiTimeRange
	} else {
		queryCondition["multi_time_range"] = []interface{}{}
	}

	// Handle realtime alerts - must use "custom" type
	if alert.Spec.IsRealTime && alert.Spec.QueryCondition.Type != "custom" {
		queryCondition["type"] = "custom"
	}

	switch alert.Spec.QueryCondition.Type {
	case "sql":
		queryCondition["sql"] = alert.Spec.QueryCondition.SQL
		queryCondition["promql"] = nil
		queryCondition["conditions"] = nil
		queryCondition["promql_condition"] = nil
		queryCondition["vrl_function"] = nil
		queryCondition["aggregation"] = nil
		queryCondition["search_event_type"] = nil

	case "custom":
		// Set to null if empty string
		if alert.Spec.QueryCondition.SQL != "" {
			queryCondition["sql"] = alert.Spec.QueryCondition.SQL
		} else {
			queryCondition["sql"] = nil
		}

		if alert.Spec.QueryCondition.VRLFunction != "" {
			queryCondition["vrl_function"] = alert.Spec.QueryCondition.VRLFunction
		} else {
			queryCondition["vrl_function"] = nil
		}

		queryCondition["promql"] = nil
		queryCondition["promql_condition"] = nil

		// Real-time alerts must have aggregation set to null
		if alert.Spec.IsRealTime {
			queryCondition["aggregation"] = nil
		} else if alert.Spec.QueryCondition.Aggregation != nil {
			// Handle aggregation only for non-real-time alerts
			agg := alert.Spec.QueryCondition.Aggregation

			// Filter out empty strings from GroupBy
			var cleanGroupBy []string
			for _, g := range agg.GroupBy {
				if g != "" {
					cleanGroupBy = append(cleanGroupBy, g)
				}
			}

			// Only add aggregation if it has meaningful values
			if agg.Function != "" || len(cleanGroupBy) > 0 {
				queryCondition["aggregation"] = map[string]interface{}{
					"group_by": cleanGroupBy,
					"function": agg.Function,
				}

				// Only add having if it has meaningful values
				if agg.Having != nil && agg.Having.Column != "" {
					queryCondition["aggregation"].(map[string]interface{})["having"] = map[string]interface{}{
						"column":   agg.Having.Column,
						"operator": agg.Having.Operator,
						"value":    agg.Having.Value,
					}
				}
			} else {
				queryCondition["aggregation"] = nil
			}
		} else {
			queryCondition["aggregation"] = nil
		}
		queryCondition["search_event_type"] = nil

		queryCondition["conditions"] = nil
		if alert.Spec.QueryCondition.Conditions != nil {
			if conditions, err := openobserve.NormalizeAlertConditions(alert.Spec.QueryCondition.Conditions.Raw); err == nil {
				queryCondition["conditions"] = conditions
			}
		}

	case "promql":
		queryCondition["promql"] = alert.Spec.QueryCondition.PromQL
		queryCondition["sql"] = nil
		queryCondition["vrl_function"] = nil
		queryCondition["aggregation"] = nil
		queryCondition["search_event_type"] = nil

		if rm := alert.Spec.QueryCondition.PromQLRuleMode; rm != nil && *rm {
			queryCondition["promql_rule_mode"] = true
		} else if cond, _, _, err := openobserve.AlertPromQLCondition(alert); err == nil {
			queryCondition["promql_condition"] = cond
		}

		// Conditions can be null for basic PromQL alerts
		queryCondition["conditions"] = nil
	}

	payload["query_condition"] = queryCondition

	frequencyType, frequency := openobserve.NormalizeFrequency(alert.Spec.TriggerCondition.FrequencyType, alert.Spec.TriggerCondition.Frequency)
	payload["trigger_condition"] = map[string]interface{}{
		"period":         alert.Spec.TriggerCondition.Period,
		"operator":       alert.Spec.TriggerCondition.Operator,
		"threshold":      alert.Spec.TriggerCondition.Threshold,
		"frequency":      frequency,
		"frequency_type": frequencyType,
		"silence":        alert.Spec.TriggerCondition.Silence,
		"timezone":       alert.Spec.TriggerCondition.Timezone,
		"align_time":     alert.Spec.TriggerCondition.AlignTime,
	}

	// Add row template
	if alert.Spec.RowTemplate != "" {
		payload["row_template"] = alert.Spec.RowTemplate
		payload["row_template_type"] = openobserve.NormalizeRowTemplateType(alert.Spec.RowTemplateType)
	}

	// Add context attributes as array (OpenObserve expects array, not map)
	if len(alert.Spec.ContextAttributes) > 0 {
		contextAttrs := []map[string]string{}
		for _, attr := range alert.Spec.ContextAttributes {
			contextAttrs = append(contextAttrs, map[string]string{
				"name":  attr.Name,
				"value": attr.Value,
				"key":   attr.Key,
			})
		}
		payload["context_attributes"] = contextAttrs
	} else {
		// Empty array for no attributes
		payload["context_attributes"] = []interface{}{}
	}

	// Add deduplication
	if alert.Spec.Deduplication != nil && alert.Spec.Deduplication.Enabled {
		dedupPayload := map[string]interface{}{
			"enabled":            alert.Spec.Deduplication.Enabled, // Field name matches API expectation
			"fingerprint_fields": alert.Spec.Deduplication.FingerprintFields,
		}
		// Use configured time window or default to alert period
		if alert.Spec.Deduplication.TimeWindowMinutes != nil {
			dedupPayload["time_window_minutes"] = *alert.Spec.Deduplication.TimeWindowMinutes
		} else {
			// Default to alert period if not specified
			dedupPayload["time_window_minutes"] = alert.Spec.TriggerCondition.Period
		}
		payload["deduplication"] = dedupPayload
	} else {
		payload["deduplication"] = nil
	}

	return payload
}

// validateAlertPayloadSchema validates the payload against OpenObserve API schema
func validateAlertPayloadSchema(payload map[string]interface{}) error {
	// Marshal and unmarshal to ensure valid JSON structure
	jsonBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("payload would not serialize to valid JSON: %v", err)
	}

	var check map[string]interface{}
	if err := json.Unmarshal(jsonBytes, &check); err != nil {
		return fmt.Errorf("payload structure is invalid: %v", err)
	}

	// Validate query_condition structure based on o2api.json schema
	queryCondition, ok := payload["query_condition"].(map[string]interface{})
	if !ok {
		return fmt.Errorf("query_condition must be an object")
	}

	queryType, ok := queryCondition["type"].(string)
	if !ok {
		return fmt.Errorf("query_condition.type must be a string")
	}

	// Validate based on query type
	switch queryType {
	case "promql":
		// Validate promql field (required for promql type)
		promql, ok := queryCondition["promql"].(string)
		if !ok || promql == "" {
			return fmt.Errorf("promql query type requires non-empty 'promql' field")
		}

		// Rule mode carries no value comparison, so there is no promql_condition to check.
		if ruleMode, _ := queryCondition["promql_rule_mode"].(bool); ruleMode {
			break
		}
		// Validate promql_condition (required fields per schema)
		promqlCond, ok := queryCondition["promql_condition"].(map[string]interface{})
		if !ok {
			return fmt.Errorf("promql query type requires 'promql_condition' object")
		}

		// Schema requires: column, operator, value
		if _, ok := promqlCond["column"].(string); !ok {
			return fmt.Errorf("promql_condition.column must be a string")
		}

		operator, ok := promqlCond["operator"].(string)
		if !ok {
			return fmt.Errorf("promql_condition.operator must be a string")
		}

		// Validate operator against enum from schema
		validOperators := map[string]bool{
			"=": true, "!=": true, ">": true, ">=": true,
			"<": true, "<=": true, "contains": true, "not_contains": true,
		}
		if !validOperators[operator] {
			return fmt.Errorf("promql_condition.operator '%s' is not valid, must be one of: =, !=, >, >=, <, <=, contains, not_contains", operator)
		}

		if promqlCond["value"] == nil {
			return fmt.Errorf("promql_condition.value is required")
		}

		// Conditions field is optional for PromQL alerts
		// The API handles the structure internally

	case "sql":
		// SQL requires sql field
		sql, ok := queryCondition["sql"].(string)
		if !ok || sql == "" {
			return fmt.Errorf("sql query type requires non-empty 'sql' field")
		}

	case "custom":
		// Custom type doesn't require specific fields
		// It can have conditions or be used for manual triggers

	case "slo":
		// sloErrors checks the SLO condition; this payload does not carry it.

	default:
		// Schema only allows specific types
		return fmt.Errorf("invalid query type '%s', must be one of: sql, promql, custom, slo", queryType)
	}

	// Validate trigger_condition
	triggerCond, ok := payload["trigger_condition"].(map[string]interface{})
	if !ok {
		return fmt.Errorf("trigger_condition must be an object")
	}

	// Validate operator in trigger_condition
	// For real-time alerts, operator is not required/used
	isRealTime, _ := payload["is_real_time"].(bool)

	operator, ok := triggerCond["operator"].(string)
	if !isRealTime {
		// For non-realtime alerts, operator is required
		if !ok || operator == "" {
			// Set a default operator if empty
			triggerCond["operator"] = ">="
		} else {
			// Validate the operator value
			validOperators := map[string]bool{
				"=": true, "!=": true, ">": true, ">=": true,
				"<": true, "<=": true, "contains": true, "not_contains": true,
			}
			if !validOperators[operator] {
				return fmt.Errorf("trigger_condition.operator '%s' is not valid", operator)
			}
		}
	}
	// For real-time alerts, operator is ignored, no validation needed

	return nil
}

// ValidatePipelineAPIPayload validates the pipeline will produce a valid OpenObserve API payload
func (v *APIValidator) ValidatePipelineAPIPayload(pipeline *o2v1alpha1.OpenObservePipeline) error {
	// Build the same payload structure that the controller will create
	payload := buildPipelinePayload(pipeline)

	// Validate the payload against OpenObserve API schema
	if err := validatePipelinePayloadSchema(payload); err != nil {
		return fmt.Errorf("pipeline would produce invalid API payload: %v", err)
	}

	return nil
}

// buildPipelinePayload builds the same payload structure as the controller
func buildPipelinePayload(pipeline *o2v1alpha1.OpenObservePipeline) map[string]interface{} {
	// Build nodes array
	nodes := []map[string]interface{}{}
	for _, node := range pipeline.Spec.Nodes {
		nodeData := map[string]interface{}{
			"id":   node.ID,
			"type": node.Type,
			"name": node.Name,
		}
		// Add config if present
		if node.Config != nil {
			nodeData["config"] = node.Config
		}
		nodes = append(nodes, nodeData)
	}

	// Build edges array
	edges := []map[string]interface{}{}
	for _, edge := range pipeline.Spec.Edges {
		edgeData := map[string]interface{}{
			"source": edge.Source,
			"target": edge.Target,
		}
		if edge.ID != "" {
			edgeData["id"] = edge.ID
		}
		edges = append(edges, edgeData)
	}

	payload := map[string]interface{}{
		"name":        pipeline.Spec.Name,
		"description": pipeline.Spec.Description,
		"enabled":     pipeline.Spec.Enabled,
		"nodes":       nodes,
		"edges":       edges,
	}

	// Add source configuration
	if pipeline.Spec.Source.StreamName != "" || pipeline.Spec.Source.StreamType != "" {
		payload["source"] = map[string]interface{}{
			"stream_name": pipeline.Spec.Source.StreamName,
			"stream_type": pipeline.Spec.Source.StreamType,
			"source_type": pipeline.Spec.Source.SourceType,
		}
	}

	return payload
}

// validatePipelinePayloadSchema validates the pipeline payload against OpenObserve API schema
func validatePipelinePayloadSchema(payload map[string]interface{}) error {
	// Marshal and unmarshal to ensure valid JSON structure
	jsonBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("payload would not serialize to valid JSON: %v", err)
	}

	var check map[string]interface{}
	if err := json.Unmarshal(jsonBytes, &check); err != nil {
		return fmt.Errorf("payload structure is invalid: %v", err)
	}

	// Validate required fields
	if _, ok := payload["name"].(string); !ok {
		return fmt.Errorf("pipeline name must be a string")
	}

	// Validate nodes structure
	nodes, ok := payload["nodes"].([]map[string]interface{})
	if !ok {
		return fmt.Errorf("nodes must be an array")
	}

	if len(nodes) == 0 {
		return fmt.Errorf("pipeline must have at least one node")
	}

	// Validate each node
	for i, node := range nodes {
		if _, ok := node["id"].(string); !ok {
			return fmt.Errorf("node[%d].id must be a string", i)
		}
		if _, ok := node["type"].(string); !ok {
			return fmt.Errorf("node[%d].type must be a string", i)
		}
		if _, ok := node["name"].(string); !ok {
			return fmt.Errorf("node[%d].name must be a string", i)
		}
	}

	// Validate edges if present
	if edges, ok := payload["edges"].([]map[string]interface{}); ok {
		for i, edge := range edges {
			if _, ok := edge["source"].(string); !ok {
				return fmt.Errorf("edge[%d].source must be a string", i)
			}
			if _, ok := edge["target"].(string); !ok {
				return fmt.Errorf("edge[%d].target must be a string", i)
			}
		}
	}

	return nil
}
