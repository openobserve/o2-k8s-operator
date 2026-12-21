package openobserve

import (
	"errors"
	"fmt"
	"net/http"
)

// ErrReadOnly is the error of a request a read-only client refused to send.
var ErrReadOnly = errors.New("read-only client: only GET and HEAD are sent")

// readOnlyTransport refuses every request that could change the server before it leaves the process.
type readOnlyTransport struct {
	next http.RoundTripper
}

func (t *readOnlyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, fmt.Errorf("%w; refused %s %s", ErrReadOnly, req.Method, req.URL.Path)
	}
	return t.next.RoundTrip(req)
}

// ReadOnly returns a copy of the client whose transport refuses any method other than GET or HEAD.
func (c *Client) ReadOnly() *Client {
	out := *c
	hc := http.Client{}
	if c.HTTPClient != nil {
		hc = *c.HTTPClient
	}
	next := hc.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	if _, ok := next.(*readOnlyTransport); !ok {
		hc.Transport = &readOnlyTransport{next: next}
	}
	out.HTTPClient = &hc
	return &out
}

// IsReadOnlyRefusal reports whether err is a write a read-only client refused.
func IsReadOnlyRefusal(err error) bool {
	return errors.Is(err, ErrReadOnly)
}
