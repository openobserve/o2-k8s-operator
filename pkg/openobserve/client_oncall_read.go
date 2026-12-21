package openobserve

import (
	"context"
	"fmt"
)

// OncallPolicyState is a team's escalation policy as GET returns it; Generated marks the server's default ladder.
type OncallPolicyState struct {
	OncallPolicy
	Generated bool `json:"ladder_is_generated"`
}

// OncallChannelState is a team's channel as GET returns it; Source is team for a channel of its own, else policy.
type OncallChannelState struct {
	Destinations             []string `json:"destinations"`
	Source                   string   `json:"source"`
	SlackSameRoomDestination *string  `json:"slack_same_room_destination"`
}

// ListOncallTeams lists the organization's on-call teams.
func (c *Client) ListOncallTeams(ctx context.Context, org string) ([]OncallTeam, error) {
	var list []OncallTeam
	if err := c.getJSON(ctx, oncallURL(c.BaseURL, org, "/teams"), &list); err != nil {
		return nil, fmt.Errorf("failed to list on-call teams: %w", c.classify(ctx, oncallFeature, err))
	}
	return list, nil
}

// GetOncallSchedule reads a team's schedule; it returns nil when the team has none yet.
func (c *Client) GetOncallSchedule(ctx context.Context, org, teamID string) (*OncallSchedule, error) {
	var out *OncallSchedule
	if err := c.getJSON(ctx, oncallTeamURL(c.BaseURL, org, teamID, "/schedule"), &out); err != nil {
		return nil, fmt.Errorf("failed to read the schedule of on-call team %s: %w", teamID, c.classify(ctx, oncallFeature, err))
	}
	return out, nil
}

// GetOncallPolicy reads a team's escalation policy.
func (c *Client) GetOncallPolicy(ctx context.Context, org, teamID string) (*OncallPolicyState, error) {
	var out *OncallPolicyState
	if err := c.getJSON(ctx, oncallTeamURL(c.BaseURL, org, teamID, "/policy"), &out); err != nil {
		return nil, fmt.Errorf("failed to read the escalation policy of on-call team %s: %w", teamID, c.classify(ctx, oncallFeature, err))
	}
	return out, nil
}

// GetOncallChannel reads a team's channel.
func (c *Client) GetOncallChannel(ctx context.Context, org, teamID string) (*OncallChannelState, error) {
	var out *OncallChannelState
	if err := c.getJSON(ctx, oncallTeamURL(c.BaseURL, org, teamID, "/channel"), &out); err != nil {
		return nil, fmt.Errorf("failed to read the channel of on-call team %s: %w", teamID, c.classify(ctx, oncallFeature, err))
	}
	return out, nil
}
