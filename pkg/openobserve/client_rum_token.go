package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
)

// RumToken is the signed-in user's RUM token for an organization; the server never returns another user's.
type RumToken struct {
	User     string  `json:"user"`
	RumToken *string `json:"rum_token"`
}

// GetRumToken reads GET /api/{org}/rumtoken, which wraps the token in "data".
func (c *Client) GetRumToken(ctx context.Context, org string) (*RumToken, error) {
	url := fmt.Sprintf("%s/api/%s/rumtoken", c.BaseURL, neturl.PathEscape(org))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if err != nil {
		return nil, err
	}
	var out struct {
		Data RumToken `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("failed to decode RUM token: %w", err)
	}
	return &out.Data, nil
}
