package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// OrgUser is a member of an organization as the user list returns it; Token is a live credential on some servers.
type OrgUser struct {
	Email       string           `json:"email"`
	FirstName   string           `json:"first_name"`
	LastName    string           `json:"last_name"`
	Role        string           `json:"role"`
	IsExternal  bool             `json:"is_external"`
	CreatedAt   int64            `json:"created_at"`
	Token       string           `json:"token,omitempty"`
	IsSystem    bool             `json:"is_system,omitempty"`
	Description string           `json:"description,omitempty"`
	Orgs        []OrgUserOrgRole `json:"orgs,omitempty"`
}

// String describes the user without the token, so printing one never leaks the credential.
func (u OrgUser) String() string {
	return fmt.Sprintf("OrgUser{Email:%s Role:%s}", u.Email, u.Role)
}

// GoString is String for %#v.
func (u OrgUser) GoString() string { return u.String() }

// OrgUserOrgRole is the role a user holds in one organization.
type OrgUserOrgRole struct {
	OrgID   string `json:"org_id"`
	OrgName string `json:"org_name"`
	Role    string `json:"role"`
}

// OrgUserCreateRequest is a new user; Password is a credential and never printed.
type OrgUserCreateRequest struct {
	Email       string   `json:"email"`
	FirstName   string   `json:"first_name"`
	LastName    string   `json:"last_name"`
	Password    string   `json:"password"`
	Role        string   `json:"role"`
	CustomRoles []string `json:"custom_role,omitempty"`
}

// String describes the request without the password.
func (u OrgUserCreateRequest) String() string {
	return "OrgUserCreateRequest{Email:" + u.Email + " Role:" + u.Role + "}"
}

// GoString is String for %#v.
func (u OrgUserCreateRequest) GoString() string { return u.String() }

// OrgUserUpdateRequest changes what it sets; CustomRoles nil leaves the custom roles alone and empty revokes them all.
type OrgUserUpdateRequest struct {
	FirstName   *string
	LastName    *string
	Role        *string
	CustomRoles []string
	NewPassword *string
}

// String describes the update without the password.
func (u OrgUserUpdateRequest) String() string {
	return fmt.Sprintf("OrgUserUpdateRequest{Role:%v CustomRoles:%v Password:%t}", u.Role != nil, u.CustomRoles, u.NewPassword != nil)
}

// GoString is String for %#v.
func (u OrgUserUpdateRequest) GoString() string { return u.String() }

// MarshalJSON writes the server's body; the role and custom roles travel together because the server reads them as one flattened field.
func (u OrgUserUpdateRequest) MarshalJSON() ([]byte, error) {
	body := map[string]interface{}{"change_password": u.NewPassword != nil}
	if u.FirstName != nil {
		body["first_name"] = *u.FirstName
	}
	if u.LastName != nil {
		body["last_name"] = *u.LastName
	}
	if u.Role != nil {
		body["role"] = *u.Role
		if u.CustomRoles != nil {
			body["custom_role"] = u.CustomRoles
		}
	}
	if u.NewPassword != nil {
		body["new_password"] = *u.NewPassword
	}
	return json.Marshal(body)
}

// OrgUserRoleOption is a built-in role the server accepts for a user.
type OrgUserRoleOption struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// OrgUsers lists the organization's users; the answer may carry tokens, so never log it.
func (c *Client) OrgUsers(ctx context.Context, org string) ([]OrgUser, error) {
	body, err := c.sendNoBody(ctx, http.MethodGet, orgURL(c.BaseURL, org, false, "/users"))
	if err != nil {
		return nil, fmt.Errorf("failed to list users: %w", err)
	}
	var out struct {
		Data []OrgUser `json:"data"`
	}
	// The decode error is dropped because it can quote the body, which may hold tokens.
	if json.Unmarshal(body, &out) != nil {
		return nil, fmt.Errorf("failed to decode the user list")
	}
	return out.Data, nil
}

