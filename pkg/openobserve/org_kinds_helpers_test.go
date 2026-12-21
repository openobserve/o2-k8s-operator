package openobserve

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// orgCall is one request the fake server received.
type orgCall struct {
	Method, Path, Query string
	Body                map[string]interface{}
}

// orgFake answers from handlers keyed by "METHOD /path" and records every request.
type orgFake struct {
	mu    sync.Mutex
	calls []orgCall
}

func (f *orgFake) all() []orgCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]orgCall(nil), f.calls...)
}

func orgKindServer(t *testing.T, handlers map[string]string) (*Client, *orgFake) {
	t.Helper()
	f := &orgFake{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]interface{}
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.calls = append(f.calls, orgCall{r.Method, r.URL.Path, r.URL.RawQuery, body})
		f.mu.Unlock()
		if resp, ok := handlers[r.Method+" "+r.URL.Path]; ok {
			status := http.StatusOK
			if len(resp) > 4 && resp[3] == ' ' && resp[0] >= '1' && resp[0] <= '5' {
				status = int(resp[0]-'0')*100 + int(resp[1]-'0')*10 + int(resp[2]-'0')
				resp = resp[4:]
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, resp)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "u", "p", "", true)
	c.MaxRetries = -1
	return c, f
}
