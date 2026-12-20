package openobserve

import (
	"context"
	"fmt"
	"net/http"
	neturl "net/url"
)

// ServerRateLimitOrg is the organization every rate-limit route lives under; the organization ruled is a query parameter.
const ServerRateLimitOrg = "_meta"

// ServerRateLimitGlobal names the instance-wide default rules in place of an organization.
const ServerRateLimitGlobal = "global_rules"

// serverRateLimitFeature classifies a server without the routes; open source answers 403 "Not Supported".
var serverRateLimitFeature = enterpriseFeature{name: "API rate limit management"}

// ServerRateLimitRules are request thresholds by API module and operation, such as Alerts/create; 0 means no limit.
type ServerRateLimitRules map[string]map[string]int64

// ServerRateLimitQuery picks the rules a read or update works on.
type ServerRateLimitQuery struct {
	// Org is the organization ruled, or ServerRateLimitGlobal.
	Org string
	// Role is set for a role's rules and empty for the module-level ones.
	Role string
	// Interval is second, minute or hour; empty is the server default, second.
	Interval string
}

// ServerRateLimitModules lists the API modules rules can name.
func (c *Client) ServerRateLimitModules(ctx context.Context) ([]string, error) {
	var out []string
	if err := c.getJSON(ctx, serverRateLimitURL(c.BaseURL, "/api_modules", nil), &out); err != nil {
		return nil, fmt.Errorf("failed to list rate limit modules: %w", c.classify(ctx, serverRateLimitFeature, err))
	}
	return out, nil
}

// ServerRateLimitRulesGet reads the module-level rules of q.Org, or a role's rules when q.Role is set.
func (c *Client) ServerRateLimitRulesGet(ctx context.Context, q ServerRateLimitQuery) (ServerRateLimitRules, error) {
	route := "/module_list"
	if q.Role != "" {
		route = "/role_list"
	}
	var out ServerRateLimitRules
	if err := c.getJSON(ctx, serverRateLimitURL(c.BaseURL, route, q.params("")), &out); err != nil {
		return nil, fmt.Errorf("failed to read rate limit rules: %w", c.classify(ctx, serverRateLimitFeature, err))
	}
	return out, nil
}

// ServerRateLimitUpdate upserts the given thresholds; operations the body leaves out keep their rules.
func (c *Client) ServerRateLimitUpdate(ctx context.Context, q ServerRateLimitQuery, rules ServerRateLimitRules) error {
	kind := "module"
	if q.Role != "" {
		kind = "role"
	}
	if _, err := c.sendJSON(ctx, http.MethodPut, serverRateLimitURL(c.BaseURL, "/update", q.params(kind)), rules); err != nil {
		return fmt.Errorf("failed to update rate limit rules: %w", c.classify(ctx, serverRateLimitFeature, err))
	}
	return nil
}

func (q ServerRateLimitQuery) params(updateType string) neturl.Values {
	v := neturl.Values{"org_id": {q.Org}}
	if updateType != "" {
		v.Set("update_type", updateType)
	}
	if q.Role != "" {
		v.Set("user_role", q.Role)
	}
	if q.Interval != "" {
		v.Set("interval", q.Interval)
	}
	return v
}

func serverRateLimitURL(base, route string, q neturl.Values) string {
	u := orgURL(base, ServerRateLimitOrg, false, "/ratelimit"+route)
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}
