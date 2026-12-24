package openobserve

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// MaxHeaderValueBytes is the longest value a headersFrom Secret key may hold.
const MaxHeaderValueBytes = 8 << 10

// RedactedValue replaces a Secret value in text that is stored or logged.
const RedactedValue = "[REDACTED]"

// MinHeaderValueBytes is the shortest value a headersFrom Secret key may hold, so redacting it never hides ordinary text.
const MinHeaderValueBytes = 8

// IsHTTPToken reports whether s is an RFC 9110 token, the form an HTTP header name takes.
func IsHTTPToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0 {
			continue
		}
		return false
	}
	return true
}

// HeaderValueProblem says why v cannot be sent as a header value, or is empty when it can; it never quotes v.
func HeaderValueProblem(v []byte) string {
	switch {
	case len(v) == 0:
		return "is empty"
	case len(v) < MinHeaderValueBytes:
		return fmt.Sprintf("is shorter than %d bytes", MinHeaderValueBytes)
	case !utf8.Valid(v):
		return "is not UTF-8 text"
	case len(v) > MaxHeaderValueBytes:
		return fmt.Sprintf("is more than %d bytes", MaxHeaderValueBytes)
	}
	for _, r := range string(v) {
		if unicode.IsControl(r) {
			return "holds a control character such as CR, LF or tab"
		}
	}
	return ""
}

// HeadersFromErrors are the admission refusals of a destination's headersFrom; names are compared case-insensitively, as HTTP does.
func HeadersFromErrors(spec o2operator.OpenObserveDestinationSpec) []string {
	if len(spec.HeadersFrom) == 0 {
		return nil
	}
	if spec.Type != "http" {
		return []string{fmt.Sprintf("headersFrom is only for http destinations: a %s destination sends no headers, so it would be dropped", spec.Type)}
	}
	var errs []string
	plain := map[string]string{}
	for k := range spec.Headers {
		plain[strings.ToLower(k)] = k
	}
	seen := map[string]int{}
	for i, h := range spec.HeadersFrom {
		lower := strings.ToLower(h.Name)
		switch {
		case !IsHTTPToken(h.Name):
			errs = append(errs, fmt.Sprintf("headersFrom[%d].name %q is not an HTTP header name: use letters, digits and !#$%%&'*+-.^_`|~ only", i, h.Name))
		case seen[lower] > 0:
			errs = append(errs, fmt.Sprintf("headersFrom[%d].name %q repeats headersFrom[%d].name; header names are case-insensitive", i, h.Name, seen[lower]-1))
		default:
			seen[lower] = i + 1
		}
		if k, ok := plain[lower]; ok {
			errs = append(errs, fmt.Sprintf("header %q is in both headers (as %q) and headersFrom[%d]; header names are case-insensitive, so set it in one", h.Name, k, i))
		}
	}
	return errs
}

// HasHeaderFrom reports whether headersFrom supplies header name, in any letter case.
func HasHeaderFrom(spec o2operator.OpenObserveDestinationSpec, name string) bool {
	for _, h := range spec.HeadersFrom {
		if strings.EqualFold(h.Name, name) {
			return true
		}
	}
	return false
}

// RedactValues replaces every value in text, raw and in its JSON-escaped, URL-escaped and base64 forms, with RedactedValue,
// in one pass over the original text, longest match first.
func RedactValues(text string, values []string) string {
	seen := map[string]bool{}
	var forms []string
	for _, v := range values {
		for _, f := range valueForms(v) {
			if f != "" && !seen[f] {
				seen[f] = true
				forms = append(forms, f)
			}
		}
	}
	if len(forms) == 0 {
		return text
	}
	sort.SliceStable(forms, func(i, j int) bool { return len(forms[i]) > len(forms[j]) })
	args := make([]string, 0, 2*len(forms))
	for _, f := range forms {
		args = append(args, f, RedactedValue)
	}
	// A Replacer never rescans what it inserted, and at each position takes the first old string in argument order.
	return strings.NewReplacer(args...).Replace(text)
}

// valueForms are the ways a server or client may quote v in an error.
func valueForms(v string) []string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	html, _ := json.Marshal(v)
	return []string{v, unquote(string(html)), unquote(strings.TrimSuffix(buf.String(), "\n")), unquote(strconv.Quote(v)),
		url.QueryEscape(v), url.PathEscape(v), base64.StdEncoding.EncodeToString([]byte(v)), base64.URLEncoding.EncodeToString([]byte(v)),
		base64.RawStdEncoding.EncodeToString([]byte(v)), base64.RawURLEncoding.EncodeToString([]byte(v))}
}

// unquote drops exactly the enclosing pair of double quotes, so a value ending in an escaped quote keeps it.
func unquote(q string) string {
	if len(q) >= 2 && q[0] == '"' && q[len(q)-1] == '"' {
		return q[1 : len(q)-1]
	}
	return q
}
