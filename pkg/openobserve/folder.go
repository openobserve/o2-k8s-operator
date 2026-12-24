package openobserve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
)

// FolderTypes are the folder types OpenObserve accepts.
var FolderTypes = []string{"dashboards", "alerts", "reports", "synthetics", "downtimes"}

// folderWrite is the body of a folder create or update; Icon is left out when nil.
type folderWrite struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Icon        *string `json:"icon,omitempty"`
}

// SaveFolder creates a folder when folderID is empty, otherwise replaces its name, description and icon.
// The update replaces the whole folder, so a nil icon is sent as the folder's current icon.
func (c *Client) SaveFolder(ctx context.Context, org, folderType, folderID, name, description string, icon *string) (*FolderResponse, error) {
	method := http.MethodPost
	url := fmt.Sprintf("%s/api/v2/%s/folders/%s", c.BaseURL, org, folderType)
	if folderID != "" {
		method = http.MethodPut
		url = fmt.Sprintf("%s/%s", url, neturl.PathEscape(folderID))
		if icon == nil {
			current, err := c.GetFolderByID(ctx, org, folderType, folderID)
			if err != nil {
				return nil, err
			}
			if current != nil {
				icon = current.Icon
			}
		}
	}
	body, err := json.Marshal(folderWrite{Name: name, Description: description, Icon: icon})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal folder: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to save folder: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := readReply(resp)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}
	if resp.StatusCode >= 400 {
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}
	out := &FolderResponse{FolderID: folderID, Name: name, Description: description, Icon: icon}
	// Older servers answer a write with an empty body; the request already says what was stored.
	if len(bytes.TrimSpace(respBody)) > 0 {
		var got FolderResponse
		if json.Unmarshal(respBody, &got) == nil && got.FolderID != "" {
			out.FolderID = got.FolderID
		}
	}
	if out.FolderID == "" {
		// A create answered without an ID is read back by name, so the caller never records a folder it cannot address.
		created, err := c.GetFolderByName(ctx, org, folderType, name)
		if err != nil {
			return nil, fmt.Errorf("folder %q was created but its ID cannot be read back: %w", name, err)
		}
		if created == nil || created.FolderID == "" {
			return nil, fmt.Errorf("folder %q was created but OpenObserve returned no ID for it", name)
		}
		out.FolderID = created.FolderID
	}
	return out, nil
}

// FolderItemCount returns how many dashboards or alerts a folder holds; known is false for other folder types.
func (c *Client) FolderItemCount(ctx context.Context, org, folderType, folderID string) (count int, known bool, err error) {
	var url, listKey string
	switch folderType {
	case "dashboards":
		url, listKey = fmt.Sprintf("%s/api/%s/dashboards?folder=%s", c.BaseURL, org, neturl.QueryEscape(folderID)), "dashboards"
	case "alerts":
		url, listKey = fmt.Sprintf("%s/api/v2/%s/alerts?folder=%s", c.BaseURL, org, neturl.QueryEscape(folderID)), "list"
	default:
		return 0, false, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, false, fmt.Errorf("failed to create request: %w", err)
	}
	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return 0, false, fmt.Errorf("failed to list the folder's %s: %w", folderType, err)
	}
	defer resp.Body.Close()
	body, err := readReply(resp)
	if err != nil {
		return 0, false, fmt.Errorf("failed to read response: %w", err)
	}
	if resp.StatusCode >= 400 {
		return 0, false, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(body))
	}
	var list map[string]json.RawMessage
	if err := json.Unmarshal(body, &list); err != nil {
		return 0, false, fmt.Errorf("failed to decode the folder's %s: %w", folderType, err)
	}
	var items []json.RawMessage
	if raw, ok := list[listKey]; ok && len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &items); err != nil {
			return 0, false, fmt.Errorf("failed to decode the folder's %s: %w", folderType, err)
		}
	}
	return len(items), true, nil
}
