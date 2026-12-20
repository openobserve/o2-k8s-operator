package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// OrgSettingsCrossLinkField is a field a cross link applies to; the server fills in the alias.
type OrgSettingsCrossLinkField struct {
	Name  string  `json:"name"`
	Alias *string `json:"alias,omitempty"`
}

// OrgSettingsCrossLink is a link shown next to log records.
type OrgSettingsCrossLink struct {
	Name   string                      `json:"name"`
	URL    string                      `json:"url"`
	Fields []OrgSettingsCrossLinkField `json:"fields"`
}

// OrgSettings is an organization's settings as read, and the body of a write, where a nil field is left out and so kept.
type OrgSettings struct {
	ScrapeInterval        *int64                  `json:"scrape_interval,omitempty"`
	TraceIDFieldName      *string                 `json:"trace_id_field_name,omitempty"`
	SpanIDFieldName       *string                 `json:"span_id_field_name,omitempty"`
	ToggleIngestionLogs   *bool                   `json:"toggle_ingestion_logs,omitempty"`
	EnableStreamingSearch *bool                   `json:"enable_streaming_search,omitempty"`
	LightModeThemeColor   *string                 `json:"light_mode_theme_color,omitempty"`
	DarkModeThemeColor    *string                 `json:"dark_mode_theme_color,omitempty"`
	MaxSeriesPerQuery     *int64                  `json:"max_series_per_query,omitempty"`
	UsageStreamEnabled    *bool                   `json:"usage_stream_enabled,omitempty"`
	RedInsightsEnabled    *bool                   `json:"red_insights_enabled,omitempty"`
	AIRCAThreadToolOutput *bool                   `json:"ai_rca_thread_tool_output,omitempty"`
	ClaimParserFunction   *string                 `json:"claim_parser_function,omitempty"`
	CrossLinks            *[]OrgSettingsCrossLink `json:"cross_links,omitempty"`
	// Read only: v1.2.0 ignores them on write and takes them from the server's environment.
	StreamingAggregationEnabled *bool  `json:"streaming_aggregation_enabled,omitempty"`
	MinAutoRefreshInterval      *int64 `json:"min_auto_refresh_interval,omitempty"`
}

// GetOrgSettings reads an organization's settings, or the defaults when none were ever written.
func (c *Client) GetOrgSettings(ctx context.Context, org string) (*OrgSettings, error) {
	var out struct {
		Data OrgSettings `json:"data"`
	}
	if err := c.getJSON(ctx, orgURL(c.BaseURL, org, false, "/settings"), &out); err != nil {
		return nil, fmt.Errorf("failed to read the settings of organization %s: %w", org, err)
	}
	return &out.Data, nil
}

// UpdateOrgSettings writes the non-nil fields of in; the server merges them, keeping every field the body leaves out.
func (c *Client) UpdateOrgSettings(ctx context.Context, org string, in OrgSettings) error {
	in.StreamingAggregationEnabled, in.MinAutoRefreshInterval = nil, nil
	if _, err := c.sendJSON(ctx, http.MethodPost, orgURL(c.BaseURL, org, false, "/settings"), in); err != nil {
		if code, body := APIStatus(err); code == http.StatusBadRequest && strings.Contains(body, "No valid field found") {
			return fmt.Errorf("OpenObserve applied none of the organization settings; claimParserFunction needs OpenObserve Enterprise: %w", err)
		}
		return fmt.Errorf("failed to write the settings of organization %s: %w", org, err)
	}
	return nil
}

// OrgSettingsFields returns the JSON fields of s that are set, by server field name.
func OrgSettingsFields(s OrgSettings) map[string]json.RawMessage {
	raw, _ := json.Marshal(s)
	out := map[string]json.RawMessage{}
	_ = json.Unmarshal(raw, &out)
	return out
}
