package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"sort"
	"strings"
)

// ServiceAccountBaseRole is the built-in role every service account holds.
const ServiceAccountBaseRole = "service_account"

// ServiceAccount is a service account as the list returns it; Token is a live credential.
type ServiceAccount struct {
	Email       string `json:"email"`
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name"`
	Role        string `json:"role"`
	Token       string `json:"token,omitempty"`
	IsSystem    bool   `json:"is_system,omitempty"`
	Description string `json:"description,omitempty"`
	CreatedAt   int64  `json:"created_at"`
}

// String describes the account without its token, so printing one never leaks the credential.
func (a ServiceAccount) String() string {
	return fmt.Sprintf("ServiceAccount{Email:%s Role:%s IsSystem:%t}", a.Email, a.Role, a.IsSystem)
}

// GoString is String for %#v.
func (a ServiceAccount) GoString() string { return a.String() }

// ServiceAccountToken is the account and token a create or a rotation returns.
type ServiceAccountToken struct {
	User  string `json:"user"`
	Token string `json:"token"`
}

// String describes the answer without the token.
func (t ServiceAccountToken) String() string { return "ServiceAccountToken{User:" + t.User + "}" }

// GoString is String for %#v.
func (t ServiceAccountToken) GoString() string { return t.String() }

// ListServiceAccounts lists the organization's service accounts; the answer carries every token, so never log it.
func (c *Client) ListServiceAccounts(ctx context.Context, org string) ([]ServiceAccount, error) {
	body, err := c.sendNoBody(ctx, http.MethodGet, orgURL(c.BaseURL, org, false, "/service_accounts"))
	if err != nil {
		return nil, fmt.Errorf("failed to list service accounts: %w", err)
	}
	var out struct {
		Data []ServiceAccount `json:"data"`
	}
	// The decode error is dropped because it can quote the body, which holds the tokens.
	if json.Unmarshal(body, &out) != nil {
		return nil, fmt.Errorf("failed to decode the service account list")
	}
	return out.Data, nil
}

// GetServiceAccount finds an account by email, ignoring case as OpenObserve does; nil means there is none.
func (c *Client) GetServiceAccount(ctx context.Context, org, email string) (*ServiceAccount, error) {
	list, err := c.ListServiceAccounts(ctx, org)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if strings.EqualFold(list[i].Email, email) {
			return &list[i], nil
		}
	}
	return nil, nil
}

// CreateServiceAccount creates an account under the lowercased email and returns its first token.
func (c *Client) CreateServiceAccount(ctx context.Context, org, email, firstName, lastName string) (*ServiceAccountToken, error) {
	req := map[string]string{"email": strings.ToLower(email), "first_name": firstName, "last_name": lastName}
	body, err := c.sendJSON(ctx, http.MethodPost, orgURL(c.BaseURL, org, false, "/service_accounts"), req)
	if err != nil {
		return nil, fmt.Errorf("failed to create service account %s: %w", email, err)
	}
	var out ServiceAccountToken
	if json.Unmarshal(body, &out) != nil || out.Token == "" {
		return nil, fmt.Errorf("OpenObserve created service account %s but returned no token", email)
	}
	return &out, nil
}

// UpdateServiceAccount sets an account's display names.
func (c *Client) UpdateServiceAccount(ctx context.Context, org, email, firstName, lastName string) error {
	req := map[string]string{"first_name": firstName, "last_name": lastName}
	if _, err := c.sendJSON(ctx, http.MethodPut, serviceAccountURL(c.BaseURL, org, email), req); err != nil {
		return fmt.Errorf("failed to update service account %s: %w", email, err)
	}
	return nil
}

// RotateServiceAccountToken issues a new token and returns it; the old one stops working at once.
func (c *Client) RotateServiceAccountToken(ctx context.Context, org, email string) (*ServiceAccountToken, error) {
	body, err := c.sendJSON(ctx, http.MethodPut, serviceAccountURL(c.BaseURL, org, email)+"?rotateToken=true", map[string]string{})
	if err != nil {
		return nil, fmt.Errorf("failed to rotate the token of service account %s: %w", email, err)
	}
	var out ServiceAccountToken
	if json.Unmarshal(body, &out) != nil || out.Token == "" {
		return nil, fmt.Errorf("OpenObserve rotated the token of service account %s but returned none", email)
	}
	return &out, nil
}

// DeleteServiceAccount removes an account and revokes its token; one already gone counts as deleted.
func (c *Client) DeleteServiceAccount(ctx context.Context, org, email string) error {
	if _, err := c.sendNoBody(ctx, http.MethodDelete, serviceAccountURL(c.BaseURL, org, email)); err != nil && !IsNotFoundError(err) {
		return fmt.Errorf("failed to delete service account %s: %w", email, err)
	}
	return nil
}

// ServiceAccountCustomRoles returns the custom roles an account holds, sorted.
func (c *Client) ServiceAccountCustomRoles(ctx context.Context, org, email string) ([]string, error) {
	var out []string
	if err := c.getJSON(ctx, orgURL(c.BaseURL, org, false, "/users/"+emailSegment(email)+"/roles"), &out); err != nil {
		return nil, fmt.Errorf("failed to read the custom roles of %s: %w", email, c.classifyFGA(ctx, err))
	}
	sort.Strings(out)
	return out, nil
}

// SetServiceAccountCustomRoles replaces an account's custom roles; it refuses an open source server, which would make the account an admin.
func (c *Client) SetServiceAccountCustomRoles(ctx context.Context, org, email string, roles []string) error {
	switch c.buildType(ctx) {
	case "opensource":
		return &EnterpriseRequiredError{Feature: "Custom roles", Err: fmt.Errorf("an open source server turns a role update into Admin, so nothing was sent")}
	case "":
		return fmt.Errorf("cannot read the server's build type from /config; custom roles are not sent to a server that may be open source")
	}
	req := map[string]interface{}{"change_password": false, "role": ServiceAccountBaseRole, "custom_role": nonNilStrings(roles)}
	if _, err := c.sendJSON(ctx, http.MethodPut, orgURL(c.BaseURL, org, false, "/users/"+emailSegment(email)), req); err != nil {
		return fmt.Errorf("failed to set the custom roles of %s: %w", email, c.classifyFGA(ctx, err))
	}
	return nil
}

// IsServiceAccountExists reports a create refused because an account with the email already exists.
func IsServiceAccountExists(err error) bool {
	code, body := APIStatus(err)
	return code == http.StatusBadRequest && strings.Contains(strings.ToLower(body), "already exists")
}

// emailSegment is an email as a path segment in the lowercase form OpenObserve stores; grants made by path keep its spelling.
func emailSegment(email string) string {
	return neturl.PathEscape(strings.ToLower(email))
}

func serviceAccountURL(base, org, email string) string {
	return orgURL(base, org, false, "/service_accounts/"+emailSegment(email))
}
