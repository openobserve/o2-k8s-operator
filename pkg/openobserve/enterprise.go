package openobserve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"regexp"
	"strconv"
	"strings"
)

// apiErrorPattern reads the status and body out of the errors send and doRequest callers return.
var apiErrorPattern = regexp.MustCompile(`(?s)\(status (\d{3})\): ?(.*)$`)

// EnterpriseRequiredError is the answer of a server that does not have an Enterprise feature at all.
type EnterpriseRequiredError struct {
	Feature string
	Err     error
}

func (e *EnterpriseRequiredError) Error() string {
	return fmt.Sprintf("%s requires OpenObserve Enterprise; this server is the open source edition or an older release (%v)", e.Feature, e.Err)
}

func (e *EnterpriseRequiredError) Unwrap() error { return e.Err }

// FeatureDisabledError is the answer of an Enterprise server that runs with the feature switched off.
type FeatureDisabledError struct {
	Feature string
	Hint    string
	Err     error
}

func (e *FeatureDisabledError) Error() string {
	return fmt.Sprintf("%s is switched off on this OpenObserve server (%s): %v", e.Feature, e.Hint, e.Err)
}

func (e *FeatureDisabledError) Unwrap() error { return e.Err }

// IsEnterpriseRequired reports whether err says the server lacks an Enterprise feature.
func IsEnterpriseRequired(err error) bool {
	var e *EnterpriseRequiredError
	return errors.As(err, &e)
}

// IsFeatureDisabled reports whether err says the feature is switched off on the server.
func IsFeatureDisabled(err error) bool {
	var e *FeatureDisabledError
	return errors.As(err, &e)
}

// APIStatus returns the HTTP status and body an API error carries, or 0 when err is not one.
func APIStatus(err error) (int, string) {
	if err == nil {
		return 0, ""
	}
	var statusErr *StatusPageAPIError
	if errors.As(err, &statusErr) {
		return statusErr.Code, statusErr.Error()
	}
	m := apiErrorPattern.FindStringSubmatch(err.Error())
	if m == nil {
		return 0, ""
	}
	code, _ := strconv.Atoi(m[1])
	return code, m[2]
}

// enterpriseFeature classifies the errors of one Enterprise API.
type enterpriseFeature struct {
	name string
	// ownNotFound recognizes the 404 body the feature's handlers send for a missing object.
	ownNotFound func(body string) bool
	// disabled maps a 403 body marker to the server setting that switches the feature off.
	disabled map[string]string
	// required are 403 body markers, besides "not supported", of an edition without the feature.
	required []string
	// badRequest maps a 400 body marker to why the server has the feature switched off.
	badRequest map[string]string
	// missingRoute, when set, is the hint for a route the server does not serve, which then never means EnterpriseRequired.
	missingRoute string
}

// classify wraps err as EnterpriseRequired or FeatureDisabled when the server lacks the feature, else returns it.
func (c *Client) classify(ctx context.Context, f enterpriseFeature, err error) error {
	code, body := APIStatus(err)
	lower := strings.ToLower(body)
	switch {
	case code == 0:
		return err
	case code == http.StatusForbidden && (editionRefusal(code, lower) || containsAny(lower, f.required)):
		return &EnterpriseRequiredError{Feature: f.name, Err: err}
	case code == http.StatusBadRequest:
		for marker, hint := range f.badRequest {
			if strings.Contains(lower, marker) {
				return &FeatureDisabledError{Feature: f.name, Hint: hint, Err: err}
			}
		}
		return err
	case code == http.StatusForbidden:
		for marker, hint := range f.disabled {
			if strings.Contains(body, marker) {
				return &FeatureDisabledError{Feature: f.name, Hint: hint, Err: err}
			}
		}
		return err
	case code == http.StatusNotFound && f.ownNotFound != nil && f.ownNotFound(body):
		return err
	case code != http.StatusNotFound && code != http.StatusUnauthorized:
		return err
	case f.missingRoute != "" && code == http.StatusNotFound:
		return &FeatureDisabledError{Feature: f.name, Hint: f.missingRoute, Err: err}
	case f.missingRoute != "":
		return err
	}
	// An open source server has no such route and answers 404, or 401 from its catch-all; /config tells it apart.
	switch c.buildType(ctx) {
	case "opensource":
		return &EnterpriseRequiredError{Feature: f.name, Err: err}
	case "enterprise", "cloud":
		if code == http.StatusNotFound {
			return &FeatureDisabledError{Feature: f.name, Hint: "the server does not serve its API; it is switched off or older than the feature", Err: err}
		}
	}
	return err
}

// missingOr returns nil for a 404 that means the object is gone, and the classified error otherwise.
func (c *Client) missingOr(ctx context.Context, f enterpriseFeature, what string, err error) error {
	err = c.classify(ctx, f, err)
	switch {
	case IsEnterpriseRequired(err) || IsFeatureDisabled(err):
		return err
	case IsNotFoundError(err):
		return nil
	}
	return fmt.Errorf("failed to read %s: %w", what, err)
}

// buildType reads build_type from the public /config, or "" when it cannot be read.
func (c *Client) buildType(ctx context.Context) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/config", nil)
	if err != nil {
		return ""
	}
	resp, err := c.doRequest(ctx, req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return ""
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return ""
	}
	var info ConfigInfo
	if json.Unmarshal(raw, &info) != nil {
		return ""
	}
	return info.BuildType
}

// editionRefusal reports the 403 "Not supported in the open source version" an edition without a feature answers.
func editionRefusal(code int, body string) bool {
	return code == http.StatusForbidden && strings.Contains(strings.ToLower(body), "not supported")
}

// containsAny reports whether s contains one of the markers.
func containsAny(s string, markers []string) bool {
	for _, m := range markers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// jsonMessage returns the message of an OpenObserve JSON error body, or "" when the body is not one.
func jsonMessage(body string) string {
	var out struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(body), &out) != nil {
		return ""
	}
	return out.Message
}

// getJSON GETs url and decodes the body into out.
func (c *Client) getJSON(ctx context.Context, url string, out interface{}) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("failed to decode the response of %s: %w", req.URL.Path, err)
	}
	return nil
}

// sendNoBody sends a request without a body and returns the response body.
func (c *Client) sendNoBody(ctx context.Context, method, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	return c.send(ctx, req)
}

// orgURL is base/api/<org><rest>, or base/api/v2/<org><rest> when v2 is set.
func orgURL(base, org string, v2 bool, rest string) string {
	if v2 {
		return fmt.Sprintf("%s/api/v2/%s%s", base, neturl.PathEscape(org), rest)
	}
	return fmt.Sprintf("%s/api/%s%s", base, neturl.PathEscape(org), rest)
}
