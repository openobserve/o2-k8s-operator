package openobserve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrNotThisDestination is a read of a destination that answered with another destination, none, or one without its type.
var ErrNotThisDestination = errors.New("OpenObserve's read of the destination returned another destination, none, or an incomplete one")

// ReplyDroppedError is an OpenObserve error told only by its classification and HTTP status; Unwrap keeps the cause for checks.
type ReplyDroppedError struct {
	msg   string
	cause error
}

func (e *ReplyDroppedError) Error() string { return e.msg }

func (e *ReplyDroppedError) Unwrap() error { return e.cause }

// CheckDestinationRead refuses a read of destination name that is another destination, none, or one without its type;
// an update keeps the read's unset fields, so such a read would copy or drop them.
func CheckDestinationRead(name string, d *Destination) error {
	switch {
	case d == nil || d.Name == "":
		return fmt.Errorf("%w (destination %s: it returned no destination); nothing is written", ErrNotThisDestination, name)
	case d.Name != name:
		return fmt.Errorf("%w (destination %s: it returned one named %q); nothing is written", ErrNotThisDestination, name, d.Name)
	case strings.TrimSpace(d.Type) == "":
		return fmt.Errorf("%w (destination %s: it returned no type, so its settings cannot be kept); nothing is written", ErrNotThisDestination, name)
	}
	return nil
}

// DropReply restates err in fixed text, so no body, message or redirect target the server sent reaches a condition, event
// or log; it is for destinations whose headers come from Secrets, which a reply may echo.
func DropReply(err error) error {
	// Only an error dropped itself is kept; one wrapped or joined with others is restated whole.
	if _, done := err.(*ReplyDroppedError); err == nil || done {
		return err
	}
	var reply *ReplyReadError
	var syntax *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	var timeout interface{ Timeout() bool }
	const kept = "; the reply is not kept, since the destination's headers come from Secrets"
	msg := "the request to OpenObserve failed; no text of the failure is kept, since the destination's headers come from Secrets"
	switch code := HTTPStatus(err); {
	case errors.Is(err, ErrNotThisDestination):
		msg = ErrNotThisDestination.Error() + "; nothing is written"
	case IsEnterpriseRequired(err):
		msg = fmt.Sprintf("this destination requires OpenObserve Enterprise or Cloud (status %d)%s", code, kept)
	case IsFeatureDisabled(err):
		msg = fmt.Sprintf("the feature is switched off on this OpenObserve server (status %d)%s", code, kept)
	case code != 0:
		msg = fmt.Sprintf("OpenObserve refused the request (status %d)%s", code, kept)
	case errors.Is(err, ErrRedirect):
		msg = "OpenObserve redirected the request; set the endpoint to the final URL"
	// A reply that was not read whole names its status as (HTTP N), as ReplyReadError does, so no not-found or conflict
	// text check takes it for a complete answer.
	case errors.As(err, &reply) && reply.Status >= 200 && reply.Status < 300 && isWrite(reply.Method):
		msg = fmt.Sprintf("OpenObserve's reply to %s (HTTP %d) was %s, so the write may have been applied%s", reply.Method, reply.Status,
			cutOrTooLarge(err), kept)
	case errors.As(err, &reply):
		msg = fmt.Sprintf("OpenObserve's reply to %s (HTTP %d) was %s%s", reply.Method, reply.Status, cutOrTooLarge(err), kept)
	case errors.Is(err, ErrResponseTooLarge):
		msg = "OpenObserve's reply exceeds O2_MAX_RESPONSE_BYTES" + kept
	case errors.As(err, &syntax), errors.As(err, &typeErr):
		msg = "OpenObserve's reply could not be decoded" + kept
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		msg = "the request to OpenObserve timed out"
	case errors.Is(err, context.Canceled):
		msg = "the request to OpenObserve was canceled"
	}
	return &ReplyDroppedError{msg: msg, cause: err}
}

// cutOrTooLarge says why a reply was not read whole.
func cutOrTooLarge(err error) string {
	if errors.Is(err, ErrResponseTooLarge) {
		return "over O2_MAX_RESPONSE_BYTES"
	}
	return "cut short"
}
