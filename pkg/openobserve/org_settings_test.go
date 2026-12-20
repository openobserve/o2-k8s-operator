package openobserve

import (
	"context"
	"strings"
	"testing"
)

func TestOrgSettingsReadAndMergeWrite(t *testing.T) {
	c, f := orgKindServer(t, map[string]string{
		"GET /api/acme/settings":  `{"data":{"scrape_interval":15,"trace_id_field_name":"trace_id","streaming_aggregation_enabled":true}}`,
		"POST /api/acme/settings": `{"code":200}`,
	})
	ctx := context.Background()
	got, err := c.GetOrgSettings(ctx, "acme")
	if err != nil || *got.ScrapeInterval != 15 || *got.TraceIDFieldName != "trace_id" {
		t.Fatalf("got %+v, %v", got, err)
	}
	interval, ro := int64(30), true
	links := []OrgSettingsCrossLink{{Name: "trace", URL: "https://example.com/{trace_id}", Fields: []OrgSettingsCrossLinkField{{Name: "trace_id"}}}}
	if err := c.UpdateOrgSettings(ctx, "acme", OrgSettings{ScrapeInterval: &interval, CrossLinks: &links, StreamingAggregationEnabled: &ro}); err != nil {
		t.Fatal(err)
	}
	post := f.all()[1]
	if post.Method != "POST" || post.Path != "/api/acme/settings" {
		t.Fatalf("call = %+v", post)
	}
	keys := []string{}
	for k := range post.Body {
		keys = append(keys, k)
	}
	if len(post.Body) != 2 || post.Body["scrape_interval"] != 30.0 || post.Body["cross_links"] == nil {
		t.Fatalf("body = %v (keys %v); only the set fields may be sent, never the read-only ones", post.Body, keys)
	}
}

func TestOrgSettingsWithNothingAppliedSaysWhy(t *testing.T) {
	c, _ := orgKindServer(t, map[string]string{"POST /api/default/settings": `400 {"code":400,"message":"No valid field found"}`})
	fn := "claims"
	err := c.UpdateOrgSettings(context.Background(), "default", OrgSettings{ClaimParserFunction: &fn})
	if err == nil || !strings.Contains(err.Error(), "needs OpenObserve Enterprise") {
		t.Fatalf("err = %v", err)
	}
}

func TestOrgSettingsFieldsListsOnlySetOnes(t *testing.T) {
	v := true
	got := OrgSettingsFields(OrgSettings{RedInsightsEnabled: &v})
	if len(got) != 1 || string(got["red_insights_enabled"]) != "true" {
		t.Fatalf("got %v", got)
	}
	if len(OrgSettingsFields(OrgSettings{})) != 0 {
		t.Fatal("an empty write has no fields")
	}
}
