package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// SLO is an objective as the SLO API sends and returns it; sli_type and config are the indicator's tag and content.
type SLO struct {
	ID                   string          `json:"id,omitempty"`
	FolderID             string          `json:"folder_id,omitempty"`
	Name                 string          `json:"name"`
	Description          string          `json:"description"`
	SliType              string          `json:"sli_type"`
	Config               json.RawMessage `json:"config"`
	GroupBy              []string        `json:"group_by,omitempty"`
	WindowSecs           int64           `json:"window_secs"`
	SliceIntervalSecs    int64           `json:"slice_interval_secs"`
	Target               float64         `json:"target"`
	Tags                 []string        `json:"tags"`
	Enabled              bool            `json:"enabled"`
	DefinitionGeneration int64           `json:"definition_generation,omitempty"`
}

type sloSingleQuery struct {
	Stream     string `json:"stream"`
	StreamType string `json:"stream_type"`
	Scope      string `json:"scope,omitempty"`
	GoodExpr   string `json:"good_expr"`
}

type sloCountQuery struct {
	Stream     string `json:"stream"`
	StreamType string `json:"stream_type"`
	SQL        string `json:"sql"`
}

type sloTimeSlice struct {
	Stream        string  `json:"stream"`
	StreamType    string  `json:"stream_type"`
	QueryLanguage string  `json:"query_language"`
	Query         string  `json:"query"`
	Scope         string  `json:"scope,omitempty"`
	Comparator    string  `json:"comparator"`
	Threshold     float64 `json:"threshold"`
	AbsentIsBad   bool    `json:"absent_is_bad,omitempty"`
}

// SLOFromSpec is the wire form of an SLO spec stored in folderID; sourceAlertID is the resolved alert of an alert indicator.
func SLOFromSpec(spec *o2operator.OpenObserveSLOSpec, folderID, sourceAlertID string) (*SLO, error) {
	slice := spec.SliceIntervalSecs
	if slice == 0 {
		slice = 300
	}
	out := &SLO{
		FolderID: folderID, Name: spec.Name, Description: spec.Description, GroupBy: spec.GroupBy,
		WindowSecs: spec.WindowSecs, SliceIntervalSecs: slice, Target: spec.Target, Tags: spec.Tags, Enabled: spec.Enabled,
	}
	if out.Tags == nil {
		out.Tags = []string{}
	}
	var config interface{}
	sli := spec.SLI
	switch {
	case sli.Count != nil && sli.Count.SingleQuery != nil:
		q := sli.Count.SingleQuery
		out.SliType = "count"
		config = map[string]interface{}{"source": map[string]interface{}{"mode": "single_query",
			"query": sloSingleQuery{Stream: q.Stream, StreamType: q.StreamType, Scope: q.Scope, GoodExpr: q.GoodExpr}}}
	case sli.Count != nil && sli.Count.DualQuery != nil:
		g, t := sli.Count.DualQuery.Good, sli.Count.DualQuery.Total
		out.SliType = "count"
		config = map[string]interface{}{"source": map[string]interface{}{"mode": "dual_query", "query": map[string]interface{}{
			"good":  sloCountQuery{Stream: g.Stream, StreamType: g.StreamType, SQL: g.SQL},
			"total": sloCountQuery{Stream: t.Stream, StreamType: t.StreamType, SQL: t.SQL}}}}
	case sli.Count != nil && sli.Count.PromQL != nil:
		out.SliType = "count"
		config = map[string]interface{}{"source": map[string]interface{}{"mode": "prom_ql",
			"query": map[string]string{"good": sli.Count.PromQL.Good, "total": sli.Count.PromQL.Total}}}
	case sli.TimeSlice != nil:
		ts := sli.TimeSlice
		out.SliType = "time_slice"
		config = sloTimeSlice{Stream: ts.Stream, StreamType: ts.StreamType, QueryLanguage: ts.QueryLanguage, Query: ts.Query,
			Scope: ts.Scope, Comparator: ts.Comparator, Threshold: ts.Threshold, AbsentIsBad: ts.AbsentIsBad}
	case sli.Alert != nil:
		if sourceAlertID == "" {
			return nil, fmt.Errorf("the alert indicator's alert is not resolved")
		}
		out.SliType = "alert"
		config = map[string]string{"alert_id": sourceAlertID}
	default:
		return nil, fmt.Errorf("spec.sli needs exactly one of count (singleQuery, dualQuery or promql), timeSlice or alert")
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal the SLO indicator: %w", err)
	}
	out.Config = raw
	return out, nil
}

