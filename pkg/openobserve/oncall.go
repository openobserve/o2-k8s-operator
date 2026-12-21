package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
)

// oncallFeature tells the JSON 404 every on-call handler sends for a missing object from a server without the routes.
var oncallFeature = enterpriseFeature{
	name:        "On-call",
	ownNotFound: func(body string) bool { return jsonMessage(body) != "" },
}

// OncallTeam is a team as the server returns it.
type OncallTeam struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Timezone    string  `json:"timezone"`
	Description *string `json:"description,omitempty"`
}

// OncallMember is one membership row.
type OncallMember struct {
	UserEmail string `json:"user_email"`
}

// OncallTimeWindow is a restriction in the schedule's timezone; days are 0 (Monday) to 6 and never null.
type OncallTimeWindow struct {
	Days        []int64 `json:"days"`
	StartMinute int64   `json:"start_minute"`
	EndMinute   int64   `json:"end_minute"`
}

// OncallShiftRule is one layer of a rotation; members and restrictions are never null.
type OncallShiftRule struct {
	Name         string             `json:"name"`
	Members      []string           `json:"members"`
	ShiftMicros  int64              `json:"shift_micros"`
	AnchorMicros int64              `json:"anchor_micros"`
	Priority     int64              `json:"priority"`
	Restrictions []OncallTimeWindow `json:"restrictions"`
	StartsAt     *int64             `json:"starts_at,omitempty"`
	EndsAt       *int64             `json:"ends_at,omitempty"`
}

// OncallRotation is one rotation; its id is chosen by the client.
type OncallRotation struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	ShiftRules []OncallShiftRule `json:"shift_rules"`
}

// OncallSchedule is the body of a schedule PUT, which replaces every rotation; no timezone means the team's.
type OncallSchedule struct {
	Timezone  *string          `json:"timezone,omitempty"`
	Rotations []OncallRotation `json:"rotations"`
}

// OncallPolicyTarget is what a step pages: a rotation, a member by email or the whole team.
type OncallPolicyTarget struct {
	Kind       string `json:"kind"`
	RotationID string `json:"rotation_id,omitempty"`
	Mode       string `json:"mode,omitempty"`
	Email      string `json:"email,omitempty"`
}

// OncallPolicyStep is one step of a ladder.
type OncallPolicyStep struct {
	AfterMicros int64                `json:"after_micros"`
	Targets     []OncallPolicyTarget `json:"targets"`
}

// OncallPolicyRung is one priority's ladder and the channels it pages on.
type OncallPolicyRung struct {
	Priority int64              `json:"priority"`
	Steps    []OncallPolicyStep `json:"steps"`
	Channels []string           `json:"channels"`
}

// OncallL0Modes is the agent's mode per priority.
type OncallL0Modes struct {
	P1 string `json:"P1"`
	P2 string `json:"P2"`
	P3 string `json:"P3"`
	P4 string `json:"P4"`
}

// OncallL0 is how the AI SRE agent relates to the team's paging.
type OncallL0 struct {
	Mode                OncallL0Modes `json:"mode"`
	TriageBudgetSeconds int64         `json:"triage_budget_seconds"`
	AllowPromotion      bool          `json:"allow_promotion"`
	MaxPromotionSteps   int64         `json:"max_promotion_steps"`
	AllowDowngrade      bool          `json:"allow_downgrade"`
	AllowSuppress       bool          `json:"allow_suppress"`
}

// OncallPolicy is the body of an escalation policy PUT, which replaces every rung.
type OncallPolicy struct {
	Rungs        []OncallPolicyRung `json:"rungs"`
	Destinations []string           `json:"destinations"`
	L0           OncallL0           `json:"l0"`
}

// OncallL0Defaults is the L0 block the server gives every new policy.
func OncallL0Defaults() OncallL0 {
	return OncallL0{Mode: OncallL0Modes{P1: "parallel", P2: "gate", P3: "gate", P4: "only"}, TriageBudgetSeconds: 90,
		AllowPromotion: true, MaxPromotionSteps: 2, AllowDowngrade: true}
}

// OncallChannel is the body of a channel PUT; nil destinations put the team back on its policy's.
type OncallChannel struct {
	Destinations             *[]string `json:"destinations,omitempty"`
	SlackSameRoomDestination *string   `json:"slack_same_room_destination,omitempty"`
}

// OncallOwnershipRule is a team's claim on a path of dimensions.
type OncallOwnershipRule struct {
	ID         string            `json:"id,omitempty"`
	TeamID     string            `json:"team_id"`
	Dimensions map[string]string `json:"dimensions"`
}

// CreateOncallTeam creates a team, which also gets the server's default escalation policy.
func (c *Client) CreateOncallTeam(ctx context.Context, org, name, timezone, description string, members []string) (*OncallTeam, error) {
	body := map[string]interface{}{"name": name, "timezone": timezone}
	if description != "" {
		body["description"] = description
	}
	// Newer servers refuse a team created without members; older ones ignore the field and get them added after.
	if len(members) > 0 {
		body["members"] = members
	}
	var out OncallTeam
	if err := c.oncallJSON(ctx, http.MethodPost, oncallURL(c.BaseURL, org, "/teams"), body, &out); err != nil {
		return nil, fmt.Errorf("failed to create on-call team %s: %w", name, err)
	}
	if out.ID == "" {
		return nil, fmt.Errorf("OpenObserve created on-call team %s but returned no id", name)
	}
	return &out, nil
}

