package openobserve

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// stallServer holds every request until the test ends, signalling arrived as each one reaches it.
func stallServer(t *testing.T) (*httptest.Server, chan struct{}) {
	t.Helper()
	arrived, release := make(chan struct{}, 4), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	return srv, arrived
}

func TestDoHonoursItsContextInFlight(t *testing.T) {
	srv, arrived := stallServer(t)
	c := NewClient(srv.URL, "u", "p", "", true)
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/config", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-arrived; cancel() }()
	done := make(chan error, 1)
	go func() {
		resp, err := c.Do(ctx, req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Do after its context was canceled in flight: err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Do kept waiting on the server after its context was canceled")
	}
}

func TestDoHonoursTheRequestContextInFlight(t *testing.T) {
	srv, arrived := stallServer(t)
	c := NewClient(srv.URL, "u", "p", "", true)
	reqCtx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, srv.URL+"/config", nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { <-arrived; cancel() }()
	done := make(chan error, 1)
	go func() {
		resp, err := c.Do(context.Background(), req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Do after the request's context was canceled: err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Do ignored the request's own context")
	}
}

func TestDoKeepsTheBodyReadableUntilClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "u", "p", "", true)
	reqCtx, cancelReq := context.WithCancel(context.Background())
	defer cancelReq()
	req, _ := http.NewRequestWithContext(reqCtx, http.MethodGet, srv.URL+"/config", nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resp, err := c.Do(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || string(body) != `{"ok":true}` {
		t.Fatalf("body = %q, err = %v", body, err)
	}
}
