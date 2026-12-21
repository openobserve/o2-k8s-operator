package openobserve

import (
	"context"
	"fmt"
	"net/http"
)

// OncallRoutingConfig is an organization's on-call routing configuration; an organization that never set it reads null.
type OncallRoutingConfig struct {
	DefaultTeamID   *string `json:"default_team_id"`
	DefaultTeamName *string `json:"default_team_name"`
}

// GetOncallRoutingConfig reads the organization's default on-call team.
func (c *Client) GetOncallRoutingConfig(ctx context.Context, org string) (*OncallRoutingConfig, error) {
	var out OncallRoutingConfig
	if err := c.getJSON(ctx, oncallURL(c.BaseURL, org, "/routing/config"), &out); err != nil {
		return nil, fmt.Errorf("failed to read the on-call routing config: %w", c.classify(ctx, oncallFeature, err))
	}
	return &out, nil
}

// SetOncallRoutingConfig nominates the organization's default team, or clears it when teamID is nil.
func (c *Client) SetOncallRoutingConfig(ctx context.Context, org string, teamID *string) error {
	body := map[string]interface{}{}
	if teamID != nil {
		body["default_team_id"] = *teamID
	}
	if err := c.oncallJSON(ctx, http.MethodPut, oncallURL(c.BaseURL, org, "/routing/config"), body, nil); err != nil {
		return fmt.Errorf("failed to set the on-call routing config: %w", err)
	}
	return nil
}