// GetOncallTeam reads a team; it returns nil when it does not exist.
func (c *Client) GetOncallTeam(ctx context.Context, org, id string) (*OncallTeam, error) {
	var out OncallTeam
	if err := c.getJSON(ctx, oncallTeamURL(c.BaseURL, org, id, ""), &out); err != nil {
		return nil, c.missingOr(ctx, oncallFeature, "on-call team "+id, err)
	}
	if out.ID == "" {
		return nil, nil
	}
	return &out, nil
}

// FindOncallTeam returns the team named name, unique in the organization, or nil.
func (c *Client) FindOncallTeam(ctx context.Context, org, name string) (*OncallTeam, error) {
	var list []OncallTeam
	if err := c.getJSON(ctx, oncallURL(c.BaseURL, org, "/teams"), &list); err != nil {
		return nil, fmt.Errorf("failed to list on-call teams: %w", c.classify(ctx, oncallFeature, err))
	}
	for i := range list {
		if list[i].Name == name {
			return &list[i], nil
		}
	}
	return nil, nil
}

// UpdateOncallTeam patches a team's name, timezone and description; an empty description is sent as null to clear it.
func (c *Client) UpdateOncallTeam(ctx context.Context, org, id, name, timezone, description string) error {
	body := map[string]interface{}{"name": name, "timezone": timezone, "description": nil}
	if description != "" {
		body["description"] = description
	}
	if err := c.oncallJSON(ctx, http.MethodPut, oncallTeamURL(c.BaseURL, org, id, ""), body, nil); err != nil {
		return fmt.Errorf("failed to update on-call team %s: %w", name, err)
	}
	return nil
}

// DeleteOncallTeam deletes a team with its members, schedule, policy and ownership rules; one already gone counts as deleted.
func (c *Client) DeleteOncallTeam(ctx context.Context, org, id string) error {
	if _, err := c.sendNoBody(ctx, http.MethodDelete, oncallTeamURL(c.BaseURL, org, id, "")); err != nil {
		if err = c.missingOr(ctx, oncallFeature, "on-call team "+id, err); err != nil {
			return fmt.Errorf("failed to delete on-call team %s: %w", id, err)
		}
	}
	return nil
}

// ListOncallMembers lists the emails of a team's members.
func (c *Client) ListOncallMembers(ctx context.Context, org, teamID string) ([]string, error) {
	var list []OncallMember
	if err := c.getJSON(ctx, oncallTeamURL(c.BaseURL, org, teamID, "/members"), &list); err != nil {
		return nil, fmt.Errorf("failed to list on-call team members: %w", c.classify(ctx, oncallFeature, err))
	}
	out := make([]string, 0, len(list))
	for _, m := range list {
		out = append(out, m.UserEmail)
	}
	return out, nil
}

// AddOncallMember adds a user to a team; adding one twice changes nothing.
func (c *Client) AddOncallMember(ctx context.Context, org, teamID, email string) error {
	if err := c.oncallJSON(ctx, http.MethodPost, oncallTeamURL(c.BaseURL, org, teamID, "/members"), map[string]string{"user_email": email}, nil); err != nil {
		return fmt.Errorf("failed to add a member to on-call team %s: %w", teamID, err)
	}
	return nil
}

// RemoveOncallMember takes a user off a team.
func (c *Client) RemoveOncallMember(ctx context.Context, org, teamID, email string) error {
	url := oncallTeamURL(c.BaseURL, org, teamID, "/members?user_email="+neturl.QueryEscape(email))
	if _, err := c.sendNoBody(ctx, http.MethodDelete, url); err != nil {
		if err = c.missingOr(ctx, oncallFeature, "on-call member", err); err != nil {
			return fmt.Errorf("failed to remove a member from on-call team %s: %w", teamID, err)
		}
	}
	return nil
}

// GetOncallScheduleRotations is the number of rotations a team's schedule has; a team without one has 0.
func (c *Client) GetOncallScheduleRotations(ctx context.Context, org, teamID string) (int, error) {
	var out *struct {
		Rotations []json.RawMessage `json:"rotations"`
	}
	if err := c.getJSON(ctx, oncallTeamURL(c.BaseURL, org, teamID, "/schedule"), &out); err != nil {
		return 0, fmt.Errorf("failed to read the schedule of on-call team %s: %w", teamID, c.classify(ctx, oncallFeature, err))
	}
	if out == nil {
		return 0, nil
	}
	return len(out.Rotations), nil
}

