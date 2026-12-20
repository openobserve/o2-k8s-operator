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

// fleetFeature tells a missing fleet object (a JSON 404) from a server without the routes; with O2_FLEET_ENABLED=false writes answer 503.
var fleetFeature = enterpriseFeature{
	name:        "Fleet management",
	ownNotFound: func(body string) bool { return jsonMessage(body) != "" },
	disabled:    map[string]string{"fleet management is disabled": "O2_FLEET_ENABLED is false"},
}

// FleetDefaultID is the ID, and the name, of the built-in fleet every organization has.
const FleetDefaultID = "default"

// fleetTokenPageSize is the largest page GET /fleet/tokens serves.
const fleetTokenPageSize = 1000

// FleetGate is the health gate run after each rollout phase.
type FleetGate struct {
	ObserveSecs int64 `json:"observe_secs"`
	WindowSecs  int64 `json:"window_secs"`
	PassPercent int64 `json:"pass_percent"`
}

// FleetSettings are a fleet's overrides, where null inherits the organization default, or the organization's defaults.
type FleetSettings struct {
	HeartbeatIntervalSecs *int64     `json:"heartbeat_interval_secs"`
	OfflineHeartbeats     *int64     `json:"offline_heartbeats"`
	RetentionDays         *int64     `json:"retention_days"`
	OfflineRatioPercent   *int64     `json:"offline_ratio_percent"`
	PhaseTimeoutSecs      *int64     `json:"phase_timeout_secs"`
	Gate                  *FleetGate `json:"gate"`
}

// FleetOrgSettings is the organization's fleet settings; a PUT replaces every field.
type FleetOrgSettings struct {
	TargetCollectorVersion *string       `json:"target_collector_version"`
	RestrictedComponents   []string      `json:"restricted_components"`
	FleetDefaults          FleetSettings `json:"fleet_defaults"`
}

// FleetVersion is a configuration version a fleet runs or should run.
type FleetVersion struct {
	Config  string `json:"config"`
	Version int64  `json:"version"`
}

// Fleet is a fleet as the server returns it.
type Fleet struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Settings FleetSettings `json:"settings"`
	State    *struct {
		Desired *FleetVersion `json:"desired"`
	} `json:"state"`
}

// Desired is the version the fleet is set to run, or nil.
func (f *Fleet) Desired() *FleetVersion {
	if f.State == nil {
		return nil
	}
	return f.State.Desired
}

// FleetConfig is a collector configuration.
type FleetConfig struct {
	ID            string `json:"id"`
	Description   string `json:"description"`
	LatestVersion int64  `json:"latest_version"`
}

// FleetConfigIssue is one validation finding.
type FleetConfigIssue struct {
	Severity string `json:"severity"`
	Text     string `json:"text"`
}

// FleetConfigIssues are validation findings by pipeline ID; the empty key holds document-level findings.
type FleetConfigIssues map[string][]FleetConfigIssue

// Errors returns the error findings, one line each, prefixed with their pipeline.
func (issues FleetConfigIssues) Errors() []string {
	keys := make([]string, 0, len(issues))
	for k := range issues {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		for _, i := range issues[k] {
			if i.Severity != "error" {
				continue
			}
			if k == "" {
				out = append(out, i.Text)
			} else {
				out = append(out, fmt.Sprintf("pipeline %s: %s", k, i.Text))
			}
		}
	}
	return out
}

// FleetToken is an enrollment token; Token carries the secret only on create.
type FleetToken struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Prefix    string `json:"prefix"`
	ExpiresAt *int64 `json:"expires_at"`
	Revoked   bool   `json:"revoked"`
	Fleet     struct {
		ID string `json:"id"`
	} `json:"fleet"`
	Token string `json:"-"`
}

// FleetTokenRequest is the body of a token create; the server refuses unknown fields.
type FleetTokenRequest struct {
	Name          string `json:"name"`
	ExpiresInDays *int64 `json:"expires_in_days,omitempty"`
	MaxUses       *int64 `json:"max_uses,omitempty"`
	Fleet         string `json:"fleet"`
}

