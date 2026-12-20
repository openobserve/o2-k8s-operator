package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

var anomalyFeature = enterpriseFeature{
	name:        "Anomaly alerts",
	ownNotFound: func(body string) bool { return strings.Contains(body, "Anomaly config not found") },
	disabled:    map[string]string{"Anomaly detection is disabled": "O2_ANOMALY_DETECTION_DISABLED=true"},
}

// AnomalyFilter is one row filter of the filters query mode.
type AnomalyFilter struct {
	Field    string      `json:"field"`
	Operator string      `json:"operator"`
	Value    interface{} `json:"value"`
}

// AnomalyWrite is the body of an anomaly config create or update; a nil nullable setting is sent as null, which clears it.
type AnomalyWrite struct {
	Name                   string           `json:"name"`
	Description            string           `json:"description"`
	StreamName             string           `json:"stream_name,omitempty"`
	StreamType             string           `json:"stream_type,omitempty"`
	QueryMode              string           `json:"query_mode"`
	Filters                *[]AnomalyFilter `json:"filters,omitempty"`
	CustomSQL              *string          `json:"custom_sql,omitempty"`
	DetectionFunction      string           `json:"detection_function"`
	DetectionFunctionField *string          `json:"detection_function_field"`
	HistogramInterval      string           `json:"histogram_interval"`
	ScheduleInterval       string           `json:"schedule_interval,omitempty"`
	DetectionWindowSeconds int64            `json:"detection_window_seconds"`
	TrainingWindowDays     int64            `json:"training_window_days"`
	RetrainIntervalDays    int64            `json:"retrain_interval_days"`
	AlertBudgetPerDay      *float64         `json:"alert_budget_per_day"`
	BandWidth              *float64         `json:"band_width"`
	AlertDirection         string           `json:"alert_direction"`
	AlertWindowBuckets     int64            `json:"alert_window_buckets"`
	AlertWindowFirePct     float64          `json:"alert_window_fire_pct"`
	AlertWindowRecoverPct  *float64         `json:"alert_window_recover_pct"`
	AlertEnabled           bool             `json:"alert_enabled"`
	AlertDestinations      []string         `json:"alert_destinations"`
	Enabled                bool             `json:"enabled"`
	FolderID               string           `json:"folder_id"`
	Owner                  *string          `json:"owner,omitempty"`
	Priority               *int64           `json:"priority"`
	Tags                   []string         `json:"tags"`
}

// AnomalyConfig is an anomaly config as GET returns it, with the training state the server keeps.
type AnomalyConfig struct {
	AnomalyID         string          `json:"anomaly_id"`
	Name              string          `json:"name"`
	StreamName        string          `json:"stream_name"`
	StreamType        string          `json:"stream_type"`
	FolderID          string          `json:"folder_id"`
	Enabled           bool            `json:"enabled"`
	DetectionFunction string          `json:"detection_function"`
	Filters           json.RawMessage `json:"filters"`
	ScheduleInterval  string          `json:"schedule_interval"`
	IsTrained         bool            `json:"is_trained"`
	Status            interface{}     `json:"status"`
	LastError         *string         `json:"last_error"`
}

// StatusLabel is the training status as text; the create answer carries a number instead.
func (a *AnomalyConfig) StatusLabel() string {
	if s, ok := a.Status.(string); ok {
		return s
	}
	return ""
}

// AnomalyFromSpec is the wire form of an anomaly alert spec in folderID; stream fields go only into a create.
func AnomalyFromSpec(spec *o2operator.OpenObserveAnomalyAlertSpec, folderID string, create, sendSchedule bool) *AnomalyWrite {
	out := &AnomalyWrite{
		Name: spec.Name, Description: spec.Description, DetectionFunction: spec.DetectionFunction,
		HistogramInterval: spec.HistogramInterval, DetectionWindowSeconds: spec.DetectionWindowSeconds,
		TrainingWindowDays: spec.TrainingWindowDays, RetrainIntervalDays: 7, AlertBudgetPerDay: spec.AlertBudgetPerDay,
		BandWidth: spec.BandWidth, AlertDirection: spec.AlertDirection, AlertWindowBuckets: spec.AlertWindowBuckets,
		AlertWindowFirePct: 100, AlertWindowRecoverPct: spec.AlertWindowRecoverPct, AlertEnabled: true,
		AlertDestinations: nonNilStrings(spec.Destinations), Enabled: spec.Enabled, FolderID: folderID,
		Priority: spec.Priority, Tags: nonNilStrings(spec.Tags),
	}
	if spec.DetectionFunctionField != "" {
		f := spec.DetectionFunctionField
		out.DetectionFunctionField = &f
	}
	if out.TrainingWindowDays == 0 {
		out.TrainingWindowDays = 28
	}
	if spec.RetrainIntervalDays != nil {
		out.RetrainIntervalDays = *spec.RetrainIntervalDays
	}
	if out.AlertDirection == "" {
		out.AlertDirection = "both"
	}
	if out.AlertWindowBuckets == 0 {
		out.AlertWindowBuckets = 1
	}
	if spec.AlertWindowFirePct != nil {
		out.AlertWindowFirePct = *spec.AlertWindowFirePct
	}
	if spec.AlertEnabled != nil {
		out.AlertEnabled = *spec.AlertEnabled
	}
	if spec.Owner != "" {
		owner := spec.Owner
		out.Owner = &owner
	}
	if create {
		out.StreamName = spec.StreamName
		out.StreamType = spec.StreamType
		if out.StreamType == "" {
			out.StreamType = "logs"
		}
	}
	// The server restarts the detection trigger whenever schedule_interval is sent.
	if create || sendSchedule {
		out.ScheduleInterval = spec.ScheduleInterval
	}
	if spec.CustomSQL != "" {
		sql := spec.CustomSQL
		out.QueryMode, out.CustomSQL = "custom_sql", &sql
		return out
	}
	filters := make([]AnomalyFilter, 0, len(spec.Filters))
	for _, f := range spec.Filters {
		filters = append(filters, AnomalyFilter{Field: f.Field, Operator: f.Operator, Value: f.Value})
	}
	out.QueryMode, out.Filters = "filters", &filters
	return out
}

