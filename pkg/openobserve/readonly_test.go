package openobserve

import (
	"context"
	"net/http"
	"testing"
)

func TestReadOnlyRefusesWritesWithoutSendingThem(t *testing.T) {
	c, f := orgKindServer(t, map[string]string{"GET /api/default/settings": `{"data":{}}`})
	ro := c.ReadOnly()
	ctx := context.Background()
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		_, err := ro.sendJSON(ctx, m, c.BaseURL+"/api/default/settings", map[string]int{"scrape_interval": 1})
		if !IsReadOnlyRefusal(err) {
			t.Errorf("%s: err = %v, want a read-only refusal", m, err)
		}
	}
	if n := len(f.all()); n != 0 {
		t.Fatalf("the server received %d request(s); a read-only client must send none", n)
	}
	if _, err := ro.GetOrgSettings(ctx, "default"); err != nil {
		t.Fatalf("GET through the read-only client: %v", err)
	}
	if got := f.all(); len(got) != 1 || got[0].Method != http.MethodGet {
		t.Fatalf("calls = %+v, want one GET", got)
	}
	if _, err := c.sendJSON(ctx, http.MethodPost, c.BaseURL+"/api/default/settings", map[string]int{}); IsReadOnlyRefusal(err) {
		t.Fatal("ReadOnly must not change the client it was made from")
	}
}

func TestReadOnlyOfReadOnlyWrapsOnce(t *testing.T) {
	c, _ := orgKindServer(t, nil)
	ro := c.ReadOnly().ReadOnly()
	inner, ok := ro.HTTPClient.Transport.(*readOnlyTransport)
	if !ok {
		t.Fatal("transport is not read-only")
	}
	if _, nested := inner.next.(*readOnlyTransport); nested {
		t.Fatal("ReadOnly wrapped the transport twice")
	}
}
