package openobserve

import (
	"context"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
	"time"
)

var regexPatternFeature = enterpriseFeature{
	name:        "Regex patterns",
	ownNotFound: func(body string) bool { return strings.Contains(body, "Pattern with id") },
}

// regexPatternSettle bounds the wait for a new pattern to reach the server's in-memory registry, which by-ID calls read.
var (
	regexPatternSettle = 20 * time.Second
	regexPatternPoll   = 500 * time.Millisecond
)

// RegexPattern is a pattern as the server returns it.
type RegexPattern struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Pattern     string `json:"pattern"`
}

// PatternAssociation is one pattern applied to one stream field; the server needs every field in a write.
type PatternAssociation struct {
	Field       string `json:"field"`
	PatternName string `json:"pattern_name"`
	Description string `json:"description"`
	Pattern     string `json:"pattern"`
	PatternID   string `json:"pattern_id"`
	Policy      string `json:"policy"`
	ApplyAt     string `json:"apply_at"`
}

// CreateRegexPattern creates a pattern and returns it as stored, found by name since the create answers no id.
func (c *Client) CreateRegexPattern(ctx context.Context, org, name, description, pattern string) (*RegexPattern, error) {
	body := RegexPattern{Name: name, Description: description, Pattern: pattern}
	if _, err := c.sendJSON(ctx, http.MethodPost, orgURL(c.BaseURL, org, false, "/re_patterns"), body); err != nil {
		return nil, fmt.Errorf("failed to create regex pattern %s: %w", name, c.classify(ctx, regexPatternFeature, err))
	}
	p, err := c.FindRegexPattern(ctx, org, name)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("OpenObserve created regex pattern %s but does not list it", name)
	}
	return p, nil
}

// ListRegexPatterns lists the organization's patterns from the database.
func (c *Client) ListRegexPatterns(ctx context.Context, org string) ([]RegexPattern, error) {
	var out struct {
		Patterns []RegexPattern `json:"patterns"`
	}
	if err := c.getJSON(ctx, orgURL(c.BaseURL, org, false, "/re_patterns"), &out); err != nil {
		return nil, fmt.Errorf("failed to list regex patterns: %w", c.classify(ctx, regexPatternFeature, err))
	}
	return out.Patterns, nil
}

// FindRegexPattern returns the pattern named name, unique in the organization, or nil.
func (c *Client) FindRegexPattern(ctx context.Context, org, name string) (*RegexPattern, error) {
	list, err := c.ListRegexPatterns(ctx, org)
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

// GetRegexPattern reads a pattern from the list, which unlike GET by id sees a pattern the registry has not loaded yet.
func (c *Client) GetRegexPattern(ctx context.Context, org, id string) (*RegexPattern, error) {
	list, err := c.ListRegexPatterns(ctx, org)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, nil
}

// UpdateRegexPattern replaces a pattern's expression; the server ignores name and description on update.
func (c *Client) UpdateRegexPattern(ctx context.Context, org string, p *RegexPattern) error {
	err := c.whileRegistrySettles(ctx, org, p.ID, isRegexPatternUnknown, func() error {
		_, err := c.sendJSON(ctx, http.MethodPut, regexPatternURL(c.BaseURL, org, p.ID), RegexPattern{Name: p.Name, Description: p.Description, Pattern: p.Pattern})
		return err
	})
	if err != nil {
		return fmt.Errorf("failed to update regex pattern %s: %w", p.Name, c.classify(ctx, regexPatternFeature, err))
	}
	return nil
}

// DeleteRegexPattern deletes a pattern; one already gone counts as deleted.
func (c *Client) DeleteRegexPattern(ctx context.Context, org, id string) error {
	err := c.whileRegistrySettles(ctx, org, id, isRegexPatternUnknown, func() error {
		_, err := c.sendNoBody(ctx, http.MethodDelete, regexPatternURL(c.BaseURL, org, id))
		return err
	})
	if err == nil {
		return nil
	}
	if isRegexPatternUnknown(err) {
		if stored, listErr := c.GetRegexPattern(ctx, org, id); listErr == nil && stored == nil {
			return nil
		}
	}
	return fmt.Errorf("failed to delete regex pattern %s: %w", id, c.classify(ctx, regexPatternFeature, err))
}

// IsRegexPatternInUse reports the refusal to delete a pattern still applied to a stream field.
func IsRegexPatternInUse(err error) bool {
	code, body := APIStatus(err)
	return code == http.StatusBadRequest && strings.Contains(body, "Cannot delete pattern, associated with")
}

// isRegexPatternUnknown is the 404 (or the 400 of a stream settings write) of a pattern the node's registry has not loaded.
func isRegexPatternUnknown(err error) bool {
	code, body := APIStatus(err)
	return (code == http.StatusNotFound && strings.Contains(body, "Pattern with id")) ||
		(code == http.StatusBadRequest && strings.Contains(body, "pattern with id"))
}

// whileRegistrySettles retries fn while it fails with a pending error for a pattern the database already holds.
func (c *Client) whileRegistrySettles(ctx context.Context, org, id string, pending func(error) bool, fn func() error) error {
	deadline := time.Now().Add(regexPatternSettle)
	for {
		err := fn()
		if err == nil || !pending(err) || time.Now().After(deadline) {
			return err
		}
		if stored, listErr := c.GetRegexPattern(ctx, org, id); listErr != nil || stored == nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(regexPatternPoll):
		}
	}
}

// GetStreamPatternAssociations reads a stream's pattern associations; found is false when the stream does not exist.
func (c *Client) GetStreamPatternAssociations(ctx context.Context, org, streamType, stream string) ([]PatternAssociation, bool, error) {
	var out struct {
		Name                string               `json:"name"`
		PatternAssociations []PatternAssociation `json:"pattern_associations"`
	}
	url := orgURL(c.BaseURL, org, false, fmt.Sprintf("/streams/%s/schema?type=%s", neturl.PathEscape(stream), neturl.QueryEscape(streamType)))
	if err := c.getJSON(ctx, url, &out); err != nil {
		if IsNotFoundError(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("failed to read the pattern associations of %s stream %s: %w", streamType, stream, err)
	}
	if out.Name == "" {
		return nil, false, nil
	}
	return out.PatternAssociations, true, nil
}

// UpdateStreamPatternAssociations applies an association delta to a stream; other settings are left alone.
func (c *Client) UpdateStreamPatternAssociations(ctx context.Context, org, streamType, stream, patternID string, add, remove []PatternAssociation) error {
	body := map[string]interface{}{"pattern_associations": map[string]interface{}{"add": nonNilAssociations(add), "remove": nonNilAssociations(remove)}}
	url := orgURL(c.BaseURL, org, false, fmt.Sprintf("/streams/%s/settings?type=%s", neturl.PathEscape(stream), neturl.QueryEscape(streamType)))
	err := c.whileRegistrySettles(ctx, org, patternID, isRegexPatternUnknown, func() error {
		_, err := c.sendJSON(ctx, http.MethodPut, url, body)
		return err
	})
	if err != nil {
		return fmt.Errorf("failed to update the pattern associations of %s stream %s: %w", streamType, stream, c.classify(ctx, regexPatternFeature, err))
	}
	return nil
}

func nonNilAssociations(in []PatternAssociation) []PatternAssociation {
	if in == nil {
		return []PatternAssociation{}
	}
	return in
}

func regexPatternURL(base, org, id string) string {
	return orgURL(base, org, false, "/re_patterns/"+neturl.PathEscape(id))
}
