package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// PasswordPolicyOrg is the only organization the instance-wide password policy is read and written on.
const PasswordPolicyOrg = "_meta"

// passwordPolicyFeature classifies a server without the policy API: open source and releases before v1.2.0 answer 404.
var passwordPolicyFeature = enterpriseFeature{name: "The password policy"}

// PasswordPolicy is the policy as the server stores it, kept as raw JSON so a write never drops a field this client does not know.
type PasswordPolicy map[string]interface{}

// PasswordPolicyGet reads the instance's password policy, or the built-in defaults when none was ever set.
func (c *Client) PasswordPolicyGet(ctx context.Context) (PasswordPolicy, error) {
	var out PasswordPolicy
	if err := c.getJSON(ctx, passwordPolicyURL(c.BaseURL), &out); err != nil {
		return nil, fmt.Errorf("failed to read the password policy: %w", c.classify(ctx, passwordPolicyFeature, err))
	}
	return out, nil
}

// PasswordPolicyPut replaces the whole policy and returns how many users the server flagged for a password reset.
func (c *Client) PasswordPolicyPut(ctx context.Context, policy PasswordPolicy) (int64, error) {
	resp, err := c.sendJSON(ctx, http.MethodPut, passwordPolicyURL(c.BaseURL), policy)
	if err != nil {
		return 0, fmt.Errorf("failed to write the password policy: %w", c.classify(ctx, passwordPolicyFeature, err))
	}
	var out struct {
		UsersFlagged int64 `json:"users_flagged"`
	}
	_ = json.Unmarshal(resp, &out)
	return out.UsersFlagged, nil
}

func passwordPolicyURL(base string) string {
	return orgURL(base, PasswordPolicyOrg, false, "/settings/password_policy")
}
