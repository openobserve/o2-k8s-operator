package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"sort"
	"strings"
	"time"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

var downtimeFeature = enterpriseFeature{
	name:        "Downtimes",
	ownNotFound: func(body string) bool { return strings.Contains(strings.ToLower(body), "downtime not found") },
	disabled:    map[string]string{"Downtimes are not enabled": "O2_DOWNTIMES_ENABLED=false"},
}

// DowntimeTargetFolders says which folders of a module a target covers: all, or some by ID.
type DowntimeTargetFolders struct {
	Kind      string   `json:"kind"`
	FolderIDs []string `json:"folder_ids,omitempty"`
}

// DowntimeTarget is one module a downtime covers.
type DowntimeTarget struct {
	Module       string                `json:"module"`
	Folders      DowntimeTargetFolders `json:"folders"`
	Tags         []string              `json:"tags,omitempty"`
	IDs          []string              `json:"ids,omitempty"`
	SloMode      string                `json:"slo_mode,omitempty"`
	IncidentMode string                `json:"incident_mode,omitempty"`
}

// DowntimeSchedule is when a downtime applies, in microseconds UTC.
type DowntimeSchedule struct {
	Repeat         string  `json:"repeat"`
	StartsAt       int64   `json:"starts_at"`
	EndsAt         *int64  `json:"ends_at,omitempty"`
	Timezone       string  `json:"timezone"`
	StartTimeLocal string  `json:"start_time_local,omitempty"`
	DurationSecs   int64   `json:"duration_secs"`
	Weekdays       []int64 `json:"weekdays"`
}

// DowntimeEvents says which downtime events are announced.
type DowntimeEvents struct {
	Started    bool `json:"started"`
	EndingSoon bool `json:"ending_soon"`
	Ended      bool `json:"ended"`
	Cancelled  bool `json:"cancelled"`
	Extended   bool `json:"extended"`
}

// DowntimeNotifications is who hears about a downtime's events.
type DowntimeNotifications struct {
	Destinations       []string       `json:"destinations"`
	Events             DowntimeEvents `json:"events"`
	EndingSoonLeadSecs int64          `json:"ending_soon_lead_secs"`
}

// Downtime is a downtime as the server stores it and the body of a write; quick-mute fields are sent back unchanged.
type Downtime struct {
	ID            string                 `json:"id,omitempty"`
	FolderID      string                 `json:"folder_id"`
	Name          string                 `json:"name"`
	Reason        *string                `json:"reason,omitempty"`
	Condition     json.RawMessage        `json:"condition,omitempty"`
	Targets       []DowntimeTarget       `json:"targets"`
	Schedule      DowntimeSchedule       `json:"schedule"`
	ShowBanner    bool                   `json:"show_banner"`
	Notifications *DowntimeNotifications `json:"notifications,omitempty"`
	Version       int64                  `json:"version,omitempty"`
	AlertGroups   json.RawMessage        `json:"alert_groups,omitempty"`
	EndOnClear    json.RawMessage        `json:"end_on_clear,omitempty"`
	Status        string                 `json:"status,omitempty"`
}

// writeBody is the downtime without the fields only the server sets.
func (d *Downtime) writeBody() *Downtime {
	body := *d
	body.ID, body.Status = "", ""
	return &body
}

// DowntimeFinished reports whether a downtime's status is final: ended or cancelled.
func DowntimeFinished(status string) bool {
	return status == "ended" || status == "cancelled" || status == "ended_early"
}

