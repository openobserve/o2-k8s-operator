package openobserve

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net/http"
	neturl "net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"golang.org/x/time/rate"
	ctrl "sigs.k8s.io/controller-runtime"
)

// transports holds one shared HTTP transport per TLS setting and CA bundle, so connections are reused.
var (
	transportsMu sync.Mutex
	transports   = map[string]*http.Transport{}
)

// defaultMaxResponseBytes caps a response body when O2_MAX_RESPONSE_BYTES is unset.
const defaultMaxResponseBytes = 64 << 20

// ErrRedirect is returned when OpenObserve answers with a redirect, which the client never follows.
var ErrRedirect = errors.New("OpenObserve answered with a redirect")

// ErrResponseTooLarge is returned when a response body exceeds the configured limit.
var ErrResponseTooLarge = errors.New("OpenObserve response exceeds O2_MAX_RESPONSE_BYTES")

// limiters holds one request rate limiter per OpenObserve endpoint, shared by every client for it.
var (
	limitersMu sync.Mutex
	limiters   = map[string]*rate.Limiter{}
)

// Retry settings for requests refused by OpenObserve's rate limiter (HTTP 429 rate_limit_exceeded).
const (
	maxRateLimitRetries = 5
	retryBaseDelay      = time.Second
	retryMaxDelay       = 30 * time.Second
	maxRetryAfter       = time.Minute
)

// orgListPageSize is the page_size sent when listing organizations.
const orgListPageSize = 100000

// legacyFrequencyMinutes converts the retired CRD frequency units the server no longer accepts
var legacyFrequencyMinutes = map[string]int64{"hours": 60, "days": 1440}

// alertCRDKeys are the top-level alert fields the CRD owns; every other stored field is kept on update.
var alertCRDKeys = []string{
	"name", "stream_name", "stream_type", "query_condition", "trigger_condition", "destinations",
	"description", "enabled", "is_real_time", "context_attributes", "row_template", "row_template_type",
	"tz_offset", "org_id", "folder_id", "deduplication",
}

// alertQueryCRDKeys are the query_condition fields the CRD owns.
var alertQueryCRDKeys = []string{
	"type", "sql", "promql", "promql_condition", "conditions", "aggregation", "vrl_function",
	"search_event_type", "multi_time_range",
}

// alertTriggerCRDKeys are the trigger_condition fields the CRD owns.
var alertTriggerCRDKeys = []string{
	"align_time", "cron", "frequency", "frequency_type", "operator", "period", "silence", "threshold",
	"timezone", "tolerance_in_secs",
}

// alertOptionalKeys, alertQueryOptionalKeys and alertTriggerOptionalKeys are owned only when the spec sets them;
// an unset one keeps the stored value, so a setting made in the UI survives an operator update or upgrade.
var alertOptionalKeys = []string{
	"template", "pending_period_sec", "notify_on_recovery", "recovery_destinations", "keep_firing_for",
	"suppress_repeats", "warning_destinations", "runbook_url", "priority", "tags", "creates_incident", "workflows",
	"oncall_team",
}

var alertQueryOptionalKeys = []string{"promql_warning_value", "promql_rule_mode", "promql_multi_alert", "slo_condition"}

var alertTriggerOptionalKeys = []string{"warning_threshold", "notify_on_warning"}

// alertAggregationOptionalKeys are aggregation fields kept from the stored alert when the spec leaves them unset.
var alertAggregationOptionalKeys = []string{"warning_value", "multi_alert"}

// alertReadOnlyKeys are server-maintained fields that an update must not send back.
var alertReadOnlyKeys = []string{"id", "owner", "last_triggered_at", "last_satisfied_at", "updated_at", "last_edited_by"}

// alertRecoveryKeys hold recovery settings, which the server refuses on a real-time alert.
var alertRecoveryKeys = []string{"recovery_destinations", "keep_firing_for", "suppress_repeats"}

// Helper functions for environment variable configuration
func getEnvAsInt(name string, defaultVal int) int {
	if value, exists := os.LookupEnv(name); exists {
		if intVal, err := strconv.Atoi(value); err == nil && intVal > 0 {
			return intVal
		}
	}
	return defaultVal
}

func getEnvAsFloat(name string, defaultVal float64) float64 {
	if value, exists := os.LookupEnv(name); exists {
		if floatVal, err := strconv.ParseFloat(value, 64); err == nil && floatVal > 0 {
			return floatVal
		}
	}
	return defaultVal
}

func getEnvAsDuration(name string, defaultVal time.Duration) time.Duration {
	if value, exists := os.LookupEnv(name); exists {
		if duration, err := time.ParseDuration(value); err == nil {
			return duration
		}
	}
	return defaultVal
}

// getSharedTransport returns the shared transport for tlsVerify and caPEM, creating it once
func getSharedTransport(tlsVerify bool, caPEM []byte) (*http.Transport, error) {
	sum := sha256.Sum256(caPEM)
	key := fmt.Sprintf("%t/%x", tlsVerify, sum)
	transportsMu.Lock()
	defer transportsMu.Unlock()
	if t, ok := transports[key]; ok {
		return t, nil
	}

	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: !tlsVerify} //nolint:gosec // only when the operator allows insecure endpoints
	if len(caPEM) > 0 {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("CA bundle contains no PEM certificates")
		}
		tlsConfig.RootCAs = pool
	}
	t := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		MaxIdleConns:        getEnvAsInt("O2_MAX_IDLE_CONNS", 100),
		MaxIdleConnsPerHost: getEnvAsInt("O2_MAX_IDLE_CONNS_PER_HOST", 10),
		MaxConnsPerHost:     getEnvAsInt("O2_MAX_CONNS_PER_HOST", 10),
		IdleConnTimeout:     getEnvAsDuration("O2_IDLE_CONN_TIMEOUT", 90*time.Second),
		ForceAttemptHTTP2:   true,
		TLSClientConfig:     tlsConfig,
	}
	transports[key] = t
	return t, nil
}

// Client is an OpenObserve API client
type Client struct {
	BaseURL     string
	Username    string
	Password    string
	Token       string
	HTTPClient  *http.Client
	Log         logr.Logger
	RateLimiter *rate.Limiter
	// sleep waits between rate-limited retries; nil means sleepCtx, tests replace it
	sleep func(ctx context.Context, d time.Duration) error
	// MaxResponseBytes caps every response body read through the client; 0 means the default
	MaxResponseBytes int64
	// MaxRetries is how often a rate-limited request (429 rate_limit_exceeded) is retried; 0 means the default of
	// 5, a negative value turns retries off
	MaxRetries int
	// ctx bounds the methods that take no context; nil means context.Background()
	ctx context.Context
}

// WithContext returns a copy of the client whose context-free methods run under ctx
func (c *Client) WithContext(ctx context.Context) *Client {
	out := *c
	out.ctx = ctx
	return &out
}

// context returns the context for methods that take none
func (c *Client) context() context.Context {
	if c.ctx != nil {
		return c.ctx
	}
	return context.Background()
}

// ConfigInfo represents the OpenObserve instance configuration
type ConfigInfo struct {
	Version    string `json:"version"`
	BuildType  string `json:"build_type"`
	BuildDate  string `json:"build_date"`
	CommitHash string `json:"commit_hash"`
	NodeRole   string `json:"node_role"`
}

// sharedLimiter returns the one rate limiter for endpoint, so the env-configured rate caps all clients together
func sharedLimiter(endpoint string, rps float64, burst int) *rate.Limiter {
	limitersMu.Lock()
	defer limitersMu.Unlock()
	if l, ok := limiters[endpoint]; ok {
		return l
	}
	l := rate.NewLimiter(rate.Limit(rps), burst)
	limiters[endpoint] = l
	return l
}

// NewClient creates a new OpenObserve API client
func NewClient(baseURL, username, password, token string, tlsVerify bool) *Client {
	c, err := NewClientWithCA(baseURL, username, password, token, tlsVerify, nil)
	if err != nil {
		// Without a CA bundle the transport cannot fail to build.
		panic(err)
	}
	return c
}

// NewClientWithCA creates a client that also trusts the PEM certificates in caPEM
func NewClientWithCA(baseURL, username, password, token string, tlsVerify bool, caPEM []byte) (*Client, error) {
	transport, err := getSharedTransport(tlsVerify, caPEM)
	if err != nil {
		return nil, err
	}

	rps := getEnvAsFloat("O2_RATE_LIMIT_RPS", 10.0)
	burst := getEnvAsInt("O2_RATE_LIMIT_BURST", 20)
	httpTimeout := getEnvAsDuration("O2_HTTP_TIMEOUT", 30*time.Second)

	baseURL = strings.TrimRight(baseURL, "/")
	return &Client{
		BaseURL:  baseURL,
		Username: username,
		Password: password,
		Token:    token,
		HTTPClient: &http.Client{
			Timeout:       httpTimeout,
			Transport:     transport,
			CheckRedirect: refuseRedirect,
		},
		Log:              ctrl.Log.WithName("openobserve-client"),
		RateLimiter:      sharedLimiter(baseURL, rps, burst),
		MaxResponseBytes: int64(getEnvAsInt("O2_MAX_RESPONSE_BYTES", defaultMaxResponseBytes)),
	}, nil
}

// Alert represents an OpenObserve alert for API v2
type AlertPayload struct {
	Name              string                `json:"name"`
	StreamName        string                `json:"stream_name"`
	StreamType        string                `json:"stream_type"`
	QueryCondition    AlertQueryCondition   `json:"query_condition"`
	TriggerCondition  AlertTriggerCondition `json:"trigger_condition"`
	Destinations      []string              `json:"destinations"`
	Description       string                `json:"description,omitempty"`
	Enabled           bool                  `json:"enabled"`
	IsRealTime        bool                  `json:"is_real_time"`
	ContextAttributes interface{}           `json:"context_attributes,omitempty"`
	RowTemplate       string                `json:"row_template,omitempty"`
	RowTemplateType   string                `json:"row_template_type,omitempty"`
	TzOffset          int32                 `json:"tz_offset,omitempty"`
	OrgID             string                `json:"org_id"`
	FolderID          string                `json:"folder_id,omitempty"`
	Deduplication     interface{}           `json:"deduplication,omitempty"`

	// Optional settings, sent only when the spec sets them (see alertOptionalKeys)
	Template             *string   `json:"template,omitempty"`
	PendingPeriodSec     *int64    `json:"pending_period_sec,omitempty"`
	NotifyOnRecovery     *bool     `json:"notify_on_recovery,omitempty"`
	RecoveryDestinations *[]string `json:"recovery_destinations,omitempty"`
	KeepFiringFor        *int64    `json:"keep_firing_for,omitempty"`
	SuppressRepeats      *bool     `json:"suppress_repeats,omitempty"`
	WarningDestinations  *[]string `json:"warning_destinations,omitempty"`
	RunbookURL           *string   `json:"runbook_url,omitempty"`
	Priority             *int64    `json:"priority,omitempty"`
	Tags                 *[]string `json:"tags,omitempty"`
	CreatesIncident      *bool     `json:"creates_incident,omitempty"`
	Workflows            *[]string `json:"workflows,omitempty"`
	OncallTeam           *string   `json:"oncall_team,omitempty"`
}

// AlertQueryCondition represents the query condition (matches o2api.json schema)
type AlertQueryCondition struct {
	Type            string      `json:"type"`
	SQL             *string     `json:"sql,omitempty"`
	PromQL          *string     `json:"promql,omitempty"`
	PromQLCondition interface{} `json:"promql_condition,omitempty"`
	Conditions      interface{} `json:"conditions,omitempty"`
	Aggregation     interface{} `json:"aggregation,omitempty"`
	VRLFunction     *string     `json:"vrl_function,omitempty"`
	SearchEventType interface{} `json:"search_event_type,omitempty"`
	MultiTimeRange  interface{} `json:"multi_time_range,omitempty"`

	PromQLWarningValue *float64    `json:"promql_warning_value,omitempty"`
	PromQLRuleMode     *bool       `json:"promql_rule_mode,omitempty"`
	PromQLMultiAlert   *bool       `json:"promql_multi_alert,omitempty"`
	SloCondition       interface{} `json:"slo_condition,omitempty"`
}

// AlertAggregation represents aggregation settings
type AlertAggregation struct {
	GroupBy  []string              `json:"group_by,omitempty"`
	Function string                `json:"function,omitempty"`
	Having   *AlertHavingCondition `json:"having,omitempty"`
}

// AlertHavingCondition represents having clause
type AlertHavingCondition struct {
	Column     string  `json:"column"`
	Operator   string  `json:"operator"`
	Value      float64 `json:"value"`
	IgnoreCase bool    `json:"ignore_case"`
}

// AlertTriggerCondition represents trigger settings
type AlertTriggerCondition struct {
	AlignTime       bool    `json:"align_time"`
	Cron            string  `json:"cron"`
	Frequency       int64   `json:"frequency"`
	FrequencyType   string  `json:"frequency_type"`
	Operator        string  `json:"operator"`
	Period          int64   `json:"period"`
	Silence         int64   `json:"silence"`
	Threshold       int64   `json:"threshold"`
	Timezone        *string `json:"timezone"`
	ToleranceInSecs *int64  `json:"tolerance_in_secs"`

	WarningThreshold *int64 `json:"warning_threshold,omitempty"`
	NotifyOnWarning  *bool  `json:"notify_on_warning,omitempty"`
}

