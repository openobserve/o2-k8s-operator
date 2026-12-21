package openobserve

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSyntheticsClientRequests(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		switch {
		case r.URL.Query().Get("page") == "0":
			fmt.Fprintf(w, `{"checks":[%s{"id":"S1","name":"n"}],"total":501}`, strings.Repeat(`{"id":"x","name":"other"},`, 499))
		case r.URL.Query().Get("page") == "1":
			fmt.Fprint(w, `{"checks":[{"id":"S2","name":"n"}],"total":501}`)
		case strings.HasSuffix(r.URL.Path, "/GONE"):
			http.Error(w, `{"code":404,"message":"check not found"}`, http.StatusNotFound)
		default:
			fmt.Fprint(w, `{}`)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "u", "p", "", true)
	ctx := context.Background()
	found, err := c.FindSynthetics(ctx, "o", "n")
	if err != nil || len(found) != 2 || found[1].ID != "S2" {
		t.Fatalf("every page must be read, got %+v %v", found, err)
	}
	if got, err := c.GetSynthetic(ctx, "o", "GONE"); got != nil || err != nil {
		t.Fatalf("a missing check reads as nil, got %+v %v", got, err)
	}
	if err := c.DeleteSynthetic(ctx, "o", "GONE", "F1"); err != nil {
		t.Fatalf("deleting a missing check succeeds, got %v", err)
	}
	if err := c.MoveSynthetic(ctx, "o", "S1", "F1", "F2"); err != nil {
		t.Fatal(err)
	}
	want := "GET /api/o/synthetics?page=0&page_size=500,GET /api/o/synthetics?page=1&page_size=500,GET /api/o/synthetics/GONE," +
		"DELETE /api/o/synthetics/GONE?folder=F1,PATCH /api/v2/o/synthetics/move?folder=F1"
	if strings.Join(calls, ",") != want {
		t.Fatalf("calls = %v", calls)
	}
}

func TestSyntheticsDisabledIsTheCatchAll404(t *testing.T) {
	if !IsSyntheticsDisabled(errors.New("API error (status 404): 404 page not found")) {
		t.Fatal("a 404 without a JSON code is the unregistered route")
	}
	if IsSyntheticsDisabled(errors.New(`API error (status 404): {"code":404,"message":"check not found"}`)) {
		t.Fatal("a 404 with a code is a missing check")
	}
}
