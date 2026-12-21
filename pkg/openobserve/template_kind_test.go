package openobserve

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// templateBodies records the JSON body of every template write.
func templateBodies(t *testing.T) (*[]map[string]interface{}, *Client) {
	t.Helper()
	var bodies []map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("%s %s: body is not JSON: %v", r.Method, r.URL.Path, err)
		}
		bodies = append(bodies, body)
		_, _ = w.Write([]byte(`{"code":200}`))
	}))
	t.Cleanup(srv.Close)
	return &bodies, NewClient(srv.URL, "u", "p", "", true)
}

func template(kind *string, typ string) *o2operator.OpenObserveAlertTemplate {
	return &o2operator.OpenObserveAlertTemplate{Spec: o2operator.OpenObserveAlertTemplateSpec{
		Name: "t1", Title: "t", Body: `{"title":"{alert_name}"}`, Type: typ, Kind: kind,
	}}
}

func TestAlertTemplateKindIsSentOnlyWhenSet(t *testing.T) {
	bodies, c := templateBodies(t)
	if _, err := c.CreateAlertTemplate(context.Background(), "default", template(nil, "http")); err != nil {
		t.Fatal(err)
	}
	if err := c.UpdateAlertTemplate(context.Background(), "default", "t1", template(nil, "http")); err != nil {
		t.Fatal(err)
	}
	for i, b := range *bodies {
		if _, ok := b["kind"]; ok {
			t.Fatalf("write %d sent kind although the spec leaves it unset, so a kind set in the UI would be lost: %v", i, b)
		}
	}
	content := "content"
	if err := c.UpdateAlertTemplate(context.Background(), "default", "t1", template(&content, "sns")); err != nil {
		t.Fatal(err)
	}
	last := (*bodies)[len(*bodies)-1]
	if last["kind"] != "content" || last["type"] != "sns" {
		t.Fatalf("kind and type must be sent as set, got %v", last)
	}
}