// AlertResponse represents the API response
// FolderRequest represents the request to create a folder
type FolderRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// FolderResponse represents the API response for a folder
type FolderResponse struct {
	FolderID    string `json:"folderId"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// Icon is a Unicode emoji or an "o2:" icon reference; nil when the server has none
	Icon *string `json:"icon,omitempty"`
}

// FolderListResponse represents the API response for listing folders
type FolderListResponse struct {
	List []FolderResponse `json:"list"`
}

type AlertResponse struct {
	ID      string                 `json:"id,omitempty"`
	Message string                 `json:"message,omitempty"`
	Code    int                    `json:"code,omitempty"`
	Data    map[string]interface{} `json:"data,omitempty"`
}

// AlertListItem represents an alert in the list response
type AlertListItem struct {
	AlertID          string                 `json:"alert_id"`
	Name             string                 `json:"name"`
	Description      string                 `json:"description"`
	Enabled          bool                   `json:"enabled"`
	Owner            string                 `json:"owner"`
	IsRealTime       bool                   `json:"is_real_time"`
	FolderID         string                 `json:"folder_id"`
	FolderName       string                 `json:"folder_name"`
	LastTriggeredAt  *int64                 `json:"last_triggered_at,omitempty"`
	LastSatisfiedAt  *int64                 `json:"last_satisfied_at,omitempty"`
	Condition        map[string]interface{} `json:"condition"`
	TriggerCondition map[string]interface{} `json:"trigger_condition"`
}

// AlertListResponse represents the list alerts API response
type AlertListResponse struct {
	List []AlertListItem `json:"list"`
}

// Do sends req through the client's single request path: auth, local pacing, and 429 retry.
func (c *Client) Do(ctx context.Context, req *http.Request) (*http.Response, error) {
	return c.doRequest(ctx, req)
}

// maxRetries resolves MaxRetries: 0 is the default, a negative value is none.
func (c *Client) maxRetries() int {
	switch {
	case c.MaxRetries < 0:
		return 0
	case c.MaxRetries == 0:
		return maxRateLimitRetries
	}
	return c.MaxRetries
}

// doRequest executes an HTTP request with rate limiting, retrying OpenObserve rate-limit refusals
func (c *Client) doRequest(ctx context.Context, req *http.Request) (*http.Response, error) {
	if ctx == nil {
		ctx = req.Context()
	}
	req, release := bindContext(ctx, req)
	resp, err := c.doWithRetry(ctx, req)
	if err != nil || resp == nil || resp.Body == nil {
		release()
		return resp, err
	}
	resp.Body = &releaseBody{ReadCloser: resp.Body, release: release}
	// Every reply is read whole here, so one cut short fails even where the caller checks only the status or decodes one value.
	body, err := readReply(resp)
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

// bindContext sends req under ctx while keeping the request's own cancellation and deadline; release frees the link.
func bindContext(ctx context.Context, req *http.Request) (*http.Request, func()) {
	reqCtx := req.Context()
	if reqCtx.Done() == nil || reqCtx.Done() == ctx.Done() {
		return req.WithContext(ctx), func() {}
	}
	bound, cancel := context.WithCancelCause(ctx)
	cancelDeadline := context.CancelFunc(func() {})
	if deadline, ok := reqCtx.Deadline(); ok {
		bound, cancelDeadline = context.WithDeadline(bound, deadline)
	}
	stop := context.AfterFunc(reqCtx, func() { cancel(context.Cause(reqCtx)) })
	return req.WithContext(bound), func() {
		stop()
		cancelDeadline()
		cancel(nil)
	}
}

// releaseBody frees the request's context link once the caller closes the body, so reading it is never cut short.
type releaseBody struct {
	io.ReadCloser
	release func()
}

func (b *releaseBody) Close() error {
	err := b.ReadCloser.Close()
	b.release()
	return err
}

// doWithRetry is doRequest's loop: pacing, the send, and the 429 retries.
func (c *Client) doWithRetry(ctx context.Context, req *http.Request) (*http.Response, error) {
	c.SetAuthHeaders(req)

	for attempt := 0; ; attempt++ {
		if err := c.RateLimiter.Wait(ctx); err != nil {
			return nil, fmt.Errorf("rate limiter error: %w", err)
		}
		c.Log.V(2).Info("Executing request", "method", req.Method, "url", req.URL.String(), "attempt", attempt+1)
		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			return resp, err
		}
		resp.Body = c.limitBody(resp.Body)
		if resp.StatusCode != http.StatusTooManyRequests || attempt >= c.maxRetries() {
			return resp, nil
		}

		body, readErr := readReply(resp)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		resp.Body = io.NopCloser(bytes.NewReader(body))
		// A 429 from a login lockout must not be retried: resending bad credentials extends the lockout.
		if !strings.Contains(string(body), "rate_limit_exceeded") {
			return resp, nil
		}
		delay, ok := retryDelay(resp.Header, attempt)
		// A wait that would outlast the caller's deadline only delays the same 429.
		if !ok || pastDeadline(delay, ctx, req.Context()) {
			return resp, nil
		}
		next, ok := rewindRequest(req)
		if !ok {
			return resp, nil
		}
		c.Log.V(1).Info("OpenObserve rate limited the request, retrying", "method", req.Method,
			"url", req.URL.String(), "attempt", attempt+1, "delay", delay.String())
		sleep := c.sleep
		if sleep == nil {
			sleep = sleepCtx
		}
		if err := sleep(ctx, delay); err != nil {
			return nil, err
		}
		if err := req.Context().Err(); err != nil {
			return nil, err
		}
		req = next
	}
}

// refuseRedirect stops at any 3xx: following one could carry the credentials to another host
func refuseRedirect(req *http.Request, _ []*http.Request) error {
	return fmt.Errorf("%w to %s; set the endpoint to the final URL", ErrRedirect, req.URL.Redacted())
}

// limitBody wraps a response body so reading past MaxResponseBytes fails with ErrResponseTooLarge
func (c *Client) limitBody(body io.ReadCloser) io.ReadCloser {
	limit := c.MaxResponseBytes
	if limit <= 0 {
		limit = defaultMaxResponseBytes
	}
	return &limitedBody{ReadCloser: body, remaining: limit}
}

// limitedBody is a response body that errors instead of reading more than remaining bytes
type limitedBody struct {
	io.ReadCloser
	remaining int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		// One more byte decides between a body of exactly the limit and an oversized one.
		var probe [1]byte
		n, err := b.ReadCloser.Read(probe[:])
		if n > 0 {
			return 0, ErrResponseTooLarge
		}
		// The probe's error is the body's: a connection closed early is io.ErrUnexpectedEOF, not a clean end.
		return 0, err
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.ReadCloser.Read(p)
	b.remaining -= int64(n)
	return n, err
}

// pastDeadline reports whether waiting d would end after the earliest deadline of ctxs
func pastDeadline(d time.Duration, ctxs ...context.Context) bool {
	wake := time.Now().Add(d)
	for _, ctx := range ctxs {
		if deadline, ok := ctx.Deadline(); ok && wake.After(deadline) {
			return true
		}
	}
	return false
}

// rewindRequest returns a copy of req whose body can be sent again, or false when it cannot
func rewindRequest(req *http.Request) (*http.Request, bool) {
	next := req.Clone(req.Context())
	if req.Body == nil || req.Body == http.NoBody {
		return next, true
	}
	if req.GetBody == nil {
		return nil, false
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, false
	}
	next.Body = body
	return next, true
}

// retryDelay returns the wait before retry attempt+1, honouring Retry-After; false means give up
func retryDelay(header http.Header, attempt int) (time.Duration, bool) {
	if v := header.Get("Retry-After"); v != "" {
		if secs, err := strconv.Atoi(v); err == nil && secs >= 0 {
			d := time.Duration(secs) * time.Second
			return d, d <= maxRetryAfter
		}
		if at, err := http.ParseTime(v); err == nil {
			d := max(time.Until(at), 0)
			return d, d <= maxRetryAfter
		}
	}
	d := retryBaseDelay << attempt
	if d <= 0 || d > retryMaxDelay {
		d = retryMaxDelay
	}
	// Jitter over the second half so requests refused together are not resent together.
	return d/2 + time.Duration(mrand.Int64N(int64(d/2)+1)), true
}

// sleepCtx waits for d, returning early with ctx's error if ctx ends first
func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// CreateAlert creates a new alert in OpenObserve using API v2
func (c *Client) CreateAlert(ctx context.Context, org string, alert *o2operator.OpenObserveAlert) (*AlertResponse, error) {
	// OpenObserve API v2: POST /api/v2/{org_id}/alerts
	url := fmt.Sprintf("%s/api/v2/%s/alerts", c.BaseURL, org)

	payload, err := c.buildAlertPayload(org, alert)
	if err != nil {
		return nil, err
	}

	// Add folder ID as query parameter if specified
	// The buildAlertPayload already resolved folder name to ID
	// For service accounts, we always need the folder parameter
	if payload.FolderID != "" {
		url = fmt.Sprintf("%s?folder=%s", url, payload.FolderID)
	} else {
		// If no folder specified, use default (required for service accounts)
		url = fmt.Sprintf("%s?folder=default", url)
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal alert: %w", err)
	}

	c.Log.V(1).Info("Creating alert", "url", url, "payload", string(body))

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	respBody, readErr := readReply(resp)
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response: %w", readErr)
	}

	if resp.StatusCode >= 400 {
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var alertResp AlertResponse
	if err := json.Unmarshal(respBody, &alertResp); err != nil {
		// Try to parse as simple response
		return &AlertResponse{Message: "Alert created successfully"}, nil
	}

	return &alertResp, nil
}

// CreateAlertRaw posts a raw JSON alert payload directly to the API without CRD conversion.
func (c *Client) CreateAlertRaw(ctx context.Context, org, folderID string, rawJSON []byte) (*AlertResponse, error) {
	if folderID == "" {
		folderID = "default"
	}
	url := fmt.Sprintf("%s/api/v2/%s/alerts?folder=%s", c.BaseURL, org, folderID)

	c.Log.V(1).Info("Creating alert (raw)", "url", url)

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(rawJSON))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	respBody, readErr := readReply(resp)
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response: %w", readErr)
	}
	if resp.StatusCode >= 400 {
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var alertResp AlertResponse
	if err := json.Unmarshal(respBody, &alertResp); err != nil {
		return &AlertResponse{Message: "Alert created successfully"}, nil
	}
	return &alertResp, nil
}

// UpdateAlert reads the stored alert, overlays the CRD-owned fields, and PUTs the result
func (c *Client) UpdateAlert(ctx context.Context, org, alertID string, alert *o2operator.OpenObserveAlert) error {
	payload, err := c.buildAlertPayload(org, alert)
	if err != nil {
		return err
	}
	desired, err := toJSONMap(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal alert: %w", err)
	}
	// The PUT replaces the whole alert, so settings made in the UI survive only if read back first.
	current, err := c.GetAlertRaw(ctx, org, alertID)
	if err != nil {
		return err
	}
	body, err := json.Marshal(MergeAlertForUpdate(current, desired))
	if err != nil {
		return fmt.Errorf("failed to marshal alert: %w", err)
	}
	c.Log.V(1).Info("Updating alert", "org", org, "alertID", alertID, "folder", payload.FolderID)
	return c.UpdateAlertRaw(ctx, org, alertID, payload.FolderID, body)
}

// MergeAlertForUpdate overlays the CRD-owned fields of desired onto the stored alert current
func MergeAlertForUpdate(current, desired map[string]interface{}) map[string]interface{} {
	body := make(map[string]interface{}, len(current)+len(desired))
	for k, v := range current {
		body[k] = v
	}
	for _, k := range alertReadOnlyKeys {
		delete(body, k)
	}
	overlayKeys(body, desired, alertCRDKeys)
	overlayIfSet(body, desired, alertOptionalKeys)

	curQC, _ := current["query_condition"].(map[string]interface{})
	desQC, _ := desired["query_condition"].(map[string]interface{})
	if desQC != nil {
		qc := map[string]interface{}{}
		// Server-only query fields (rule mode, warning value) belong to one query type, so a type change drops them.
		if curQC != nil && curQC["type"] == desQC["type"] {
			for k, v := range curQC {
				qc[k] = v
			}
		}
		overlayKeys(qc, desQC, alertQueryCRDKeys)
		overlayIfSet(qc, desQC, alertQueryOptionalKeys)
		keepSQLAggregation(qc, curQC)
		keepAggregationSettings(qc, curQC)
		body["query_condition"] = qc
	}

	curTC, _ := current["trigger_condition"].(map[string]interface{})
	desTC, _ := desired["trigger_condition"].(map[string]interface{})
	if desTC != nil {
		tc := map[string]interface{}{}
		for k, v := range curTC {
			tc[k] = v
		}
		overlayKeys(tc, desTC, alertTriggerCRDKeys)
		overlayIfSet(tc, desTC, alertTriggerOptionalKeys)
		body["trigger_condition"] = tc
	}

	if realTime, _ := desired["is_real_time"].(bool); realTime {
		for _, k := range alertRecoveryKeys {
			delete(body, k)
		}
		body["notify_on_recovery"] = false
	}
	return body
}

// overlayKeys sets each key from src on dst, deleting it from dst when src leaves it out
func overlayKeys(dst, src map[string]interface{}, keys []string) {
	for _, k := range keys {
		if v, ok := src[k]; ok {
			dst[k] = v
		} else {
			delete(dst, k)
		}
	}
}

// overlayIfSet sets each key that src sets on dst and leaves the others as stored
func overlayIfSet(dst, src map[string]interface{}, keys []string) {
	for _, k := range keys {
		if v, ok := src[k]; ok {
			dst[k] = v
		}
	}
}

// keepAggregationSettings carries the stored aggregation's warning value and multi-alert flag into a desired
// aggregation of the same query type that leaves them unset.
func keepAggregationSettings(qc, current map[string]interface{}) {
	if current == nil || current["type"] != qc["type"] {
		return
	}
	des, _ := qc["aggregation"].(map[string]interface{})
	cur, _ := current["aggregation"].(map[string]interface{})
	if des == nil || cur == nil {
		return
	}
	for _, k := range alertAggregationOptionalKeys {
		if _, set := des[k]; !set {
			if v, ok := cur[k]; ok {
				des[k] = v
			}
		}
	}
}

// keepSQLAggregation keeps a SQL alert's stored aggregation, whose group_by the server derives from the query
func keepSQLAggregation(qc, current map[string]interface{}) {
	// The CRD has no aggregation for SQL alerts; a custom alert's group_by is the spec's alone, so empty clears it.
	if qc["type"] != "sql" || current == nil || current["type"] != "sql" {
		return
	}
	if _, set := qc["aggregation"]; set {
		return
	}
	if agg, ok := current["aggregation"]; ok && agg != nil {
		qc["aggregation"] = agg
	}
}

// toJSONMap converts v to a generic JSON object
func toJSONMap(v interface{}) (map[string]interface{}, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// FindAlertFolder returns the folder holding alertID, trying knownFolderID, the org-wide list, then each folder
func (c *Client) FindAlertFolder(ctx context.Context, org, alertID, knownFolderID string) (string, error) {
	match := func(a AlertListItem) bool { return a.AlertID == alertID }
	searched := ""
	var knownErr error
	if knownFolderID != "" {
		found, err := c.findAlertIn(org, knownFolderID, match)
		if found != nil {
			return found.FolderID, nil
		}
		// A folder that failed to list is tried again in the full scan.
		if err == nil {
			searched = knownFolderID
		}
		knownErr = err
	}
	found, err := c.findAlertAnywhere(ctx, org, searched, match)
	if err == nil && found == nil && knownErr != nil && IsTemporary(knownErr) {
		// The scan may not list the known folder, such as the built-in default one, so its failure still stands.
		return "", knownErr
	}
	if err != nil || found == nil {
		return "", err
	}
	return found.FolderID, nil
}

// FindAlertByNameInFolder returns the alert named name in folderID, or nil when there is none
func (c *Client) FindAlertByNameInFolder(org, folderID, name string) (*AlertListItem, error) {
	return c.findAlertIn(org, folderID, func(a AlertListItem) bool { return a.Name == name })
}

// findAlertIn returns the first alert in one folder's list (all folders for "") that matches
func (c *Client) findAlertIn(org, folderID string, match func(AlertListItem) bool) (*AlertListItem, error) {
	list, err := c.ListAlertsWithFolder(org, folderID)
	if err != nil {
		return nil, err
	}
	for _, a := range list.List {
		if match(a) {
			found := a
			if found.FolderID == "" {
				found.FolderID = folderID
			}
			return &found, nil
		}
	}
	return nil, nil
}

// findAlertAnywhere searches the org-wide list, then every alert folder except skipFolderID
func (c *Client) findAlertAnywhere(ctx context.Context, org, skipFolderID string, match func(AlertListItem) bool) (*AlertListItem, error) {
	// Under folder RBAC the org-wide list omits alerts reachable only through a folder grant.
	found, orgErr := c.findAlertIn(org, "", match)
	if found != nil && found.FolderID != "" {
		return found, nil
	}
	folders, err := c.ListFolders(ctx, org, "alerts")
	if err == nil && len(folders) == 0 && orgErr != nil && IsTemporary(orgErr) {
		// No folder to scan covers the org-wide list that failed, so that failure is the answer.
		return nil, orgErr
	}
	if err != nil {
		// A failure a retry may get past is kept over a refusal, so the caller retries instead of giving up.
		if orgErr != nil && !IsTemporary(err) {
			return nil, orgErr
		}
		return nil, err
	}
	var scanErr error
	for _, f := range folders {
		if f.FolderID == skipFolderID {
			continue
		}
		hit, err := c.findAlertIn(org, f.FolderID, match)
		if err != nil {
			if scanErr == nil || (IsTemporary(err) && !IsTemporary(scanErr)) {
				scanErr = fmt.Errorf("listing alert folder %q: %w", f.FolderID, err)
			}
			continue
		}
		if hit != nil {
			return hit, nil
		}
	}
	return nil, scanErr
}

// DeleteAlert deletes an alert using API v2
func (c *Client) DeleteAlert(ctx context.Context, org, alertID string) error {
	return c.DeleteAlertWithFolder(ctx, org, alertID, "")
}

// DeleteAlertWithFolder deletes an alert with optional folder parameter
func (c *Client) DeleteAlertWithFolder(ctx context.Context, org, alertID, folderID string) error {
	// OpenObserve API v2: DELETE /api/v2/{org_id}/alerts/{alert_id}
	url := fmt.Sprintf("%s/api/v2/%s/alerts/%s", c.BaseURL, org, alertID)

	// Add folder parameter if specified (required for service accounts)
	if folderID != "" {
		url = fmt.Sprintf("%s?folder=%s", url, folderID)
	}

	req, err := http.NewRequestWithContext(ctx, "DELETE", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 && resp.StatusCode != 404 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		return apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	return nil
}

// GetAlert retrieves an alert using API v2
func (c *Client) GetAlert(org, alertID string) (*AlertResponse, error) {
	// OpenObserve API v2: GET /api/v2/{org_id}/alerts/{alert_id}
	url := fmt.Sprintf("%s/api/v2/%s/alerts/%s", c.BaseURL, org, alertID)

	req, err := http.NewRequestWithContext(c.context(), "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(req.Context(), req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == 404 {
		return nil, nil
	}

	if resp.StatusCode >= 400 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var alertResp AlertResponse
	if err := json.NewDecoder(resp.Body).Decode(&alertResp); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return &alertResp, nil
}

// ListAlerts lists all alerts for an organization
func (c *Client) ListAlerts(org string) (*AlertListResponse, error) {
	return c.ListAlertsWithFolder(org, "")
}

// ListAlertsWithFolder lists alerts for an organization, optionally filtered by folder
func (c *Client) ListAlertsWithFolder(org, folder string) (*AlertListResponse, error) {
	// OpenObserve API v2: GET /api/v2/{org_id}/alerts?folder={folder_id}
	// Note: folder parameter must be a folder ID for service accounts
	var url string

	if folder != "" {
		// With folder specified - use query parameter (expects folder ID)
		url = fmt.Sprintf("%s/api/v2/%s/alerts?folder=%s", c.BaseURL, org, neturl.QueryEscape(folder))
		c.Log.V(1).Info("Listing alerts with folder", "org", org, "folder", folder)
	} else {
		// No folder - list all alerts
		url = fmt.Sprintf("%s/api/v2/%s/alerts", c.BaseURL, org)
		c.Log.V(1).Info("Listing all alerts", "org", org)
	}

	req, err := http.NewRequestWithContext(c.context(), "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(req.Context(), req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var listResp AlertListResponse
	if err := json.NewDecoder(resp.Body).Decode(&listResp); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return &listResp, nil
}

// ListAlertFolders lists all accessible alert folders for the organization
func (c *Client) ListAlertFolders(org string) ([]FolderResponse, error) {
	return c.ListFolders(c.context(), org, "alerts")
}

// GetAlertByName finds an alert by name in the organization
func (c *Client) GetAlertByName(org, alertName string) (*AlertListItem, error) {
	// Try with default folder for backwards compatibility
	return c.GetAlertByNameInFolder(org, alertName, "default")
}

// CheckAlertExists checks if an alert with a specific ID exists
func (c *Client) CheckAlertExists(ctx context.Context, org, alertID, folderID string) (bool, error) {
	// Try to get the alert by ID
	url := fmt.Sprintf("%s/api/v2/%s/alerts/%s", c.BaseURL, org, alertID)
	if folderID != "" && folderID != "default" {
		url = fmt.Sprintf("%s?folder=%s", url, folderID)
	}

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return false, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return false, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	// If we get 404, the alert doesn't exist
	if resp.StatusCode == 404 {
		return false, nil
	}

	// If we get 200, the alert exists
	if resp.StatusCode == 200 {
		return true, nil
	}

	// For any other status, return an error
	body, readErr := readReply(resp)
	if readErr != nil {
		return false, readErr
	}
	return false, apiErrorf(resp.StatusCode, "unexpected status code %d: %s", resp.StatusCode, string(body))
}

// ToggleAlertEnabled enables or disables an alert using the dedicated endpoint
func (c *Client) ToggleAlertEnabled(ctx context.Context, org, alertID string, enabled bool, folderID string) error {
	// Use the enable endpoint with value=true for enabling, value=false for disabling
	// PATCH /api/v2/{org_id}/alerts/{alert_id}/enable?value=true/false
	url := fmt.Sprintf("%s/api/v2/%s/alerts/%s/enable", c.BaseURL, org, alertID)

	// Add folder parameter if specified (required for service accounts)
	// Also add the value parameter which determines enable (true) or disable (false)
	if folderID != "" {
		url = fmt.Sprintf("%s?folder=%s&value=%t", url, folderID, enabled)
	} else {
		url = fmt.Sprintf("%s?folder=default&value=%t", url, enabled)
	}

	req, err := http.NewRequestWithContext(ctx, "PATCH", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		action := "enable"
		if !enabled {
			action = "disable"
		}
		return apiErrorf(resp.StatusCode, "failed to %s alert (status %d): %s", action, resp.StatusCode, string(body))
	}

	return nil
}

// GetAlertByNameInFolder finds an alert by name in a specific folder
func (c *Client) GetAlertByNameInFolder(org, alertName, folderName string) (*AlertListItem, error) {
	// First try without folder parameter
	listResp, err := c.ListAlerts(org)
	if err != nil {
		// If we get a 403 (service account), retry with specified folder
		if strings.Contains(err.Error(), "403") {
			c.Log.V(1).Info("Retrying alert list with folder for service account", "folder", folderName)
			listResp, err = c.ListAlertsWithFolder(org, folderName)
			if err != nil {
				// If the specified folder fails, try default folder as last resort
				if folderName != "default" && strings.Contains(err.Error(), "404") {
					c.Log.V(1).Info("Folder not found, trying default folder", "folder", folderName)
					listResp, err = c.ListAlertsWithFolder(org, "default")
					if err != nil {
						return nil, err
					}
				} else {
					return nil, err
				}
			}
		} else {
			return nil, err
		}
	}

	if listResp != nil && listResp.List != nil {
		for _, alert := range listResp.List {
			if alert.Name == alertName {
				return &alert, nil
			}
		}
	}

	return nil, nil // Not found
}

// DestinationTemplate represents an alert destination/template in OpenObserve
type DestinationTemplate struct {
	Name    string                 `json:"name"`
	Type    string                 `json:"type"`
	Enabled bool                   `json:"enabled"`
	Config  map[string]interface{} `json:"config"`
}

// ListDestinations lists all alert destinations/templates for an organization
func (c *Client) ListDestinations(org string) ([]DestinationTemplate, error) {
	// OpenObserve API: GET /api/{org_id}/alerts/destinations
	url := fmt.Sprintf("%s/api/%s/alerts/destinations", c.BaseURL, org)

	req, err := http.NewRequestWithContext(c.context(), "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(req.Context(), req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var destinations []DestinationTemplate
	if err := json.NewDecoder(resp.Body).Decode(&destinations); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return destinations, nil
}

// ValidateDestinations checks if the specified destinations exist in OpenObserve
func (c *Client) ValidateDestinations(org string, destinationNames []string) ([]string, error) {
	if len(destinationNames) == 0 {
		return nil, nil // No destinations to validate
	}

	// Get all available destinations
	availableDestinations, err := c.ListDestinations(org)
	if err != nil {
		// If we can't list destinations, try alternative endpoint
		// Some OpenObserve versions use /api/{org_id}/alerts/templates
		url := fmt.Sprintf("%s/api/%s/alerts/templates", c.BaseURL, org)
		req, err := http.NewRequestWithContext(c.context(), "GET", url, nil)
		if err != nil {
			return nil, fmt.Errorf("failed to create request: %w", err)
		}

		resp, err := c.doRequest(req.Context(), req)
		if err != nil {
			return nil, fmt.Errorf("failed to list destinations/templates: %w", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode >= 400 {
			// If both endpoints fail, return the original error
			return nil, fmt.Errorf("unable to validate destinations: %w", err)
		}

		if err := json.NewDecoder(resp.Body).Decode(&availableDestinations); err != nil {
			return nil, fmt.Errorf("failed to decode templates response: %w", err)
		}
	}

	// Create a map of available destination names for quick lookup
	availableMap := make(map[string]bool)
	for _, dest := range availableDestinations {
		availableMap[dest.Name] = true
	}

	// Find missing destinations
	var missingDestinations []string
	for _, name := range destinationNames {
		if !availableMap[name] {
			missingDestinations = append(missingDestinations, name)
		}
	}

	return missingDestinations, nil
}

// Stream represents a data stream in OpenObserve
type Stream struct {
	Name         string `json:"name"`
	Type         string `json:"stream_type"`
	StorageType  string `json:"storage_type"`
	SchemaExists bool   `json:"schema_exists"`
}

// Folder represents a folder in OpenObserve

// GetStream retrieves a stream from OpenObserve
func (c *Client) GetStream(org, streamName, streamType string) (*Stream, error) {
	// Try the list endpoint first as it's more reliable
	// OpenObserve API: GET /api/{org_id}/streams
	if streamType == "" {
		streamType = "logs"
	}

	c.Log.V(1).Info("Looking for stream", "streamName", streamName, "streamType", streamType, "org", org)

	streams, err := c.ListStreams(org, streamType)
	if err != nil {
		c.Log.V(1).Info("ListStreams failed", "error", err)
		// If list fails, try direct endpoint
		// OpenObserve API: GET /api/{org_id}/streams/{stream_name}
		url := fmt.Sprintf("%s/api/%s/streams/%s", c.BaseURL, org, neturl.PathEscape(streamName))

		req, err := http.NewRequestWithContext(c.context(), "GET", url, nil)
		if err != nil {
			return nil, fmt.Errorf("failed to create request: %w", err)
		}

		// Add stream_type query parameter if specified
		if streamType != "" {
			q := req.URL.Query()
			q.Add("type", streamType)
			req.URL.RawQuery = q.Encode()
		}

		resp, err := c.doRequest(req.Context(), req)
		if err != nil {
			return nil, fmt.Errorf("failed to send request: %w", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode == 404 {
			return nil, nil // Stream not found
		}

		if resp.StatusCode >= 400 {
			respBody, readErr := readReply(resp)
			if readErr != nil {
				return nil, readErr
			}
			return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
		}

		var stream Stream
		if err := json.NewDecoder(resp.Body).Decode(&stream); err != nil {
			return nil, fmt.Errorf("failed to decode response: %w", err)
		}

		return &stream, nil
	}

	// Check if stream exists in the list
	c.Log.V(1).Info("Got streams from ListStreams", "count", len(streams))
	for _, stream := range streams {
		c.Log.V(2).Info("Checking stream", "streamName", stream.Name, "streamType", stream.Type, "lookingFor", streamName)
		if stream.Name == streamName {
			c.Log.V(1).Info("Found matching stream", "streamName", streamName)
			return &stream, nil
		}
	}

	c.Log.V(1).Info("Stream not found in list", "streamName", streamName)
	return nil, nil // Stream not found in list
}

// ListStreams lists all streams for an organization
func (c *Client) ListStreams(org, streamType string) ([]Stream, error) {
	// OpenObserve API: GET /api/{org_id}/streams
	url := fmt.Sprintf("%s/api/%s/streams", c.BaseURL, org)

	c.Log.V(1).Info("Listing streams", "url", url, "streamType", streamType)

	req, err := http.NewRequestWithContext(c.context(), "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(req.Context(), req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	c.Log.V(1).Info("ListStreams response", "statusCode", resp.StatusCode)

	if resp.StatusCode >= 400 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		c.Log.V(1).Info("ListStreams error response", "statusCode", resp.StatusCode, "body", string(respBody))
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	// The /api/{org_id}/streams endpoint returns: {"list": [...], "total": N}
	var response struct {
		List []struct {
			Name        string `json:"name"`
			StreamType  string `json:"stream_type"`
			StorageType string `json:"storage_type"`
			Stats       struct {
				DocNum         int64   `json:"doc_num"`
				DocTimeMin     int64   `json:"doc_time_min"`
				DocTimeMax     int64   `json:"doc_time_max"`
				StorageSize    float64 `json:"storage_size"`
				CompressedSize float64 `json:"compressed_size"`
			} `json:"stats"`
		} `json:"list"`
		Total int `json:"total"`
	}

	respBody, err := readReply(resp)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	if err := json.Unmarshal(respBody, &response); err != nil {
		// Log the raw response for debugging
		c.Log.Error(err, "Failed to parse ListStreams response", "rawResponse", string(respBody))
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	c.Log.V(1).Info("ListStreams response", "totalStreams", response.Total)

	// Convert response to our Stream type
	var allStreams []Stream
	for _, s := range response.List {
		// If streamType filter is specified, only include matching types
		if streamType == "" || s.StreamType == streamType {
			stream := Stream{
				Name:        s.Name,
				Type:        s.StreamType,
				StorageType: s.StorageType,
			}
			allStreams = append(allStreams, stream)
			c.Log.V(2).Info("Added stream", "streamName", s.Name, "streamType", s.StreamType)
		}
	}

	c.Log.V(1).Info("Returning streams", "count", len(allStreams))
	return allStreams, nil
}

// ResolveFolderName resolves a folder name to its ID using the v2 API
// This works with service accounts unlike the v1 API
func (c *Client) ResolveFolderName(org, folderType, folderName string) (string, error) {
	// "default" is a built-in folder
	if folderName == "default" {
		return "default", nil
	}

	// Check if it already looks like an ID (contains numbers and specific pattern)
	if strings.Contains(folderName, "folder") && strings.Contains(folderName, "_") {
		c.Log.V(1).Info("Folder name looks like an ID, using as-is", "folder", folderName)
		return folderName, nil
	}

	// Try to get folder by name directly using the dedicated endpoint
	folder, err := c.GetFolderByName(c.context(), org, folderType, folderName)
	if err == nil && folder != nil {
		c.Log.V(1).Info("Resolved folder name to ID", "name", folderName, "id", folder.FolderID)
		return folder.FolderID, nil
	}

	// Fallback: List folders and search by name
	c.Log.V(1).Info("Trying to resolve folder by listing all folders", "folderName", folderName)
	folders, err := c.ListFolders(c.context(), org, folderType)
	if err != nil {
		return "", fmt.Errorf("failed to list folders: %w", err)
	}

	for _, f := range folders {
		if f.Name == folderName {
			return f.FolderID, nil
		}
	}

	return "", fmt.Errorf("folder '%s' not found", folderName)
}

// ListFolders lists all folders of a specific type
func (c *Client) ListFolders(ctx context.Context, org, folderType string) ([]FolderResponse, error) {
	url := fmt.Sprintf("%s/api/v2/%s/folders/%s", c.BaseURL, org, folderType)
	c.Log.V(1).Info("Listing folders", "url", url, "folderType", folderType)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to list folders: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var folderList FolderListResponse
	if err := json.NewDecoder(resp.Body).Decode(&folderList); err != nil {
		return nil, fmt.Errorf("failed to decode folder list: %w", err)
	}

	return folderList.List, nil
}

// GetFolderByName gets a folder by name
func (c *Client) GetFolderByName(ctx context.Context, org, folderType, folderName string) (*FolderResponse, error) {
	url := fmt.Sprintf("%s/api/v2/%s/folders/%s/name/%s", c.BaseURL, org, folderType, neturl.PathEscape(folderName))
	c.Log.V(1).Info("Getting folder by name", "url", url)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to get folder: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == 404 {
		return nil, nil // Folder not found
	}

	if resp.StatusCode >= 400 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var folder FolderResponse
	if err := json.NewDecoder(resp.Body).Decode(&folder); err != nil {
		return nil, fmt.Errorf("failed to decode folder: %w", err)
	}

	return &folder, nil
}

// GetFolderByID gets a folder by ID
func (c *Client) GetFolderByID(ctx context.Context, org, folderType, folderID string) (*FolderResponse, error) {
	url := fmt.Sprintf("%s/api/v2/%s/folders/%s/%s", c.BaseURL, org, folderType, neturl.PathEscape(folderID))
	c.Log.V(1).Info("Getting folder by ID", "url", url)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to get folder: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == 404 {
		return nil, nil // Folder not found
	}

	if resp.StatusCode >= 400 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var folder FolderResponse
	if err := json.NewDecoder(resp.Body).Decode(&folder); err != nil {
		return nil, fmt.Errorf("failed to decode folder: %w", err)
	}

	return &folder, nil
}

// CreateFolder creates a new folder
func (c *Client) CreateFolder(ctx context.Context, org, folderType, name, description string) (*FolderResponse, error) {
	url := fmt.Sprintf("%s/api/v2/%s/folders/%s", c.BaseURL, org, folderType)

	payload := map[string]string{
		"name":        name,
		"description": description,
	}

	jsonData, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(jsonData))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to create folder: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var folder FolderResponse
	if err := json.NewDecoder(resp.Body).Decode(&folder); err != nil {
		return nil, fmt.Errorf("failed to decode folder response: %w", err)
	}

	return &folder, nil
}

// UpdateFolder replaces a folder's name and description; the server requires both fields
func (c *Client) UpdateFolder(ctx context.Context, org, folderType, folderID, name, description string) error {
	url := fmt.Sprintf("%s/api/v2/%s/folders/%s/%s", c.BaseURL, org, folderType, neturl.PathEscape(folderID))

	payload := map[string]string{"name": name, "description": description}

	jsonData, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "PUT", url, bytes.NewReader(jsonData))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to update folder: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		return apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	return nil
}

// DeleteFolder deletes a folder
func (c *Client) DeleteFolder(ctx context.Context, org, folderType, folderID string) error {
	url := fmt.Sprintf("%s/api/v2/%s/folders/%s/%s", c.BaseURL, org, folderType, neturl.PathEscape(folderID))

	req, err := http.NewRequestWithContext(ctx, "DELETE", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to delete folder: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 && resp.StatusCode != 404 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		return apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	return nil
}

// GetOrCreateFolder gets an existing folder or creates a new one if it doesn't exist
func (c *Client) GetOrCreateFolder(org, folderType, folderName string) (string, error) {
	// "default" is a built-in folder, no need to create or fetch it
	if folderName == "default" {
		c.Log.V(1).Info("Using built-in default folder", "folderID", "default")
		return "default", nil
	}

	// First try to list folders and find the one with matching name
	// Using v2 API which works with service accounts
	url := fmt.Sprintf("%s/api/v2/%s/folders/%s", c.BaseURL, org, folderType)
	c.Log.V(1).Info("Listing folders using v2 API", "url", url)

	req, err := http.NewRequestWithContext(c.context(), "GET", url, nil)
	if err != nil {
		return "", fmt.Errorf("failed to create list request: %w", err)
	}

	resp, err := c.doRequest(req.Context(), req)
	if err != nil {
		return "", fmt.Errorf("failed to list folders: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		// Creating on a failed lookup would make a second folder with the same name.
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return "", readErr
		}
		return "", apiErrorf(resp.StatusCode, "failed to list folders (status %d): %s", resp.StatusCode, string(respBody))
	}
	{
		var folderList FolderListResponse
		if err := json.NewDecoder(resp.Body).Decode(&folderList); err != nil {
			return "", fmt.Errorf("failed to decode folder list: %w", err)
		}

		c.Log.V(1).Info("Found existing folders", "count", len(folderList.List))
		// Check if folder already exists
		for _, folder := range folderList.List {
			c.Log.V(2).Info("Checking folder", "name", folder.Name, "id", folder.FolderID)
			if folder.Name == folderName {
				c.Log.Info("Found existing folder", "folderName", folderName, "folderID", folder.FolderID)
				return folder.FolderID, nil
			}
		}
	}

	// Folder doesn't exist, create it
	c.Log.Info("Folder not present, creating new folder", "folderName", folderName, "folderType", folderType)
	folderReq := FolderRequest{
		Name:        folderName,
		Description: fmt.Sprintf("Folder for %s", folderName),
	}

	jsonBody, err := json.Marshal(folderReq)
	if err != nil {
		return "", fmt.Errorf("failed to marshal folder request: %w", err)
	}

	createReq, err := http.NewRequestWithContext(c.context(), "POST", url, bytes.NewBuffer(jsonBody))
	if err != nil {
		return "", fmt.Errorf("failed to create folder request: %w", err)
	}

	createReq.Header.Set("Content-Type", "application/json")

	createResp, err := c.doRequest(createReq.Context(), createReq)
	if err != nil {
		return "", fmt.Errorf("failed to create folder: %w", err)
	}
	defer createResp.Body.Close()

	if createResp.StatusCode >= 400 {
		respBody, readErr := readReply(createResp)
		if readErr != nil {
			return "", readErr
		}
		return "", apiErrorf(createResp.StatusCode, "failed to create folder (status %d): %s", createResp.StatusCode, string(respBody))
	}

	var folderResp FolderResponse
	if err := json.NewDecoder(createResp.Body).Decode(&folderResp); err != nil {
		return "", fmt.Errorf("failed to decode folder response: %w", err)
	}

	c.Log.Info("Successfully created new folder", "folderName", folderName, "folderID", folderResp.FolderID)
	return folderResp.FolderID, nil
}

// ValidateConnection checks that OpenObserve is reachable and the credentials are accepted
func (c *Client) ValidateConnection(org string) error {
	ctx := c.context()
	// build_type is informational only: every resource the operator manages exists on all builds.
	if configInfo, err := c.GetConfigInfoForOrg(ctx, org); err != nil {
		// Fixed fields only: a refused redirect's error names the Location the server chose, which may carry tokens.
		c.Log.V(1).Info("Could not read OpenObserve config, continuing", "status", HTTPStatus(err), "redirected", errors.Is(err, ErrRedirect),
			"temporary", IsTemporary(err))
	} else {
		c.Log.Info("Connected to OpenObserve", "endpoint", CanonicalEndpoint(c.BaseURL), "build_type", configInfo.BuildType)
	}

	url := fmt.Sprintf("%s/api/organizations", c.BaseURL)
	c.Log.V(1).Info("Validating credentials", "endpoint", url)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("connection failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := readReply(resp)
	if err != nil {
		return fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		c.Log.Info("Authentication failed", "status", resp.StatusCode, "response", string(body))
		return fmt.Errorf("authentication failed: invalid credentials")
	}

	// In status page proxy mode every host outside the app and operational host lists, IP literals and localhost is a page domain.
	if resp.StatusCode == http.StatusNotFound && strings.Contains(string(body), "isn't connected to a status page") {
		return apiErrorf(resp.StatusCode, "the server answered %s as a custom status page domain, not its API (status 404): point the "+
			"Config at the server's own URL, or add %s to ZO_STATUS_PAGE_DOMAIN_APP_HOSTS (or ZO_STATUS_PAGE_DOMAIN_OPERATIONAL_HOSTS) "+
			"on the server", req.URL.Host, req.URL.Hostname())
	}
	if resp.StatusCode >= 400 {
		c.Log.Info("API error", "status", resp.StatusCode, "response", string(body))
		return apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(body))
	}

	// A proxy's HTML sign-in page also answers 200, so only the organization list envelope proves the API answered.
	var orgsResponse struct {
		Data *[]struct {
			Identifier string `json:"identifier"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &orgsResponse); err != nil || orgsResponse.Data == nil {
		snippet := body
		if len(snippet) > 80 {
			snippet = snippet[:80]
		}
		return fmt.Errorf("unexpected response from %s: not an OpenObserve organization list: %q", url, snippet)
	}
	found := false
	for _, o := range *orgsResponse.Data {
		if o.Identifier == org {
			found = true
			break
		}
	}
	if !found && len(*orgsResponse.Data) > 0 {
		c.Log.V(1).Info("Organization not found in user's organizations, but user is authenticated",
			"requested_org", org)
	}

	return nil
}

