package openobserve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
)

// UpdateTemplateRaw replaces an alert template with a raw JSON body.
func (c *Client) UpdateTemplateRaw(ctx context.Context, org, name string, rawJSON []byte) error {
	url := fmt.Sprintf("%s/api/%s/alerts/templates/%s", c.BaseURL, neturl.PathEscape(org), neturl.PathEscape(name))
	return c.putRaw(ctx, url, rawJSON)
}

// UpdateDestinationRaw replaces an alert or pipeline destination with a raw JSON body.
func (c *Client) UpdateDestinationRaw(ctx context.Context, org, name string, pipeline bool, rawJSON []byte) error {
	url := fmt.Sprintf("%s/api/%s/alerts/destinations/%s", c.BaseURL, neturl.PathEscape(org), neturl.PathEscape(name))
	if pipeline {
		url += "?module=pipeline"
	}
	return c.putRaw(ctx, url, rawJSON)
}

// UpdateFunctionRaw replaces a function with a raw JSON body.
func (c *Client) UpdateFunctionRaw(ctx context.Context, org, name string, rawJSON []byte) error {
	url := fmt.Sprintf("%s/api/%s/functions/%s", c.BaseURL, neturl.PathEscape(org), neturl.PathEscape(name))
	return c.putRaw(ctx, url, rawJSON)
}

// UpdatePipelineRaw replaces a pipeline with a raw JSON body, setting the pipeline_id and version the server matches on.
func (c *Client) UpdatePipelineRaw(ctx context.Context, org, pipelineID string, version *int64, rawJSON []byte) error {
	body, err := rawObject("pipeline", rawJSON)
	if err != nil {
		return err
	}
	body["pipeline_id"] = rawValue(pipelineID)
	if version != nil {
		body["version"] = rawValue(*version)
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("failed to marshal pipeline: %w", err)
	}
	return c.putRaw(ctx, fmt.Sprintf("%s/api/%s/pipelines", c.BaseURL, neturl.PathEscape(org)), payload)
}

// UpdateDashboardRaw replaces a dashboard in its folder with a raw JSON body; hash is the one last read, for optimistic locking.
func (c *Client) UpdateDashboardRaw(ctx context.Context, org, dashboardID, folderID, hash string, rawJSON []byte) error {
	body, err := rawObject("dashboard", rawJSON)
	if err != nil {
		return err
	}
	body["dashboardId"] = rawValue(dashboardID)
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("failed to marshal dashboard: %w", err)
	}
	q := neturl.Values{}
	if folderID != "" {
		q.Set("folder", folderID)
	}
	if hash != "" {
		q.Set("hash", hash)
	}
	url := fmt.Sprintf("%s/api/%s/dashboards/%s", c.BaseURL, neturl.PathEscape(org), neturl.PathEscape(dashboardID))
	if len(q) > 0 {
		url += "?" + q.Encode()
	}
	return c.putRaw(ctx, url, payload)
}

// rawObject splits a JSON object into its members, each kept as written so numbers beyond float64 precision survive.
func rawObject(kind string, rawJSON []byte) (map[string]json.RawMessage, error) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(rawJSON, &body); err != nil {
		return nil, fmt.Errorf("%s body is not a JSON object: %w", kind, err)
	}
	if body == nil {
		return nil, fmt.Errorf("%s body is not a JSON object: got null", kind)
	}
	return body, nil
}

// rawValue encodes a string or integer, which cannot fail.
func rawValue(v interface{}) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func (c *Client) putRaw(ctx context.Context, url string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	_, err = c.send(ctx, req)
	return err
}
