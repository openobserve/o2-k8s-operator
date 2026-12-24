package openobserve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
)

// TaggedAlert is the subset of an alert list item the PrometheusRuleBinding controller reads.
type TaggedAlert struct {
	AlertID  string   `json:"alert_id"`
	Name     string   `json:"name"`
	FolderID string   `json:"folder_id"`
	Enabled  bool     `json:"enabled"`
	Owner    string   `json:"owner"`
	Tags     []string `json:"tags"`
}

// ListAlertsWithTags returns every alert in the org carrying all the given tags.
// It filters client-side: the server's ?tags= filter reads an eventually consistent
// cache, which would hide a just-created alert and cause a duplicate create.
func (c *Client) ListAlertsWithTags(ctx context.Context, org string, tags []string) ([]TaggedAlert, error) {
	url := fmt.Sprintf("%s/api/v2/%s/alerts", c.BaseURL, org)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if err != nil {
		return nil, err
	}
	var resp struct {
		List []TaggedAlert `json:"list"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("failed to decode alert list: %w", err)
	}
	out := make([]TaggedAlert, 0, len(resp.List))
	for _, a := range resp.List {
		if hasAllTags(a.Tags, tags) {
			out = append(out, a)
		}
	}
	return out, nil
}

// GetAlertRaw returns an alert's stored body as generic JSON.
func (c *Client) GetAlertRaw(ctx context.Context, org, alertID string) (map[string]interface{}, error) {
	url := fmt.Sprintf("%s/api/v2/%s/alerts/%s", c.BaseURL, org, alertID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if err != nil {
		return nil, err
	}
	var out map[string]interface{}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("failed to decode alert: %w", err)
	}
	return out, nil
}

// UpdateAlertRaw replaces an alert by id with a raw JSON body.
func (c *Client) UpdateAlertRaw(ctx context.Context, org, alertID, folderID string, rawJSON []byte) error {
	url := fmt.Sprintf("%s/api/v2/%s/alerts/%s?folder=%s", c.BaseURL, org, alertID, neturl.QueryEscape(folderID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(rawJSON))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	_, err = c.send(ctx, req)
	return err
}

// MoveAlerts moves alerts from one folder to another, keeping their ids and history.
func (c *Client) MoveAlerts(ctx context.Context, org, srcFolderID, dstFolderID string, alertIDs []string) error {
	url := fmt.Sprintf("%s/api/v2/%s/alerts/move?folder=%s", c.BaseURL, org, neturl.QueryEscape(srcFolderID))
	body, err := json.Marshal(map[string]interface{}{
		"alert_ids":          alertIDs,
		"anomaly_config_ids": []string{},
		"dst_folder_id":      dstFolderID,
	})
	if err != nil {
		return fmt.Errorf("failed to marshal move request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	_, err = c.send(ctx, req)
	return err
}

// ListMetricStreamNames returns the names of every metrics stream in the org.
func (c *Client) ListMetricStreamNames(ctx context.Context, org string) ([]string, error) {
	url := fmt.Sprintf("%s/api/%s/streams?type=metrics&fetchSchema=false", c.BaseURL, org)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if err != nil {
		return nil, err
	}
	var resp struct {
		List []struct {
			Name       string `json:"name"`
			StreamType string `json:"stream_type"`
		} `json:"list"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("failed to decode stream list: %w", err)
	}
	names := make([]string, 0, len(resp.List))
	for _, s := range resp.List {
		if s.StreamType == "" || s.StreamType == "metrics" {
			names = append(names, s.Name)
		}
	}
	return names, nil
}

// send executes a request and returns the body, or an error carrying the status code.
func (c *Client) send(ctx context.Context, req *http.Request) ([]byte, error) {
	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()
	body, err := readReply(resp)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}
	if resp.StatusCode >= 400 {
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(body))
	}
	return body, nil
}

func hasAllTags(have, want []string) bool {
	set := make(map[string]bool, len(have))
	for _, t := range have {
		set[strings.ToLower(t)] = true
	}
	for _, t := range want {
		if !set[strings.ToLower(t)] {
			return false
		}
	}
	return true
}
