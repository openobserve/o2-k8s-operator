package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
)

// StreamStats are the size figures the stream list reports for each stream.
type StreamStats struct {
	DocNum         int64   `json:"doc_num"`
	DocTimeMin     int64   `json:"doc_time_min"`
	DocTimeMax     int64   `json:"doc_time_max"`
	StorageSize    float64 `json:"storage_size"`
	CompressedSize float64 `json:"compressed_size"`
}

// StreamListItem is a stream as GET /api/{org}/streams lists it: its settings and its size.
type StreamListItem struct {
	StreamDetails
	Stats StreamStats `json:"stats"`
}

// ListStreamDetails lists the streams of streamType ("" for every type) with their settings but without their schema.
func (c *Client) ListStreamDetails(ctx context.Context, org, streamType string) ([]StreamListItem, error) {
	url := fmt.Sprintf("%s/api/%s/streams?fetchSchema=false", c.BaseURL, neturl.PathEscape(org))
	if streamType != "" {
		url += "&type=" + neturl.QueryEscape(streamType)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to list streams: %w", err)
	}
	var out struct {
		List []StreamListItem `json:"list"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("failed to decode streams: %w", err)
	}
	return out.List, nil
}