// GetConfigInfo retrieves the OpenObserve configuration, falling back to the "default" org's config
func (c *Client) GetConfigInfo() (*ConfigInfo, error) {
	return c.GetConfigInfoForOrg(c.context(), "default")
}

// GetConfigInfoForOrg reads /config, and /api/{org}/config when /config answers with an HTTP error
func (c *Client) GetConfigInfoForOrg(ctx context.Context, org string) (*ConfigInfo, error) {
	info, status, err := c.fetchConfig(ctx, fmt.Sprintf("%s/config", c.BaseURL))
	// Only an HTTP error falls back: a proxy may forward just /api/*, while a timeout would only repeat.
	if err == nil || status == 0 {
		return info, err
	}
	if org == "" {
		org = "default"
	}
	fallback, _, fbErr := c.fetchConfig(ctx, fmt.Sprintf("%s/api/%s/config", c.BaseURL, neturl.PathEscape(org)))
	if fbErr != nil {
		return nil, fmt.Errorf("%w; fallback: %v", err, fbErr)
	}
	return fallback, nil
}

// fetchConfig GETs one config URL; status is the HTTP status, or 0 when no response arrived
func (c *Client) fetchConfig(ctx context.Context, url string) (*ConfigInfo, int, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to create request: %w", err)
	}
	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return nil, 0, readErr
		}
		return nil, resp.StatusCode, apiErrorf(resp.StatusCode, "failed to get config (status %d): %s", resp.StatusCode, string(respBody))
	}

	var configInfo ConfigInfo
	if err := json.NewDecoder(resp.Body).Decode(&configInfo); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("failed to decode config response: %w", err)
	}
	return &configInfo, resp.StatusCode, nil
}

// NormalizeFrequency maps a CRD frequencyType/frequency to the server's: minutes or cron only
func NormalizeFrequency(frequencyType string, frequency int64) (string, int64) {
	if mult, ok := legacyFrequencyMinutes[frequencyType]; ok {
		return "minutes", frequency * mult
	}
	if frequencyType == "cron" {
		return "cron", frequency
	}
	return "minutes", frequency
}

