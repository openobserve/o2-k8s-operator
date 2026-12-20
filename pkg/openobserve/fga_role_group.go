package openobserve

import (
	"context"
	"fmt"
	"net/http"
	neturl "net/url"
	"sort"
	"strings"
)

// fgaFeature classifies the role and group APIs: an open source server answers 403 Not Supported.
var fgaFeature = enterpriseFeature{name: "Custom roles and groups"}

// fgaDisabledBodies are the 500 answers of an Enterprise server whose OpenFGA is off (probed on openobserve-enterprise:latest).
var fgaDisabledBodies = []string{"Failed to list roles", "Something went wrong", "Failed to get role permissions", "Failed to update role",
	"Failed to delete role", "Failed to list groups", "Failed to create group", "Failed to update group", "Failed to get group", "Failed to delete group"}

// FGAPermission grants Permission on Object, a resource type as type:_all_<org> or one object as type:name.
type FGAPermission struct {
	Object     string `json:"object"`
	Permission string `json:"permission"`
}

// FGARoleUpdate is a delta applied to a role; the server adds and removes exactly what it lists.
type FGARoleUpdate struct {
	Add         []FGAPermission `json:"add"`
	Remove      []FGAPermission `json:"remove"`
	AddUsers    []string        `json:"add_users,omitempty"`
	RemoveUsers []string        `json:"remove_users,omitempty"`
}

// Empty reports whether the update changes nothing.
func (u FGARoleUpdate) Empty() bool {
	return len(u.Add)+len(u.Remove)+len(u.AddUsers)+len(u.RemoveUsers) == 0
}

// FGAGroup is a group's members and roles.
type FGAGroup struct {
	Name  string   `json:"name"`
	Users []string `json:"users"`
	Roles []string `json:"roles"`
}

// FGAGroupUpdate is a delta applied to a group.
type FGAGroupUpdate struct {
	AddUsers    []string `json:"add_users,omitempty"`
	RemoveUsers []string `json:"remove_users,omitempty"`
	AddRoles    []string `json:"add_roles,omitempty"`
	RemoveRoles []string `json:"remove_roles,omitempty"`
}

// Empty reports whether the update changes nothing.
func (u FGAGroupUpdate) Empty() bool {
	return len(u.AddUsers)+len(u.RemoveUsers)+len(u.AddRoles)+len(u.RemoveRoles) == 0
}

// ListFGARoles returns the organization's custom role names, sorted.
func (c *Client) ListFGARoles(ctx context.Context, org string) ([]string, error) {
	var out []string
	if err := c.getJSON(ctx, orgURL(c.BaseURL, org, false, "/roles"), &out); err != nil {
		return nil, fmt.Errorf("failed to list roles: %w", c.classifyFGA(ctx, err))
	}
	sort.Strings(out)
	return out, nil
}

// FGARoleExists reports whether the organization has the custom role.
func (c *Client) FGARoleExists(ctx context.Context, org, name string) (bool, error) {
	roles, err := c.ListFGARoles(ctx, org)
	if err != nil {
		return false, err
	}
	for _, r := range roles {
		if r == name {
			return true, nil
		}
	}
	return false, nil
}

// CreateFGARole creates a custom role; OpenObserve answers 200 for a name that already exists, so check FGARoleExists first.
func (c *Client) CreateFGARole(ctx context.Context, org, name string) error {
	if _, err := c.sendJSON(ctx, http.MethodPost, orgURL(c.BaseURL, org, false, "/roles"), map[string]string{"role": name}); err != nil {
		return fmt.Errorf("failed to create role %s: %w", name, c.classifyFGA(ctx, err))
	}
	return nil
}

// FGARolePermissions returns every permission the role holds.
func (c *Client) FGARolePermissions(ctx context.Context, org, name string) ([]FGAPermission, error) {
	var out []FGAPermission
	if err := c.getJSON(ctx, fgaRoleURL(c.BaseURL, org, name)+"/permissions", &out); err != nil {
		return nil, fmt.Errorf("failed to read the permissions of role %s: %w", name, c.classifyFGA(ctx, err))
	}
	return out, nil
}

// FGARoleUsers returns the emails assigned the role directly, sorted.
func (c *Client) FGARoleUsers(ctx context.Context, org, name string) ([]string, error) {
	var out []string
	if err := c.getJSON(ctx, fgaRoleURL(c.BaseURL, org, name)+"/users", &out); err != nil {
		return nil, fmt.Errorf("failed to read the users of role %s: %w", name, c.classifyFGA(ctx, err))
	}
	sort.Strings(out)
	return out, nil
}

// UpdateFGARole applies a delta to a role.
func (c *Client) UpdateFGARole(ctx context.Context, org, name string, u FGARoleUpdate) error {
	if u.Add == nil {
		u.Add = []FGAPermission{}
	}
	if u.Remove == nil {
		u.Remove = []FGAPermission{}
	}
	if _, err := c.sendJSON(ctx, http.MethodPut, fgaRoleURL(c.BaseURL, org, name), u); err != nil {
		return fmt.Errorf("failed to update role %s: %w", name, c.classifyFGA(ctx, err))
	}
	return nil
}

// DeleteFGARole deletes a custom role; one already gone counts as deleted.
func (c *Client) DeleteFGARole(ctx context.Context, org, name string) error {
	if _, err := c.sendNoBody(ctx, http.MethodDelete, fgaRoleURL(c.BaseURL, org, name)); err != nil && !IsNotFoundError(err) {
		return fmt.Errorf("failed to delete role %s: %w", name, c.classifyFGA(ctx, err))
	}
	return nil
}

