package openobserve

import (
	"context"
	"strings"
	"testing"
)

func TestAlertCalibrationGetAndPut(t *testing.T) {
	c, f := orgKindServer(t, map[string]string{
		"GET /api/v2/acme/alert_calibration/config": `{"enabled":true,"frequency_minutes":1440,"window_minutes":43200}`,
		"PUT /api/v2/acme/alert_calibration/config": `{"enabled":false,"frequency_minutes":60,"window_minutes":10}`,
	})
	ctx := context.Background()
	got, err := c.GetAlertCalibrationConfig(ctx, "acme")
	if err != nil || *got != (AlertCalibrationConfig{true, 1440, 43200}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if err := c.PutAlertCalibrationConfig(ctx, "acme", AlertCalibrationConfig{false, 60, 10}); err != nil {
		t.Fatal(err)
	}
	put := f.all()[1]
	if put.Method != "PUT" || put.Body["enabled"] != false || put.Body["frequency_minutes"] != 60.0 || put.Body["window_minutes"] != 10.0 {
		t.Fatalf("put = %+v", put)
	}
}

func TestAlertCalibrationSwitchedOffIsFeatureDisabled(t *testing.T) {
	c, _ := orgKindServer(t, map[string]string{
		"GET /config": `{"build_type":"enterprise"}`,
		"GET /api/v2/default/alert_calibration/config": `404 {"code":404,"message":"Alert calibration is disabled"}`,
	})
	_, err := c.GetAlertCalibrationConfig(context.Background(), "default")
	if !IsFeatureDisabled(err) || !strings.Contains(err.Error(), "O2_ALERT_CALIBRATION_ENABLED is false") {
		t.Fatalf("err = %v", err)
	}
}

func TestAlertCalibrationOnOpenSourceIsEnterpriseRequired(t *testing.T) {
	c, _ := orgKindServer(t, map[string]string{"GET /config": `{"build_type":"opensource"}`})
	if _, err := c.GetAlertCalibrationConfig(context.Background(), "default"); !IsEnterpriseRequired(err) {
		t.Fatalf("err = %v", err)
	}
}
