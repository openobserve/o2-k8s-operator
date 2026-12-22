package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
)

// Synthetic is a synthetic check as the synthetics API sends and returns it.
type Synthetic struct {
	ID                  string              `json:"id,omitempty"`
	FolderID            string              `json:"folder_id,omitempty"`
	TzOffset            int32               `json:"tz_offset"`
	Name                string              `json:"name"`
	Description         string              `json:"description"`
	Tags                []string            `json:"tags"`
	Type                string              `json:"type"`
	Target              string              `json:"target"`
	Config              json.RawMessage     `json:"config"`
	Frequency           SyntheticFrequency  `json:"frequency"`
	Locations           []string            `json:"locations"`
	Enabled             bool                `json:"enabled"`
	Destinations        []string            `json:"destinations"`
	Template            string              `json:"template"`
	Retries             int32               `json:"retries"`
	WaitBeforeRetrySecs int32               `json:"wait_before_retry_secs"`
	AlertIfFails        int32               `json:"alert_if_fails"`
	CooldownMins        int32               `json:"cooldown_mins"`
	CollectRUMData      bool                `json:"collect_rum_data"`
	SessionReplay       bool                `json:"session_replay"`
	Auth                *SyntheticAuth      `json:"auth,omitempty"`
	Cookies             []SyntheticCookie   `json:"cookies,omitempty"`
	Variables           []SyntheticVariable `json:"variables"`
}

// SyntheticFrequency is a check's schedule.
type SyntheticFrequency struct {
	Type     string `json:"type"`
	Interval int64  `json:"interval"`
	Cron     string `json:"cron"`
	Timezone string `json:"timezone,omitempty"`
}

// SyntheticAuth is the tagged authentication of a check; type selects which other fields apply.
type SyntheticAuth struct {
	Type       string `json:"type"`
	Username   string `json:"username,omitempty"`
	Password   string `json:"password,omitempty"`
	Token      string `json:"token,omitempty"`
	SecretName string `json:"secret_name,omitempty"`
}

// SyntheticCookie is one cookie set before a browser journey.
type SyntheticCookie struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Domain   string `json:"domain"`
	Path     string `json:"path"`
	HTTPOnly bool   `json:"http_only"`
	Secure   bool   `json:"secure"`
}

// SyntheticVariable is one variable injected into the probe environment.
type SyntheticVariable struct {
	Name    string `json:"name"`
	Value   string `json:"value"`
	Secure  bool   `json:"secure"`
	Example string `json:"example"`
}

// CreateSynthetic creates a check in folderID and returns its ID; the server takes the folder from the query only.
func (c *Client) CreateSynthetic(ctx context.Context, org, folderID string, check *Synthetic) (string, error) {
	body := *check
	body.ID, body.FolderID = "", folderID
	url := fmt.Sprintf("%s/api/%s/synthetics?folder=%s", c.BaseURL, neturl.PathEscape(org), neturl.QueryEscape(folderID))
	resp, err := c.sendJSON(ctx, http.MethodPost, url, body)
	if err != nil {
		return "", fmt.Errorf("failed to create synthetic %s: %w", check.Name, err)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp, &created); err != nil || created.ID == "" {
		return "", fmt.Errorf("OpenObserve created synthetic %s but returned no id", check.Name)
	}
	return created.ID, nil
}

// UpdateSynthetic replaces a check that lives in folderID; the update never moves it.
func (c *Client) UpdateSynthetic(ctx context.Context, org, id, folderID string, check *Synthetic) error {
	body := *check
	// An empty folder_id fails the server's foreign key with no hint, so the current folder is always sent.
	body.ID, body.FolderID = id, folderID
	url := fmt.Sprintf("%s?folder=%s", syntheticURL(c.BaseURL, org, id), neturl.QueryEscape(folderID))
	if _, err := c.sendJSON(ctx, http.MethodPut, url, body); err != nil {
		return fmt.Errorf("failed to update synthetic %s: %w", check.Name, err)
	}
	return nil
}

// GetSynthetic reads a check; it returns nil when it does not exist.
func (c *Client) GetSynthetic(ctx context.Context, org, id string) (*Synthetic, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, syntheticURL(c.BaseURL, org, id), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if IsNotFoundError(err) && !IsSyntheticsDisabled(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read synthetic %s: %w", id, err)
	}
	var out Synthetic
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("failed to decode synthetic %s: %w", id, err)
	}
	if out.ID == "" {
		return nil, nil
	}
	// A reply for another check must never stand in for the one requested.
	if out.ID != id {
		return nil, fmt.Errorf("failed to read synthetic %s: OpenObserve returned another check", id)
	}
	return &out, nil
}

// SyntheticListItem is one check of the list endpoint.
type SyntheticListItem struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	FolderID string `json:"folder_id"`
	Enabled  bool   `json:"enabled"`
}

// FindSynthetics returns every check named name; names are not unique, so there may be several.
func (c *Client) FindSynthetics(ctx context.Context, org, name string) ([]SyntheticListItem, error) {
	var found []SyntheticListItem
	const pageSize = 500
	for page := 0; ; page++ {
		url := fmt.Sprintf("%s/api/%s/synthetics?page=%d&page_size=%d", c.BaseURL, neturl.PathEscape(org), page, pageSize)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, fmt.Errorf("failed to create request: %w", err)
		}
		body, err := c.send(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("failed to list synthetics: %w", err)
		}
		var out struct {
			Checks []SyntheticListItem `json:"checks"`
			Total  int                 `json:"total"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			return nil, fmt.Errorf("failed to decode synthetics: %w", err)
		}
		for _, s := range out.Checks {
			if s.Name == name {
				found = append(found, s)
			}
		}
		if len(out.Checks) < pageSize || (page+1)*pageSize >= out.Total {
			return found, nil
		}
	}
}

// MoveSynthetic moves a check into another synthetics folder; the update endpoint does not.
func (c *Client) MoveSynthetic(ctx context.Context, org, id, fromFolderID, toFolderID string) error {
	url := fmt.Sprintf("%s/api/v2/%s/synthetics/move?folder=%s", c.BaseURL, neturl.PathEscape(org), neturl.QueryEscape(fromFolderID))
	body := map[string]interface{}{"synthetic_ids": []string{id}, "dst_folder_id": toFolderID}
	if _, err := c.sendJSON(ctx, http.MethodPatch, url, body); err != nil {
		return fmt.Errorf("failed to move synthetic %s: %w", id, err)
	}
	return nil
}

// DeleteSynthetic deletes a check; one already gone counts as deleted.
func (c *Client) DeleteSynthetic(ctx context.Context, org, id, folderID string) error {
	url := syntheticURL(c.BaseURL, org, id)
	if folderID != "" {
		url += "?folder=" + neturl.QueryEscape(folderID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	if _, err := c.send(ctx, req); err != nil && (!IsNotFoundError(err) || IsSyntheticsDisabled(err)) {
		return fmt.Errorf("failed to delete synthetic %s: %w", id, err)
	}
	return nil
}

// IsSyntheticsDisabled reports the catch-all 404 (no JSON code) of a server whose synthetics routes are off.
func IsSyntheticsDisabled(err error) bool {
	return IsNotFoundError(err) && !strings.Contains(err.Error(), `"code"`)
}

func syntheticURL(base, org, id string) string {
	return fmt.Sprintf("%s/api/%s/synthetics/%s", base, neturl.PathEscape(org), neturl.PathEscape(id))
}