// DowntimeFromSpec is the wire form of a downtime spec in folderID; targets carries the resolved targets.
func DowntimeFromSpec(spec *o2operator.OpenObserveDowntimeSpec, folderID string, targets []DowntimeTarget) (*Downtime, error) {
	out := &Downtime{FolderID: folderID, Name: spec.Name, Targets: targets, ShowBanner: true}
	if spec.Reason != "" {
		reason := spec.Reason
		out.Reason = &reason
	}
	if spec.ShowBanner != nil {
		out.ShowBanner = *spec.ShowBanner
	}
	if spec.Condition != nil && len(spec.Condition.Raw) > 0 {
		out.Condition = spec.Condition.Raw
	}
	s := spec.Schedule
	sched := DowntimeSchedule{Repeat: orDefault(s.Repeat, "none"), Timezone: orDefault(s.Timezone, "UTC"),
		StartTimeLocal: s.StartTimeLocal, DurationSecs: s.DurationSecs, Weekdays: []int64{}}
	start, err := time.Parse(time.RFC3339, s.StartsAt)
	if err != nil {
		return nil, fmt.Errorf("spec.schedule.startsAt: %w", err)
	}
	sched.StartsAt = start.UnixMicro()
	if s.EndsAt != "" {
		end, err := time.Parse(time.RFC3339, s.EndsAt)
		if err != nil {
			return nil, fmt.Errorf("spec.schedule.endsAt: %w", err)
		}
		micros := end.UnixMicro()
		sched.EndsAt = &micros
	}
	if len(s.Weekdays) > 0 {
		sched.Weekdays = append([]int64(nil), s.Weekdays...)
		sort.Slice(sched.Weekdays, func(i, j int) bool { return sched.Weekdays[i] < sched.Weekdays[j] })
	}
	out.Schedule = sched
	if n := spec.Notifications; n != nil {
		has := func(e string) bool {
			for _, v := range n.Events {
				if v == e {
					return true
				}
			}
			return false
		}
		lead := n.EndingSoonLeadSecs
		if lead == 0 {
			lead = 600
		}
		out.Notifications = &DowntimeNotifications{Destinations: nonNilStrings(n.Destinations), EndingSoonLeadSecs: lead,
			Events: DowntimeEvents{Started: has("started"), EndingSoon: has("ending_soon"), Ended: has("ended"),
				Cancelled: has("cancelled"), Extended: has("extended")}}
	}
	return out, nil
}

// CreateDowntime creates a downtime and returns its ID.
func (c *Client) CreateDowntime(ctx context.Context, org string, d *Downtime) (string, error) {
	resp, err := c.sendJSON(ctx, http.MethodPost, orgURL(c.BaseURL, org, true, "/downtimes"), d.writeBody())
	if err != nil {
		return "", fmt.Errorf("failed to create downtime %s: %w", d.Name, c.classify(ctx, downtimeFeature, err))
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp, &created); err != nil || created.ID == "" {
		return "", fmt.Errorf("OpenObserve created downtime %s but returned no id", d.Name)
	}
	return created.ID, nil
}

// GetDowntime reads a downtime; it returns nil when it does not exist.
func (c *Client) GetDowntime(ctx context.Context, org, id string) (*Downtime, error) {
	var out Downtime
	err := c.getJSON(ctx, downtimeURL(c.BaseURL, org, id), &out)
	if code, _ := APIStatus(err); code == http.StatusForbidden && !strings.Contains(err.Error(), "Not Supported") {
		// With RBAC an ID without a permission tuple, which is every deleted ID, answers 403; the list tells them apart.
		if found, listErr := c.findDowntimeByID(ctx, org, id); listErr == nil && found == nil {
			return nil, nil
		}
	}
	if err != nil {
		return nil, c.missingOr(ctx, downtimeFeature, "downtime "+id, err)
	}
	if out.ID == "" {
		return nil, fmt.Errorf("OpenObserve returned downtime %s without an id", id)
	}
	return &out, nil
}

// ListDowntimes lists the organization's downtimes, ended and cancelled ones included.
func (c *Client) ListDowntimes(ctx context.Context, org string) ([]Downtime, error) {
	var out struct {
		Items []Downtime `json:"items"`
	}
	if err := c.getJSON(ctx, orgURL(c.BaseURL, org, true, "/downtimes"), &out); err != nil {
		return nil, fmt.Errorf("failed to list downtimes: %w", c.classify(ctx, downtimeFeature, err))
	}
	return out.Items, nil
}