// GetFleetOrgSettings reads the organization's fleet settings.
func (c *Client) GetFleetOrgSettings(ctx context.Context, org string) (*FleetOrgSettings, error) {
	var out FleetOrgSettings
	if err := c.getJSON(ctx, fleetURL(c.BaseURL, org, "/settings"), &out); err != nil {
		return nil, fmt.Errorf("failed to read the fleet settings: %w", c.classifyOff(ctx, fleetFeature, err))
	}
	return &out, nil
}

// PutFleetOrgSettings replaces the organization's fleet settings; null defaults are the built-in ones.
func (c *Client) PutFleetOrgSettings(ctx context.Context, org string, s FleetOrgSettings) error {
	if s.RestrictedComponents == nil {
		s.RestrictedComponents = []string{}
	}
	if _, err := c.sendJSON(ctx, http.MethodPut, fleetURL(c.BaseURL, org, "/settings"), s); err != nil {
		return fmt.Errorf("failed to write the fleet settings: %w", c.classifyOff(ctx, fleetFeature, err))
	}
	return nil
}

// CreateFleet creates a fleet and returns its generated ID.
func (c *Client) CreateFleet(ctx context.Context, org, name string) (string, error) {
	var out Fleet
	if err := c.fleetJSON(ctx, http.MethodPost, fleetURL(c.BaseURL, org, "/fleets"), map[string]string{"name": name}, &out); err != nil {
		return "", fmt.Errorf("failed to create fleet %s: %w", name, err)
	}
	if out.ID == "" {
		return "", fmt.Errorf("OpenObserve created fleet %s but returned no id", name)
	}
	return out.ID, nil
}

// GetFleet reads a fleet; it returns nil when it does not exist.
func (c *Client) GetFleet(ctx context.Context, org, id string) (*Fleet, error) {
	var out Fleet
	if err := c.getJSON(ctx, fleetURL(c.BaseURL, org, "/fleets/"+neturl.PathEscape(id)), &out); err != nil {
		return nil, c.fleetMissingOr(ctx, "fleet "+id, err)
	}
	if out.ID == "" {
		return nil, nil
	}
	return &out, nil
}

// FindFleet returns the fleet named name, or nil.
func (c *Client) FindFleet(ctx context.Context, org, name string) (*Fleet, error) {
	var out struct {
		Items []Fleet `json:"items"`
	}
	if err := c.getJSON(ctx, fleetURL(c.BaseURL, org, "/fleets"), &out); err != nil {
		return nil, fmt.Errorf("failed to list fleets: %w", c.classifyOff(ctx, fleetFeature, err))
	}
	for i := range out.Items {
		if out.Items[i].Name == name {
			return &out.Items[i], nil
		}
	}
	return nil, nil
}

// RenameFleet renames a fleet.
func (c *Client) RenameFleet(ctx context.Context, org, id, name string) error {
	if err := c.fleetJSON(ctx, http.MethodPatch, fleetURL(c.BaseURL, org, "/fleets/"+neturl.PathEscape(id)), map[string]string{"name": name}, nil); err != nil {
		return fmt.Errorf("failed to rename fleet %s: %w", id, err)
	}
	return nil
}

// PutFleetSettings replaces a fleet's overrides; a null field inherits the organization default.
func (c *Client) PutFleetSettings(ctx context.Context, org, id string, s FleetSettings) error {
	if err := c.fleetJSON(ctx, http.MethodPut, fleetURL(c.BaseURL, org, "/fleets/"+neturl.PathEscape(id)+"/settings"), s, nil); err != nil {
		return fmt.Errorf("failed to set the overrides of fleet %s: %w", id, err)
	}
	return nil
}

// SetFleetDesired sets the configuration version a fleet runs, which starts a rollout to it.
func (c *Client) SetFleetDesired(ctx context.Context, org, id string, v FleetVersion) error {
	if err := c.fleetJSON(ctx, http.MethodPut, fleetURL(c.BaseURL, org, "/fleets/"+neturl.PathEscape(id)+"/desired"), v, nil); err != nil {
		return fmt.Errorf("failed to set the desired version of fleet %s: %w", id, err)
	}
	return nil
}

