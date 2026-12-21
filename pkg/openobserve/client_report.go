package openobserve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"strings"
)

// ReportListItem is one row of GET /api/v2/{org}/reports.
type ReportListItem struct {
	ReportID    string `json:"report_id"`
	FolderID    string `json:"folder_id"`
	FolderName  string `json:"folder_name"`
	Name        string `json:"name"`
	Owner       string `json:"owner,omitempty"`
	Description string `json:"description,omitempty"`
	CreatedAt   int64  `json:"created_at"`
	Enabled     bool   `json:"enabled"`
	// IsCached is true for a report without recipients, which only renders its dashboards to warm the cache.
	IsCached  bool   `json:"is_cached"`
	LastRunAt *int64 `json:"last_run_at,omitempty"`
	NextRunAt *int64 `json:"next_run_at,omitempty"`
}

// ListReports lists the reports of folderID, or of every folder when it is empty, once each.
func (c *Client) ListReports(ctx context.Context, org, folderID string) ([]ReportListItem, error) {
	url := reportsURL(c.BaseURL, org)
	if folderID != "" {
		url += "?folder=" + neturl.QueryEscape(folderID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to list reports: %w", err)
	}
	var rows []ReportListItem
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("failed to decode reports: %w", err)
	}
	// Older servers list a report once per dashboard it renders.
	seen := make(map[string]bool, len(rows))
	out := rows[:0]
	for _, r := range rows {
		if !seen[r.ReportID] {
			seen[r.ReportID] = true
			out = append(out, r)
		}
	}
	return out, nil
}

// GetReportRaw returns a report as the server stores it (camelCase at the top level), or nil when there is none.
func (c *Client) GetReportRaw(ctx context.Context, org, reportID string) (map[string]interface{}, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reportsURL(c.BaseURL, org)+"/"+neturl.PathEscape(reportID), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if IsReportNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read report %s: %w", reportID, err)
	}
	var out map[string]interface{}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("failed to decode report %s: %w", reportID, err)
	}
	return out, nil
}

// CreateReportRaw creates a report in folderID ("" for the default folder); the server answers without its ID.
func (c *Client) CreateReportRaw(ctx context.Context, org, folderID string, body []byte) error {
	url := reportsURL(c.BaseURL, org)
	if folderID != "" {
		url += "?folder=" + neturl.QueryEscape(folderID)
	}
	return c.sendReport(ctx, http.MethodPost, url, body)
}

// UpdateReportRaw replaces a report and, when moveTo is set, moves it to that report folder in the same call.
func (c *Client) UpdateReportRaw(ctx context.Context, org, reportID, moveTo string, body []byte) error {
	url := reportsURL(c.BaseURL, org) + "/" + neturl.PathEscape(reportID)
	if moveTo != "" {
		url += "?folder=" + neturl.QueryEscape(moveTo)
	}
	return c.sendReport(ctx, http.MethodPut, url, body)
}

// DeleteReport deletes a report; IsReportNotFound tells a report that does not exist.
func (c *Client) DeleteReport(ctx context.Context, org, reportID string) error {
	return c.sendReport(ctx, http.MethodDelete, reportsURL(c.BaseURL, org)+"/"+neturl.PathEscape(reportID), nil)
}

// IsReportNotFound reports the 404 the reports API answers for a report that does not exist.
func IsReportNotFound(err error) bool {
	return IsNotFoundError(err) && strings.Contains(strings.ToLower(err.Error()), "report not found")
}

func (c *Client) sendReport(ctx context.Context, method, url string, body []byte) error {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	_, err = c.send(ctx, req)
	return err
}

func reportsURL(base, org string) string {
	return fmt.Sprintf("%s/api/v2/%s/reports", base, neturl.PathEscape(org))
}
