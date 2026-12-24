package openobserve

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"syscall"
)

// ReplyReadError is a reply whose body could not be read in full; it names the request and status, never the body.
type ReplyReadError struct {
	Method string
	Path   string
	Status int
	Err    error
}

func (e *ReplyReadError) Error() string {
	if e.Status >= 200 && e.Status < 300 && isWrite(e.Method) {
		return fmt.Sprintf("%s %s: the reply (HTTP %d) was cut short, so the write may have been applied: %v", e.Method, e.Path, e.Status, e.Err)
	}
	return fmt.Sprintf("%s %s: the reply (HTTP %d) could not be read: %v", e.Method, e.Path, e.Status, e.Err)
}

func (e *ReplyReadError) Unwrap() error { return e.Err }

// APIError is a reply with an error status; Code is the HTTP status, so callers classify it without parsing the text.
type APIError struct {
	Code int
	msg  string
}

func (e *APIError) Error() string { return e.msg }

// apiErrorf is an APIError with status code whose text is format applied to args.
func apiErrorf(code int, format string, args ...interface{}) error {
	return &APIError{Code: code, msg: fmt.Sprintf(format, args...)}
}

// readReply reads the whole reply body; a failure names the request's method and path and keeps the status.
func readReply(resp *http.Response) ([]byte, error) {
	body, err := io.ReadAll(resp.Body)
	if err == nil {
		return body, nil
	}
	method, path := "", ""
	if resp.Request != nil {
		method = resp.Request.Method
		if resp.Request.URL != nil {
			path = resp.Request.URL.Path
		}
	}
	return nil, &ReplyReadError{Method: method, Path: path, Status: resp.StatusCode, Err: err}
}

// isWrite reports whether method can change state on the server.
func isWrite(method string) bool {
	return method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions && method != ""
}

// HTTPStatus is the HTTP status a typed API error carries, or 0; it never parses error text.
func HTTPStatus(err error) int {
	var apiErr *APIError
	var pageErr *StatusPageAPIError
	switch {
	case errors.As(err, &apiErr):
		return apiErr.Code
	case errors.As(err, &pageErr):
		return pageErr.Code
	}
	return 0
}

// IsTemporary reports a timeout, a network, DNS or dial failure, a reply cut short, or a 429 or 5xx; a refused redirect,
// a certificate error, a TLS alert, a request the client refuses to send and every other status are not temporary.
func IsTemporary(err error) bool {
	if err == nil || errors.Is(err, ErrRedirect) || errors.Is(err, ErrResponseTooLarge) || certificateError(err) {
		return false
	}
	var reply *ReplyReadError
	if errors.As(err, &reply) {
		return true
	}
	if code := HTTPStatus(err); code != 0 {
		return code == http.StatusTooManyRequests || code >= 500
	}
	// Only transport failures count; every http.Client error is a net.Error, so that interface alone would match a refused header too.
	var opErr *net.OpError
	var dnsErr *net.DNSError
	var timeout interface{ Timeout() bool }
	switch {
	case errors.As(err, &opErr):
		return opErr.Op != "remote error"
	case errors.As(err, &dnsErr), errors.As(err, &timeout) && timeout.Timeout():
		return true
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) ||
		errors.Is(err, syscall.ENETDOWN) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
}

// certificateError reports a TLS failure that stays until the server's certificate or the CA bundle changes.
func certificateError(err error) bool {
	var unknownAuthority x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var hostname x509.HostnameError
	var verification *tls.CertificateVerificationError
	var recordHeader tls.RecordHeaderError
	return errors.As(err, &unknownAuthority) || errors.As(err, &invalid) || errors.As(err, &hostname) || errors.As(err, &verification) ||
		errors.As(err, &recordHeader)
}