// OrgUserGet finds a user by email, ignoring case as OpenObserve does; nil means there is none.
func (c *Client) OrgUserGet(ctx context.Context, org, email string) (*OrgUser, error) {
	list, err := c.OrgUsers(ctx, org)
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

// OrgUserCreate creates a user under the lowercased email, so custom roles granted with it are kept under the stored spelling.
func (c *Client) OrgUserCreate(ctx context.Context, org string, u OrgUserCreateRequest) error {
	u.Email = strings.ToLower(u.Email)
	if _, err := c.sendJSON(ctx, http.MethodPost, orgURL(c.BaseURL, org, false, "/users"), u); err != nil {
		return fmt.Errorf("failed to create user %s: %w", u.Email, err)
	}
	return nil
}

// OrgUserUpdate applies an update to a user.
func (c *Client) OrgUserUpdate(ctx context.Context, org, email string, u OrgUserUpdateRequest) error {
	if _, err := c.sendJSON(ctx, http.MethodPut, orgURL(c.BaseURL, org, false, "/users/"+emailSegment(email)), u); err != nil {
		return fmt.Errorf("failed to update user %s: %w", email, err)
	}
	return nil
}

// OrgUserAddToOrg makes an existing user a member of org with the role; a member already answers 409.
func (c *Client) OrgUserAddToOrg(ctx context.Context, org, email, role string, customRoles []string) error {
	req := map[string]interface{}{"role": role}
	if len(customRoles) > 0 {
		req["custom_role"] = customRoles
	}
	if _, err := c.sendJSON(ctx, http.MethodPost, orgURL(c.BaseURL, org, false, "/users/"+emailSegment(email)), req); err != nil {
		return fmt.Errorf("failed to add user %s to %s: %w", email, org, err)
	}
	return nil
}

// OrgUserDelete removes a user from the organization; one already gone counts as removed.
func (c *Client) OrgUserDelete(ctx context.Context, org, email string) error {
	if _, err := c.sendNoBody(ctx, http.MethodDelete, orgURL(c.BaseURL, org, false, "/users/"+emailSegment(email))); err != nil && !IsNotFoundError(err) {
		return fmt.Errorf("failed to delete user %s: %w", email, err)
	}
	return nil
}

// OrgUserBuiltinRoles returns the built-in roles the server offers, decoding both the label/value and the older bare-name answers.
func (c *Client) OrgUserBuiltinRoles(ctx context.Context, org string) ([]OrgUserRoleOption, error) {
	body, err := c.sendNoBody(ctx, http.MethodGet, orgURL(c.BaseURL, org, false, "/users/roles"))
	if err != nil {
		return nil, fmt.Errorf("failed to list the built-in user roles: %w", err)
	}
	var options []OrgUserRoleOption
	if json.Unmarshal(body, &options) == nil {
		return options, nil
	}
	var names []string
	if err := json.Unmarshal(body, &names); err != nil {
		return nil, fmt.Errorf("failed to decode the built-in user roles: %w", err)
	}
	// A failed decode above leaves zero-valued entries behind.
	options = nil
	for _, n := range names {
		options = append(options, OrgUserRoleOption{Label: n, Value: n})
	}
	return options, nil
}

// OrgUserCustomRoles returns the custom roles a user holds, sorted.
func (c *Client) OrgUserCustomRoles(ctx context.Context, org, email string) ([]string, error) {
	var out []string
	if err := c.getJSON(ctx, orgURL(c.BaseURL, org, false, "/users/"+emailSegment(email)+"/roles"), &out); err != nil {
		return nil, fmt.Errorf("failed to read the custom roles of %s: %w", email, c.classifyFGA(ctx, err))
	}
	sort.Strings(out)
	return out, nil
}

// OrgUserAlreadyExists reports a create or membership refused because the user is already there.
func OrgUserAlreadyExists(err error) bool {
	code, body := APIStatus(err)
	return code == http.StatusConflict || (code == http.StatusBadRequest && strings.Contains(strings.ToLower(body), "already"))
}
