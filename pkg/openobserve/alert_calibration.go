package openobserve

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// alertCalibrationFeature recognizes an Enterprise server running with O2_ALERT_CALIBRATION_ENABLED=false, which answers 404.
var alertCalibrationFeature = enterpriseFeature{
	name:     "Alert calibration",
	disabled: map[string]string{"Alert calibration is disabled": "O2_ALERT_CALIBRATION_ENABLED is false"},
}

// Alert calibration defaults the server creates an organization's config with.
const (
	AlertCalibrationDefaultEnabled   = true
	AlertCalibrationDefaultFrequency = 1440
	AlertCalibrationDefaultWindow    = 43200
)

// AlertCalibrationConfig is an organization's alert calibration config, as read and as written.
type AlertCalibrationConfig struct {
	Enabled          bool  `json:"enabled"`
	FrequencyMinutes int64 `json:"frequency_minutes"`
	WindowMinutes    int64 `json:"window_minutes"`
}

// GetAlertCalibrationConfig reads an organization's config; the server creates it with the defaults on the first read.
func (c *Client) GetAlertCalibrationConfig(ctx context.Context, org string) (*AlertCalibrationConfig, error) {
	var out AlertCalibrationConfig
	if err := c.getJSON(ctx, orgURL(c.BaseURL, org, true, "/alert_calibration/config"), &out); err != nil {
		return nil, fmt.Errorf("failed to read the alert calibration config: %w", c.classifyOff(ctx, alertCalibrationFeature, err))
	}
	return &out, nil
}

// PutAlertCalibrationConfig writes every field of an organization's config.
func (c *Client) PutAlertCalibrationConfig(ctx context.Context, org string, in AlertCalibrationConfig) error {
	if _, err := c.sendJSON(ctx, http.MethodPut, orgURL(c.BaseURL, org, true, "/alert_calibration/config"), in); err != nil {
		return fmt.Errorf("failed to write the alert calibration config: %w", c.classifyOff(ctx, alertCalibrationFeature, err))
	}
	return nil
}

// classifyOff reports FeatureDisabled for a body naming a switched-off setting whatever its status, then classifies as usual.
func (c *Client) classifyOff(ctx context.Context, f enterpriseFeature, err error) error {
	if code, body := APIStatus(err); code != 0 {
		for marker, hint := range f.disabled {
			if strings.Contains(strings.ToLower(body), strings.ToLower(marker)) {
				return &FeatureDisabledError{Feature: f.name, Hint: hint, Err: err}
			}
		}
	}
	return c.classify(ctx, f, err)
}
