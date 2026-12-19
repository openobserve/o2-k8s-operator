package openobserve

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// orgServer answers /api/organizations with one organization and counts the calls.
func orgServer(t *testing.T, calls *int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/organizations" {
			http.NotFound(w, r)
			return
		}
		atomic.AddInt32(calls, 1)
		_, _ = w.Write([]byte(`{"data":[{"name":"Team A","identifier":"team_a_id"}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func resetOrgCache(t *testing.T, ttl time.Duration) {
	t.Helper()
	old := orgCacheTTL
	orgCacheTTL = ttl
	orgCacheMu.Lock()
	orgCache = map[string]orgCacheEntry{}
	orgCacheMu.Unlock()
	t.Cleanup(func() { orgCacheTTL = old })
}

func TestResolveOrgIdentifierIsCachedPerCredential(t *testing.T) {
	resetOrgCache(t, time.Minute)
	var calls int32
	srv := orgServer(t, &calls)
	a := NewClient(srv.URL, "a@example.com", "pw", "", true)
	for i := 0; i < 3; i++ {
		id, err := a.ResolveOrgIdentifier(context.Background(), "Team A")
		if err != nil || id != "team_a_id" {
			t.Fatalf("resolve %d: %q, %v", i, id, err)
		}
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("three resolutions by one credential listed organizations %d times, want 1", n)
	}
	b := NewClient(srv.URL, "b@example.com", "pw", "", true)
	if _, err := b.ResolveOrgIdentifier(context.Background(), "Team A"); err != nil {
		t.Fatal(err)
	}
	if n := atomic.LoadInt32(&calls); n != 2 {
		t.Fatalf("another credential must not reuse the first one's resolution: %d calls, want 2", n)
	}
}

func TestResolveOrgIdentifierCacheExpiresAndSkipsFailures(t *testing.T) {
	resetOrgCache(t, time.Millisecond)
	var calls int32
	srv := orgServer(t, &calls)
	c := NewClient(srv.URL, "a@example.com", "pw", "", true)
	if _, err := c.ResolveOrgIdentifier(context.Background(), "Team A"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := c.ResolveOrgIdentifier(context.Background(), "Team A"); err != nil {
		t.Fatal(err)
	}
	if n := atomic.LoadInt32(&calls); n != 2 {
		t.Fatalf("an expired entry must be resolved again: %d calls, want 2", n)
	}
	resetOrgCache(t, time.Minute)
	for i := 0; i < 2; i++ {
		if _, err := c.ResolveOrgIdentifier(context.Background(), "Missing"); err == nil {
			t.Fatal("an unknown organization must fail")
		}
	}
	if n := atomic.LoadInt32(&calls); n != 4 {
		t.Fatalf("failed resolutions must not be cached: %d calls, want 4", n)
	}
}

func TestResolveOrgIdentifierCacheDisabled(t *testing.T) {
	resetOrgCache(t, 0)
	var calls int32
	srv := orgServer(t, &calls)
	c := NewClient(srv.URL, "a@example.com", "pw", "", true)
	for i := 0; i < 2; i++ {
		if _, err := c.ResolveOrgIdentifier(context.Background(), "Team A"); err != nil {
			t.Fatal(err)
		}
	}
	if n := atomic.LoadInt32(&calls); n != 2 {
		t.Fatalf("O2_ORG_CACHE_TTL=0 must disable the cache: %d calls, want 2", n)
	}
}

func TestFunctionTestBlockedIsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"Access to this endpoint is blocked"}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "a@example.com", "pw", "", true)
	_, err := c.TestFunction(context.Background(), "default", ".", []interface{}{map[string]string{"a": "b"}})
	if !errors.Is(err, ErrFunctionTestUnavailable) {
		t.Fatalf("a blocked test API must be ErrFunctionTestUnavailable, got %v", err)
	}
}

func TestFunctionTestOtherForbiddenIsAFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"Unauthorized Access"}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "a@example.com", "pw", "", true)
	_, err := c.TestFunction(context.Background(), "default", ".", nil)
	if err == nil || errors.Is(err, ErrFunctionTestUnavailable) {
		t.Fatalf("a permission error must stay a test failure, got %v", err)
	}
}
