package openobserve

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestObjectiveCallsNameTheFolderAndKeepRawBodies(t *testing.T) {
	c, calls := reportTestServer(t, map[string]string{
		"PUT /api/default/slos/s1/enable":       `{"code":200}`,
		"POST /api/default/slos/move":           `{"code":200}`,
		"GET /api/default/slos/s1/groups":       `{"list":[]}`,
		"POST /api/default/slos":                `{"code":200,"id":"s9"}`,
		"PUT /api/default/synthetics/y1/enable": `{"code":200}`,
		"POST /api/default/synthetics":          `{"id":"y9","name":"n"}`,
		"PUT /api/default/synthetics/y1":        `{"id":"y1"}`,
		"GET /api/default/synthetics/locations": `{"locations":[{"id":"l1","kind":"public","types":["http"],"status":"online"}]}`,
		"GET /api/v2/default/alerts":            `{"list":[{"alert_id":"a1","name":"x","alert_type":"composite","folder_id":"f"}]}`,
		"DELETE /api/default/synthetics/y1":     `{"code":200}`,
		"DELETE /api/default/slos/s1":           `{"code":200}`,
		"GET /api/default/synthetics":           `{"checks":[{"id":"y1","name":"n","folder_id":"f","type":"http"}],"total":1}`,
	})
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(c.SetSLOEnabled(ctx, "default", "s1", "", true))
	must(c.MoveSLOs(ctx, "default", "f1", "f2", []string{"s1"}))
	if _, err := c.SLOGroups(ctx, "default", "s1", "f1"); err != nil {
		t.Fatal(err)
	}
	if id, err := c.CreateSLORaw(ctx, "default", []byte(`{"name":"n","id_big":12345678901234567890}`)); err != nil || id != "s9" {
		t.Fatalf("create SLO: %q %v", id, err)
	}
	must(c.SetSyntheticEnabled(ctx, "default", "y1", "f", false))
	if id, err := c.CreateSyntheticRaw(ctx, "default", "f", []byte(`{"name":"n","big":12345678901234567890}`)); err != nil || id != "y9" {
		t.Fatalf("create synthetic: %q %v", id, err)
	}
	must(c.UpdateSyntheticRaw(ctx, "default", "y1", "", []byte(`{"name":"n","folder_id":""}`)))
	must(c.DeleteSyntheticStrict(ctx, "default", "y1", "f"))
	must(c.DeleteSLOStrict(ctx, "default", "s1", "f"))
	locs, err := c.ListSyntheticLocations(ctx, "default")
	if err != nil || len(locs) != 1 || locs[0].ID != "l1" {
		t.Fatalf("locations: %+v %v", locs, err)
	}
	alerts, err := c.ListTypedAlerts(ctx, "default", "")
	if err != nil || len(alerts) != 1 || alerts[0].AlertType != "composite" {
		t.Fatalf("typed alerts: %+v %v", alerts, err)
	}
	checks, err := c.ListSyntheticChecks(ctx, "default", "f")
	if err != nil || len(checks) != 1 {
		t.Fatalf("checks: %+v %v", checks, err)
	}
	var got []string
	for _, call := range *calls {
		got = append(got, fmt.Sprintf("%s %s?%s %s", call.Method, call.Path, call.Query, call.Body))
	}
	want := []string{
		"PUT /api/default/slos/s1/enable?value=true&folder=default ",
		`POST /api/default/slos/move?folder=f1 {"dst_folder_id":"f2","slo_ids":["s1"]}`,
		"GET /api/default/slos/s1/groups?folder=f1 ",
		`POST /api/default/slos? {"name":"n","id_big":12345678901234567890}`,
		`PUT /api/default/synthetics/y1/enable?folder=f {"enabled":false}`,
		`POST /api/default/synthetics?folder=f {"big":12345678901234567890,"folder_id":"f","name":"n"}`,
		`PUT /api/default/synthetics/y1?folder=default {"folder_id":"default","name":"n"}`,
		"DELETE /api/default/synthetics/y1?folder=f ",
		"DELETE /api/default/slos/s1?folder=f ",
		"GET /api/default/synthetics/locations? ",
		"GET /api/v2/default/alerts? ",
		"GET /api/default/synthetics?page=0&page_size=500&folder=f ",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("requests:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if err := c.DeleteSLOStrict(ctx, "default", "gone", "f"); err == nil || !IsNotFoundError(err) {
		t.Fatalf("a strict delete of a missing SLO must fail with 404, got %v", err)
	}
}

func TestCreatedIDNeedsAnID(t *testing.T) {
	if _, err := createdID(json.RawMessage(`{"code":200}`), "SLO"); err == nil {
		t.Fatal("a create answer without id must fail")
	}
}