// NormalizeRowTemplateType maps the CRD value to the server enum, accepting the legacy lowercase "json"
func NormalizeRowTemplateType(rowTemplateType string) string {
	if strings.EqualFold(rowTemplateType, "json") {
		return "Json"
	}
	return "String"
}

// NormalizeAlertConditions decodes spec conditions; v1 trees and v2 objects pass unchanged, null and {} give nil
func NormalizeAlertConditions(raw []byte) (interface{}, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var conditions interface{}
	if err := json.Unmarshal(raw, &conditions); err != nil {
		return nil, fmt.Errorf("invalid conditions: %w", err)
	}
	if m, ok := conditions.(map[string]interface{}); ok && len(m) == 0 {
		return nil, nil
	}
	return conditions, nil
}

// AlertPromQLCondition returns promql_condition and the trigger operator/threshold for a PromQL alert
func AlertPromQLCondition(alert *o2operator.OpenObserveAlert) (map[string]interface{}, string, int64, error) {
	tc := alert.Spec.TriggerCondition
	pc := alert.Spec.QueryCondition.PromQLCondition
	if pc != nil && len(pc.Raw) > 0 && string(pc.Raw) != "null" {
		var raw map[string]interface{}
		if err := json.Unmarshal(pc.Raw, &raw); err != nil {
			return nil, "", 0, fmt.Errorf("invalid promqlCondition: %w", err)
		}
		cond := make(map[string]interface{}, len(raw))
		for k, v := range raw {
			if k == "ignoreCase" {
				k = "ignore_case"
			}
			cond[k] = v
		}
		// With an explicit promqlCondition the trigger threshold is the server's series-count gate.
		op, threshold := tc.Operator, tc.Threshold
		if op == "" {
			op = ">="
		}
		// Only the always-true ">= 0" becomes ">= 1"; "= 0" (no series) and the like are deliberate.
		if op == ">=" && threshold == 0 {
			threshold = 1
		}
		return cond, op, threshold, nil
	}
	// Legacy specs put the value comparison in triggerCondition; move it and keep the gate at ">= 1".
	op := tc.Operator
	if op == "" {
		op = ">="
	}
	cond := map[string]interface{}{
		"column":      "value",
		"operator":    op,
		"value":       tc.Threshold,
		"ignore_case": false,
	}
	return cond, ">=", 1, nil
}

// ResolveAlertFolderID returns the folder ID an alert spec targets, creating a named folder when missing
func (c *Client) ResolveAlertFolderID(org string, alert *o2operator.OpenObserveAlert) (string, error) {
	if alert.Spec.FolderName != "" && alert.Spec.FolderName != "default" {
		folderID, err := c.GetOrCreateFolder(org, "alerts", alert.Spec.FolderName)
		if err != nil {
			return "", fmt.Errorf("failed to get or create folder '%s': %w", alert.Spec.FolderName, err)
		}
		return folderID, nil
	}
	if alert.Spec.FolderID != "" {
		return alert.Spec.FolderID, nil
	}
	return "default", nil
}

func (c *Client) buildAlertPayload(org string, alert *o2operator.OpenObserveAlert) (*AlertPayload, error) {
	folderID, err := c.ResolveAlertFolderID(org, alert)
	if err != nil {
		return nil, err
	}
	return alertPayloadIn(org, folderID, alert)
}

// alertPayloadIn is the API payload of an alert spec stored in folderID.
func alertPayloadIn(org, folderID string, alert *o2operator.OpenObserveAlert) (*AlertPayload, error) {
	if org == "" {
		org = "default"
	}

	payload := &AlertPayload{
		Name:         alert.Spec.Name,
		StreamName:   alert.Spec.StreamName,
		StreamType:   alert.Spec.StreamType,
		Destinations: alert.Spec.Destinations,
		Description:  alert.Spec.Description,
		Enabled:      alert.Spec.Enabled,
		IsRealTime:   alert.Spec.IsRealTime,
		RowTemplate:  alert.Spec.RowTemplate,
		OrgID:        org,
	}

	payload.FolderID = folderID

	if alert.Spec.ContextAttributes != nil {
		contextAttrs := make(map[string]string, len(alert.Spec.ContextAttributes))
		for _, attr := range alert.Spec.ContextAttributes {
			contextAttrs[attr.Key] = attr.Value
		}
		payload.ContextAttributes = contextAttrs
	}

	if alert.Spec.RowTemplate != "" {
		payload.RowTemplateType = NormalizeRowTemplateType(alert.Spec.RowTemplateType)
	}

	// The server drops deduplication on save; it is still sent for older servers that honour it.
	if alert.Spec.Deduplication != nil {
		dedupPayload := map[string]interface{}{
			"enabled":            alert.Spec.Deduplication.Enabled,
			"fingerprint_fields": alert.Spec.Deduplication.FingerprintFields,
		}
		if alert.Spec.Deduplication.TimeWindowMinutes != nil {
			dedupPayload["time_window_minutes"] = *alert.Spec.Deduplication.TimeWindowMinutes
		} else {
			dedupPayload["time_window_minutes"] = alert.Spec.TriggerCondition.Period
		}
		payload.Deduplication = dedupPayload
	}

	if alert.Spec.TzOffset != nil {
		payload.TzOffset = *alert.Spec.TzOffset
	}

	payload.Template = alert.Spec.Template
	payload.PendingPeriodSec = alert.Spec.PendingPeriodSec
	payload.NotifyOnRecovery = alert.Spec.NotifyOnRecovery
	payload.RecoveryDestinations = alert.Spec.RecoveryDestinations
	payload.KeepFiringFor = alert.Spec.KeepFiringFor
	payload.SuppressRepeats = alert.Spec.SuppressRepeats
	payload.WarningDestinations = alert.Spec.WarningDestinations
	payload.RunbookURL = alert.Spec.RunbookURL
	payload.Priority = alert.Spec.Priority
	payload.Tags = alert.Spec.Tags
	payload.CreatesIncident = alert.Spec.CreatesIncident
	payload.Workflows = alert.Spec.Workflows
	payload.OncallTeam = alert.Spec.OncallTeam

	// Real-time alerts only support the "custom" query type.
	queryType := alert.Spec.QueryCondition.Type
	if alert.Spec.IsRealTime && queryType != "custom" {
		queryType = "custom"
	}
	payload.QueryCondition = AlertQueryCondition{Type: queryType}

	triggerOperator := alert.Spec.TriggerCondition.Operator
	triggerThreshold := alert.Spec.TriggerCondition.Threshold

	switch queryType {
	case "sql":
		sql := alert.Spec.QueryCondition.SQL
		payload.QueryCondition.SQL = &sql
		payload.QueryCondition.VRLFunction = encodeVRL(alert.Spec.QueryCondition.VRLFunction)

	case "promql":
		promql := alert.Spec.QueryCondition.PromQL
		payload.QueryCondition.PromQL = &promql
		if rm := alert.Spec.QueryCondition.PromQLRuleMode; rm != nil && *rm {
			// Rule mode fires on every returned series, so the server refuses a value comparison and wants ">= 1".
			if triggerOperator == "" {
				triggerOperator = ">="
			}
			if triggerOperator == ">=" && triggerThreshold == 0 {
				triggerThreshold = 1
			}
		} else {
			cond, op, threshold, err := AlertPromQLCondition(alert)
			if err != nil {
				return nil, err
			}
			payload.QueryCondition.PromQLCondition = cond
			triggerOperator, triggerThreshold = op, threshold
		}
		payload.QueryCondition.PromQLWarningValue = alert.Spec.QueryCondition.PromQLWarningValue
		payload.QueryCondition.PromQLRuleMode = alert.Spec.QueryCondition.PromQLRuleMode
		payload.QueryCondition.PromQLMultiAlert = alert.Spec.QueryCondition.PromQLMultiAlert

	case "slo":
		if sc := alert.Spec.QueryCondition.SloCondition; sc != nil {
			payload.QueryCondition.SloCondition = sloConditionPayload(sc)
		}
		// An SLO alert has no count gate; the server refuses any trigger operator and threshold but its defaults.
		triggerOperator, triggerThreshold = "=", 0

	case "custom":
		if alert.Spec.QueryCondition.SQL != "" {
			sql := alert.Spec.QueryCondition.SQL
			payload.QueryCondition.SQL = &sql
		}
		// The server base64-decodes vrl_function for every scheduled alert, custom included.
		payload.QueryCondition.VRLFunction = encodeVRL(alert.Spec.QueryCondition.VRLFunction)
		if alert.Spec.QueryCondition.Conditions != nil {
			conditions, err := NormalizeAlertConditions(alert.Spec.QueryCondition.Conditions.Raw)
			if err != nil {
				return nil, err
			}
			payload.QueryCondition.Conditions = conditions
		}
	}

	if len(alert.Spec.QueryCondition.MultiTimeRange) > 0 {
		multiTimeRange := []map[string]string{}
		for _, tr := range alert.Spec.QueryCondition.MultiTimeRange {
			multiTimeRange = append(multiTimeRange, map[string]string{
				"offSet": tr.Offset,
			})
		}
		payload.QueryCondition.MultiTimeRange = multiTimeRange
	} else {
		payload.QueryCondition.MultiTimeRange = []interface{}{}
	}

	if !alert.Spec.IsRealTime && alert.Spec.QueryCondition.Aggregation != nil {
		agg := alert.Spec.QueryCondition.Aggregation

		var cleanGroupBy []string
		for _, g := range agg.GroupBy {
			if g != "" {
				cleanGroupBy = append(cleanGroupBy, g)
			}
		}

		aggregationMap := map[string]interface{}{
			"group_by": cleanGroupBy,
			"function": agg.Function,
		}
		if agg.Having != nil && agg.Having.Column != "" {
			aggregationMap["having"] = map[string]interface{}{
				"column":      agg.Having.Column,
				"operator":    agg.Having.Operator,
				"value":       agg.Having.Value,
				"ignore_case": agg.Having.IgnoreCase,
			}
		}
		if agg.WarningValue != nil {
			aggregationMap["warning_value"] = *agg.WarningValue
		}
		if agg.MultiAlert != nil {
			aggregationMap["multi_alert"] = *agg.MultiAlert
		}
		payload.QueryCondition.Aggregation = aggregationMap
	}

	frequencyType, frequency := NormalizeFrequency(alert.Spec.TriggerCondition.FrequencyType, alert.Spec.TriggerCondition.Frequency)

	var timezone *string
	if alert.Spec.TriggerCondition.Timezone != "" {
		timezone = &alert.Spec.TriggerCondition.Timezone
	}

	payload.TriggerCondition = AlertTriggerCondition{
		AlignTime:       alert.Spec.TriggerCondition.AlignTime,
		Cron:            alert.Spec.TriggerCondition.Cron,
		Frequency:       frequency,
		FrequencyType:   frequencyType,
		Operator:        triggerOperator,
		Period:          alert.Spec.TriggerCondition.Period,
		Silence:         alert.Spec.TriggerCondition.Silence,
		Threshold:       triggerThreshold,
		Timezone:        timezone,
		ToleranceInSecs: alert.Spec.TriggerCondition.ToleranceInSecs,

		WarningThreshold: alert.Spec.TriggerCondition.WarningThreshold,
		NotifyOnWarning:  alert.Spec.TriggerCondition.NotifyOnWarning,
	}

	return payload, nil
}

// sloConditionPayload is the wire form of an SLO condition; optional fields are sent only when set.
func sloConditionPayload(sc *o2operator.SloCondition) map[string]interface{} {
	out := map[string]interface{}{
		"slo_id":   sc.SloID,
		"kind":     sc.Kind,
		"operator": sc.Operator,
		"critical": sc.Critical,
	}
	if sc.Warning != nil {
		out["warning"] = *sc.Warning
	}
	if sc.LongWindowSecs != nil {
		out["long_window_secs"] = *sc.LongWindowSecs
	}
	if sc.ShortWindowSecs != nil {
		out["short_window_secs"] = *sc.ShortWindowSecs
	}
	if sc.MultiAlert != nil {
		out["multi_alert"] = *sc.MultiAlert
	}
	return out
}

// encodeVRL base64-encodes a VRL function as the server expects, or returns nil when empty
func encodeVRL(vrl string) *string {
	if vrl == "" {
		return nil
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(vrl))
	return &encoded
}

// SetAuthHeaders adds authentication headers to the request
// OpenObserve uses HTTP Basic Authentication for both user and service accounts
func (c *Client) SetAuthHeaders(req *http.Request) {
	// Authentication in OpenObserve:
	// - User accounts: Basic Auth with username:password
	// - Service accounts: Basic Auth with username:token (token acts as password)
	// The presence of token vs password field determines the account type

	if c.Username != "" {
		if c.Token != "" {
			// Service account: use token as password in Basic Auth
			// Format: Base64(username:token) with "Basic " prefix
			req.SetBasicAuth(c.Username, c.Token)
			c.Log.V(1).Info("Using service account auth", "credential", "token")
		} else if c.Password != "" {
			// User account: use password in Basic Auth
			// Format: Base64(username:password) with "Basic " prefix
			req.SetBasicAuth(c.Username, c.Password)
			c.Log.V(1).Info("Using user account auth", "credential", "password")
		}
	}
}

// Pipeline API methods

// PipelinePayload represents an OpenObserve pipeline for API v2
type PipelinePayload struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description,omitempty"`
	Enabled     bool                   `json:"enabled"`
	Org         string                 `json:"org,omitempty"`
	PipelineID  string                 `json:"pipeline_id,omitempty"`
	Version     *int64                 `json:"version,omitempty"`
	Source      *PipelineSourcePayload `json:"source"`
	Nodes       []PipelineNodePayload  `json:"nodes"`
	Edges       []PipelineEdgePayload  `json:"edges"` // Required field, even if empty
}

type PipelineSourcePayload struct {
	Type             string                 `json:"type"` // The discriminator field: "logs", "metrics", "traces", etc.
	OrgID            string                 `json:"org_id,omitempty"`
	StreamName       string                 `json:"stream_name,omitempty"`
	StreamType       string                 `json:"stream_type,omitempty"`
	SourceType       string                 `json:"source_type,omitempty"`
	QueryCondition   map[string]interface{} `json:"query_condition,omitempty"`
	TriggerCondition map[string]interface{} `json:"trigger_condition,omitempty"`
	TzOffset         int                    `json:"tz_offset,omitempty"`
	Delay            int                    `json:"delay,omitempty"`
}

type PipelineNodePayload struct {
	ID       string                 `json:"id"`
	Type     string                 `json:"type,omitempty"`
	Data     map[string]interface{} `json:"data,omitempty"`
	IOType   string                 `json:"io_type,omitempty"`
	Meta     map[string]string      `json:"meta,omitempty"`
	Position *NodePositionPayload   `json:"position,omitempty"`
	Style    map[string]interface{} `json:"style,omitempty"`
}

type NodePositionPayload struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type PipelineEdgePayload struct {
	ID     string `json:"id,omitempty"`
	Source string `json:"source"`
	Target string `json:"target"`
}

// PipelineResponse represents the API response for pipeline operations
type PipelineResponse struct {
	ID      string                 `json:"id,omitempty"`
	Name    string                 `json:"name,omitempty"`
	Message string                 `json:"message,omitempty"`
	Code    int                    `json:"code,omitempty"`
	Data    map[string]interface{} `json:"data,omitempty"`
	Version *int32                 `json:"version,omitempty"`
}

// PipelineListItem represents a single pipeline in the list response
type PipelineListItem struct {
	ID          string                 `json:"id"`
	PipelineID  string                 `json:"pipeline_id"` // Numeric ID used for deletion
	Name        string                 `json:"name"`
	Description string                 `json:"description,omitempty"`
	Enabled     bool                   `json:"enabled"`
	Version     *int64                 `json:"version,omitempty"` // Version for optimistic locking
	Source      *PipelineSourcePayload `json:"source,omitempty"`
}

// PipelineListResponse represents the API response for listing pipelines
type PipelineListResponse struct {
	List []PipelineListItem `json:"list"`
}

// PipelineStreamListItem represents a pipeline with full details including source
type PipelineStreamListItem struct {
	ID          string                 `json:"id"`
	PipelineID  string                 `json:"pipeline_id"`
	Name        string                 `json:"name"`
	Description string                 `json:"description,omitempty"`
	Enabled     bool                   `json:"enabled"`
	Version     *int64                 `json:"version,omitempty"`
	Source      *PipelineSourcePayload `json:"source,omitempty"`
	Nodes       []PipelineNodePayload  `json:"nodes,omitempty"`
	Edges       []PipelineEdgePayload  `json:"edges,omitempty"`
	PausedAt    *int64                 `json:"paused_at,omitempty"`
	LastError   *string                `json:"last_error,omitempty"`
	Org         string                 `json:"org,omitempty"`
}

// PipelineStreamListResponse represents the response from /pipelines/streams
type PipelineStreamListResponse struct {
	List []PipelineStreamListItem `json:"list"`
}

// PipelineStreamInUse represents a stream that is already in use by a pipeline
type PipelineStreamInUse struct {
	OrgID      string `json:"org_id"`
	StreamName string `json:"stream_name"`
	StreamType string `json:"stream_type"`
}

// PipelineStreamsInUseResponse represents the response from /pipelines/streams endpoint
type PipelineStreamsInUseResponse struct {
	List []PipelineStreamInUse `json:"list"`
}

// FunctionStream represents stream configuration for a function
type FunctionStream struct {
	ApplyBeforeFlattening bool   `json:"applyBeforeFlattening"`
	IsRemoved             bool   `json:"isRemoved"`
	Order                 int    `json:"order"`
	Stream                string `json:"stream"`
	StreamType            string `json:"streamType"`
}

// Function represents a VRL function in OpenObserve
type Function struct {
	Function  string           `json:"function"`
	Name      string           `json:"name"`
	NumArgs   int              `json:"numArgs"`
	Params    string           `json:"params,omitempty"`
	Streams   []FunctionStream `json:"streams,omitempty"`
	TransType int              `json:"transType,omitempty"`
}

// FunctionsListResponse represents the response from /functions endpoint
type FunctionsListResponse struct {
	List []Function `json:"list"`
}

