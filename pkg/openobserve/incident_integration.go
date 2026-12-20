package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
)

var incidentIntegrationFeature = enterpriseFeature{
	name:        "Incident integrations",
	ownNotFound: func(body string) bool { return strings.Contains(strings.ToLower(body), "integration not found") },
	disabled:    map[string]string{"External alert sources not enabled": "O2_INCIDENTS_ENABLED is not true"},
}

// IncidentIntegration is an integration as the create and the list return it; the token is withheld from a caller who may not rotate it.
type IncidentIntegration struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	SourceType   string          `json:"source_type"`
	Token        string          `json:"token,omitempty"`
	Enabled      bool            `json:"enabled"`
	Config       json.RawMessage `json:"config,omitempty"`
	Destinations []string        `json:"destinations"`
}

// IncidentEventsPath is the path senders post alerts to, relative to the endpoint; it carries the token.
func IncidentEventsPath(org, token string) string {
	return fmt.Sprintf("/api/v2/%s/incidents/events/%s", neturl.PathEscape(org), neturl.PathEscape(token))
}

// CreateIncidentIntegration creates an integration and returns it with its token.
func (c *Client) CreateIncidentIntegration(ctx context.Context, org, name, sourceType string, config json.RawMessage, destinations []string) (*IncidentIntegration, error) {
	body := map[string]interface{}{"name": name, "source_type": sourceType, "destinations": nonNilStrings(destinations)}
	if len(config) > 0 {
		body["config"] = config
	} else {
		body["config"] = map[string]interface{}{}
	}
	resp, err := c.sendJSON(ctx, http.MethodPost, orgURL(c.BaseURL, org, true, "/incidents/integrations"), body)
	if err != nil {
		return nil, fmt.Errorf("failed to create incident integration %s: %w", name, c.classify(ctx, incidentIntegrationFeature, err))
	}
	var out IncidentIntegration
	if err := json.Unmarshal(resp, &out); err != nil || out.ID == "" {
		return nil, fmt.Errorf("OpenObserve created incident integration %s but returned no id", name)
	}
	return &out, nil
}

// IncidentIntegrationExists checks an integration by its senders route, which unlike the list never creates the org's default integration.
func (c *Client) IncidentIntegrationExists(ctx context.Context, org, id string) (bool, error) {
	if err := c.getJSON(ctx, incidentIntegrationURL(c.BaseURL, org, id)+"/senders", nil); err != nil {
		err = c.classify(ctx, incidentIntegrationFeature, err)
		if IsNotFoundError(err) && !IsEnterpriseRequired(err) && !IsFeatureDisabled(err) {
			return false, nil
		}
		return false, fmt.Errorf("failed to check incident integration %s: %w", id, err)
	}
	return true, nil
}

// ListIncidentIntegrations lists the organization's integrations; the server creates its built-in default integration on the first list.
func (c *Client) ListIncidentIntegrations(ctx context.Context, org string) ([]IncidentIntegration, error) {
	var out struct {
		Integrations []IncidentIntegration `json:"integrations"`
	}
	if err := c.getJSON(ctx, orgURL(c.BaseURL, org, true, "/incidents/integrations"), &out); err != nil {
		return nil, fmt.Errorf("failed to list incident integrations: %w", c.classify(ctx, incidentIntegrationFeature, err))
	}
	return out.Integrations, nil
}

// UpdateIncidentIntegration sets an integration's name and destinations.
func (c *Client) UpdateIncidentIntegration(ctx context.Context, org, id, name string, destinations []string) error {
	body := map[string]interface{}{"name": name, "destinations": nonNilStrings(destinations)}
	if _, err := c.sendJSON(ctx, http.MethodPatch, incidentIntegrationURL(c.BaseURL, org, id), body); err != nil {
		return fmt.Errorf("failed to update incident integration %s: %w", name, c.classify(ctx, incidentIntegrationFeature, err))
	}
	return nil
}

// SetIncidentIntegrationEnabled switches an integration on or off.
func (c *Client) SetIncidentIntegrationEnabled(ctx context.Context, org, id string, enabled bool) error {
	if _, err := c.sendJSON(ctx, http.MethodPatch, incidentIntegrationURL(c.BaseURL, org, id)+"/enable", map[string]bool{"enabled": enabled}); err != nil {
		return fmt.Errorf("failed to switch incident integration %s: %w", id, c.classify(ctx, incidentIntegrationFeature, err))
	}
	return nil
}

// RotateIncidentIntegrationToken issues a new token and returns it; the old one stops working at once.
func (c *Client) RotateIncidentIntegrationToken(ctx context.Context, org, id string) (string, error) {
	resp, err := c.sendNoBody(ctx, http.MethodPost, incidentIntegrationURL(c.BaseURL, org, id)+"/rotate")
	if err != nil {
		return "", fmt.Errorf("failed to rotate the token of incident integration %s: %w", id, c.classify(ctx, incidentIntegrationFeature, err))
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(resp, &out); err != nil || out.Token == "" {
		return "", fmt.Errorf("OpenObserve rotated the token of incident integration %s but returned none", id)
	}
	return out.Token, nil
}

// DeleteIncidentIntegration deletes an integration; one already gone counts as deleted.
func (c *Client) DeleteIncidentIntegration(ctx context.Context, org, id string) error {
	if _, err := c.sendNoBody(ctx, http.MethodDelete, incidentIntegrationURL(c.BaseURL, org, id)); err != nil {
		err = c.classify(ctx, incidentIntegrationFeature, err)
		if IsNotFoundError(err) && !IsEnterpriseRequired(err) && !IsFeatureDisabled(err) {
			return nil
		}
		return fmt.Errorf("failed to delete incident integration %s: %w", id, err)
	}
	return nil
}

// IsNameTaken reports a create or rename refused because another object of the organization has the name.
func IsNameTaken(err error) bool {
	code, body := APIStatus(err)
	lower := strings.ToLower(body)
	return code >= 400 && (strings.Contains(lower, "already exists") || strings.Contains(lower, "unique") || strings.Contains(lower, "duplicate"))
}

func incidentIntegrationURL(base, org, id string) string {
	return orgURL(base, org, true, "/incidents/integrations/"+neturl.PathEscape(id))
}