// DeleteFleet deletes a fleet with no collectors and no live tokens; one already gone counts as deleted.
func (c *Client) DeleteFleet(ctx context.Context, org, id string) error {
	if _, err := c.sendNoBody(ctx, http.MethodDelete, fleetURL(c.BaseURL, org, "/fleets/"+neturl.PathEscape(id))); err != nil {
		if err = c.fleetMissingOr(ctx, "fleet "+id, err); err != nil {
			return fmt.Errorf("failed to delete fleet %s: %w", id, err)
		}
	}
	return nil
}

// CreateFleetConfig creates a configuration whose draft is yaml.
func (c *Client) CreateFleetConfig(ctx context.Context, org, id, description, yaml string) error {
	body := map[string]string{"id": id, "description": description, "yaml": yaml}
	if err := c.fleetJSON(ctx, http.MethodPost, fleetURL(c.BaseURL, org, "/configs"), body, nil); err != nil {
		return fmt.Errorf("failed to create fleet configuration %s: %w", id, err)
	}
	return nil
}

// GetFleetConfig reads a configuration; it returns nil when it does not exist.
func (c *Client) GetFleetConfig(ctx context.Context, org, id string) (*FleetConfig, error) {
	var out FleetConfig
	if err := c.getJSON(ctx, fleetConfigURL(c.BaseURL, org, id), &out); err != nil {
		return nil, c.fleetMissingOr(ctx, "fleet configuration "+id, err)
	}
	if out.ID == "" {
		return nil, nil
	}
	return &out, nil
}

// FleetConfigVersionYAML reads the YAML of one published version.
func (c *Client) FleetConfigVersionYAML(ctx context.Context, org, id string, version int64) (string, error) {
	var out struct {
		YAML string `json:"yaml"`
	}
	if err := c.getJSON(ctx, fmt.Sprintf("%s/versions/%d", fleetConfigURL(c.BaseURL, org, id), version), &out); err != nil {
		return "", fmt.Errorf("failed to read version %d of fleet configuration %s: %w", version, id, c.classifyOff(ctx, fleetFeature, err))
	}
	return out.YAML, nil
}

// ValidateFleetConfig validates yaml against the organization's rules without saving it.
func (c *Client) ValidateFleetConfig(ctx context.Context, org, yaml string) (FleetConfigIssues, error) {
	var out struct {
		Issues FleetConfigIssues `json:"issues"`
	}
	if err := c.fleetJSON(ctx, http.MethodPost, fleetURL(c.BaseURL, org, "/configs/validate"), map[string]string{"yaml": yaml}, &out); err != nil {
		return nil, fmt.Errorf("failed to validate a fleet configuration: %w", err)
	}
	return out.Issues, nil
}

// PublishFleetConfigVersion publishes yaml as the configuration's next immutable version and returns its number.
func (c *Client) PublishFleetConfigVersion(ctx context.Context, org, id, yaml, message string) (int64, error) {
	var out struct {
		Version int64 `json:"version"`
	}
	body := map[string]string{"yaml": yaml, "message": message}
	if err := c.fleetJSON(ctx, http.MethodPost, fleetConfigURL(c.BaseURL, org, id)+"/versions", body, &out); err != nil {
		return 0, fmt.Errorf("failed to publish fleet configuration %s: %w", id, err)
	}
	if out.Version < 1 {
		return 0, fmt.Errorf("OpenObserve published fleet configuration %s but returned no version", id)
	}
	return out.Version, nil
}

// DeleteFleetConfig deletes a configuration and its versions; one already gone counts as deleted.
func (c *Client) DeleteFleetConfig(ctx context.Context, org, id string) error {
	if _, err := c.sendNoBody(ctx, http.MethodDelete, fleetConfigURL(c.BaseURL, org, id)); err != nil {
		if err = c.fleetMissingOr(ctx, "fleet configuration "+id, err); err != nil {
			return fmt.Errorf("failed to delete fleet configuration %s: %w", id, err)
		}
	}
	return nil
}