// PipelineDestination represents a destination for pipelines
type PipelineDestination struct {
	Name          string            `json:"name"`
	URL           string            `json:"url,omitempty"`
	Method        string            `json:"method,omitempty"`
	SkipTLSVerify bool              `json:"skip_tls_verify,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	Emails        []string          `json:"emails,omitempty"`
	Type          string            `json:"type,omitempty"`
	// OutputFormat is a string ("json") or an object for esbulk/stringseparated formats.
	OutputFormat json.RawMessage        `json:"output_format,omitempty"`
	Metadata     map[string]interface{} `json:"metadata,omitempty"`
}

// Organization represents an organization in OpenObserve
type Organization struct {
	ID              int    `json:"id"`
	Identifier      string `json:"identifier"`
	Name            string `json:"name"`
	UserEmail       string `json:"user_email"`
	IngestThreshold int64  `json:"ingest_threshold"`
	SearchThreshold int64  `json:"search_threshold"`
	Type            string `json:"type"`
	UserObj         struct {
		FirstName string `json:"first_name"`
		LastName  string `json:"last_name"`
		Email     string `json:"email"`
	} `json:"UserObj"`
	Plan int `json:"plan"`
}

// OrganizationsResponse represents the response from /api/organizations
type OrganizationsResponse struct {
	Data []Organization `json:"data"`
}

// CreatePipeline creates a new pipeline in OpenObserve
func (c *Client) CreatePipeline(ctx context.Context, org string, pipeline *o2operator.OpenObservePipeline) (*PipelineResponse, error) {
	// OpenObserve API: POST /api/{org_id}/pipelines
	url := fmt.Sprintf("%s/api/%s/pipelines", c.BaseURL, org)

	payload := c.buildPipelinePayload(org, pipeline)

	// Debug: Log the payload structure
	c.Log.V(1).Info("Pipeline payload before marshaling",
		"name", payload.Name,
		"sourceType", payload.Source.SourceType,
		"nodeCount", len(payload.Nodes),
		"edgeCount", len(payload.Edges))

	for i, node := range payload.Nodes {
		c.Log.V(2).Info("Pipeline node",
			"index", i,
			"id", node.ID,
			"type", node.Type,
			"ioType", node.IOType,
			"hasData", node.Data != nil)
		if node.Data != nil {
			if nodeType, ok := node.Data["node_type"]; ok {
				c.Log.V(2).Info("Node details", "nodeType", nodeType)
			}
		}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal pipeline: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	respBody, readErr := readReply(resp)
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response: %w", readErr)
	}

	if resp.StatusCode >= 400 {
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	// API returns empty JSON {} with no ID, so we just return success
	return &PipelineResponse{Message: "Pipeline created successfully"}, nil
}

// UpdatePipeline updates an existing pipeline
func (c *Client) UpdatePipeline(ctx context.Context, org, pipelineID string, version *int64, pipeline *o2operator.OpenObservePipeline) error {
	// OpenObserve API: PUT /api/{org_id}/pipelines (pipeline_id in body)
	requestURL := fmt.Sprintf("%s/api/%s/pipelines", c.BaseURL, org)
	c.Log.V(1).Info("Updating pipeline", "url", requestURL, "pipelineId", pipelineID, "version", version)

	payload := c.buildPipelinePayload(org, pipeline)
	// Add pipeline_id and version to payload for update
	payload.PipelineID = pipelineID
	payload.Version = version

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal pipeline: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "PUT", requestURL, bytes.NewBuffer(body))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		return apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	return nil
}

// DeletePipeline deletes a pipeline by ID
func (c *Client) DeletePipeline(ctx context.Context, org, pipelineID string) error {
	// OpenObserve API: DELETE /api/{org_id}/pipelines/{pipeline_id}
	url := fmt.Sprintf("%s/api/%s/pipelines/%s", c.BaseURL, org, neturl.PathEscape(pipelineID))

	req, err := http.NewRequestWithContext(ctx, "DELETE", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 && resp.StatusCode != 404 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		return apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	return nil
}

// DeletePipelineByName deletes a pipeline by name
func (c *Client) DeletePipelineByName(org, pipelineName string) error {
	// OpenObserve API: DELETE /api/{org_id}/pipelines/{pipeline_name}
	// Since API doesn't expose IDs, we try using the name
	url := fmt.Sprintf("%s/api/%s/pipelines/%s", c.BaseURL, org, neturl.PathEscape(pipelineName))

	req, err := http.NewRequestWithContext(c.context(), "DELETE", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(req.Context(), req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 && resp.StatusCode != 404 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		return apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	return nil
}

// ListPipelines retrieves all pipelines for an organization
func (c *Client) ListPipelines(ctx context.Context, org string) (*PipelineListResponse, error) {
	// OpenObserve API: GET /api/{org_id}/pipelines
	url := fmt.Sprintf("%s/api/%s/pipelines", c.BaseURL, org)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	respBody, readErr := readReply(resp)
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response: %w", readErr)
	}

	if resp.StatusCode >= 400 {
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var listResp PipelineListResponse
	if err := json.Unmarshal(respBody, &listResp); err != nil {
		return nil, fmt.Errorf("failed to unmarshal response: %w", err)
	}

	return &listResp, nil
}

// ListPipelinesByStream retrieves pipelines with their source stream information
func (c *Client) ListPipelinesByStream(org string) (*PipelineStreamListResponse, error) {
	// OpenObserve API: GET /api/{org_id}/pipelines/streams
	url := fmt.Sprintf("%s/api/%s/pipelines/streams", c.BaseURL, org)

	req, err := http.NewRequestWithContext(c.context(), "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(req.Context(), req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	respBody, readErr := readReply(resp)
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response: %w", readErr)
	}

	if resp.StatusCode >= 400 {
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var listResp PipelineStreamListResponse
	if err := json.Unmarshal(respBody, &listResp); err != nil {
		return nil, fmt.Errorf("failed to unmarshal response: %w", err)
	}

	return &listResp, nil
}

// GetStreamsInUseByPipelines retrieves the list of streams that are already in use by pipelines
func (c *Client) GetStreamsInUseByPipelines(ctx context.Context, org string) (*PipelineStreamsInUseResponse, error) {
	// OpenObserve API: GET /api/{org_id}/pipelines/streams
	url := fmt.Sprintf("%s/api/%s/pipelines/streams", c.BaseURL, org)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	respBody, readErr := readReply(resp)
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response: %w", readErr)
	}

	if resp.StatusCode >= 400 {
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var listResp PipelineStreamsInUseResponse
	if err := json.Unmarshal(respBody, &listResp); err != nil {
		return nil, fmt.Errorf("failed to unmarshal response: %w", err)
	}

	return &listResp, nil
}

// ListFunctions retrieves the list of available VRL functions in OpenObserve
func (c *Client) ListFunctions(ctx context.Context, org string) (*FunctionsListResponse, error) {
	// OpenObserve API: GET /api/{org_id}/functions
	url := fmt.Sprintf("%s/api/%s/functions", c.BaseURL, org)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	respBody, readErr := readReply(resp)
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response: %w", readErr)
	}

	if resp.StatusCode >= 400 {
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var listResp FunctionsListResponse
	if err := json.Unmarshal(respBody, &listResp); err != nil {
		return nil, fmt.Errorf("failed to unmarshal response: %w", err)
	}

	return &listResp, nil
}

// ListPipelineDestinations retrieves the list of available destinations for pipelines
func (c *Client) ListPipelineDestinations(ctx context.Context, org string) ([]PipelineDestination, error) {
	// OpenObserve API: GET /api/{org_id}/alerts/destinations?module=pipeline
	url := fmt.Sprintf("%s/api/%s/alerts/destinations?module=pipeline", c.BaseURL, org)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	respBody, readErr := readReply(resp)
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response: %w", readErr)
	}

	if resp.StatusCode >= 400 {
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var destinations []PipelineDestination
	if err := json.Unmarshal(respBody, &destinations); err != nil {
		return nil, fmt.Errorf("failed to unmarshal response: %w", err)
	}

	return destinations, nil
}

// ListOrganizations retrieves the list of organizations in OpenObserve
func (c *Client) ListOrganizations(ctx context.Context) (*OrganizationsResponse, error) {
	// The server caps the list at page_size (default 100) and has no offset, so ask for all of them.
	url := fmt.Sprintf("%s/api/organizations?page_size=%d", c.BaseURL, orgListPageSize)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	respBody, readErr := readReply(resp)
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response: %w", readErr)
	}

	if resp.StatusCode >= 400 {
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var orgsResp OrganizationsResponse
	if err := json.Unmarshal(respBody, &orgsResp); err != nil {
		return nil, fmt.Errorf("failed to unmarshal response: %w", err)
	}

	return &orgsResp, nil
}

// CreateOrganization creates a new organization in OpenObserve
func (c *Client) CreateOrganization(ctx context.Context, name, identifier string) (*Organization, error) {
	// OpenObserve API: POST /api/organizations
	url := fmt.Sprintf("%s/api/organizations", c.BaseURL)

	payload := map[string]string{
		"name":       name,
		"identifier": identifier,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal organization: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	respBody, readErr := readReply(resp)
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response: %w", readErr)
	}

	if resp.StatusCode >= 400 {
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var org Organization
	if err := json.Unmarshal(respBody, &org); err != nil {
		return nil, fmt.Errorf("failed to unmarshal response: %w", err)
	}

	return &org, nil
}

// OrganizationSummary is the server's OrgSummary from GET /api/{org}/summary
type OrganizationSummary struct {
	Streams struct {
		NumStreams          int64   `json:"num_streams"`
		NumUserStreams      int64   `json:"num_user_streams"`
		TotalRecords        int64   `json:"total_records"`
		TotalStorageSize    float64 `json:"total_storage_size"`
		TotalCompressedSize float64 `json:"total_compressed_size"`
		TotalIndexSize      float64 `json:"total_index_size"`
	} `json:"streams"`
	Pipelines       TriggerSummary `json:"pipelines"`
	Alerts          TriggerSummary `json:"alerts"`
	TotalFunctions  int64          `json:"total_functions"`
	TotalDashboards int64          `json:"total_dashboards"`
}

// TriggerSummary counts the realtime and scheduled alerts or pipelines in an org summary
type TriggerSummary struct {
	NumRealtime   int64 `json:"num_realtime"`
	NumScheduled  int64 `json:"num_scheduled"`
	TriggerStatus struct {
		Healthy int64 `json:"healthy"`
		Failed  int64 `json:"failed"`
		Warning int64 `json:"warning"`
	} `json:"trigger_status"`
}

// GetOrganizationSummary retrieves summary statistics for an organization
func (c *Client) GetOrganizationSummary(ctx context.Context, org string) (*OrganizationSummary, error) {
	// OpenObserve API: GET /api/{org_id}/summary
	url := fmt.Sprintf("%s/api/%s/summary", c.BaseURL, org)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	respBody, readErr := readReply(resp)
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response: %w", readErr)
	}

	if resp.StatusCode >= 400 {
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var summary OrganizationSummary
	if err := json.Unmarshal(respBody, &summary); err != nil {
		return nil, fmt.Errorf("failed to unmarshal response: %w", err)
	}

	return &summary, nil
}

// ResolveOrgIdentifier resolves an organization identifier or display name to its identifier
func (c *Client) ResolveOrgIdentifier(ctx context.Context, orgName string) (string, error) {
	if orgName == "default" || orgName == "" {
		return "default", nil
	}
	if id, ok := c.cachedOrgIdentifier(orgName); ok {
		return id, nil
	}
	id, err := c.resolveOrgIdentifier(ctx, orgName)
	if err == nil {
		c.storeOrgIdentifier(orgName, id)
	}
	return id, err
}

// resolveOrgIdentifier lists the organizations and matches orgName by name, then by identifier.
func (c *Client) resolveOrgIdentifier(ctx context.Context, orgName string) (string, error) {
	orgsResp, err := c.ListOrganizations(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to list organizations: %w", err)
	}

	// Name first, as earlier releases did: flipping the order would re-point existing resources at another org.
	var matches []Organization
	identifierMatch := false
	for _, org := range orgsResp.Data {
		if org.Name == orgName {
			matches = append(matches, org)
		}
		if org.Identifier == orgName {
			identifierMatch = true
		}
	}
	switch {
	case len(matches) == 1:
		if matches[0].Identifier == "" {
			return matches[0].Name, nil
		}
		c.Log.V(1).Info("Resolved org name to identifier", "name", orgName, "identifier", matches[0].Identifier)
		return matches[0].Identifier, nil
	case identifierMatch:
		return orgName, nil
	case len(matches) > 1:
		ids := make([]string, 0, len(matches))
		for _, org := range matches {
			ids = append(ids, org.Identifier)
		}
		return "", fmt.Errorf("organization name '%s' is ambiguous: it matches identifiers %v; use the identifier", orgName, ids)
	default:
		availableOrgs := make([]string, 0, len(orgsResp.Data))
		for _, org := range orgsResp.Data {
			availableOrgs = append(availableOrgs, fmt.Sprintf("%s (id: %s)", org.Name, org.Identifier))
		}
		return "", fmt.Errorf("organization '%s' not found. Available: %v", orgName, availableOrgs)
	}
}

// GetPipeline retrieves a pipeline
func (c *Client) GetPipeline(org, pipelineID string) (*PipelineResponse, error) {
	// OpenObserve API: GET /api/{org_id}/pipelines/{pipeline_id}
	url := fmt.Sprintf("%s/api/%s/pipelines/%s", c.BaseURL, org, neturl.PathEscape(pipelineID))

	req, err := http.NewRequestWithContext(c.context(), "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(req.Context(), req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == 404 {
		return nil, nil
	}

	if resp.StatusCode >= 400 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var pipelineResp PipelineResponse
	if err := json.NewDecoder(resp.Body).Decode(&pipelineResp); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return &pipelineResp, nil
}

// generateSimpleID generates a unique ID for conditions
func generateSimpleID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// normalizeTriggerFrequency rewrites a snake_case trigger map to the server's minutes/cron frequency types
func normalizeTriggerFrequency(tc map[string]interface{}) {
	freqType, _ := tc["frequency_type"].(string)
	var freq int64
	switch f := tc["frequency"].(type) {
	case float64:
		freq = int64(f)
	case int64:
		freq = f
	}
	newType, newFreq := NormalizeFrequency(freqType, freq)
	tc["frequency_type"] = newType
	if newFreq != freq {
		tc["frequency"] = newFreq
	}
}

func (c *Client) buildPipelinePayload(org string, pipeline *o2operator.OpenObservePipeline) *PipelinePayload {
	// The org parameter should already be the resolved identifier
	// passed from the controller after resolution
	// Don't override it with the spec Org which contains the name
	if org == "" {
		org = "default" // Final fallback
	}

	// Determine the source type (logs, metrics, traces) for the discriminator field
	sourceType := "logs" // default
	if pipeline.Spec.Source.StreamType != "" {
		sourceType = pipeline.Spec.Source.StreamType
	}

	payload := &PipelinePayload{
		Name:        pipeline.Spec.Name,
		Description: pipeline.Spec.Description,
		Enabled:     pipeline.Spec.Enabled,
		Org:         org, // Use the resolved identifier, not the name
		PipelineID:  pipeline.Spec.PipelineID,
		Version:     pipeline.Spec.Version,
		Source: &PipelineSourcePayload{
			Type:       sourceType, // Discriminator field: logs, metrics, traces
			OrgID:      org,        // Use the resolved identifier, not the name
			StreamName: pipeline.Spec.Source.StreamName,
			StreamType: pipeline.Spec.Source.StreamType,
			SourceType: pipeline.Spec.Source.SourceType,
		},
	}

	// Set default source type if not specified
	if payload.Source.SourceType == "" {
		payload.Source.SourceType = "realtime"
	}

	var sourceNode PipelineNodePayload
	var userNodesStartIndex int

	// Handle scheduled vs realtime sources differently
	if payload.Source.SourceType == "scheduled" {
		// For scheduled pipelines, check if source has query conditions directly
		// or if there's a query node in the user nodes
		var queryNode *o2operator.PipelineNode
		hasSourceQueryCondition := pipeline.Spec.Source.QueryCondition != nil

		c.Log.V(1).Info("Processing scheduled pipeline", "hasSourceQueryCondition", hasSourceQueryCondition)

		if !hasSourceQueryCondition {
			// Look for a query node in user nodes
			for i := range pipeline.Spec.Nodes {
				if pipeline.Spec.Nodes[i].Type == "query" {
					queryNode = &pipeline.Spec.Nodes[i]
					c.Log.V(1).Info("Found query node in user nodes", "nodeId", queryNode.ID)
					break
				}
			}
		}

		if hasSourceQueryCondition {
			c.Log.V(1).Info("Creating query source node from source conditions")
			// Use query/trigger conditions from source
			// Convert QueryCondition and TriggerCondition to map[string]interface{}
			var queryCondMap map[string]interface{}
			var triggerCondMap map[string]interface{}

			if pipeline.Spec.Source.QueryCondition != nil {
				// Convert to map first
				var tempMap map[string]interface{}
				qcBytes, _ := json.Marshal(pipeline.Spec.Source.QueryCondition)
				_ = json.Unmarshal(qcBytes, &tempMap)

				// Create new map with fixed field names (avoid concurrent map modification)
				queryCondMap = make(map[string]interface{})
				for k, v := range tempMap {
					switch k {
					case "promqlCondition":
						queryCondMap["promql_condition"] = v
					case "searchEventType":
						queryCondMap["search_event_type"] = v
					case "vrlFunction":
						queryCondMap["vrl_function"] = v
					case "multiTimeRange":
						queryCondMap["multi_time_range"] = v
					default:
						queryCondMap[k] = v
					}
				}

				// Fix nested promql_condition fields
				if promqlCond, exists := queryCondMap["promql_condition"]; exists {
					if promqlCondMap, ok := promqlCond.(map[string]interface{}); ok {
						// Create new map for nested structure to avoid concurrent modification
						fixedPromqlCond := make(map[string]interface{})
						for k, v := range promqlCondMap {
							if k == "ignoreCase" {
								fixedPromqlCond["ignore_case"] = v
							} else {
								fixedPromqlCond[k] = v
							}
						}
						queryCondMap["promql_condition"] = fixedPromqlCond
					}
				}

				payload.Source.QueryCondition = queryCondMap
				c.Log.V(2).Info("Query condition fixed", "queryCondition", queryCondMap)
			}

			if pipeline.Spec.Source.TriggerCondition != nil {
				// Convert to map first
				var tempMap map[string]interface{}
				tcBytes, _ := json.Marshal(pipeline.Spec.Source.TriggerCondition)
				_ = json.Unmarshal(tcBytes, &tempMap)

				// Create new map with fixed field names (avoid concurrent map modification)
				triggerCondMap = make(map[string]interface{})
				for k, v := range tempMap {
					switch k {
					case "frequencyType":
						triggerCondMap["frequency_type"] = v
					case "alignTime":
						triggerCondMap["align_time"] = v
					case "toleranceInSecs":
						triggerCondMap["tolerance_in_secs"] = v
					default:
						triggerCondMap[k] = v
					}
				}
				normalizeTriggerFrequency(triggerCondMap)

				payload.Source.TriggerCondition = triggerCondMap
				c.Log.V(2).Info("Trigger condition fixed", "triggerCondition", triggerCondMap)
			}

			payload.Source.TzOffset = pipeline.Spec.Source.TzOffset
			payload.Source.Delay = pipeline.Spec.Source.Delay

			// Create query source node - IMPORTANT: data field is required
			sourceNodeID := "query-source"
			sourceNode = PipelineNodePayload{
				ID:     sourceNodeID,
				Type:   "input",
				IOType: "input",
				Data: map[string]interface{}{
					"node_type":         "query",
					"org_id":            org,
					"stream_type":       pipeline.Spec.Source.StreamType,
					"query_condition":   queryCondMap,   // Already fixed to snake_case above
					"trigger_condition": triggerCondMap, // Already fixed to snake_case above
					"tz_offset":         pipeline.Spec.Source.TzOffset,
					"delay":             pipeline.Spec.Source.Delay,
				},
				Meta: map[string]string{
					"name": "Query Source",
				},
				Position: &NodePositionPayload{
					X: 300,
					Y: 0,
				},
			}

			// Ensure data is never nil
			if sourceNode.Data == nil {
				sourceNode.Data = make(map[string]interface{})
				sourceNode.Data["node_type"] = "query"
				sourceNode.Data["org_id"] = org
				sourceNode.Data["stream_type"] = pipeline.Spec.Source.StreamType
			}

			userNodesStartIndex = 0 // Include all user nodes
		} else if queryNode != nil {
			// Parse query node config
			var queryConfig map[string]interface{}
			if queryNode.Config != nil && queryNode.Config.Raw != nil {
				_ = json.Unmarshal(queryNode.Config.Raw, &queryConfig)
			}

			// Extract scheduled-specific fields and add to source
			if queryCondition, ok := queryConfig["query_condition"].(map[string]interface{}); ok {
				payload.Source.QueryCondition = queryCondition
			}
			if triggerCondition, ok := queryConfig["trigger_condition"].(map[string]interface{}); ok {
				normalizeTriggerFrequency(triggerCondition)
				payload.Source.TriggerCondition = triggerCondition
			}
			if tzOffset, ok := queryConfig["tz_offset"].(float64); ok {
				payload.Source.TzOffset = int(tzOffset)
			}
			if delay, ok := queryConfig["delay"].(float64); ok {
				payload.Source.Delay = int(delay)
			}

			// Create query node as source node
			sourceNode = PipelineNodePayload{
				ID:     queryNode.ID,
				Type:   "input",
				IOType: "input",
				Data: map[string]interface{}{
					"node_type": "query",
					"org_id":    org,
				},
				Meta: map[string]string{
					"name": queryNode.Name,
				},
				Position: &NodePositionPayload{
					X: 300,
					Y: 0,
				},
			}

			// Add stream_type if present
			if streamType, ok := queryConfig["stream_type"].(string); ok {
				sourceNode.Data["stream_type"] = streamType
			}

			// Add query and trigger conditions to node data
			if payload.Source.QueryCondition != nil {
				sourceNode.Data["query_condition"] = payload.Source.QueryCondition
			}
			if payload.Source.TriggerCondition != nil {
				sourceNode.Data["trigger_condition"] = payload.Source.TriggerCondition
			}
			if payload.Source.TzOffset != 0 {
				sourceNode.Data["tz_offset"] = payload.Source.TzOffset
			}
			if payload.Source.Delay != 0 {
				sourceNode.Data["delay"] = payload.Source.Delay
			}

			// For scheduled pipelines with explicit query node, skip it in user nodes (it's already the source)
			userNodesStartIndex = 1
			c.Log.V(1).Info("Using query node as source, skipping first user node")
		} else {
			// No query conditions in source or nodes - this shouldn't happen for scheduled pipelines
			c.Log.Info("Scheduled pipeline without query conditions - creating default query source")
			sourceNodeID := "query-source"
			sourceNode = PipelineNodePayload{
				ID:     sourceNodeID,
				Type:   "input",
				IOType: "input",
				Data: map[string]interface{}{
					"node_type":   "query",
					"org_id":      org,
					"stream_type": pipeline.Spec.Source.StreamType,
				},
				Meta: map[string]string{
					"name": "Query Source",
				},
				Position: &NodePositionPayload{
					X: 300,
					Y: 0,
				},
			}
			userNodesStartIndex = 0
		}
	} else {
		// Realtime pipeline - create stream source node
		sourceNodeID := fmt.Sprintf("source-%s", pipeline.Spec.Source.StreamName)
		// Use sourceType variable (which defaults to "logs" if not specified)
		streamTypeForNode := sourceType
		if pipeline.Spec.Source.StreamType != "" {
			streamTypeForNode = pipeline.Spec.Source.StreamType
		}
		sourceNode = PipelineNodePayload{
			ID:     sourceNodeID,
			Type:   "input",
			IOType: "input",
			Data: map[string]interface{}{
				"type":        sourceType, // Discriminator field for internally tagged enum
				"node_type":   "stream",
				"org_id":      org,
				"stream_name": pipeline.Spec.Source.StreamName,
				"stream_type": streamTypeForNode, // Use the defaulted value, not the empty string
			},
			Meta: map[string]string{
				"name": fmt.Sprintf("Source: %s", pipeline.Spec.Source.StreamName),
			},
			Position: &NodePositionPayload{
				X: 300,
				Y: 0,
			},
		}
		userNodesStartIndex = 0
	}

	// Build nodes array: source node + user-defined nodes
	totalNodes := 1 + len(pipeline.Spec.Nodes) - userNodesStartIndex
	payload.Nodes = make([]PipelineNodePayload, totalNodes)
	payload.Nodes[0] = sourceNode

	// Build edge maps for graph analysis
	nodesWithOutgoing := make(map[string]bool)
	nodesWithIncoming := make(map[string]bool)
	childrenMap := make(map[string][]string)

	for _, edge := range pipeline.Spec.Edges {
		nodesWithOutgoing[edge.Source] = true
		nodesWithIncoming[edge.Target] = true
		childrenMap[edge.Source] = append(childrenMap[edge.Source], edge.Target)
	}

	// Identify branch root nodes (nodes without incoming edges)
	branchRoots := []string{}
	for _, node := range pipeline.Spec.Nodes {
		if !nodesWithIncoming[node.ID] {
			branchRoots = append(branchRoots, node.ID)
		}
	}

	// Calculate positions for each branch
	branchCount := len(branchRoots)
	if branchCount == 0 {
		branchCount = 1 // Fallback for linear pipeline
	}

	// Calculate horizontal spacing for branches
	baseX := 300.0
	horizontalSpacing := 200.0

	// For multiple branches, spread them out horizontally
	var startX float64
	if branchCount == 1 {
		startX = baseX
	} else {
		totalWidth := float64(branchCount-1) * horizontalSpacing
		startX = baseX - (totalWidth / 2)
	}

	// Build position map using BFS for each branch
	nodePositions := make(map[string]*NodePositionPayload)
	nodeDepths := make(map[string]int)

	for branchIdx, rootID := range branchRoots {
		branchX := startX + float64(branchIdx)*horizontalSpacing

		// BFS to assign depths in this branch
		queue := []string{rootID}
		nodeDepths[rootID] = 0

		for len(queue) > 0 {
			currentID := queue[0]
			queue = queue[1:]

			currentDepth := nodeDepths[currentID]
			nodePositions[currentID] = &NodePositionPayload{
				X: branchX,
				Y: float64(currentDepth*150 + 150), // Start at 150 below source
			}

			// Add children to queue
			for _, childID := range childrenMap[currentID] {
				if _, visited := nodeDepths[childID]; !visited {
					nodeDepths[childID] = currentDepth + 1
					queue = append(queue, childID)
				}
			}
		}
	}

	// Process user-defined nodes (starting from userNodesStartIndex)
	for i := userNodesStartIndex; i < len(pipeline.Spec.Nodes); i++ {
		node := pipeline.Spec.Nodes[i]
		nodeIndex := i + 1 - userNodesStartIndex // Offset by 1 since source is at index 0

		// Determine io_type if not specified
		ioType := node.IOType
		if ioType == "" {
			// Determine based on node type and edges
			// - stream and remote_stream nodes without outgoing edges: "output"
			// - processing nodes (condition, function, query): "default"
			if (node.Type == "stream" || node.Type == "remote_stream") && !nodesWithOutgoing[node.ID] {
				ioType = "output"
			} else {
				ioType = "default"
			}
		}

		nodePayload := PipelineNodePayload{
			ID:     node.ID,
			Type:   ioType, // Type should match IOType
			IOType: ioType,
		}

		// Initialize Meta - copy from node or create new
		if node.Meta != nil {
			nodePayload.Meta = make(map[string]string, len(node.Meta)+1)
			for k, v := range node.Meta {
				nodePayload.Meta[k] = v
			}
		} else {
			nodePayload.Meta = make(map[string]string)
		}

		// Add name to meta for UI convenience
		if node.Name != "" {
			nodePayload.Meta["name"] = node.Name
		}

		// Convert RawExtension to map - prefer Config, then Data
		if node.Config != nil && node.Config.Raw != nil {
			var config map[string]interface{}
			if err := json.Unmarshal(node.Config.Raw, &config); err == nil {
				nodePayload.Data = config
			}
		} else if node.Data != nil && node.Data.Raw != nil {
			var data map[string]interface{}
			if err := json.Unmarshal(node.Data.Raw, &data); err == nil {
				nodePayload.Data = data
			}
		}

		// Initialize data map if it doesn't exist - CRITICAL: data field is required by API
		if nodePayload.Data == nil {
			nodePayload.Data = make(map[string]interface{})
		}

		// Add type discriminator field for internally tagged enum
		// For stream nodes, set the appropriate stream type
		if node.Type == "stream" {
			// Determine stream type from config or default to "logs"
			streamType := "logs"
			if st, ok := nodePayload.Data["stream_type"].(string); ok && st != "" {
				streamType = st
			}
			nodePayload.Data["type"] = streamType // Discriminator field
		}

		// Add node_type INSIDE data map (required by API)
		if node.Type != "" {
			nodePayload.Data["node_type"] = node.Type
		} else {
			// Default node type if not specified
			nodePayload.Data["node_type"] = "function"
			c.Log.Info("Node has no type specified, defaulting to 'function'", "nodeId", node.ID)
		}

		// Special handling for different node types
		switch node.Type {
		case "condition":
			// Ensure conditions are wrapped in {"and": [...]}
			if condVal, ok := nodePayload.Data["condition"]; ok {
				// Move "condition" to "conditions"
				nodePayload.Data["conditions"] = condVal
				delete(nodePayload.Data, "condition")
			}
			// If conditions exist but not wrapped in "and", wrap them
			if condVal, ok := nodePayload.Data["conditions"]; ok {
				if condArr, isArray := condVal.([]interface{}); isArray {
					// Process each condition to add missing IDs
					processedConditions := make([]map[string]interface{}, 0)
					for _, cond := range condArr {
						if condMap, ok := cond.(map[string]interface{}); ok {
							// Add ID if not present
							if _, hasID := condMap["id"]; !hasID {
								condMap["id"] = generateSimpleID()
							}
							processedConditions = append(processedConditions, condMap)
						}
					}
					// Wrap in {"and": [...]}
					nodePayload.Data["conditions"] = map[string]interface{}{
						"and": processedConditions,
					}
				}
			}

		case "function":
			// Extract VRL function code from "function" field and put in "name"
			if funcCode, ok := nodePayload.Data["function"]; ok {
				nodePayload.Data["name"] = funcCode
				delete(nodePayload.Data, "function")
			}
			// Set default function fields if not present
			if _, ok := nodePayload.Data["after_flatten"]; !ok {
				nodePayload.Data["after_flatten"] = false
			}
			if _, ok := nodePayload.Data["num_args"]; !ok {
				nodePayload.Data["num_args"] = 0
			}

		case "stream":
			// Add org_id to stream nodes
			if _, ok := nodePayload.Data["org_id"]; !ok {
				nodePayload.Data["org_id"] = org
			}

		case "remote_stream":
			// Remote stream nodes have a simple structure
			// Required fields: node_type, org_id, destination_name

			// Ensure org_id is set
			if _, ok := nodePayload.Data["org_id"]; !ok {
				nodePayload.Data["org_id"] = org
			}

			// Ensure destination_name is properly set from config
			if destName, ok := nodePayload.Data["destination_name"]; !ok || destName == "" {
				// Default to "openobserve" if not specified
				nodePayload.Data["destination_name"] = "openobserve"
			}

			// Remove any extra fields that might have been added from config
			// Keep only: node_type, org_id, destination_name
			cleanData := map[string]interface{}{
				"node_type":        "remote_stream",
				"org_id":           nodePayload.Data["org_id"],
				"destination_name": nodePayload.Data["destination_name"],
			}
			nodePayload.Data = cleanData
		}

		// Only add conditions field for condition nodes
		// Function and other nodes should NOT have conditions field
		if node.Type == "condition" {
			// Ensure condition node has conditions field (even if empty)
			if _, hasConditions := nodePayload.Data["conditions"]; !hasConditions {
				nodePayload.Data["conditions"] = map[string]interface{}{
					"and": []interface{}{},
				}
			}
		}

		// Handle position - use calculated position from branch layout
		if node.Position != nil {
			// User specified position - use it
			nodePayload.Position = &NodePositionPayload{
				X: node.Position.X,
				Y: node.Position.Y,
			}
		} else if pos, ok := nodePositions[node.ID]; ok {
			// Use calculated branch position
			nodePayload.Position = pos
		} else {
			// Fallback: simple vertical layout
			nodePayload.Position = &NodePositionPayload{
				X: 300.0,
				Y: float64(nodeIndex * 150),
			}
		}

		// Convert style RawExtension to map if exists
		if node.Style != nil && node.Style.Raw != nil {
			var style map[string]interface{}
			if err := json.Unmarshal(node.Style.Raw, &style); err == nil {
				nodePayload.Style = style
			}
		}

		payload.Nodes[nodeIndex] = nodePayload
	}

	// Build edges: automatically connect source to nodes without incoming edges, then user-defined edges

	// For both scheduled and realtime pipelines, connect source to nodes without incoming edges
	// This ensures the pipeline graph is properly connected
	var nodesToConnectToSource []string

	// Find all nodes without incoming edges - they need to connect to the source
	// This applies to both scheduled and realtime pipelines
	for i := userNodesStartIndex; i < len(pipeline.Spec.Nodes); i++ {
		node := pipeline.Spec.Nodes[i]
		if !nodesWithIncoming[node.ID] {
			nodesToConnectToSource = append(nodesToConnectToSource, node.ID)
			c.Log.V(1).Info("Node has no incoming edges, will connect to source", "nodeId", node.ID)
		}
	}

	// Calculate total edges: source connections + user edges
	totalEdges := len(nodesToConnectToSource) + len(pipeline.Spec.Edges)

	// Always initialize edges array, even if empty (API requires this field)
	if totalEdges == 0 {
		payload.Edges = []PipelineEdgePayload{}
	} else {
		payload.Edges = make([]PipelineEdgePayload, 0, totalEdges)
	}

	// Add edges from source to nodes without incoming edges
	for _, nodeID := range nodesToConnectToSource {
		payload.Edges = append(payload.Edges, PipelineEdgePayload{
			ID:     fmt.Sprintf("edge-%s-%s", sourceNode.ID, nodeID),
			Source: sourceNode.ID,
			Target: nodeID,
		})
	}

	// Add user-defined edges
	for _, edge := range pipeline.Spec.Edges {
		// Generate edge ID if not provided
		edgeID := edge.ID
		if edgeID == "" {
			edgeID = fmt.Sprintf("edge-%s-%s", edge.Source, edge.Target)
		}
		payload.Edges = append(payload.Edges, PipelineEdgePayload{
			ID:     edgeID,
			Source: edge.Source,
			Target: edge.Target,
		})
	}

	c.Log.V(1).Info("Final edges", "count", len(payload.Edges))
	for _, edge := range payload.Edges {
		c.Log.V(2).Info("Edge", "source", edge.Source, "target", edge.Target)
	}

	return payload
}

// ============================================================================
// OpenObserve Functions API Methods
// ============================================================================

// FunctionPayload represents a function in OpenObserve API
type FunctionPayload struct {
	Name      string           `json:"name"`
	Function  string           `json:"function"`
	NumArgs   int32            `json:"numArgs"`
	Params    string           `json:"params"`
	Streams   []FunctionStream `json:"streams,omitempty"`
	TransType int32            `json:"transType"`
}

// FunctionListResponse represents the list functions API response
type FunctionListResponse struct {
	List []FunctionPayload `json:"list"`
}

// FunctionTestRequest represents the test function request
type FunctionTestRequest struct {
	Events   []interface{} `json:"events"`
	Function string        `json:"function"`
	// Without it the server guesses the language and can take VRL for JavaScript.
	TransType int32 `json:"trans_type"`
}

// FunctionTestResponse represents the test function response
type FunctionTestResponse struct {
	Results []struct {
		Message string      `json:"message"`
		Event   interface{} `json:"event"`
	} `json:"results"`
}

// FunctionDependencyResponse represents function dependencies
type FunctionDependencyResponse struct {
	List []o2operator.FunctionDependency `json:"list"`
}

// GetFunctionByName retrieves a function by name from OpenObserve
func (c *Client) GetFunctionByName(ctx context.Context, org, functionName string) (*FunctionPayload, error) {
	url := fmt.Sprintf("%s/api/%s/functions", c.BaseURL, org)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "failed to list functions: status %d, body: %s", resp.StatusCode, string(body))
	}

	var listResp FunctionListResponse
	if err := json.NewDecoder(resp.Body).Decode(&listResp); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	// Find the function by name
	for _, fn := range listResp.List {
		if fn.Name == functionName {
			return &fn, nil
		}
	}

	return nil, fmt.Errorf("function not found: %s", functionName)
}

// CreateFunction creates a new function in OpenObserve
func (c *Client) CreateFunction(ctx context.Context, org string, function *o2operator.OpenObserveFunction) error {
	url := fmt.Sprintf("%s/api/%s/functions", c.BaseURL, org)

	payload := c.buildFunctionPayload(function)

	jsonData, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal function payload: %w", err)
	}

	c.Log.V(1).Info("Creating function", "url", url, "functionName", function.Spec.Name)
	c.Log.V(2).Info("Function payload", "payload", string(jsonData))

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(jsonData))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	body, readErr := readReply(resp)
	if readErr != nil {
		return readErr
	}

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		// Check if function already exists
		var errResp struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(body, &errResp); err == nil && errResp.Code == 400 && errResp.Message == "Function already exist" {
			c.Log.Info("Function already exists, will update instead", "functionName", function.Spec.Name)
			return nil
		}
		return apiErrorf(resp.StatusCode, "failed to create function: status %d, body: %s", resp.StatusCode, string(body))
	}

	c.Log.Info("Function created successfully", "functionName", function.Spec.Name)
	return nil
}

// UpdateFunction updates an existing function in OpenObserve
func (c *Client) UpdateFunction(ctx context.Context, org, functionName string, function *o2operator.OpenObserveFunction) error {
	url := fmt.Sprintf("%s/api/%s/functions/%s", c.BaseURL, org, neturl.PathEscape(functionName))

	payload := c.buildFunctionPayload(function)

	jsonData, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal function payload: %w", err)
	}

	c.Log.V(1).Info("Updating function", "url", url, "functionName", functionName)
	c.Log.V(2).Info("Function payload", "payload", string(jsonData))

	req, err := http.NewRequestWithContext(ctx, "PUT", url, bytes.NewBuffer(jsonData))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		return apiErrorf(resp.StatusCode, "failed to update function: status %d, body: %s", resp.StatusCode, string(body))
	}

	c.Log.Info("Function updated successfully", "functionName", functionName)
	return nil
}

// DeleteFunction deletes a function from OpenObserve
func (c *Client) DeleteFunction(ctx context.Context, org, functionName string) error {
	return c.DeleteFunctionWithForce(ctx, org, functionName, false)
}

// DeleteFunctionWithForce deletes a function from OpenObserve with optional force flag
func (c *Client) DeleteFunctionWithForce(ctx context.Context, org, functionName string, force bool) error {
	url := fmt.Sprintf("%s/api/%s/functions/%s?force=%v", c.BaseURL, org, neturl.PathEscape(functionName), force)

	c.Log.V(1).Info("Deleting function", "url", url, "functionName", functionName, "force", force)

	req, err := http.NewRequestWithContext(ctx, "DELETE", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		body, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		// Parse error response to provide better error messages
		if resp.StatusCode == http.StatusConflict {
			return apiErrorf(resp.StatusCode, "function has dependencies: status %d, body: %s", resp.StatusCode, string(body))
		} else if resp.StatusCode == http.StatusBadRequest && strings.Contains(string(body), "associated with streams") {
			return apiErrorf(resp.StatusCode, "function is associated with streams: status %d, body: %s", resp.StatusCode, string(body))
		}
		return apiErrorf(resp.StatusCode, "failed to delete function: status %d, body: %s", resp.StatusCode, string(body))
	}

	c.Log.Info("Function deleted successfully", "functionName", functionName, "force", force)
	return nil
}

// GetFunctionDependencies retrieves function dependencies from OpenObserve
func (c *Client) GetFunctionDependencies(ctx context.Context, org, functionName string) ([]o2operator.FunctionDependency, error) {
	url := fmt.Sprintf("%s/api/%s/functions/%s", c.BaseURL, org, neturl.PathEscape(functionName))

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "failed to get function dependencies: status %d, body: %s", resp.StatusCode, string(body))
	}

	var depResp FunctionDependencyResponse
	if err := json.NewDecoder(resp.Body).Decode(&depResp); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return depResp.List, nil
}

// ErrFunctionTestUnavailable marks a server that blocks the function test API, as OpenObserve Cloud does.
var ErrFunctionTestUnavailable = errors.New("the server does not allow function test runs")

// TestFunction tests a VRL function with provided events
func (c *Client) TestFunction(ctx context.Context, org, functionCode string, events []interface{}) (string, error) {
	return c.TestFunctionWithType(ctx, org, functionCode, 0, events)
}

// TestFunctionWithType tests a function of the given trans_type (0 VRL, 1 JavaScript)
func (c *Client) TestFunctionWithType(ctx context.Context, org, functionCode string, transType int32, events []interface{}) (string, error) {
	url := fmt.Sprintf("%s/api/%s/functions/test", c.BaseURL, org)

	testReq := FunctionTestRequest{
		Events:    events,
		Function:  functionCode,
		TransType: transType,
	}

	jsonData, err := json.Marshal(testReq)
	if err != nil {
		return "", fmt.Errorf("failed to marshal test request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(jsonData))
	if err != nil {
		return "", fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return "", fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	body, readErr := readReply(resp)
	if readErr != nil {
		return "", fmt.Errorf("failed to read response: %w", readErr)
	}

	if resp.StatusCode == http.StatusForbidden && strings.Contains(string(body), "Access to this endpoint is blocked") {
		return "", fmt.Errorf("%w: status %d, body: %s", ErrFunctionTestUnavailable, resp.StatusCode, string(body))
	}
	if resp.StatusCode != http.StatusOK {
		return "", apiErrorf(resp.StatusCode, "function test failed: status %d, body: %s", resp.StatusCode, string(body))
	}

	var testResp FunctionTestResponse
	if err := json.Unmarshal(body, &testResp); err != nil {
		return "", fmt.Errorf("failed to decode test response: %w", err)
	}

	// Format test results for display
	resultStr := fmt.Sprintf("Test passed with %d events processed successfully", len(testResp.Results))
	for i, result := range testResp.Results {
		if result.Message != "" {
			resultStr += fmt.Sprintf("\nEvent %d: %s", i+1, result.Message)
		}
	}

	return resultStr, nil
}

// buildFunctionPayload builds the API payload from a Kubernetes function resource
func (c *Client) buildFunctionPayload(function *o2operator.OpenObserveFunction) FunctionPayload {
	payload := FunctionPayload{
		Name:      function.Spec.Name,
		Function:  function.Spec.Function,
		NumArgs:   function.Spec.NumArgs,
		Params:    function.Spec.Params,
		TransType: function.Spec.TransType,
	}

	return payload
}

// AlertTemplate represents an OpenObserve alert template
type AlertTemplate struct {
	Name      string `json:"name"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Type      string `json:"type"`
	IsDefault bool   `json:"isDefault"`
	// Kind is custom or content; left out, the server picks custom on create and keeps the stored kind on update
	Kind *string `json:"kind,omitempty"`
}

