package openobserve

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestFleetListsPageAndNeverKeepTokenValues(t *testing.T) {
	c, f := orgKindServer(t, map[string]string{
		"GET /api/acme/fleet/fleets":     `{"total":1,"items":[{"id":"default","name":"default","settings":{},"state":{"desired":{"config":"c","version":2}}}]}`,
		"GET /api/acme/fleet/configs":    `{"total":1,"items":[{"id":"c","description":"d","latest_version":2,"live_version":1,"collectors":3}]}`,
		"GET /api/acme/fleet/configs/c":  `{"id":"c","description":"d","latest_version":2,"draft":{"yaml":"a: 1\n"},"versions":[{"version":1,"author":"a","message":"m","live":true}]}`,
		"GET /api/acme/fleet/configs/no": `404 {"code":404,"message":"configuration no not found"}`,
		"GET /api/acme/fleet/tokens":     `{"total":1,"items":[{"id":"t","name":"n","prefix":"o2ft_x","fleet":{"id":"default"},"revoked":false,"token":"o2ft_secret-value"}]}`,
	})
	ctx := context.Background()
	fleets, err := c.ListFleets(ctx, "acme")
	if err != nil || len(fleets) != 1 || fleets[0].Desired().Version != 2 {
		t.Fatalf("fleets %+v %v", fleets, err)
	}
	configs, err := c.ListFleetConfigs(ctx, "acme")
	if err != nil || len(configs) != 1 || *configs[0].LiveVersion != 1 || configs[0].Collectors != 3 {
		t.Fatalf("configs %+v %v", configs, err)
	}
	d, err := c.GetFleetConfigDetail(ctx, "acme", "c")
	if err != nil || d.Draft.YAML != "a: 1\n" || len(d.Versions) != 1 || !d.Versions[0].Live {
		t.Fatalf("detail %+v %v", d, err)
	}
	if missing, err := c.GetFleetConfigDetail(ctx, "acme", "no"); err != nil || missing != nil {
		t.Fatalf("missing %v %v", missing, err)
	}
	tokens, err := c.ListFleetTokens(ctx, "acme")
	raw, _ := json.Marshal(tokens)
	if err != nil || len(tokens) != 1 || strings.Contains(string(raw), "secret-value") {
		t.Fatalf("tokens %s %v", raw, err)
	}
	if q := f.all()[0].Query; q != "offset=0&limit=1000" {
		t.Fatalf("query = %s", q)
	}
}
