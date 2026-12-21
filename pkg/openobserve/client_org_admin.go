package openobserve

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// OrgRename changes an organization's display name; its identifier, and so every API path, stays the same.
func (c *Client) OrgRename(ctx context.Context, org, newName string) error {
	if strings.TrimSpace(newName) == "" {
		return errors.New("the new organization name is empty")
	}
	if _, err := c.sendJSON(ctx, http.MethodPut, orgURL(c.BaseURL, org, false, "/rename"), map[string]string{"new_name": newName}); err != nil {
		return fmt.Errorf("failed to rename organization %s: %w", org, err)
	}
	return nil
}
