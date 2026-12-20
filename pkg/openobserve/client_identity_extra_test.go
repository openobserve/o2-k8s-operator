package openobserve

import (
	"context"
	"net/http"
	"testing"
)

func TestFGAResourcesAreSortedAndClassified(t *testing.T) {
	c, _ := identityServer(t, map[string]identityAnswer{
		"GET /api/o1/resources": ok(`[{"key":"dashboard","order":2},{"key":"stream","order":1,"has_entities":true}]`),
	})
	got, err := c.FGAResources(context.Background(), "o1")
	if err != nil || len(got) != 2 || got[0].Key != "stream" || !got[0].HasEntities {
		t.Fatalf("resources = %+v, %v", got, err)
	}
	oss, _ := identityServer(t, map[string]identityAnswer{"GET /api/o1/resources": {http.StatusForbidden, `"Not Supported"`}})
	if _, err := oss.FGAResources(context.Background(), "o1"); !IsEnterpriseRequired(err) {
		t.Fatalf("open source answer = %v", err)
	}
}
