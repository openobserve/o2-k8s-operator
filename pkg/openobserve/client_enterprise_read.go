package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
)

// StreamAssociations is one stream's pattern associations as the stream list reports them.
type StreamAssociations struct {
	StreamName   string
	StreamType   string
	Associations []PatternAssociation
}

// ListAnomaliesRaw lists the organization's anomaly configs with every field the server keeps.
func (c *Client) ListAnomaliesRaw(ctx context.Context, org string) ([]map[string]interface{}, error) {
	var out []map[string]interface{}
	if err := c.getJSON(ctx, orgURL(c.BaseURL, org, false, "/anomaly_detection"), &out); err != nil {
		return nil, fmt.Errorf("failed to list anomaly alerts: %w", c.classify(ctx, anomalyFeature, err))
	}
	return out, nil
}

// GetAnomalyRaw reads an anomaly config with every field; it returns nil when it does not exist.
func (c *Client) GetAnomalyRaw(ctx context.Context, org, id string) (map[string]interface{}, error) {
	var out map[string]interface{}
	err := c.getJSON(ctx, anomalyURL(c.BaseURL, org, id), &out)
	if code, _ := APIStatus(err); code == http.StatusForbidden {
		// With RBAC an ID without a permission tuple answers 403, like a deleted one; the list tells them apart.
		if list, listErr := c.ListAnomaliesRaw(ctx, org); listErr == nil {
			for _, a := range list {
				if jsonString(a, "anomaly_id") == id {
					return a, nil
				}
			}
			return nil, nil
		}
	}
	if err != nil {
		return nil, c.missingOr(ctx, anomalyFeature, "anomaly alert "+id, err)
	}
	return out, nil
}

// CreateAnomalyRaw creates an anomaly config from a raw API body and returns its ID.
func (c *Client) CreateAnomalyRaw(ctx context.Context, org string, body json.RawMessage) (string, error) {
	resp, err := c.sendJSON(ctx, http.MethodPost, orgURL(c.BaseURL, org, false, "/anomaly_detection"), body)
	if err != nil {
		return "", fmt.Errorf("failed to create anomaly alert: %w", c.classify(ctx, anomalyFeature, err))
	}
	var created struct {
		AnomalyID string `json:"anomaly_id"`
	}
	if err := json.Unmarshal(resp, &created); err != nil || created.AnomalyID == "" {
		return "", fmt.Errorf("OpenObserve created the anomaly alert but returned no anomaly_id")
	}
	return created.AnomalyID, nil
}

// UpdateAnomalyRaw replaces an anomaly config's settings with a raw API body.
func (c *Client) UpdateAnomalyRaw(ctx context.Context, org, id string, body json.RawMessage) error {
	if _, err := c.sendJSON(ctx, http.MethodPut, anomalyURL(c.BaseURL, org, id), body); err != nil {
		return fmt.Errorf("failed to update anomaly alert %s: %w", id, c.classify(ctx, anomalyFeature, err))
	}
	return nil
}

// CreateDowntimeRaw creates a downtime from a raw API body and returns its ID.
func (c *Client) CreateDowntimeRaw(ctx context.Context, org string, body json.RawMessage) (string, error) {
	resp, err := c.sendJSON(ctx, http.MethodPost, orgURL(c.BaseURL, org, true, "/downtimes"), body)
	if err != nil {
		return "", fmt.Errorf("failed to create downtime: %w", c.classify(ctx, downtimeFeature, err))
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp, &created); err != nil || created.ID == "" {
		return "", fmt.Errorf("OpenObserve created the downtime but returned no id")
	}
	return created.ID, nil
}

// UpdateDowntimeRaw replaces a downtime with a raw API body, which must carry the stored version.
func (c *Client) UpdateDowntimeRaw(ctx context.Context, org, id string, body json.RawMessage) error {
	if _, err := c.sendJSON(ctx, http.MethodPut, downtimeURL(c.BaseURL, org, id), body); err != nil {
		return fmt.Errorf("failed to update downtime %s: %w", id, c.classify(ctx, downtimeFeature, err))
	}
	return nil
}

// ListStreamPatternAssociations lists the pattern associations of every stream of streamType that has any.
func (c *Client) ListStreamPatternAssociations(ctx context.Context, org, streamType string) ([]StreamAssociations, error) {
	url := orgURL(c.BaseURL, org, false, "/streams?fetchSchema=false&type="+neturl.QueryEscape(streamType))
	var out struct {
		List []struct {
			Name                string               `json:"name"`
			StreamType          string               `json:"stream_type"`
			PatternAssociations []PatternAssociation `json:"pattern_associations"`
		} `json:"list"`
	}
	if err := c.getJSON(ctx, url, &out); err != nil {
		return nil, fmt.Errorf("failed to list %s streams: %w", streamType, err)
	}
	var result []StreamAssociations
	for _, s := range out.List {
		if len(s.PatternAssociations) == 0 {
			continue
		}
		result = append(result, StreamAssociations{StreamName: s.Name, StreamType: orDefault(s.StreamType, streamType), Associations: s.PatternAssociations})
	}
	return result, nil
}

// IncidentIntegrationSenders returns the senders an integration has seen; unlike the list it has no side effect.
func (c *Client) IncidentIntegrationSenders(ctx context.Context, org, id string) (json.RawMessage, error) {
	var out json.RawMessage
	if err := c.getJSON(ctx, incidentIntegrationURL(c.BaseURL, org, id)+"/senders", &out); err != nil {
		return nil, fmt.Errorf("failed to read the senders of incident integration %s: %w", id, c.classify(ctx, incidentIntegrationFeature, err))
	}
	return out, nil
}
