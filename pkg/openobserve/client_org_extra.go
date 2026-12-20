package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
)

// fleetListPageSize is the largest page the fleet lists serve.
const fleetListPageSize = 1000

// FleetConfigSummary is a collector configuration as its list shows it.
type FleetConfigSummary struct {
	ID            string `json:"id"`
	Description   string `json:"description"`
	LatestVersion int64  `json:"latest_version"`
	LiveVersion   *int64 `json:"live_version"`
	Collectors    int64  `json:"collectors"`
	Fleets        []struct {
		ID   string  `json:"id"`
		Name *string `json:"name"`
	} `json:"fleets"`
	UpdatedAt int64  `json:"updated_at"`
	UpdatedBy string `json:"updated_by"`
}

// FleetConfigVersionInfo is one published version of a configuration.
type FleetConfigVersionInfo struct {
	Version int64   `json:"version"`
	Author  string  `json:"author"`
	At      int64   `json:"at"`
	Message string  `json:"message"`
	Live    bool    `json:"live"`
	State   *string `json:"state"`
}

// FleetConfigDetail is a configuration with its unpublished draft and its versions.
type FleetConfigDetail struct {
	FleetConfigSummary
	Draft *struct {
		YAML string `json:"yaml"`
		By   string `json:"by"`
		At   int64  `json:"at"`
	} `json:"draft"`
	Versions []FleetConfigVersionInfo `json:"versions"`
}

// FleetTokenInfo is an enrollment token as listed; it never carries the token value, which the list returns to writers.
type FleetTokenInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Prefix    string `json:"prefix"`
	CreatedAt int64  `json:"created_at"`
	ExpiresAt *int64 `json:"expires_at"`
	Uses      int64  `json:"uses"`
	MaxUses   *int64 `json:"max_uses"`
	Revoked   bool   `json:"revoked"`
	Fleet     struct {
		ID   string  `json:"id"`
		Name *string `json:"name"`
	} `json:"fleet"`
}

// ListFleets lists the organization's fleets; the server creates the built-in default fleet on the first list.
func (c *Client) ListFleets(ctx context.Context, org string) ([]Fleet, error) {
	var out []Fleet
	err := c.fleetPages(ctx, org, "/fleets", func(raw json.RawMessage) error {
		var page []Fleet
		err := json.Unmarshal(raw, &page)
		out = append(out, page...)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list fleets: %w", err)
	}
	return out, nil
}

// ListFleetConfigs lists the organization's collector configurations.
func (c *Client) ListFleetConfigs(ctx context.Context, org string) ([]FleetConfigSummary, error) {
	var out []FleetConfigSummary
	err := c.fleetPages(ctx, org, "/configs", func(raw json.RawMessage) error {
		var page []FleetConfigSummary
		err := json.Unmarshal(raw, &page)
		out = append(out, page...)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list fleet configurations: %w", err)
	}
	return out, nil
}

// GetFleetConfigDetail reads a configuration with its draft and versions; it returns nil when it does not exist.
func (c *Client) GetFleetConfigDetail(ctx context.Context, org, id string) (*FleetConfigDetail, error) {
	var out FleetConfigDetail
	if err := c.getJSON(ctx, fleetConfigURL(c.BaseURL, org, id), &out); err != nil {
		return nil, c.fleetMissingOr(ctx, "fleet configuration "+id, err)
	}
	if out.ID == "" {
		return nil, nil
	}
	return &out, nil
}

// ListFleetTokens lists the organization's enrollment tokens, revoked ones included, without their values.
func (c *Client) ListFleetTokens(ctx context.Context, org string) ([]FleetTokenInfo, error) {
	var out []FleetTokenInfo
	err := c.fleetPages(ctx, org, "/tokens", func(raw json.RawMessage) error {
		var page []FleetTokenInfo
		err := json.Unmarshal(raw, &page)
		out = append(out, page...)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list enrollment tokens: %w", err)
	}
	return out, nil
}

// fleetPages reads every page of a fleet list, handing each page's items to add.
func (c *Client) fleetPages(ctx context.Context, org, route string, add func(json.RawMessage) error) error {
	for offset, seen := 0, 0; ; offset += fleetListPageSize {
		var page struct {
			Total int               `json:"total"`
			Items []json.RawMessage `json:"items"`
		}
		url := fleetURL(c.BaseURL, org, fmt.Sprintf("%s?offset=%d&limit=%d", route, offset, fleetListPageSize))
		if err := c.getJSON(ctx, url, &page); err != nil {
			return c.classifyOff(ctx, fleetFeature, err)
		}
		raw, _ := json.Marshal(page.Items)
		if err := add(raw); err != nil {
			return fmt.Errorf("failed to decode the response: %w", err)
		}
		seen += len(page.Items)
		if len(page.Items) == 0 || seen >= page.Total {
			return nil
		}
	}
}
