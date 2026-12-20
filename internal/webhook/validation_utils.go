package webhook

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// admissionBudget bounds a whole admission review, under the webhooks' 10s timeoutSeconds.
const admissionBudget = 9 * time.Second

// ValidationUtils provides utility functions for validating alert fields
type ValidationUtils struct{}

// ValidateSQL performs basic SQL syntax validation
func (v *ValidationUtils) ValidateSQL(sql string) error {
	if sql == "" {
		return fmt.Errorf("SQL query cannot be empty")
	}

	// Convert to uppercase for checking
	upperSQL := strings.ToUpper(strings.TrimSpace(sql))

	// Check for dangerous operations
	dangerousOps := []string{
		"DROP TABLE", "DROP DATABASE", "DELETE FROM", "TRUNCATE",
		"ALTER TABLE", "CREATE TABLE", "INSERT INTO", "UPDATE",
	}
	for _, op := range dangerousOps {
		if strings.Contains(upperSQL, op) {
			return fmt.Errorf("dangerous SQL operation '%s' not allowed in alerts", op)
		}
	}

	// Basic SELECT validation
	if !strings.HasPrefix(upperSQL, "SELECT") {
		return fmt.Errorf("alert queries must start with SELECT")
	}

	// Check for balanced parentheses
	openCount := strings.Count(sql, "(")
	closeCount := strings.Count(sql, ")")
	if openCount != closeCount {
		return fmt.Errorf("unbalanced parentheses in SQL query")
	}

	// Check for balanced quotes
	singleQuotes := strings.Count(sql, "'") - strings.Count(sql, "\\'")
	if singleQuotes%2 != 0 {
		return fmt.Errorf("unbalanced single quotes in SQL query")
	}

	doubleQuotes := strings.Count(sql, "\"") - strings.Count(sql, "\\\"")
	if doubleQuotes%2 != 0 {
		return fmt.Errorf("unbalanced double quotes in SQL query")
	}

	return nil
}