// AlertTemplateResponse represents the API response for alert templates
type AlertTemplateResponse struct {
	Message string `json:"message,omitempty"`
	Code    int    `json:"code,omitempty"`
}

// AlertTemplateListResponse represents the list alert templates API response
type AlertTemplateListResponse struct {
	Templates []AlertTemplate `json:"list"`
}

// CreateTemplateRaw posts a raw JSON template payload directly to the API.
func (c *Client) CreateTemplateRaw(ctx context.Context, org string, rawJSON []byte) error {
	url := fmt.Sprintf("%s/api/%s/alerts/templates", c.BaseURL, org)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(rawJSON))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()
	body, readErr := readReply(resp)
	if readErr != nil {
		return readErr
	}
	if resp.StatusCode >= 400 {
		return apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(body))
	}
	return nil
}

// CreateDestinationRaw posts a raw JSON destination payload directly to the API.
func (c *Client) CreateDestinationRaw(ctx context.Context, org string, rawJSON []byte) error {
	url := fmt.Sprintf("%s/api/%s/alerts/destinations", c.BaseURL, org)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(rawJSON))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()
	body, readErr := readReply(resp)
	if readErr != nil {
		return readErr
	}
	if resp.StatusCode >= 400 {
		return apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(body))
	}
	return nil
}

