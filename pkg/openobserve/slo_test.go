package openobserve

import (
	"testing"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func TestSLOFromSpecNeedsOneIndicator(t *testing.T) {
	spec := &o2operator.OpenObserveSLOSpec{Name: "s", Target: 99, WindowSecs: 604800}
	if _, err := SLOFromSpec(spec, "default", ""); err == nil {
		t.Fatal("an SLO without an indicator must be refused")
	}
	spec.SLI.Alert = &o2operator.SLOAlertIndicator{AlertRef: "a"}
	if _, err := SLOFromSpec(spec, "default", ""); err == nil {
		t.Fatal("an unresolved alert indicator must be refused")
	}
	got, err := SLOFromSpec(spec, "F1", "K1")
	if err != nil || got.SliType != "alert" || string(got.Config) != `{"alert_id":"K1"}` || got.SliceIntervalSecs != 300 || got.FolderID != "F1" {
		t.Fatalf("got %+v, %v", got, err)
	}
}