func (c *Client) findDowntimeByID(ctx context.Context, org, id string) (*Downtime, error) {
	list, err := c.ListDowntimes(ctx, org)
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

// FindDowntimes returns the downtimes named name in folderID; names are not unique.
func (c *Client) FindDowntimes(ctx context.Context, org, folderID, name string) ([]Downtime, error) {
	list, err := c.ListDowntimes(ctx, org)
	if err != nil {
		return nil, err
	}
	var out []Downtime
	for _, d := range list {
		if d.Name == name && sameFolderID(d.FolderID, folderID) {
			out = append(out, d)
		}
	}
	return out, nil
}

// UpdateDowntime replaces a downtime's definition in the folder it is in; current supplies the version and quick-mute fields.
func (c *Client) UpdateDowntime(ctx context.Context, org string, current, d *Downtime) error {
	body := d.writeBody()
	body.FolderID, body.Version = current.FolderID, current.Version
	body.AlertGroups, body.EndOnClear = current.AlertGroups, current.EndOnClear
	if _, err := c.sendJSON(ctx, http.MethodPut, downtimeURL(c.BaseURL, org, current.ID), body); err != nil {
		return fmt.Errorf("failed to update downtime %s: %w", d.Name, c.classify(ctx, downtimeFeature, err))
	}
	return nil
}

// MoveDowntime moves a downtime into another downtimes folder.
func (c *Client) MoveDowntime(ctx context.Context, org, id, folderID string) error {
	body := map[string]interface{}{"downtime_ids": []string{id}, "dst_folder_id": folderID}
	if _, err := c.sendJSON(ctx, http.MethodPatch, orgURL(c.BaseURL, org, true, "/downtimes/move"), body); err != nil {
		return fmt.Errorf("failed to move downtime %s: %w", id, c.classify(ctx, downtimeFeature, err))
	}
	return nil
}

// CancelDowntime ends an active window now or calls off a scheduled one; one that already ended needs nothing.
func (c *Client) CancelDowntime(ctx context.Context, org, id string) error {
	_, err := c.sendNoBody(ctx, http.MethodPost, downtimeURL(c.BaseURL, org, id)+"/cancel")
	if code, body := APIStatus(err); code == http.StatusConflict && strings.Contains(strings.ToLower(body), "already") {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to cancel downtime %s: %w", id, c.classify(ctx, downtimeFeature, err))
	}
	return nil
}

// DeleteDowntime deletes a downtime that is no longer active or scheduled; one already gone counts as deleted.
func (c *Client) DeleteDowntime(ctx context.Context, org, id string) error {
	_, err := c.sendNoBody(ctx, http.MethodDelete, downtimeURL(c.BaseURL, org, id))
	if code, body := APIStatus(err); code == http.StatusForbidden && !strings.Contains(body, "Not Supported") {
		if found, listErr := c.findDowntimeByID(ctx, org, id); listErr == nil && found == nil {
			return nil
		}
	}
	if err != nil && (!IsNotFoundError(err) || !downtimeFeature.ownNotFound(err.Error())) {
		return fmt.Errorf("failed to delete downtime %s: %w", id, c.classify(ctx, downtimeFeature, err))
	}
	return nil
}

// IsDowntimeKept reports the refusal to delete a downtime that already corrected SLO slices.
func IsDowntimeKept(err error) bool {
	code, body := APIStatus(err)
	return code == http.StatusConflict && strings.Contains(body, "corrected SLO slices")
}

// IsDowntimeStarted reports the refusal to change more than the end of a downtime that has started.
func IsDowntimeStarted(err error) bool {
	code, body := APIStatus(err)
	return code == http.StatusConflict && strings.Contains(body, "already started")
}

func downtimeURL(base, org, id string) string {
	return orgURL(base, org, true, "/downtimes/"+neturl.PathEscape(id))
}

// sameFolderID compares folder IDs, where an empty one is the default folder.
func sameFolderID(a, b string) bool {
	return orDefault(a, "default") == orDefault(b, "default")
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
