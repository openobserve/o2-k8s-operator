package openobserve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
)

// ListTemplatesRaw returns every alert template of org as generic JSON.
func (c *Client) ListTemplatesRaw(ctx context.Context, org string) ([]map[string]interface{}, error) {
	return c.getList(ctx, fmt.Sprintf("%s/api/%s/alerts/templates", c.BaseURL, neturl.PathEscape(org)), "list")
}

// ListDestinationsRaw returns the destinations of org as generic JSON; module is "alert", "pipeline" or "" for both.
func (c *Client) ListDestinationsRaw(ctx context.Context, org, module string) ([]map[string]interface{}, error) {
	url := fmt.Sprintf("%s/api/%s/alerts/destinations", c.BaseURL, neturl.PathEscape(org))
	if module != "" {
		url += "?module=" + neturl.QueryEscape(module)
	}
	return c.getList(ctx, url, "list")
}

// ListFunctionsRaw returns every function of org as generic JSON.
func (c *Client) ListFunctionsRaw(ctx context.Context, org string) ([]map[string]interface{}, error) {
	return c.getList(ctx, fmt.Sprintf("%s/api/%s/functions", c.BaseURL, neturl.PathEscape(org)), "list")
}

// ListPipelinesRaw returns every pipeline of org, with its nodes and edges, as generic JSON.
func (c *Client) ListPipelinesRaw(ctx context.Context, org string) ([]map[string]interface{}, error) {
	return c.getList(ctx, fmt.Sprintf("%s/api/%s/pipelines", c.BaseURL, neturl.PathEscape(org)), "list")
}

// GetDashboardRaw returns a dashboard's object and hash (see DashboardFromEnvelope), or nil when there is none.
func (c *Client) GetDashboardRaw(ctx context.Context, org, dashboardID string) (map[string]interface{}, string, error) {
	url := fmt.Sprintf("%s/api/%s/dashboards/%s", c.BaseURL, neturl.PathEscape(org), neturl.PathEscape(dashboardID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if err != nil {
		if IsNotFoundError(err) {
			return nil, "", nil
		}
		return nil, "", err
	}
	return DashboardFromEnvelope(body)
}

// getList GETs url and decodes either a JSON array or an object holding the array under key.
func (c *Client) getList(ctx context.Context, url, key string) ([]map[string]interface{}, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if err != nil {
		return nil, err
	}
	var list []map[string]interface{}
	if err := json.Unmarshal(body, &list); err == nil {
		return list, nil
	}
	var wrapped map[string]json.RawMessage
	if err := json.Unmarshal(body, &wrapped); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}
	if raw, ok := wrapped[key]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("failed to decode response: %w", err)
		}
	}
	return list, nil
}

// CreateDestinationRawIn creates a destination from a raw JSON body in the alert or, when pipeline is set, the pipeline module.
func (c *Client) CreateDestinationRawIn(ctx context.Context, org string, pipeline bool, rawJSON []byte) error {
	url := fmt.Sprintf("%s/api/%s/alerts/destinations", c.BaseURL, neturl.PathEscape(org))
	if pipeline {
		url += "?module=pipeline"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(rawJSON))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	_, err = c.send(ctx, req)
	return err
}
