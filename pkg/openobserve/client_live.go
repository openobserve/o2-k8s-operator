package openobserve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
	"time"
)

// ErrorCodeStreamNotFound is the code of the server's "Search stream not found", a stream with no schema yet.
const ErrorCodeStreamNotFound = 20002

// queryCheckWindow is the time range a SQL check plans for; result_schema builds a plan and scans nothing.
const queryCheckWindow = 15 * time.Minute

// AlertLiveState is one alert of GET /api/v2/{org}/alerts, reduced to its live fields; times are Unix microseconds.
type AlertLiveState struct {
	AlertID string `json:"alert_id"`
	// Enabled is nil when the server does not say, which is not taken as disabled
	Enabled         *bool  `json:"enabled"`
	LastTriggeredAt *int64 `json:"last_triggered_at,omitempty"`
	LastSatisfiedAt *int64 `json:"last_satisfied_at,omitempty"`
	// LastOutcome is the last run's outcome: firing, normal, error, notify_failed or succeeded; empty before the first run
	LastOutcome string `json:"last_outcome,omitempty"`
	// ActiveDowntime is the downtime muting the alert now, on Enterprise only
	ActiveDowntime json.RawMessage `json:"active_downtime,omitempty"`
}

// Muted reports whether a downtime mutes the alert now.
func (a *AlertLiveState) Muted() bool {
	v := strings.TrimSpace(string(a.ActiveDowntime))
	return v != "" && v != "null"
}

// AlertLiveList is the alert list with its live fields; StatusUnavailable means the server could not read run state.
type AlertLiveList struct {
	List              []AlertLiveState `json:"list"`
	StatusUnavailable bool             `json:"status_unavailable,omitempty"`
}

// SLOMeasurement is the server's current measurement of an SLO; the figures are nil when it has too little data.
type SLOMeasurement struct {
	NoData bool `json:"no_data"`
	// SLI is the attainment in percent, 0 to 100
	SLI *float64 `json:"sli"`
	// ErrorBudgetRemaining is a percentage, negative once overspent
	ErrorBudgetRemaining *float64 `json:"error_budget_remaining"`
	BurnRate             *float64 `json:"burn_rate"`
	// ComputedAt is in Unix seconds
	ComputedAt *int64 `json:"computed_at"`
}

// SLOLiveState is one SLO of GET /api/{org}/slos with its measurement, nil before the first one.
type SLOLiveState struct {
	ID     string          `json:"id"`
	Status *SLOMeasurement `json:"status"`
}

// QueryRejectedError is a 400 from a parse-only query check: the server says the query is invalid.
type QueryRejectedError struct {
	Message string
	// Code is the server's error code, such as 20002 for a stream without a schema; the HTTP status when it sends none
	Code int
	// Inner is the error's subject, such as the stream a 20002 names
	Inner string
}

func (e *QueryRejectedError) Error() string { return e.Message }

// IsQueryRejected reports whether err is the server's verdict that a query is invalid.
func IsQueryRejected(err error) bool {
	var q *QueryRejectedError
	return errors.As(err, &q)
}

// ListAlertLiveStates lists every alert of the organization with its live fields in one call.
func (c *Client) ListAlertLiveStates(ctx context.Context, org string) (*AlertLiveList, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/v2/%s/alerts", c.BaseURL, neturl.PathEscape(org)), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to list alerts: %w", err)
	}
	var out AlertLiveList
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("failed to decode alerts: %w", err)
	}
	return &out, nil
}

// ListSLOLiveStates lists every SLO of the organization with its measurement in one call.
func (c *Client) ListSLOLiveStates(ctx context.Context, org string) ([]SLOLiveState, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/%s/slos", c.BaseURL, neturl.PathEscape(org)), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to list SLOs: %w", err)
	}
	var out struct {
		List []SLOLiveState `json:"list"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("failed to decode SLOs: %w", err)
	}
	return out.List, nil
}

// CheckSQL asks the server to plan sql without running it; a *QueryRejectedError means the server says it is invalid.
func (c *Client) CheckSQL(ctx context.Context, org, streamType, sql string) error {
	end := time.Now()
	payload := map[string]interface{}{"query": map[string]interface{}{
		"sql": sql, "start_time": end.Add(-queryCheckWindow).UnixMicro(), "end_time": end.UnixMicro(),
	}}
	url := fmt.Sprintf("%s/api/%s/result_schema", c.BaseURL, neturl.PathEscape(org))
	if streamType != "" {
		url += "?type=" + neturl.QueryEscape(streamType)
	}
	return queryVerdict(c.sendJSON(ctx, http.MethodPost, url, payload))
}

// CheckPromQL asks the server to parse query; a *QueryRejectedError means the server says it is invalid.
func (c *Client) CheckPromQL(ctx context.Context, org, query string) error {
	url := fmt.Sprintf("%s/api/%s/prometheus/api/v1/parse_tree", c.BaseURL, neturl.PathEscape(org))
	return queryVerdict(c.sendJSON(ctx, http.MethodPost, url, map[string]string{"query": query}))
}

// queryVerdict turns a 400 into a QueryRejectedError carrying the server's message; any other error is returned as is.
func queryVerdict(_ []byte, err error) error {
	var apiErr *APIError
	if err == nil || !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadRequest {
		return err
	}
	msg, code, inner := replyMessage(apiErr.msg)
	// The flat reply {code: 20002, message: "Search stream not found: <stream>"} names the stream only in its message.
	if code == ErrorCodeStreamNotFound && inner == "" {
		inner = strings.TrimSpace(strings.TrimPrefix(msg, "Search stream not found:"))
	}
	return &QueryRejectedError{Message: msg, Code: code, Inner: inner}
}

// replyMessage is the message, code and subject of an error reply text "API error (status N): {...}", or the text when
// it holds none. A search error's message is "ErrorCode# " and the JSON of the error, whose fields are used.
func replyMessage(text string) (string, int, string) {
	body := text
	if i := strings.Index(text, "{"); i >= 0 {
		body = text[i:]
	}
	var reply struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if json.Unmarshal([]byte(body), &reply) != nil {
		return strings.TrimSpace(text), 0, ""
	}
	msg, code, subject := reply.Message, reply.Code, ""
	if msg == "" {
		msg = reply.Error
	}
	if inner, ok := strings.CutPrefix(msg, "ErrorCode# "); ok {
		var e struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Inner   string `json:"inner"`
		}
		if json.Unmarshal([]byte(inner), &e) == nil && e.Message != "" {
			msg, code, subject = e.Message, e.Code, e.Inner
		}
	}
	if msg == "" {
		return strings.TrimSpace(body), code, subject
	}
	return strings.TrimSpace(msg), code, subject
}