// ValidatePromQL performs basic PromQL syntax validation
func (v *ValidationUtils) ValidatePromQL(promql string) error {
	if promql == "" {
		return fmt.Errorf("PromQL expression cannot be empty")
	}

	// Check for balanced brackets and parentheses
	brackets := []struct {
		open  string
		close string
	}{
		{"(", ")"},
		{"{", "}"},
		{"[", "]"},
	}

	for _, bracket := range brackets {
		openCount := strings.Count(promql, bracket.open)
		closeCount := strings.Count(promql, bracket.close)
		if openCount != closeCount {
			return fmt.Errorf("unbalanced %s%s in PromQL expression", bracket.open, bracket.close)
		}
	}

	// Validate metric name format (basic check)
	// Metric names should start with letter or underscore
	metricNameRegex := regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*`)
	parts := strings.Fields(promql)
	if len(parts) > 0 {
		// Check first part as potential metric name
		firstPart := strings.Split(parts[0], "{")[0]
		firstPart = strings.Split(firstPart, "(")[0]
		if !metricNameRegex.MatchString(firstPart) && !isPromQLFunction(firstPart) {
			return fmt.Errorf("invalid metric name format: %s", firstPart)
		}
	}

	// Check for valid operators
	validOperators := []string{"==", "!=", "=~", "!~", ">", "<", ">=", "<="}
	hasValidOperator := false
	for _, op := range validOperators {
		if strings.Contains(promql, op) {
			hasValidOperator = true
			break
		}
	}

	// It's okay to not have operators for simple metric queries
	// but check if it looks like a complete expression
	if !hasValidOperator && strings.Contains(promql, "{") && strings.Contains(promql, "}") {
		// Has label selectors, should probably have an operator
		labelContent := extractBetween(promql, "{", "}")
		if labelContent != "" && !strings.Contains(labelContent, "=") && !strings.Contains(labelContent, "!") {
			return fmt.Errorf("label selectors must contain operators")
		}
	}

	return nil
}

// ValidateCron validates a cron expression
func (v *ValidationUtils) ValidateCron(cron string) error {
	if cron == "" {
		return nil // Empty cron is valid (not used)
	}

	// Standard cron format: minute hour day month weekday
	// Or extended format with seconds: second minute hour day month weekday
	fields := strings.Fields(cron)
	if len(fields) != 5 && len(fields) != 6 {
		return fmt.Errorf("cron expression must have 5 or 6 fields, got %d", len(fields))
	}

	// Validate each field
	var limits []struct {
		name string
		min  int
		max  int
	}

	if len(fields) == 5 {
		limits = []struct {
			name string
			min  int
			max  int
		}{
			{"minute", 0, 59},
			{"hour", 0, 23},
			{"day", 1, 31},
			{"month", 1, 12},
			{"weekday", 0, 7}, // 0 and 7 are Sunday
		}
	} else {
		limits = []struct {
			name string
			min  int
			max  int
		}{
			{"second", 0, 59},
			{"minute", 0, 59},
			{"hour", 0, 23},
			{"day", 1, 31},
			{"month", 1, 12},
			{"weekday", 0, 7},
		}
	}

	for i, field := range fields {
		if i >= len(limits) {
			break
		}
		if err := validateCronField(field, limits[i].name, limits[i].min, limits[i].max); err != nil {
			return err
		}
	}

	return nil
}

// ValidateTimezone validates an IANA timezone name
func (v *ValidationUtils) IsValidTimezone(timezone string) bool {
	if timezone == "" {
		return true // Empty timezone is valid (use default)
	}

	// Try to load the timezone
	_, err := time.LoadLocation(timezone)
	return err == nil
}

// ValidateOperator validates comparison operators
func (v *ValidationUtils) ValidateOperator(operator string) error {
	validOperators := []string{"=", "!=", ">=", "<=", ">", "<"}
	for _, valid := range validOperators {
		if operator == valid {
			return nil
		}
	}
	return fmt.Errorf("invalid operator '%s', must be one of: %v", operator, validOperators)
}

// ValidateStreamType validates stream type
func (v *ValidationUtils) ValidateStreamType(streamType string) error {
	validTypes := []string{"logs", "metrics", "traces"}
	for _, valid := range validTypes {
		if streamType == valid {
			return nil
		}
	}
	return fmt.Errorf("invalid stream type '%s', must be one of: %v", streamType, validTypes)
}

// ValidateFrequencyType accepts the server's minutes and cron, plus the legacy hours and days the operator converts
func (v *ValidationUtils) ValidateFrequencyType(frequencyType string) error {
	validTypes := []string{"minutes", "cron", "hours", "days"}
	for _, valid := range validTypes {
		if frequencyType == valid {
			return nil
		}
	}
	return fmt.Errorf("invalid frequency type '%s', must be one of: minutes, cron", frequencyType)
}

// TriggerScheduleWarnings warns about legacy frequency units and a cron that the frequency type ignores
func TriggerScheduleWarnings(field string, tc *v1.TriggerCondition) []string {
	if tc == nil {
		return nil
	}
	var warnings []string
	switch tc.FrequencyType {
	case "hours", "days":
		_, minutes := openobserve.NormalizeFrequency(tc.FrequencyType, tc.Frequency)
		warnings = append(warnings, fmt.Sprintf("%s.frequencyType %q is deprecated; it is sent as %d minutes. Use frequencyType: minutes",
			field, tc.FrequencyType, minutes))
	case "cron":
	default:
		if tc.Cron != "" {
			warnings = append(warnings, fmt.Sprintf("%s.cron is ignored unless %s.frequencyType is cron", field, field))
		}
	}
	return warnings
}

// TriggerScheduleErrors rejects a cron frequency type without a cron expression
func TriggerScheduleErrors(field string, tc *v1.TriggerCondition) []string {
	if tc != nil && tc.FrequencyType == "cron" && tc.Cron == "" {
		return []string{fmt.Sprintf("%s.cron is required when %s.frequencyType is cron", field, field)}
	}
	return nil
}

// ValidateQueryType validates query type
func (v *ValidationUtils) ValidateQueryType(queryType string) error {
	validTypes := []string{"custom", "sql", "promql", "slo"}
	for _, valid := range validTypes {
		if queryType == valid {
			return nil
		}
	}
	return fmt.Errorf("invalid query type '%s', must be one of: %v", queryType, validTypes)
}

// ExtractTemplateFields extracts field names from a row template
func (v *ValidationUtils) ExtractTemplateFields(template string) []string {
	var fields []string
	regex := regexp.MustCompile(`\{([^}]+)\}`)
	matches := regex.FindAllStringSubmatch(template, -1)
	for _, match := range matches {
		if len(match) > 1 {
			fields = append(fields, match[1])
		}
	}
	return fields
}

// GetQueryResultFields attempts to determine what fields a query will return
func (v *ValidationUtils) GetQueryResultFields(queryCondition interface{}) []string {
	// This is a simplified version - in production, you'd parse the SQL/PromQL
	// to determine actual output fields
	var fields []string

	// For SQL, parse SELECT clause
	if sqlQuery, ok := queryCondition.(string); ok {
		upperSQL := strings.ToUpper(sqlQuery)
		selectIdx := strings.Index(upperSQL, "SELECT")
		fromIdx := strings.Index(upperSQL, "FROM")

		if selectIdx >= 0 && fromIdx > selectIdx {
			selectClause := sqlQuery[selectIdx+6 : fromIdx]
			// Parse field names from SELECT clause
			parts := strings.Split(selectClause, ",")
			for _, part := range parts {
				part = strings.TrimSpace(part)
				// Handle "field AS alias"
				if asIdx := strings.LastIndex(strings.ToUpper(part), " AS "); asIdx > 0 {
					fields = append(fields, strings.TrimSpace(part[asIdx+4:]))
				} else {
					// Simple field name
					fields = append(fields, part)
				}
			}
		}
	}

	// Add common fields that are always available
	fields = append(fields, "_timestamp", "_source")

	return fields
}

// Helper functions

func validateCronField(field, name string, min, max int) error {
	// Handle special characters
	if field == "*" || field == "?" {
		return nil
	}

	// Handle ranges (e.g., 1-5)
	if strings.Contains(field, "-") {
		parts := strings.Split(field, "-")
		if len(parts) != 2 {
			return fmt.Errorf("invalid range in %s field: %s", name, field)
		}
		// Further validation could parse and check the range values
		return nil
	}

	// Handle steps (e.g., */5)
	if strings.Contains(field, "/") {
		parts := strings.Split(field, "/")
		if len(parts) != 2 {
			return fmt.Errorf("invalid step in %s field: %s", name, field)
		}
		return nil
	}

	// Handle lists (e.g., 1,3,5)
	if strings.Contains(field, ",") {
		// Each item in the list should be validated
		return nil
	}

	// If it's a plain number, could validate it's within range
	// For simplicity, we'll accept it
	return nil
}

func extractBetween(s, start, end string) string {
	startIdx := strings.Index(s, start)
	if startIdx == -1 {
		return ""
	}
	startIdx += len(start)

	endIdx := strings.Index(s[startIdx:], end)
	if endIdx == -1 {
		return ""
	}

	return s[startIdx : startIdx+endIdx]
}

func isPromQLFunction(name string) bool {
	functions := []string{
		"sum", "avg", "min", "max", "count",
		"rate", "irate", "increase", "delta",
		"histogram_quantile", "predict_linear",
		"abs", "ceil", "floor", "round",
		"sort", "sort_desc",
	}

	for _, fn := range functions {
		if name == fn {
			return true
		}
	}
	return false
}

// ValidateAlertName validates the alert name
func (v *ValidationUtils) ValidateAlertName(name string) error {
	if name == "" {
		return fmt.Errorf("alert name cannot be empty")
	}

	if len(name) < 3 {
		return fmt.Errorf("alert name must be at least 3 characters long")
	}

	if len(name) > 100 {
		return fmt.Errorf("alert name cannot exceed 100 characters")
	}

	// Check for valid characters (alphanumeric, hyphens, underscores)
	validNameRegex := regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)
	if !validNameRegex.MatchString(name) {
		return fmt.Errorf("alert name must start with alphanumeric and contain only alphanumeric, hyphens, and underscores")
	}

	return nil
}

// ValidateDescription validates the alert description
func (v *ValidationUtils) ValidateDescription(description string) error {
	if len(description) > 500 {
		return fmt.Errorf("description cannot exceed 500 characters")
	}
	return nil
}

// ValidateContextAttributes validates context attributes
func (v *ValidationUtils) ValidateContextAttributes(attributes map[string]string) error {
	if len(attributes) > 20 {
		return fmt.Errorf("cannot have more than 20 context attributes")
	}

	for key, value := range attributes {
		// Validate key format
		if !regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*$`).MatchString(key) {
			return fmt.Errorf("context attribute key '%s' must start with letter and contain only alphanumeric and underscores", key)
		}

		// Validate value length
		if len(value) > 500 {
			return fmt.Errorf("context attribute value for '%s' cannot exceed 500 characters", key)
		}
	}

	return nil
}

// placeholderErrors refuses each field that still holds an export's placeholder, which the controller would refuse to sync.
func placeholderErrors(paths []string) []string {
	errs := make([]string, 0, len(paths))
	for _, p := range paths {
		errs = append(errs, fmt.Sprintf("%s: still holds %s from o2 export; put the real credential here, or name the Secret that holds it", p, openobserve.SecretPlaceholder))
	}
	return errs
}