// CreateAnomaly creates an anomaly config and returns its ID.
func (c *Client) CreateAnomaly(ctx context.Context, org string, body *AnomalyWrite) (string, error) {
	resp, err := c.sendJSON(ctx, http.MethodPost, orgURL(c.BaseURL, org, false, "/anomaly_detection"), body)
	if err != nil {
		return "", fmt.Errorf("failed to create anomaly alert %s: %w", body.Name, c.classify(ctx, anomalyFeature, err))
	}
	var created struct {
		AnomalyID string `json:"anomaly_id"`
	}
	if err := json.Unmarshal(resp, &created); err != nil || created.AnomalyID == "" {
		return "", fmt.Errorf("OpenObserve created anomaly alert %s but returned no anomaly_id", body.Name)
	}
	return created.AnomalyID, nil
}

// GetAnomaly reads an anomaly config; it returns nil when it does not exist.
func (c *Client) GetAnomaly(ctx context.Context, org, id string) (*AnomalyConfig, error) {
	var out AnomalyConfig
	err := c.getJSON(ctx, anomalyURL(c.BaseURL, org, id), &out)
	if code, _ := APIStatus(err); code == http.StatusForbidden {
		// With RBAC an ID without a permission tuple, which is every deleted ID, answers 403; the list tells them apart.
		if found, listErr := c.findAnomalyByID(ctx, org, id); listErr == nil {
			return found, nil
		}
	}
	if err != nil {
		return nil, c.missingOr(ctx, anomalyFeature, fmt.Sprintf("anomaly alert %s", id), err)
	}
	if out.AnomalyID == "" {
		return nil, fmt.Errorf("OpenObserve returned anomaly alert %s without anomaly_id", id)
	}
	return &out, nil
}

func (c *Client) findAnomalyByID(ctx context.Context, org, id string) (*AnomalyConfig, error) {
	list, err := c.ListAnomalies(ctx, org)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].AnomalyID == id {
			return &list[i], nil
		}
	}
	return nil, nil
}

// ListAnomalies lists the organization's anomaly configs.
func (c *Client) ListAnomalies(ctx context.Context, org string) ([]AnomalyConfig, error) {
	var out []AnomalyConfig
	if err := c.getJSON(ctx, orgURL(c.BaseURL, org, false, "/anomaly_detection"), &out); err != nil {
		return nil, fmt.Errorf("failed to list anomaly alerts: %w", c.classify(ctx, anomalyFeature, err))
	}
	return out, nil
}

// FindAnomalies returns the anomaly configs named name; names are not unique.
func (c *Client) FindAnomalies(ctx context.Context, org, name string) ([]AnomalyConfig, error) {
	list, err := c.ListAnomalies(ctx, org)
	if err != nil {
		return nil, err
	}
	var out []AnomalyConfig
	for _, a := range list {
		if a.Name == name {
			out = append(out, a)
		}
	}
	return out, nil
}

// UpdateAnomaly replaces an anomaly config's settings; a different folder_id moves it.
func (c *Client) UpdateAnomaly(ctx context.Context, org, id string, body *AnomalyWrite) error {
	if _, err := c.sendJSON(ctx, http.MethodPut, anomalyURL(c.BaseURL, org, id), body); err != nil {
		return fmt.Errorf("failed to update anomaly alert %s: %w", body.Name, c.classify(ctx, anomalyFeature, err))
	}
	return nil
}

// DeleteAnomaly deletes an anomaly config; one already gone counts as deleted.
func (c *Client) DeleteAnomaly(ctx context.Context, org, id string) error {
	_, err := c.sendNoBody(ctx, http.MethodDelete, anomalyURL(c.BaseURL, org, id))
	if code, _ := APIStatus(err); code == http.StatusForbidden {
		if found, listErr := c.findAnomalyByID(ctx, org, id); listErr == nil && found == nil {
			return nil
		}
	}
	if err != nil && !IsNotFoundError(err) {
		return fmt.Errorf("failed to delete anomaly alert %s: %w", id, c.classify(ctx, anomalyFeature, err))
	}
	return nil
}

func anomalyURL(base, org, id string) string {
	return orgURL(base, org, false, "/anomaly_detection/"+neturl.PathEscape(id))
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
