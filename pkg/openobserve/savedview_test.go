package openobserve

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
)

func TestSaveSavedViewSendsTheTypeOnlyOnCreate(t *testing.T) {
	c, calls := streamServer(t, map[string]http.HandlerFunc{
		"POST /api/default/savedviews":   reply(200, `{"org_id":"default","view_id":"V1","view_name":"Errors"}`),
		"PUT /api/default/savedviews/V1": reply(200, `{"view_id":"V1"}`),
	})
	data := json.RawMessage(`{"query":"level = 'error'"}`)
	id, err := c.SaveSavedView(context.Background(), "default", "", "traces", "Errors", data)
	if err != nil || id != "V1" {
		t.Fatalf("create: %q, %v", id, err)
	}
	if id, err = c.SaveSavedView(context.Background(), "default", "V1", "traces", "Errors 2", data); err != nil || id != "V1" {
		t.Fatalf("update: %q, %v", id, err)
	}
	want := []streamCall{
		{"POST", "/api/default/savedviews", "", `{"data":{"query":"level = 'error'"},"view_name":"Errors","view_type":"traces"}`},
		{"PUT", "/api/default/savedviews/V1", "", `{"data":{"query":"level = 'error'"},"view_name":"Errors 2"}`},
	}
	if !reflect.DeepEqual(*calls, want) {
		t.Fatalf("calls\n got %+v\nwant %+v", *calls, want)
	}
}

func TestSavedViewMissingAnswersReadAsAbsent(t *testing.T) {
	c, _ := streamServer(t, map[string]http.HandlerFunc{
		"GET /api/default/savedviews/OLD":    reply(400, `{"code":400,"message":"view OLD does not exist"}`),
		"DELETE /api/default/savedviews/OLD": reply(404, `{"code":404,"message":"Saved view not found"}`),
	})
	got, err := c.GetSavedView(context.Background(), "default", "OLD")
	if err != nil || got != nil {
		t.Fatalf("got %+v, %v; want nil, nil", got, err)
	}
	if err := c.DeleteSavedView(context.Background(), "default", "OLD"); err != nil {
		t.Fatalf("deleting a view that is gone must succeed, got %v", err)
	}
}

func TestFindSavedViewMatchesNameIgnoringCaseAndType(t *testing.T) {
	c, _ := streamServer(t, map[string]http.HandlerFunc{
		"GET /api/default/savedviews": reply(200, `{"views":[{"view_id":"T","view_name":"Errors","view_type":"traces"},
			{"view_id":"L","view_name":"ERRORS"}]}`),
	})
	got, err := c.FindSavedView(context.Background(), "default", "logs", "errors")
	if err != nil || got == nil || got.ViewID != "L" {
		t.Fatalf("a view without a type is a logs view; got %+v, %v", got, err)
	}
	if got, _ := c.FindSavedView(context.Background(), "default", "metrics_explorer", "errors"); got != nil {
		t.Fatalf("another type must not match, got %+v", got)
	}
}
