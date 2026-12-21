package openobserve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
)

// TypedAlert is an alert list entry with its alert type, which AlertListItem leaves out.
type TypedAlert struct {
	AlertID    string `json:"alert_id"`
	Name       string `json:"name"`
	FolderID   string `json:"folder_id"`
	FolderName string `json:"folder_name"`
	AlertType  string `json:"alert_type"`
	Enabled    bool   `json:"enabled"`
}

// SyntheticCheckSummary is one check of the synthetics list, which leaves out config and credentials.
type SyntheticCheckSummary struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	FolderID  string   `json:"folder_id"`
	Type      string   `json:"type"`
	Target    string   `json:"target"`
	Locations []string `json:"locations"`
	Enabled   bool     `json:"enabled"`
	Status    string   `json:"status"`
}

// SyntheticLocation is one place synthetic checks can probe from.
type SyntheticLocation struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Region     string   `json:"region"`
	Provider   string   `json:"provider"`
	Kind       string   `json:"kind"`
	Enabled    bool     `json:"enabled"`
	Types      []string `json:"types"`
	LiveAgents int64    `json:"live_agents"`
	Status     string   `json:"status"`
}

// ListTypedAlerts lists the alerts of org, or of one folder when folderID is set, with their alert types.
func (c *Client) ListTypedAlerts(ctx context.Context, org, folderID string) ([]TypedAlert, error) {
	url := fmt.Sprintf("%s/api/v2/%s/alerts", c.BaseURL, neturl.PathEscape(org))
	if folderID != "" {
		url += "?folder=" + neturl.QueryEscape(folderID)
	}
	body, err := c.getBody(ctx, url)
	if err != nil {
		return nil, err
	}
	var out struct {
		List []TypedAlert `json:"list"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("failed to decode alerts: %w", err)
	}
	return out.List, nil
}

// SetSLOEnabled measures or pauses an SLO in folderID.
func (c *Client) SetSLOEnabled(ctx context.Context, org, sloID, folderID string, enabled bool) error {
	url := fmt.Sprintf("%s/api/%s/slos/%s/enable?value=%t&folder=%s", c.BaseURL, neturl.PathEscape(org), neturl.PathEscape(sloID),
		enabled, neturl.QueryEscape(orDefaultFolder(folderID)))
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	if _, err := c.send(ctx, req); err != nil {
		return fmt.Errorf("failed to set SLO %s enabled=%t: %w", sloID, enabled, err)
	}
	return nil
}

// MoveSLOs moves SLOs from one alerts folder into another.
func (c *Client) MoveSLOs(ctx context.Context, org, fromFolderID, toFolderID string, sloIDs []string) error {
	url := fmt.Sprintf("%s/api/%s/slos/move?folder=%s", c.BaseURL, neturl.PathEscape(org), neturl.QueryEscape(orDefaultFolder(fromFolderID)))
	body := map[string]interface{}{"slo_ids": sloIDs, "dst_folder_id": toFolderID}
	if _, err := c.sendJSON(ctx, http.MethodPost, url, body); err != nil {
		return fmt.Errorf("failed to move SLOs to folder %s: %w", toFolderID, err)
	}
	return nil
}

// SLOGroups returns the per-group status of an SLO in folderID as the server sends it.
func (c *Client) SLOGroups(ctx context.Context, org, sloID, folderID string) (json.RawMessage, error) {
	url := fmt.Sprintf("%s/api/%s/slos/%s/groups?folder=%s", c.BaseURL, neturl.PathEscape(org), neturl.PathEscape(sloID),
		neturl.QueryEscape(orDefaultFolder(folderID)))
	body, err := c.getBody(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("failed to read the groups of SLO %s: %w", sloID, err)
	}
	return body, nil
}

// CreateSLORaw creates an SLO from a raw API body and returns its ID.
func (c *Client) CreateSLORaw(ctx context.Context, org string, body []byte) (string, error) {
	resp, err := c.sendRaw(ctx, http.MethodPost, fmt.Sprintf("%s/api/%s/slos", c.BaseURL, neturl.PathEscape(org)), body)
	if err != nil {
		return "", fmt.Errorf("failed to create SLO: %w", err)
	}
	return createdID(resp, "SLO")
}

// UpdateSLORaw replaces an SLO in folderID with a raw API body.
func (c *Client) UpdateSLORaw(ctx context.Context, org, sloID, folderID string, body []byte) error {
	if _, err := c.sendRaw(ctx, http.MethodPut, sloURL(c.BaseURL, org, sloID, folderID), body); err != nil {
		return fmt.Errorf("failed to update SLO %s: %w", sloID, err)
	}
	return nil
}

// DeleteSLOStrict deletes an SLO in folderID; unlike DeleteSLO, one that is already gone is an error.
func (c *Client) DeleteSLOStrict(ctx context.Context, org, sloID, folderID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, sloURL(c.BaseURL, org, sloID, folderID), nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	if _, err := c.send(ctx, req); err != nil {
		return fmt.Errorf("failed to delete SLO %s: %w", sloID, err)
	}
	return nil
}

// ListSyntheticChecks lists every synthetic check of org, or of one synthetics folder when folderID is set.
func (c *Client) ListSyntheticChecks(ctx context.Context, org, folderID string) ([]SyntheticCheckSummary, error) {
	var all []SyntheticCheckSummary
	const pageSize = 500
	for page := 0; ; page++ {
		url := fmt.Sprintf("%s/api/%s/synthetics?page=%d&page_size=%d", c.BaseURL, neturl.PathEscape(org), page, pageSize)
		if folderID != "" {
			url += "&folder=" + neturl.QueryEscape(folderID)
		}
		body, err := c.getBody(ctx, url)
		if err != nil {
			return nil, fmt.Errorf("failed to list synthetics: %w", err)
		}
		var out struct {
			Checks []SyntheticCheckSummary `json:"checks"`
			Total  int                     `json:"total"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			return nil, fmt.Errorf("failed to decode synthetics: %w", err)
		}
		all = append(all, out.Checks...)
		if len(out.Checks) < pageSize || (page+1)*pageSize >= out.Total {
			return all, nil
		}
	}
}