// CreatePipelineRaw posts a raw JSON pipeline payload directly to the API.
func (c *Client) CreatePipelineRaw(ctx context.Context, org string, rawJSON []byte) error {
	url := fmt.Sprintf("%s/api/%s/pipelines", c.BaseURL, org)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(rawJSON))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()
	body, readErr := readReply(resp)
	if readErr != nil {
		return readErr
	}
	if resp.StatusCode >= 400 {
		return apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(body))
	}
	return nil
}

// CreateFunctionRaw posts a raw JSON function payload directly to the API.
func (c *Client) CreateFunctionRaw(ctx context.Context, org string, rawJSON []byte) error {
	url := fmt.Sprintf("%s/api/%s/functions", c.BaseURL, org)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(rawJSON))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()
	body, readErr := readReply(resp)
	if readErr != nil {
		return readErr
	}
	if resp.StatusCode >= 400 {
		return apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(body))
	}
	return nil
}

// CreateAlertTemplate creates a new alert template in OpenObserve
func (c *Client) CreateAlertTemplate(ctx context.Context, org string, alertTemplate *o2operator.OpenObserveAlertTemplate) (*AlertTemplateResponse, error) {
	// OpenObserve API: POST /api/{org_id}/alerts/templates
	url := fmt.Sprintf("%s/api/%s/alerts/templates", c.BaseURL, org)

	payload := AlertTemplate{
		Name:      alertTemplate.Spec.Name,
		Title:     alertTemplate.Spec.Title,
		Body:      alertTemplate.Spec.Body,
		Type:      alertTemplate.Spec.Type,
		IsDefault: alertTemplate.Spec.IsDefault,
		Kind:      alertTemplate.Spec.Kind,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal alert template: %w", err)
	}

	c.Log.V(1).Info("Creating alert template", "url", url, "payload", string(body))

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	respBody, readErr := readReply(resp)
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response: %w", readErr)
	}

	if resp.StatusCode >= 400 {
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var templateResp AlertTemplateResponse
	if err := json.Unmarshal(respBody, &templateResp); err != nil {
		// Try to parse as simple response
		return &AlertTemplateResponse{Message: "Alert template created successfully"}, nil
	}

	return &templateResp, nil
}

// UpdateAlertTemplate updates an existing alert template in OpenObserve
func (c *Client) UpdateAlertTemplate(ctx context.Context, org, templateName string, alertTemplate *o2operator.OpenObserveAlertTemplate) error {
	// OpenObserve API: PUT /api/{org_id}/alerts/templates/{template_name}
	url := fmt.Sprintf("%s/api/%s/alerts/templates/%s", c.BaseURL, org, neturl.PathEscape(templateName))

	payload := AlertTemplate{
		Name:      alertTemplate.Spec.Name,
		Title:     alertTemplate.Spec.Title,
		Body:      alertTemplate.Spec.Body,
		Type:      alertTemplate.Spec.Type,
		IsDefault: alertTemplate.Spec.IsDefault,
		Kind:      alertTemplate.Spec.Kind,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal alert template: %w", err)
	}

	c.Log.V(1).Info("Updating alert template", "url", url, "payload", string(body))

	req, err := http.NewRequestWithContext(ctx, "PUT", url, bytes.NewBuffer(body))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		return apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	return nil
}

// DeleteAlertTemplate deletes an alert template from OpenObserve
func (c *Client) DeleteAlertTemplate(ctx context.Context, org, templateName string) error {
	// OpenObserve API: DELETE /api/{org_id}/alerts/templates/{template_name}
	url := fmt.Sprintf("%s/api/%s/alerts/templates/%s", c.BaseURL, org, neturl.PathEscape(templateName))

	req, err := http.NewRequestWithContext(ctx, "DELETE", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 && resp.StatusCode != 404 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		return apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	return nil
}

// GetAlertTemplateByName gets an alert template by name
func (c *Client) GetAlertTemplateByName(ctx context.Context, org, templateName string) (*AlertTemplate, error) {
	// OpenObserve API: GET /api/{org_id}/alerts/templates/{template_name}
	url := fmt.Sprintf("%s/api/%s/alerts/templates/%s", c.BaseURL, org, neturl.PathEscape(templateName))

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == 404 {
		return nil, nil // Template not found
	}

	if resp.StatusCode >= 400 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var template AlertTemplate
	if err := json.NewDecoder(resp.Body).Decode(&template); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return &template, nil
}

// ListAlertTemplates lists all alert templates in an organization
func (c *Client) ListAlertTemplates(ctx context.Context, org string) ([]AlertTemplate, error) {
	// OpenObserve API: GET /api/{org_id}/alerts/templates
	url := fmt.Sprintf("%s/api/%s/alerts/templates", c.BaseURL, org)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		respBody, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var templates []AlertTemplate
	if err := json.NewDecoder(resp.Body).Decode(&templates); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return templates, nil
}

// IsNotFoundError checks if an error represents a 404 not found; a status page or domain 404 counts only once a list confirmed it.
func IsNotFoundError(err error) bool {
	var cut *ReplyReadError
	if err == nil || errors.As(err, &cut) {
		return false
	}
	var statusErr *StatusPageAPIError
	if errors.As(err, &statusErr) {
		return statusErr.Missing
	}
	// A typed reply is classified by its status, so a 503 whose text quotes a 404 is not absence.
	if code := HTTPStatus(err); code != 0 {
		return code == http.StatusNotFound
	}
	return strings.Contains(err.Error(), "(status 404)")
}

// IsFunctionInUse reports the server's refusal to delete a function that streams still use.
func IsFunctionInUse(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Code == http.StatusBadRequest && strings.HasPrefix(apiErr.msg, "function is associated with streams")
}

// IsConflictError checks if error is a 409 conflict error
func IsConflictError(err error) bool {
	var cut *ReplyReadError
	if err == nil || errors.As(err, &cut) {
		return false
	}
	// A typed temporary reply is never a conflict, whatever its text quotes; other refusals may word an in-use answer.
	switch code := HTTPStatus(err); {
	case code == http.StatusConflict:
		return true
	case code == http.StatusTooManyRequests || code >= 500:
		return false
	}
	errStr := err.Error()
	return strings.Contains(errStr, "(status 409)") ||
		strings.Contains(errStr, "is currently in use") ||
		strings.Contains(errStr, "is in use for")
}

// Destination represents an OpenObserve destination
type Destination struct {
	Name                string            `json:"name"`
	Type                string            `json:"type"`
	DestinationTypeName string            `json:"destination_type_name,omitempty"`
	URL                 string            `json:"url,omitempty"`
	Method              string            `json:"method,omitempty"`
	Headers             map[string]string `json:"headers,omitempty"`
	Metadata            map[string]string `json:"metadata,omitempty"`
	SkipTLSVerify       bool              `json:"skip_tls_verify,omitempty"`
	OutputFormat        interface{}       `json:"output_format,omitempty"`
	Emails              []string          `json:"emails,omitempty"`
	Template            string            `json:"template,omitempty"`
	ActionID            string            `json:"action_id,omitempty"`
	AWSRegion           string            `json:"aws_region,omitempty"`
	SNSTopicArn         string            `json:"sns_topic_arn,omitempty"`
}

// DestinationResponse represents the API response for destinations
type DestinationResponse struct {
	Message string `json:"message,omitempty"`
	Code    int    `json:"code,omitempty"`
}

// CreateDestination creates a new destination in OpenObserve
func (c *Client) CreateDestination(ctx context.Context, org string, destination *o2operator.OpenObserveDestination) error {
	if err := unresolvedHeadersFrom(destination); err != nil {
		return err
	}
	jsonData, err := json.Marshal(destinationBody(destination, nil))
	if err != nil {
		return fmt.Errorf("failed to marshal destination request: %w", err)
	}

	c.Log.V(1).Info("Creating destination", "destination", destination.Spec.Name, "type", destination.Spec.Type)

	url := fmt.Sprintf("%s/api/%s/alerts/destinations", c.BaseURL, org)
	if destination.Spec.DestinationTypeName != "" {
		url += "?module=pipeline"
	}

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(jsonData))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		body, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		return destinationEdition(destination, apiErrorf(resp.StatusCode, "failed to create destination: %s (status %d)", string(body),
			resp.StatusCode), resp.StatusCode, body)
	}

	return nil
}

// UpdateDestination replaces a destination, re-sending the server's values for fields the spec leaves unset
func (c *Client) UpdateDestination(ctx context.Context, org, destinationName string, destination *o2operator.OpenObserveDestination) error {
	if err := unresolvedHeadersFrom(destination); err != nil {
		return err
	}
	// The PUT replaces the whole destination, so a UI-chosen format or prebuilt type is read back first.
	current, err := c.GetDestinationByName(ctx, org, destinationName)
	if err != nil {
		return fmt.Errorf("failed to read destination before update: %w", err)
	}
	if err := CheckDestinationRead(destinationName, current); err != nil {
		return err
	}
	jsonData, err := json.Marshal(destinationBody(destination, current))
	if err != nil {
		return fmt.Errorf("failed to marshal destination request: %w", err)
	}

	url := fmt.Sprintf("%s/api/%s/alerts/destinations/%s", c.BaseURL, org, neturl.PathEscape(destinationName))
	if destination.Spec.DestinationTypeName != "" {
		url += "?module=pipeline"
	}

	req, err := http.NewRequestWithContext(ctx, "PUT", url, bytes.NewBuffer(jsonData))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		return destinationEdition(destination, apiErrorf(resp.StatusCode, "failed to update destination: %s (status %d)", string(body),
			resp.StatusCode), resp.StatusCode, body)
	}

	return nil
}

// unresolvedHeadersFrom refuses a destination whose headersFrom was not moved into headers; the body has no place for references.
func unresolvedHeadersFrom(destination *o2operator.OpenObserveDestination) error {
	if len(destination.Spec.HeadersFrom) == 0 {
		return nil
	}
	return fmt.Errorf("destination %s: spec.headersFrom must be resolved into spec.headers before it is sent; nothing was sent", destination.Spec.Name)
}

// destinationEdition is err as EnterpriseRequired when the edition refuses the destination, as open source refuses pipeline ones.
func destinationEdition(destination *o2operator.OpenObserveDestination, err error, code int, body []byte) error {
	if !editionRefusal(code, string(body)) {
		return err
	}
	feature := "Pipeline destinations"
	if destination.IsAlertDestination() {
		feature = fmt.Sprintf("Alert destinations of type %q", destination.Spec.Type)
	}
	return &EnterpriseRequiredError{Feature: feature, Err: err}
}

// destinationBody builds the create/update body; current, when set, supplies values the spec leaves unset
func destinationBody(destination *o2operator.OpenObserveDestination, current *Destination) map[string]interface{} {
	spec := destination.Spec
	method := spec.Method
	if method == "" {
		method = "post"
	}
	body := map[string]interface{}{
		"name": spec.Name,
		"type": spec.Type,
	}

	if destination.IsAlertDestination() {
		body["template"] = spec.Template
		switch spec.Type {
		case "email":
			emails := spec.Emails
			if emails == nil {
				emails = []string{}
			}
			body["emails"] = emails
		case "sns":
			body["sns_topic_arn"] = spec.SNSTopicArn
			body["aws_region"] = spec.AWSRegion
		default:
			body["url"] = spec.URL
			body["method"] = method
			body["skip_tls_verify"] = spec.SkipTLSVerify
			body["headers"] = nonNilHeaders(spec.Headers)
			if spec.ActionID != "" {
				body["action_id"] = spec.ActionID
			}
		}
	} else {
		body["destination_type_name"] = spec.DestinationTypeName
		body["url"] = spec.URL
		body["method"] = method
		body["skip_tls_verify"] = spec.SkipTLSVerify
		body["headers"] = nonNilHeaders(spec.Headers)
	}

	switch {
	case spec.OutputFormat != nil:
		body["output_format"] = spec.OutputFormat
	case current != nil && current.OutputFormat != nil:
		body["output_format"] = current.OutputFormat
	case !destination.IsAlertDestination() || spec.Type == "http":
		body["output_format"] = "json"
	}

	switch {
	case len(spec.Metadata) > 0:
		body["metadata"] = spec.Metadata
	case current != nil && len(current.Metadata) > 0:
		body["metadata"] = current.Metadata
	}

	// A prebuilt alert destination keeps its type name; dropping it would leave it half converted.
	if destination.IsAlertDestination() && current != nil && current.DestinationTypeName != "" {
		body["destination_type_name"] = current.DestinationTypeName
	}
	return body
}

// nonNilHeaders returns headers, or an empty map so the field serialises as {}
func nonNilHeaders(headers map[string]string) map[string]string {
	if headers == nil {
		return map[string]string{}
	}
	return headers
}

// DeleteDestination deletes a destination from OpenObserve
func (c *Client) DeleteDestination(ctx context.Context, org, destinationName string) error {
	url := fmt.Sprintf("%s/api/%s/alerts/destinations/%s", c.BaseURL, org, neturl.PathEscape(destinationName))

	req, err := http.NewRequestWithContext(ctx, "DELETE", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	// Check response
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		body, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		// Check for conflict error (destination in use)
		if resp.StatusCode == http.StatusConflict {
			return apiErrorf(resp.StatusCode, "destination is currently in use: %s (status %d)", string(body), resp.StatusCode)
		}
		return apiErrorf(resp.StatusCode, "failed to delete destination: %s (status %d)", string(body), resp.StatusCode)
	}

	return nil
}

