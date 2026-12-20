package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
)

// IngestionToken is an org-level ingestion token as the create and the list return it; Token is a live credential.
type IngestionToken struct {
	Name        string `json:"name"`
	Token       string `json:"token"`
	Description string `json:"description"`
	IsDefault   bool   `json:"is_default"`
	Enabled     bool   `json:"enabled"`
	CreatedBy   string `json:"created_by"`
	CreatedAt   int64  `json:"created_at"`
}

// String describes the token without its value, so printing one never leaks the credential.
func (t IngestionToken) String() string {
	return fmt.Sprintf("IngestionToken{Name:%s Enabled:%t IsDefault:%t}", t.Name, t.Enabled, t.IsDefault)
}

// GoString is String for %#v.
func (t IngestionToken) GoString() string { return t.String() }

// ListIngestionTokens lists the organization's ingestion tokens; the answer carries every token value, so never log it.
func (c *Client) ListIngestionTokens(ctx context.Context, org string) ([]IngestionToken, error) {
	body, err := c.sendNoBody(ctx, http.MethodGet, orgURL(c.BaseURL, org, false, "/ingestion-tokens"))
	if err != nil {
		return nil, fmt.Errorf("failed to list ingestion tokens: %w", err)
	}
	var out struct {
		Data []IngestionToken `json:"data"`
	}
	// The decode error is dropped because it can quote the body, which holds the tokens.
	if json.Unmarshal(body, &out) != nil {
		return nil, fmt.Errorf("failed to decode the ingestion token list")
	}
	return out.Data, nil
}

// GetIngestionToken reads one token from the list, the only read OpenObserve offers; nil means there is none by that name.
func (c *Client) GetIngestionToken(ctx context.Context, org, name string) (*IngestionToken, error) {
	list, err := c.ListIngestionTokens(ctx, org)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Name == name {
			return &list[i], nil
		}
	}
	return nil, nil
}

// CreateIngestionToken creates an enabled token and returns it with its value.
func (c *Client) CreateIngestionToken(ctx context.Context, org, name, description string) (*IngestionToken, error) {
	req := map[string]string{"name": name}
	if description != "" {
		req["description"] = description
	}
	body, err := c.sendJSON(ctx, http.MethodPost, orgURL(c.BaseURL, org, false, "/ingestion-tokens"), req)
	if err != nil {
		return nil, fmt.Errorf("failed to create ingestion token %s: %w", name, err)
	}
	var out struct {
		Data IngestionToken `json:"data"`
	}
	if json.Unmarshal(body, &out) != nil || out.Data.Token == "" {
		return nil, fmt.Errorf("OpenObserve created ingestion token %s but returned no token", name)
	}
	return &out.Data, nil
}

// SetIngestionTokenEnabled enables or disables a token; disabling is the closest thing to a delete OpenObserve offers.
func (c *Client) SetIngestionTokenEnabled(ctx context.Context, org, name string, enabled bool) error {
	u := orgURL(c.BaseURL, org, false, "/ingestion-tokens/"+neturl.PathEscape(name))
	if _, err := c.sendJSON(ctx, http.MethodPatch, u, map[string]bool{"enabled": enabled}); err != nil {
		return fmt.Errorf("failed to switch ingestion token %s: %w", name, err)
	}
	return nil
}

// IsIngestionTokenExists reports a create refused because a token, possibly disabled, already has the name.
func IsIngestionTokenExists(err error) bool {
	code, body := APIStatus(err)
	return code == http.StatusBadRequest && strings.Contains(strings.ToLower(body), "already exists")
}
