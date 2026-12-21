package openobserve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
)

// SavedView is a saved explorer view as GET /api/{org}/savedviews/{id} returns it.
type SavedView struct {
	ViewID   string          `json:"view_id"`
	ViewName string          `json:"view_name"`
	ViewType string          `json:"view_type,omitempty"`
	Data     json.RawMessage `json:"data,omitempty"`
}

// Type is the view's type; servers that predate view types only have logs views.
func (v *SavedView) Type() string {
	if v.ViewType == "" {
		return "logs"
	}
	return v.ViewType
}

// savedViewWrite is the body of a create (with a type) or an update (which keeps the type).
type savedViewWrite struct {
	Data     json.RawMessage `json:"data"`
	ViewName string          `json:"view_name"`
	ViewType string          `json:"view_type,omitempty"`
}

// ListSavedViews lists the organization's views without their data.
func (c *Client) ListSavedViews(ctx context.Context, org string) ([]SavedView, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/%s/savedviews", c.BaseURL, org), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to list saved views: %w", err)
	}
	var out struct {
		Views []SavedView `json:"views"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("failed to decode saved views: %w", err)
	}
	return out.Views, nil
}

// FindSavedView returns the view of viewType named name, compared ignoring case as the server does, or nil.
func (c *Client) FindSavedView(ctx context.Context, org, viewType, name string) (*SavedView, error) {
	views, err := c.ListSavedViews(ctx, org)
	if err != nil {
		return nil, err
	}
	for i := range views {
		if strings.EqualFold(views[i].ViewName, name) && views[i].Type() == viewType {
			return &views[i], nil
		}
	}
	return nil, nil
}

// GetSavedView reads a view; it returns nil when the view does not exist.
func (c *Client) GetSavedView(ctx context.Context, org, viewID string) (*SavedView, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, savedViewURL(c.BaseURL, org, viewID), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if IsSavedViewMissing(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read saved view %s: %w", viewID, err)
	}
	var out SavedView
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("failed to decode saved view %s: %w", viewID, err)
	}
	if out.ViewID == "" {
		return nil, nil
	}
	return &out, nil
}

// SaveSavedView creates a view when viewID is empty, otherwise replaces its name and data; it returns the view ID.
func (c *Client) SaveSavedView(ctx context.Context, org, viewID, viewType, name string, data json.RawMessage) (string, error) {
	method, url := http.MethodPost, fmt.Sprintf("%s/api/%s/savedviews", c.BaseURL, org)
	payload := savedViewWrite{Data: data, ViewName: name, ViewType: viewType}
	if viewID != "" {
		// The server keeps the type a view was created with.
		method, url, payload.ViewType = http.MethodPut, savedViewURL(c.BaseURL, org, viewID), ""
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("failed to marshal saved view: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.send(ctx, req)
	if err != nil {
		return "", fmt.Errorf("failed to save saved view %s: %w", name, err)
	}
	if viewID != "" {
		return viewID, nil
	}
	var created struct {
		ViewID string `json:"view_id"`
	}
	if err := json.Unmarshal(resp, &created); err != nil || created.ViewID == "" {
		return "", fmt.Errorf("OpenObserve created saved view %s but returned no view_id", name)
	}
	return created.ViewID, nil
}

// DeleteSavedView deletes a view; a view that is already gone counts as deleted.
func (c *Client) DeleteSavedView(ctx context.Context, org, viewID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, savedViewURL(c.BaseURL, org, viewID), nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	if _, err := c.send(ctx, req); err != nil && !IsSavedViewMissing(err) {
		return fmt.Errorf("failed to delete saved view %s: %w", viewID, err)
	}
	return nil
}

// IsSavedViewMissing reports the answer for a view that does not exist: 404, or 400 "does not exist" on older servers.
func IsSavedViewMissing(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "(status 404)") || (strings.Contains(msg, "(status 400)") && strings.Contains(msg, "does not exist"))
}

func savedViewURL(base, org, viewID string) string {
	return fmt.Sprintf("%s/api/%s/savedviews/%s", base, org, neturl.PathEscape(viewID))
}