// GetDestinationByName retrieves a destination by name from OpenObserve
func (c *Client) GetDestinationByName(ctx context.Context, org, destinationName string) (*Destination, error) {
	url := fmt.Sprintf("%s/api/%s/alerts/destinations/%s", c.BaseURL, org, neturl.PathEscape(destinationName))

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, apiErrorf(resp.StatusCode, "destination not found (status 404)")
	}

	if resp.StatusCode != http.StatusOK {
		body, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "failed to get destination: %s (status %d)", string(body), resp.StatusCode)
	}

	// Parse response
	var destination Destination
	if err := json.NewDecoder(resp.Body).Decode(&destination); err != nil {
		return nil, fmt.Errorf("failed to decode destination response: %w", err)
	}

	return &destination, nil
}

// ListDestinationsWithContext retrieves all destinations from OpenObserve with context
func (c *Client) ListDestinationsWithContext(ctx context.Context, org string) ([]Destination, error) {
	url := fmt.Sprintf("%s/api/%s/alerts/destinations", c.BaseURL, org)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "failed to list destinations: %s (status %d)", string(body), resp.StatusCode)
	}

	// Parse response
	var destinations []Destination
	if err := json.NewDecoder(resp.Body).Decode(&destinations); err != nil {
		return nil, fmt.Errorf("failed to decode destinations response: %w", err)
	}

	return destinations, nil
}

// CheckAlertTemplateExists checks if an alert template exists
func (c *Client) CheckAlertTemplateExists(ctx context.Context, org, templateName string) (bool, error) {
	template, err := c.GetAlertTemplateByName(ctx, org, templateName)
	if err != nil {
		if IsNotFoundError(err) {
			return false, nil
		}
		return false, err
	}
	return template != nil, nil
}

// Dashboard API types

// DashboardResponse represents the response from dashboard API operations
type DashboardResponse struct {
	DashboardID string `json:"dashboard_id"`
	Title       string `json:"title"`
	Hash        string `json:"hash,omitempty"`
}

// DashboardListItem represents a dashboard in the list response
type DashboardListItem struct {
	DashboardID string `json:"dashboard_id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	FolderID    string `json:"folder_id"`
	Owner       string `json:"owner"`
	Created     string `json:"created"`
	Hash        string `json:"hash,omitempty"`
}

// DashboardListResponse represents the list of dashboards
type DashboardListResponse struct {
	Dashboards []DashboardListItem `json:"dashboards"`
}

// CreateDashboardRaw posts a raw JSON dashboard payload directly to the API.
func (c *Client) CreateDashboardRaw(ctx context.Context, org, folderID string, rawJSON []byte) (*DashboardResponse, error) {
	if folderID == "" {
		folderID = "default"
	}
	url := fmt.Sprintf("%s/api/%s/dashboards", c.BaseURL, org)
	if folderID != "default" {
		url = fmt.Sprintf("%s?folder=%s", url, folderID)
	}

	c.Log.V(1).Info("Creating dashboard (raw)", "url", url)

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(rawJSON))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	respBody, readErr := readReply(resp)
	if readErr != nil {
		return nil, fmt.Errorf("failed to read response: %w", readErr)
	}
	if resp.StatusCode >= 400 {
		return nil, apiErrorf(resp.StatusCode, "API error (status %d): %s", resp.StatusCode, string(respBody))
	}

	created, err := decodeDashboardEnvelope(respBody)
	if err != nil {
		return &DashboardResponse{}, nil
	}
	return &DashboardResponse{DashboardID: created.DashboardID, Title: created.Title, Hash: created.Hash}, nil
}

// CreateDashboard creates a new dashboard in OpenObserve
func (c *Client) CreateDashboard(ctx context.Context, org, folderID string, dashboard *o2operator.OpenObserveDashboard) (*DashboardResponse, error) {
	// Parse the dashboard raw data
	var dashboardData map[string]interface{}
	if err := json.Unmarshal(dashboard.Spec.Dashboard.Raw, &dashboardData); err != nil {
		return nil, fmt.Errorf("failed to parse dashboard data: %w", err)
	}

	// Don't set dashboardId - let OpenObserve generate it
	// Remove any dashboardId from the payload if present
	delete(dashboardData, "dashboardId")

	// Set the title from spec
	dashboardData["title"] = dashboard.Spec.Title
	if dashboard.Spec.Description != "" {
		dashboardData["description"] = dashboard.Spec.Description
	}

	// Remove any existing folder_id to avoid conflicts
	delete(dashboardData, "folder_id")
	delete(dashboardData, "folderId")

	// Set the folder_id in the dashboard payload (always include it)
	dashboardData["folder_id"] = folderID
	c.Log.Info("Setting dashboard folder", "folder_id", folderID, "title", dashboard.Spec.Title)

	// Marshal the dashboard data
	payloadBytes, err := json.Marshal(dashboardData)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal dashboard: %w", err)
	}

	// Create the request URL - add folder as query parameter if not default
	url := fmt.Sprintf("%s/api/%s/dashboards", c.BaseURL, org)
	if folderID != "" && folderID != "default" {
		url = fmt.Sprintf("%s?folder=%s", url, folderID)
	}
	c.Log.Info("Creating dashboard", "url", url, "folderID", folderID, "org", org)

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(payloadBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		body, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "failed to create dashboard: %s (status %d)", string(body), resp.StatusCode)
	}

	// Read the response body
	body, err := readReply(resp)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	c.Log.V(2).Info("Dashboard create response", "body", string(body))

	created, err := decodeDashboardEnvelope(body)
	if err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}
	result := DashboardResponse{DashboardID: created.DashboardID, Title: created.Title, Hash: created.Hash}
	if result.DashboardID == "" {
		// Titles are not unique, so this lookup is only a fallback for servers that return no body.
		byTitle, err := c.GetDashboardByTitle(ctx, org, folderID, dashboard.Spec.Title)
		if err != nil {
			return nil, fmt.Errorf("dashboard created but failed to retrieve ID: %w", err)
		}
		if byTitle == nil {
			return nil, fmt.Errorf("dashboard created but not found when fetching by title '%s'", dashboard.Spec.Title)
		}
		result.DashboardID, result.Hash = byTitle.DashboardID, byTitle.Hash
	}

	c.Log.Info("Dashboard created successfully", "dashboardId", result.DashboardID, "title", dashboard.Spec.Title)
	return &result, nil
}

// UpdateDashboard updates an existing dashboard in OpenObserve
func (c *Client) UpdateDashboard(ctx context.Context, org, dashboardID, folderID, hash string, dashboard *o2operator.OpenObserveDashboard) error {
	// Parse the dashboard raw data
	var dashboardData map[string]interface{}
	if err := json.Unmarshal(dashboard.Spec.Dashboard.Raw, &dashboardData); err != nil {
		return fmt.Errorf("failed to parse dashboard data: %w", err)
	}

	// Set the title and dashboardId (use the dashboardID parameter passed in)
	dashboardData["title"] = dashboard.Spec.Title
	dashboardData["dashboardId"] = dashboardID // Use the ID from parameter (should be deterministic)
	if dashboard.Spec.Description != "" {
		dashboardData["description"] = dashboard.Spec.Description
	}

	// Remove any existing folder_id to avoid conflicts
	delete(dashboardData, "folder_id")
	delete(dashboardData, "folderId")

	// Set the folder_id in the dashboard payload (always include it)
	dashboardData["folder_id"] = folderID
	c.Log.Info("Updating dashboard folder", "folder_id", folderID, "dashboardID", dashboardID, "title", dashboard.Spec.Title)

	// Marshal the dashboard data
	payloadBytes, err := json.Marshal(dashboardData)
	if err != nil {
		return fmt.Errorf("failed to marshal dashboard: %w", err)
	}

	// Create the request URL - add folder as query parameter if not default
	url := fmt.Sprintf("%s/api/%s/dashboards/%s", c.BaseURL, org, dashboardID)
	if folderID != "" && folderID != "default" {
		url = fmt.Sprintf("%s?folder=%s", url, folderID)
	}
	// Add hash for optimistic locking
	if hash != "" {
		if folderID != "" && folderID != "default" {
			url = fmt.Sprintf("%s&hash=%s", url, hash)
		} else {
			url = fmt.Sprintf("%s?hash=%s", url, hash)
		}
	}
	c.Log.Info("Updating dashboard", "url", url, "folderID", folderID)

	req, err := http.NewRequestWithContext(ctx, "PUT", url, bytes.NewBuffer(payloadBytes))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		return apiErrorf(resp.StatusCode, "failed to update dashboard: %s (status %d)", string(body), resp.StatusCode)
	}

	c.Log.V(1).Info("Dashboard updated successfully", "dashboardId", dashboardID)
	return nil
}

// DeleteDashboard deletes a dashboard from OpenObserve
func (c *Client) DeleteDashboard(ctx context.Context, org, dashboardID, folderID string) error {
	// Build URL with folder parameter
	url := fmt.Sprintf("%s/api/%s/dashboards/%s?folder=%s", c.BaseURL, org, dashboardID, folderID)
	c.Log.Info("Deleting dashboard", "url", url, "dashboardID", dashboardID, "folderID", folderID)

	req, err := http.NewRequestWithContext(ctx, "DELETE", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	// 404 means already deleted, which is fine
	if resp.StatusCode == http.StatusNotFound {
		c.Log.V(1).Info("Dashboard already deleted or not found", "dashboardId", dashboardID)
		return nil
	}

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		body, readErr := readReply(resp)
		if readErr != nil {
			return readErr
		}
		// Check for conflict error (dashboard in use)
		if resp.StatusCode == http.StatusConflict {
			return apiErrorf(resp.StatusCode, "dashboard is currently in use: %s (status %d)", string(body), resp.StatusCode)
		}
		return apiErrorf(resp.StatusCode, "failed to delete dashboard: %s (status %d)", string(body), resp.StatusCode)
	}

	c.Log.V(1).Info("Dashboard deleted successfully", "dashboardId", dashboardID)
	return nil
}

// GetDashboard retrieves a dashboard by ID from OpenObserve
func (c *Client) GetDashboard(ctx context.Context, org, dashboardID string) (*DashboardListItem, error) {
	url := fmt.Sprintf("%s/api/%s/dashboards/%s", c.BaseURL, org, dashboardID)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	// Check if dashboard exists
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}

	if resp.StatusCode != http.StatusOK {
		body, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "failed to get dashboard: %s (status %d)", string(body), resp.StatusCode)
	}

	body, err := readReply(resp)
	if err != nil {
		return nil, fmt.Errorf("failed to read dashboard response: %w", err)
	}
	dashboard, err := decodeDashboardEnvelope(body)
	if err != nil {
		return nil, fmt.Errorf("failed to decode dashboard response: %w", err)
	}
	return dashboard, nil
}

// decodeDashboardEnvelope reads {v1..v8, version, hash} into a list item; FolderID is not in the envelope
func decodeDashboardEnvelope(body []byte) (*DashboardListItem, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, err
	}
	var version int
	if raw, ok := envelope["version"]; ok {
		_ = json.Unmarshal(raw, &version)
	}
	item := &DashboardListItem{}
	if raw, ok := envelope["hash"]; ok {
		_ = json.Unmarshal(raw, &item.Hash)
	}

	inner := body
	if raw, ok := envelope[fmt.Sprintf("v%d", version)]; ok && version > 0 && string(raw) != "null" {
		inner = raw
	}
	var fields struct {
		DashboardID  string `json:"dashboardId"`
		DashboardID1 string `json:"dashboard_id"`
		Title        string `json:"title"`
		Description  string `json:"description"`
		Owner        string `json:"owner"`
		FolderID     string `json:"folder_id"`
	}
	if err := json.Unmarshal(inner, &fields); err != nil {
		return nil, err
	}
	item.DashboardID = fields.DashboardID
	if item.DashboardID == "" {
		item.DashboardID = fields.DashboardID1
	}
	item.Title, item.Description, item.Owner, item.FolderID = fields.Title, fields.Description, fields.Owner, fields.FolderID
	return item, nil
}

// MoveDashboard moves a dashboard between folders, keeping its ID
func (c *Client) MoveDashboard(ctx context.Context, org, dashboardID, fromFolderID, toFolderID string) error {
	url := fmt.Sprintf("%s/api/%s/folders/dashboards/%s", c.BaseURL, org, neturl.PathEscape(dashboardID))
	body, err := json.Marshal(map[string]string{"from": fromFolderID, "to": toFolderID})
	if err != nil {
		return fmt.Errorf("failed to marshal move request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, "PUT", url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	_, err = c.send(ctx, req)
	return err
}

// FindDashboardFolder returns the folder holding dashboardID, trying knownFolderID first; "" if not found
func (c *Client) FindDashboardFolder(ctx context.Context, org, dashboardID, knownFolderID string) (string, error) {
	inFolder := func(folderID string) (bool, error) {
		list, err := c.ListDashboards(ctx, org, folderID)
		if err != nil {
			return false, err
		}
		for _, d := range list {
			if d.DashboardID == dashboardID {
				return true, nil
			}
		}
		return false, nil
	}
	searched := ""
	if knownFolderID != "" {
		ok, err := inFolder(knownFolderID)
		if ok {
			return knownFolderID, nil
		}
		if err == nil {
			searched = knownFolderID
		}
	}
	folders, err := c.ListFolders(ctx, org, "dashboards")
	if err != nil {
		return "", err
	}
	if !containsFolder(folders, "default") {
		folders = append(folders, FolderResponse{FolderID: "default"})
	}
	for _, f := range folders {
		if f.FolderID == searched {
			continue
		}
		ok, err := inFolder(f.FolderID)
		if err != nil {
			return "", err
		}
		if ok {
			return f.FolderID, nil
		}
	}
	return "", nil
}

// containsFolder reports whether folders includes folderID
func containsFolder(folders []FolderResponse, folderID string) bool {
	for _, f := range folders {
		if f.FolderID == folderID {
			return true
		}
	}
	return false
}

// GetDashboardByTitle retrieves a dashboard by title from OpenObserve
// This is used to check for existing dashboards with the same title in a folder
func (c *Client) GetDashboardByTitle(ctx context.Context, org, folderID, title string) (*DashboardListItem, error) {
	// Get all dashboards in the specific folder using folder parameter
	url := fmt.Sprintf("%s/api/%s/dashboards?folder=%s", c.BaseURL, org, folderID)

	c.Log.Info("Fetching dashboards to find by title", "url", url, "folderID", folderID, "title", title)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "failed to list dashboards: %s (status %d)", string(body), resp.StatusCode)
	}

	// Parse response - could be array or object with dashboards field
	body, err := readReply(resp)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	// Debug log only - too verbose for info level
	c.Log.V(2).Info("Dashboard list API response", "body", string(body))

	var dashboards []DashboardListItem

	// Try to unmarshal as array first
	if err := json.Unmarshal(body, &dashboards); err != nil {
		c.Log.V(1).Info("Not an array, trying as object with dashboards field", "parseError", err.Error())
		// Try as object with dashboards field
		var response DashboardListResponse
		if err := json.Unmarshal(body, &response); err != nil {
			c.Log.Error(err, "Failed to parse dashboard response as object")
			return nil, fmt.Errorf("failed to decode dashboards response: %w", err)
		}
		dashboards = response.Dashboards
		c.Log.V(1).Info("Parsed as object", "dashboardCount", len(dashboards))
	} else {
		c.Log.V(1).Info("Parsed as array", "dashboardCount", len(dashboards))
	}

	c.Log.Info("Retrieved dashboards list", "count", len(dashboards))

	// Log all dashboards for debugging
	for i, dash := range dashboards {
		c.Log.Info("Dashboard in list", "index", i, "title", dash.Title, "folderID", dash.FolderID, "dashboardID", dash.DashboardID)
	}

	// Find dashboard with matching title and folder
	for _, dashboard := range dashboards {
		if dashboard.Title == title && dashboard.FolderID == folderID {
			c.Log.Info("Found matching dashboard", "dashboardID", dashboard.DashboardID, "title", title, "folderID", folderID)
			return &dashboard, nil
		}
	}

	c.Log.Info("No matching dashboard found", "title", title, "folderID", folderID, "searchedCount", len(dashboards))
	return nil, nil
}

// GetDashboardsByTitle retrieves ALL dashboards with matching title from a folder
// Used for deletion to clean up any duplicates
func (c *Client) GetDashboardsByTitle(ctx context.Context, org, folderID, title string) ([]DashboardListItem, error) {
	// Get all dashboards in the specific folder using folder parameter
	url := fmt.Sprintf("%s/api/%s/dashboards?folder=%s", c.BaseURL, org, folderID)

	c.Log.Info("Fetching all dashboards with title", "url", url, "folderID", folderID, "title", title)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "failed to list dashboards: %s (status %d)", string(body), resp.StatusCode)
	}

	// Parse response
	body, err := readReply(resp)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	var dashboards []DashboardListItem

	// Try to unmarshal as array first
	if err := json.Unmarshal(body, &dashboards); err != nil {
		// Try as object with dashboards field
		var response DashboardListResponse
		if err := json.Unmarshal(body, &response); err != nil {
			return nil, fmt.Errorf("failed to decode dashboards response: %w", err)
		}
		dashboards = response.Dashboards
	}

	// Find ALL dashboards with matching title and folder
	var matches []DashboardListItem
	for _, dashboard := range dashboards {
		if dashboard.Title == title && dashboard.FolderID == folderID {
			matches = append(matches, dashboard)
		}
	}

	c.Log.Info("Found matching dashboards", "title", title, "folderID", folderID, "count", len(matches))
	return matches, nil
}

// ListDashboards retrieves ALL dashboards from a folder (no title filter)
func (c *Client) ListDashboards(ctx context.Context, org, folderID string) ([]DashboardListItem, error) {
	// Get all dashboards in the specific folder using folder parameter
	url := fmt.Sprintf("%s/api/%s/dashboards?folder=%s", c.BaseURL, org, folderID)

	c.Log.V(1).Info("Listing all dashboards in folder", "url", url, "folderID", folderID)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, readErr := readReply(resp)
		if readErr != nil {
			return nil, readErr
		}
		return nil, apiErrorf(resp.StatusCode, "failed to list dashboards: %s (status %d)", string(body), resp.StatusCode)
	}

	// Parse response
	body, err := readReply(resp)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	var dashboards []DashboardListItem

	// Try to unmarshal as array first
	if err := json.Unmarshal(body, &dashboards); err != nil {
		// Try as object with dashboards field
		var response DashboardListResponse
		if err := json.Unmarshal(body, &response); err != nil {
			return nil, fmt.Errorf("failed to decode dashboards response: %w", err)
		}
		dashboards = response.Dashboards
	}

	c.Log.Info("Retrieved all dashboards", "count", len(dashboards))
	return dashboards, nil
}