// CreateSLO creates an SLO and returns its ID.
func (c *Client) CreateSLO(ctx context.Context, org string, slo *SLO) (string, error) {
	body := *slo
	body.ID = ""
	resp, err := c.sendJSON(ctx, http.MethodPost, fmt.Sprintf("%s/api/%s/slos", c.BaseURL, neturl.PathEscape(org)), body)
	if err != nil {
		return "", fmt.Errorf("failed to create SLO %s: %w", slo.Name, err)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp, &created); err != nil || created.ID == "" {
		return "", fmt.Errorf("OpenObserve created SLO %s but returned no id", slo.Name)
	}
	return created.ID, nil
}

// UpdateSLO replaces an SLO now in folderID; a different folder_id in slo moves it.
func (c *Client) UpdateSLO(ctx context.Context, org, sloID, folderID string, slo *SLO) error {
	body := *slo
	body.ID = sloID
	if _, err := c.sendJSON(ctx, http.MethodPut, sloURL(c.BaseURL, org, sloID, folderID), body); err != nil {
		return fmt.Errorf("failed to update SLO %s: %w", slo.Name, err)
	}
	return nil
}

// GetSLO reads an SLO expected in folderID; it returns nil when it does not exist.
func (c *Client) GetSLO(ctx context.Context, org, sloID, folderID string) (*SLO, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sloURL(c.BaseURL, org, sloID, folderID), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if IsNotFoundError(err) {
		return nil, nil
	}
	if err != nil && strings.Contains(err.Error(), "(status 403)") {
		// Enterprise authorizes an SLO as an alert of the folder the query names, so one moved elsewhere is found by listing.
		return c.findSLOByID(ctx, org, sloID)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read SLO %s: %w", sloID, err)
	}
	var out SLO
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("failed to decode SLO %s: %w", sloID, err)
	}
	if out.ID == "" {
		return nil, nil
	}
	return &out, nil
}

// CanManageSLOs reports whether the account may read, update and delete an SLO: a missing ID answers 404 only then.
func (c *Client) CanManageSLOs(ctx context.Context, org, folderID string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sloURL(c.BaseURL, org, "o2-operator-access-check", folderID), nil)
	if err != nil {
		return false, fmt.Errorf("failed to create request: %w", err)
	}
	_, err = c.send(ctx, req)
	switch {
	case err == nil || IsNotFoundError(err):
		return true, nil
	case strings.Contains(err.Error(), "(status 403)"):
		return false, nil
	default:
		return false, err
	}
}

func (c *Client) findSLOByID(ctx context.Context, org, sloID string) (*SLO, error) {
	list, err := c.ListSLOs(ctx, org, "")
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == sloID {
			return &list[i], nil
		}
	}
	return nil, nil
}

// ListSLOs lists the organization's SLOs, or one alerts folder's when folderID is set.
func (c *Client) ListSLOs(ctx context.Context, org, folderID string) ([]SLO, error) {
	url := fmt.Sprintf("%s/api/%s/slos", c.BaseURL, neturl.PathEscape(org))
	if folderID != "" {
		url += "?folder=" + neturl.QueryEscape(folderID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to list SLOs: %w", err)
	}
	var out struct {
		List []SLO `json:"list"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("failed to decode SLOs: %w", err)
	}
	return out.List, nil
}

// FindSLO returns the SLO named name in folderID, where names are unique, or nil.
func (c *Client) FindSLO(ctx context.Context, org, folderID, name string) (*SLO, error) {
	list, err := c.ListSLOs(ctx, org, folderID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Name == name && (list[i].FolderID == "" || list[i].FolderID == folderID) {
			return &list[i], nil
		}
	}
	return nil, nil
}

// DeleteSLO deletes an SLO in folderID, and with it the SLO alerts that watch it; one already gone counts as deleted.
func (c *Client) DeleteSLO(ctx context.Context, org, sloID, folderID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, sloURL(c.BaseURL, org, sloID, folderID), nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	if _, err := c.send(ctx, req); err != nil && !IsNotFoundError(err) {
		return fmt.Errorf("failed to delete SLO %s: %w", sloID, err)
	}
	return nil
}

// sloURL names the folder too: Enterprise checks an SLO request as one on an alert of that folder.
func sloURL(base, org, sloID, folderID string) string {
	if folderID == "" {
		folderID = "default"
	}
	return fmt.Sprintf("%s/api/%s/slos/%s?folder=%s", base, neturl.PathEscape(org), neturl.PathEscape(sloID), neturl.QueryEscape(folderID))
}