// CreateFleetToken creates an enrollment token; the result carries its secret, which no other call returns.
func (c *Client) CreateFleetToken(ctx context.Context, org string, req FleetTokenRequest) (*FleetToken, error) {
	resp, err := c.sendJSON(ctx, http.MethodPost, fleetURL(c.BaseURL, org, "/tokens"), req)
	if err != nil {
		return nil, fmt.Errorf("failed to create enrollment token %s: %w", req.Name, c.classifyOff(ctx, fleetFeature, err))
	}
	var out FleetToken
	var secret struct {
		Token *string `json:"token"`
	}
	// The body holds the secret, so a decoding error never quotes it.
	if json.Unmarshal(resp, &out) != nil || json.Unmarshal(resp, &secret) != nil || out.ID == "" || secret.Token == nil || *secret.Token == "" {
		return nil, fmt.Errorf("OpenObserve created enrollment token %s but its answer had no id or token", req.Name)
	}
	out.Token = *secret.Token
	return &out, nil
}

// FindFleetToken finds a token in the organization's list, the only read the API has; it returns nil when absent.
func (c *Client) FindFleetToken(ctx context.Context, org, id string) (*FleetToken, error) {
	for offset := 0; ; offset += fleetTokenPageSize {
		var out struct {
			Total int          `json:"total"`
			Items []FleetToken `json:"items"`
		}
		url := fleetURL(c.BaseURL, org, fmt.Sprintf("/tokens?offset=%d&limit=%d", offset, fleetTokenPageSize))
		if err := c.getJSON(ctx, url, &out); err != nil {
			return nil, fmt.Errorf("failed to list enrollment tokens: %w", c.classifyOff(ctx, fleetFeature, err))
		}
		for i := range out.Items {
			if out.Items[i].ID == id {
				return &out.Items[i], nil
			}
		}
		if len(out.Items) == 0 || offset+len(out.Items) >= out.Total {
			return nil, nil
		}
	}
}

// RevokeFleetToken revokes a token and disconnects its collectors; the server keeps it listed as revoked.
func (c *Client) RevokeFleetToken(ctx context.Context, org, id string) error {
	if _, err := c.sendNoBody(ctx, http.MethodPost, fleetURL(c.BaseURL, org, "/tokens/"+neturl.PathEscape(id)+"/revoke")); err != nil {
		if err = c.fleetMissingOr(ctx, "enrollment token "+id, err); err != nil {
			return fmt.Errorf("failed to revoke enrollment token %s: %w", id, err)
		}
	}
	return nil
}

// IsFleetInUse reports a delete the server refused because fleets, collectors, rollouts or tokens still reference the object.
func IsFleetInUse(err error) bool {
	code, body := APIStatus(err)
	return code == http.StatusConflict && strings.Contains(body, "references")
}

// IsFleetConflict reports a 409 such as a name or ID that already exists.
func IsFleetConflict(err error) bool {
	code, _ := APIStatus(err)
	return code == http.StatusConflict
}

// FleetValidationIssues returns the findings of a publish the server refused with 422.
func FleetValidationIssues(err error) (FleetConfigIssues, bool) {
	code, body := APIStatus(err)
	if code != http.StatusUnprocessableEntity {
		return nil, false
	}
	var out struct {
		Issues FleetConfigIssues `json:"issues"`
	}
	if json.Unmarshal([]byte(body), &out) != nil {
		return nil, false
	}
	return out.Issues, true
}

// fleetJSON sends v and decodes the answer into out, classifying a server without fleet management.
func (c *Client) fleetJSON(ctx context.Context, method, url string, v, out interface{}) error {
	resp, err := c.sendJSON(ctx, method, url, v)
	if err != nil {
		return c.classifyOff(ctx, fleetFeature, err)
	}
	if out != nil {
		if err := json.Unmarshal(resp, out); err != nil {
			return fmt.Errorf("failed to decode the response: %w", err)
		}
	}
	return nil
}

// fleetMissingOr is missingOr that also recognizes the 503 of a server with fleet management switched off.
func (c *Client) fleetMissingOr(ctx context.Context, what string, err error) error {
	off := c.classifyOff(ctx, fleetFeature, err)
	switch {
	case IsEnterpriseRequired(off) || IsFeatureDisabled(off):
		return off
	case IsNotFoundError(err):
		return nil
	}
	return fmt.Errorf("%s: %w", what, off)
}

func fleetURL(base, org, rest string) string {
	return orgURL(base, org, false, "/fleet"+rest)
}

func fleetConfigURL(base, org, id string) string {
	return fleetURL(base, org, "/configs/"+neturl.PathEscape(id))
}