// SetSyntheticEnabled runs or pauses a check in folderID.
func (c *Client) SetSyntheticEnabled(ctx context.Context, org, id, folderID string, enabled bool) error {
	url := fmt.Sprintf("%s/enable?folder=%s", syntheticURL(c.BaseURL, org, id), neturl.QueryEscape(orDefaultFolder(folderID)))
	if _, err := c.sendJSON(ctx, http.MethodPut, url, map[string]bool{"enabled": enabled}); err != nil {
		return fmt.Errorf("failed to set synthetic %s enabled=%t: %w", id, enabled, err)
	}
	return nil
}

// ListSyntheticLocations lists the locations checks of org can probe from.
func (c *Client) ListSyntheticLocations(ctx context.Context, org string) ([]SyntheticLocation, error) {
	body, err := c.getBody(ctx, fmt.Sprintf("%s/api/%s/synthetics/locations", c.BaseURL, neturl.PathEscape(org)))
	if err != nil {
		return nil, fmt.Errorf("failed to list synthetic locations: %w", err)
	}
	var out struct {
		Locations []SyntheticLocation `json:"locations"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("failed to decode synthetic locations: %w", err)
	}
	return out.Locations, nil
}

// CreateSyntheticRaw creates a check in folderID from a raw API body and returns its ID.
func (c *Client) CreateSyntheticRaw(ctx context.Context, org, folderID string, body []byte) (string, error) {
	body, err := withFolderID(body, orDefaultFolder(folderID))
	if err != nil {
		return "", err
	}
	url := fmt.Sprintf("%s/api/%s/synthetics?folder=%s", c.BaseURL, neturl.PathEscape(org), neturl.QueryEscape(orDefaultFolder(folderID)))
	resp, err := c.sendRaw(ctx, http.MethodPost, url, body)
	if err != nil {
		return "", fmt.Errorf("failed to create synthetic: %w", err)
	}
	return createdID(resp, "synthetic")
}

// UpdateSyntheticRaw replaces a check in folderID with a raw API body; the check stays in its folder.
func (c *Client) UpdateSyntheticRaw(ctx context.Context, org, id, folderID string, body []byte) error {
	// An empty folder_id fails the server's foreign key with no hint, so the current folder is always sent.
	body, err := withFolderID(body, orDefaultFolder(folderID))
	if err != nil {
		return err
	}
	url := fmt.Sprintf("%s?folder=%s", syntheticURL(c.BaseURL, org, id), neturl.QueryEscape(orDefaultFolder(folderID)))
	if _, err := c.sendRaw(ctx, http.MethodPut, url, body); err != nil {
		return fmt.Errorf("failed to update synthetic %s: %w", id, err)
	}
	return nil
}

// DeleteSyntheticStrict deletes a check in folderID; unlike DeleteSynthetic, one that is already gone is an error.
func (c *Client) DeleteSyntheticStrict(ctx context.Context, org, id, folderID string) error {
	url := fmt.Sprintf("%s?folder=%s", syntheticURL(c.BaseURL, org, id), neturl.QueryEscape(orDefaultFolder(folderID)))
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	if _, err := c.send(ctx, req); err != nil {
		return fmt.Errorf("failed to delete synthetic %s: %w", id, err)
	}
	return nil
}

func (c *Client) getBody(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	return c.send(ctx, req)
}

func (c *Client) sendRaw(ctx context.Context, method, url string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	return c.send(ctx, req)
}

// createdID reads the ID of a create response, which is the stored object or a {code, id} envelope.
func createdID(resp []byte, what string) (string, error) {
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp, &created); err != nil || created.ID == "" {
		return "", fmt.Errorf("OpenObserve created the %s but returned no id", what)
	}
	return created.ID, nil
}

// withFolderID sets folder_id in a raw JSON object, keeping large numbers exact.
func withFolderID(body []byte, folderID string) ([]byte, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return nil, fmt.Errorf("the body is not a JSON object: %w", err)
	}
	id, err := json.Marshal(folderID)
	if err != nil {
		return nil, err
	}
	obj["folder_id"] = id
	return json.Marshal(obj)
}

func orDefaultFolder(folderID string) string {
	if folderID == "" {
		return "default"
	}
	return folderID
}
