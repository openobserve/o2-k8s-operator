package openobserve

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTestFunctionSendsTransType(t *testing.T) {
	cases := []struct {
		name string
		call func(c *Client) error
		want float64
	}{
		{"vrl by default", func(c *Client) error {
			_, err := c.TestFunction(context.Background(), "default", ".a = 1", []interface{}{map[string]interface{}{"x": 1}})
			return err
		}, 0},
		{"javascript", func(c *Client) error {
			_, err := c.TestFunctionWithType(context.Background(), "default", "row.a = 1", 1, []interface{}{map[string]interface{}{"x": 1}})
			return err
		}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got map[string]interface{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/default/functions/test" {
					t.Errorf("path = %s", r.URL.Path)
				}
				_ = json.NewDecoder(r.Body).Decode(&got)
				_, _ = w.Write([]byte(`{"results":[{"event":{"a":1},"message":""}]}`))
			}))
			defer srv.Close()
			if err := tc.call(NewClient(srv.URL, "u", "p", "", true)); err != nil {
				t.Fatalf("test call: %v", err)
			}
			tt, ok := got["trans_type"].(float64)
			if !ok || tt != tc.want {
				t.Fatalf("trans_type = %v, want %v", got["trans_type"], tc.want)
			}
		})
	}
}
