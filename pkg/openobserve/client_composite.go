package openobserve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
)

// CompositeChild is one alert a composite expression refers to, as the validate endpoint resolves it.
type CompositeChild struct {
	AlertID    string  `json:"alert_id"`
	Accessible bool    `json:"accessible"`
	Name       *string `json:"name,omitempty"`
	AlertType  *string `json:"alert_type,omitempty"`
	FolderID   *string `json:"folder_id,omitempty"`
	Enabled    *bool   `json:"enabled,omitempty"`
	Level      *string `json:"level,omitempty"`
	Stale      *bool   `json:"stale,omitempty"`
	Truth      *bool   `json:"truth,omitempty"`
}

// CompositeWarning is one problem the validate endpoint found, such as a child that does not exist.
type CompositeWarning struct {
	Code    string `json:"code"`
	AlertID string `json:"alert_id"`
}

// CompositeValidation is the answer of POST /api/v2/{org}/alerts/composites/validate.
type CompositeValidation struct {
	Valid               bool               `json:"valid"`
	CanonicalExpression *string            `json:"canonical_expression,omitempty"`
	Children            []CompositeChild   `json:"children"`
	Result              *bool              `json:"result,omitempty"`
	ResultLevel         *string            `json:"result_level,omitempty"`
	Warnings            []CompositeWarning `json:"warnings"`
}

// CompositeReference is one composite alert that uses a given alert as a child.
type CompositeReference struct {
	AlertID  string `json:"alert_id"`
	Name     string `json:"name"`
	FolderID string `json:"folder_id"`
}

// CompositeReferences is the answer of GET /api/v2/{org}/alerts/{id}/composite-references.
type CompositeReferences struct {
	References []CompositeReference `json:"references"`
	// HiddenReferenceCount counts referencing composites the caller may not read, so an empty list is not proof of none.
	HiddenReferenceCount int64 `json:"hidden_reference_count"`
}

// ValidateCompositeCondition asks the server to parse a composite_condition and resolve its children without saving anything.
func (c *Client) ValidateCompositeCondition(ctx context.Context, org string, condition json.RawMessage, compositeID string) (*CompositeValidation, error) {
	body := map[string]interface{}{"composite_condition": condition}
	if compositeID != "" {
		body["composite_id"] = compositeID
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal composite condition: %w", err)
	}
	url := fmt.Sprintf("%s/api/v2/%s/alerts/composites/validate", c.BaseURL, neturl.PathEscape(org))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	respBody, err := c.send(ctx, req)
	if err != nil {
		return nil, err
	}
	var out CompositeValidation
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, fmt.Errorf("failed to decode validation result: %w", err)
	}
	return &out, nil
}

// ListCompositeReferences returns the composite alerts that use alertID as a child.
func (c *Client) ListCompositeReferences(ctx context.Context, org, alertID string) (*CompositeReferences, error) {
	url := fmt.Sprintf("%s/api/v2/%s/alerts/%s/composite-references", c.BaseURL, neturl.PathEscape(org), neturl.PathEscape(alertID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	respBody, err := c.send(ctx, req)
	if err != nil {
		return nil, err
	}
	var out CompositeReferences
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, fmt.Errorf("failed to decode composite references: %w", err)
	}
	return &out, nil
}
