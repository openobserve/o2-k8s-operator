package openobserve

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// reportCall is one request the fake reports server received.
type reportCall struct {
	Method, Path, Query, Body string
}

// reportTestServer answers from fixed "METHOD /path" replies (404 "Report not found" otherwise) and records requests.
func reportTestServer(t *testing.T, replies map[string]string) (*Client, *[]reportCall) {
	t.Helper()
	var calls []reportCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, reportCall{r.Method, r.URL.Path, r.URL.RawQuery, string(body)})
		reply, ok := replies[r.Method+" "+r.URL.Path]
		if !ok {
			http.Error(w, `{"code":404,"message":"Report not found"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "u", "p", "", true), &calls
}

func TestListReportsOncePerReport(t *testing.T) {
	c, calls := reportTestServer(t, map[string]string{
		"GET /api/v2/default/reports": `[{"report_id":"R1","folder_id":"f","name":"daily","enabled":false},
			{"report_id":"R1","folder_id":"f","name":"daily"},{"report_id":"R2","folder_id":"f","name":"weekly","is_cached":true}]`,
	})
	got, err := c.ListReports(context.Background(), "default", "f")
	if err != nil || len(got) != 2 || got[0].ReportID != "R1" || got[1].ReportID != "R2" || !got[1].IsCached {
		t.Fatalf("got %+v, %v", got, err)
	}
	if (*calls)[0].Query != "folder=f" {
		t.Fatalf("the folder filter was not sent: %+v", *calls)
	}
}

func TestReportWritesAndMissingReport(t *testing.T) {
	c, calls := reportTestServer(t, map[string]string{
		"POST /api/v2/default/reports":      `{"code":200,"message":"Report saved"}`,
		"PUT /api/v2/default/reports/R1":    `{"code":200,"message":"Report updated"}`,
		"DELETE /api/v2/default/reports/R1": `{"code":200,"message":"Report deleted"}`,
	})
	ctx := context.Background()
	if err := c.CreateReportRaw(ctx, "default", "f", []byte(`{"name":"daily"}`)); err != nil {
		t.Fatal(err)
	}
	if err := c.UpdateReportRaw(ctx, "default", "R1", "g", []byte(`{"name":"daily"}`)); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteReport(ctx, "default", "R1"); err != nil {
		t.Fatal(err)
	}
	got, err := c.GetReportRaw(ctx, "default", "R9")
	if err != nil || got != nil {
		t.Fatalf("a missing report must read as nil, got %v, %v", got, err)
	}
	if err := c.DeleteReport(ctx, "default", "R9"); !IsReportNotFound(err) {
		t.Fatalf("deleting a missing report must be told apart, got %v", err)
	}
	want := []reportCall{
		{"POST", "/api/v2/default/reports", "folder=f", `{"name":"daily"}`},
		{"PUT", "/api/v2/default/reports/R1", "folder=g", `{"name":"daily"}`},
		{"DELETE", "/api/v2/default/reports/R1", "", ""},
		{"GET", "/api/v2/default/reports/R9", "", ""},
		{"DELETE", "/api/v2/default/reports/R9", "", ""},
	}
	if !reflect.DeepEqual(*calls, want) {
		t.Fatalf("calls\n got %+v\nwant %+v", *calls, want)
	}
}

func TestListStreamDetailsReadsSettingsWithoutSchema(t *testing.T) {
	c, calls := reportTestServer(t, map[string]string{
		"GET /api/default/streams": `{"list":[{"name":"app","stream_type":"logs","storage_type":"disk",
			"settings":{"full_text_search_keys":["message"],"data_retention":3}}],"total":1}`,
	})
	got, err := c.ListStreamDetails(context.Background(), "default", "logs")
	if err != nil || len(got) != 1 || got[0].Name != "app" || got[0].Settings.DataRetention != 3 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if (*calls)[0].Query != "fetchSchema=false&type=logs" {
		t.Fatalf("query = %q", (*calls)[0].Query)
	}
}
