package openobserve

import (
	"context"
	"fmt"
	"sort"
)

// FGAResource is a resource type a custom role's permission can name.
type FGAResource struct {
	Key         string `json:"key"`
	DisplayName string `json:"display_name"`
	Order       int    `json:"order"`
	Parent      string `json:"parent"`
	Visible     bool   `json:"visible"`
	HasEntities bool   `json:"has_entities"`
}

// FGAResources lists the resource types permissions can name, in the server's order.
func (c *Client) FGAResources(ctx context.Context, org string) ([]FGAResource, error) {
	var out []FGAResource
	if err := c.getJSON(ctx, orgURL(c.BaseURL, org, false, "/resources"), &out); err != nil {
		return nil, fmt.Errorf("failed to list resources: %w", c.classifyFGA(ctx, err))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Order < out[j].Order })
	return out, nil
}