// ListFGAGroups returns the organization's group names, sorted.
func (c *Client) ListFGAGroups(ctx context.Context, org string) ([]string, error) {
	var out []string
	if err := c.getJSON(ctx, orgURL(c.BaseURL, org, false, "/groups"), &out); err != nil {
		return nil, fmt.Errorf("failed to list groups: %w", c.classifyFGA(ctx, err))
	}
	sort.Strings(out)
	return out, nil
}

// GetFGAGroup returns a group, or nil when there is none; the details route answers 200 for any name, so the list decides.
func (c *Client) GetFGAGroup(ctx context.Context, org, name string) (*FGAGroup, error) {
	groups, err := c.ListFGAGroups(ctx, org)
	if err != nil {
		return nil, err
	}
	found := false
	for _, g := range groups {
		found = found || g == name
	}
	if !found {
		return nil, nil
	}
	var out FGAGroup
	if err := c.getJSON(ctx, fgaGroupURL(c.BaseURL, org, name), &out); err != nil {
		if IsNotFoundError(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read group %s: %w", name, c.classifyFGA(ctx, err))
	}
	if out.Name == "" {
		out.Name = name
	}
	sort.Strings(out.Users)
	sort.Strings(out.Roles)
	return &out, nil
}

// CreateFGAGroup creates an empty group; OpenObserve links a group to the organization only when it is created without users.
func (c *Client) CreateFGAGroup(ctx context.Context, org, name string) error {
	body := FGAGroup{Name: name, Users: []string{}, Roles: []string{}}
	if _, err := c.sendJSON(ctx, http.MethodPost, orgURL(c.BaseURL, org, false, "/groups"), body); err != nil {
		return fmt.Errorf("failed to create group %s: %w", name, c.classifyFGA(ctx, err))
	}
	return nil
}

// UpdateFGAGroup applies a delta to a group.
func (c *Client) UpdateFGAGroup(ctx context.Context, org, name string, u FGAGroupUpdate) error {
	if _, err := c.sendJSON(ctx, http.MethodPut, fgaGroupURL(c.BaseURL, org, name), u); err != nil {
		return fmt.Errorf("failed to update group %s: %w", name, c.classifyFGA(ctx, err))
	}
	return nil
}

// DeleteFGAGroup deletes a group; one already gone counts as deleted.
func (c *Client) DeleteFGAGroup(ctx context.Context, org, name string) error {
	if _, err := c.sendNoBody(ctx, http.MethodDelete, fgaGroupURL(c.BaseURL, org, name)); err != nil && !IsNotFoundError(err) {
		return fmt.Errorf("failed to delete group %s: %w", name, c.classifyFGA(ctx, err))
	}
	return nil
}

// FGAPermissionObject expands a bare resource type to the organization wildcard OpenObserve stores, type:_all_<org>.
func FGAPermissionObject(object, org string) string {
	if strings.Contains(object, ":") {
		return object
	}
	return object + ":_all_" + org
}

// DiffFGAPermissions returns the permissions to add and to remove so current becomes desired, sorted.
func DiffFGAPermissions(current, desired []FGAPermission) (add, remove []FGAPermission) {
	have := map[FGAPermission]bool{}
	for _, p := range current {
		have[p] = true
	}
	want := map[FGAPermission]bool{}
	for _, p := range desired {
		if !have[p] && !want[p] {
			add = append(add, p)
		}
		want[p] = true
	}
	for p := range have {
		if !want[p] {
			remove = append(remove, p)
		}
	}
	sortPermissions(add)
	sortPermissions(remove)
	return add, remove
}

// DiffFGAEmails returns the emails to add and to remove; desired is lowercased because grants are kept under the spelling sent.
func DiffFGAEmails(current, desired []string) (add, remove []string) {
	lower := make([]string, len(desired))
	for i, e := range desired {
		lower[i] = strings.ToLower(e)
	}
	return DiffFGANames(current, lower)
}

// DiffFGANames returns the names to add and to remove so current becomes desired, sorted.
func DiffFGANames(current, desired []string) (add, remove []string) {
	have := map[string]bool{}
	for _, s := range current {
		have[s] = true
	}
	want := map[string]bool{}
	for _, s := range desired {
		if !have[s] && !want[s] {
			add = append(add, s)
		}
		want[s] = true
	}
	for s := range have {
		if !want[s] {
			remove = append(remove, s)
		}
	}
	sort.Strings(add)
	sort.Strings(remove)
	return add, remove
}

// classifyFGA reports an open source server as EnterpriseRequired and an Enterprise server without OpenFGA as FeatureDisabled.
func (c *Client) classifyFGA(ctx context.Context, err error) error {
	err = c.classify(ctx, fgaFeature, err)
	if IsEnterpriseRequired(err) || IsFeatureDisabled(err) {
		return err
	}
	code, body := APIStatus(err)
	if code != http.StatusInternalServerError {
		return err
	}
	msg := jsonMessage(body)
	for _, b := range fgaDisabledBodies {
		if msg == b {
			if bt := c.buildType(ctx); bt == "enterprise" || bt == "cloud" {
				return &FeatureDisabledError{Feature: fgaFeature.name, Hint: "O2_OPENFGA_ENABLED is not true", Err: err}
			}
		}
	}
	return err
}

func sortPermissions(in []FGAPermission) {
	sort.Slice(in, func(i, j int) bool {
		if in[i].Object != in[j].Object {
			return in[i].Object < in[j].Object
		}
		return in[i].Permission < in[j].Permission
	})
}

func fgaRoleURL(base, org, name string) string {
	return orgURL(base, org, false, "/roles/"+neturl.PathEscape(name))
}

func fgaGroupURL(base, org, name string) string {
	return orgURL(base, org, false, "/groups/"+neturl.PathEscape(name))
}