// SetOncallSchedule replaces a team's schedule.
func (c *Client) SetOncallSchedule(ctx context.Context, org, teamID string, s *OncallSchedule) error {
	if s.Rotations == nil {
		s.Rotations = []OncallRotation{}
	}
	if err := c.oncallJSON(ctx, http.MethodPut, oncallTeamURL(c.BaseURL, org, teamID, "/schedule"), s, nil); err != nil {
		return fmt.Errorf("failed to set the schedule of on-call team %s: %w", teamID, err)
	}
	return nil
}

// SetOncallPolicy replaces a team's escalation policy.
func (c *Client) SetOncallPolicy(ctx context.Context, org, teamID string, p *OncallPolicy) error {
	if err := c.oncallJSON(ctx, http.MethodPut, oncallTeamURL(c.BaseURL, org, teamID, "/policy"), p, nil); err != nil {
		return fmt.Errorf("failed to set the escalation policy of on-call team %s: %w", teamID, err)
	}
	return nil
}

// SetOncallChannel writes a team's channel.
func (c *Client) SetOncallChannel(ctx context.Context, org, teamID string, ch *OncallChannel) error {
	if err := c.oncallJSON(ctx, http.MethodPut, oncallTeamURL(c.BaseURL, org, teamID, "/channel"), ch, nil); err != nil {
		return fmt.Errorf("failed to set the channel of on-call team %s: %w", teamID, err)
	}
	return nil
}

// ListOncallOwnershipRules lists the organization's ownership rules; the server has no single-rule read.
func (c *Client) ListOncallOwnershipRules(ctx context.Context, org string) ([]OncallOwnershipRule, error) {
	var out []OncallOwnershipRule
	if err := c.getJSON(ctx, oncallURL(c.BaseURL, org, "/ownership"), &out); err != nil {
		return nil, fmt.Errorf("failed to list on-call ownership rules: %w", c.classify(ctx, oncallFeature, err))
	}
	return out, nil
}

// CreateOncallOwnershipRule claims a dimension path for a team and returns the rule's ID.
func (c *Client) CreateOncallOwnershipRule(ctx context.Context, org string, rule *OncallOwnershipRule) (string, error) {
	var out OncallOwnershipRule
	body := OncallOwnershipRule{TeamID: rule.TeamID, Dimensions: rule.Dimensions}
	if err := c.oncallJSON(ctx, http.MethodPost, oncallURL(c.BaseURL, org, "/ownership"), body, &out); err != nil {
		return "", fmt.Errorf("failed to create on-call ownership rule: %w", err)
	}
	if out.ID == "" {
		return "", fmt.Errorf("OpenObserve created the on-call ownership rule but returned no id")
	}
	return out.ID, nil
}

// UpdateOncallOwnershipRule replaces a rule's team and dimensions.
func (c *Client) UpdateOncallOwnershipRule(ctx context.Context, org string, rule *OncallOwnershipRule) error {
	body := OncallOwnershipRule{TeamID: rule.TeamID, Dimensions: rule.Dimensions}
	if err := c.oncallJSON(ctx, http.MethodPut, oncallURL(c.BaseURL, org, "/ownership/"+neturl.PathEscape(rule.ID)), body, nil); err != nil {
		return fmt.Errorf("failed to update on-call ownership rule %s: %w", rule.ID, err)
	}
	return nil
}

// DeleteOncallOwnershipRule deletes a rule; one already gone counts as deleted.
func (c *Client) DeleteOncallOwnershipRule(ctx context.Context, org, id string) error {
	if _, err := c.sendNoBody(ctx, http.MethodDelete, oncallURL(c.BaseURL, org, "/ownership/"+neturl.PathEscape(id))); err != nil {
		if err = c.missingOr(ctx, oncallFeature, "on-call ownership rule "+id, err); err != nil {
			return fmt.Errorf("failed to delete on-call ownership rule %s: %w", id, err)
		}
	}
	return nil
}

// OncallMessage is the server's message in an on-call error, for a condition that should not echo a whole body.
func OncallMessage(err error) string {
	if _, body := APIStatus(err); body != "" {
		if m := jsonMessage(body); m != "" {
			return m
		}
	}
	return err.Error()
}

// oncallJSON sends v and decodes the answer into out, classifying a server without on-call.
func (c *Client) oncallJSON(ctx context.Context, method, url string, v, out interface{}) error {
	resp, err := c.sendJSON(ctx, method, url, v)
	if err != nil {
		return c.classify(ctx, oncallFeature, err)
	}
	if out != nil {
		if err := json.Unmarshal(resp, out); err != nil {
			return fmt.Errorf("failed to decode the response: %w", err)
		}
	}
	return nil
}

func oncallURL(base, org, rest string) string {
	return orgURL(base, org, false, "/oncall"+rest)
}

func oncallTeamURL(base, org, teamID, rest string) string {
	return oncallURL(base, org, "/teams/"+neturl.PathEscape(teamID)+rest)
}

// IsOncallConflict reports a 409 from the on-call API, such as a path another rule already claims.
func IsOncallConflict(err error) bool {
	code, body := APIStatus(err)
	return code == http.StatusConflict && !strings.Contains(body, "Not Supported")
}
