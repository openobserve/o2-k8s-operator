package openobserve

import (
	"context"
	"fmt"
	"net/http"
	neturl "net/url"
)

// SetPipelineEnabled pauses or resumes a pipeline via PUT /api/{org}/pipelines/{id}/enable?value=
func (c *Client) SetPipelineEnabled(ctx context.Context, org, pipelineID string, enabled bool) error {
	url := fmt.Sprintf("%s/api/%s/pipelines/%s/enable?value=%t", c.BaseURL, neturl.PathEscape(org),
		neturl.PathEscape(pipelineID), enabled)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	_, err = c.send(ctx, req)
	return err
}
