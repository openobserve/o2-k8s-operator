package openobserve

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompositeExpressionCanonicalForm(t *testing.T) {
	cases := map[string]string{
		"{a} && {b}":          "({a} && {b})",
		"({a} && {b})":        "({a} && {b})",
		"{a} || {b} && {c}":   "({a} || ({b} && {c}))",
		"({a} || {b}) && {c}": "(({a} || {b}) && {c})",
		"{a} && {b} && {c}":   "(({a} && {b}) && {c})",
		"!{a} && {b}":         "((!{a}) && {b})",
		"  {a}\t&&\n{ b }  ":  "({a} && {b})",
		"!!{a} || {b}":        "((!(!{a})) || {b})",
	}
	for in, want := range cases {
		got, err := CanonicalCompositeExpression(in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestCompositeOperandsRefusesWhatTheServerRefuses(t *testing.T) {
	for name, in := range map[string]string{
		"empty":            "",
		"single child":     "{a}",
		"duplicate":        "{a} && {a}",
		"single ampersand": "{a} & {b}",
		"unclosed paren":   "({a} && {b}",
		"unclosed brace":   "{a && {b}",
		"empty operand":    "{} && {b}",
		"bare identifier":  "a && {b}",
		"trailing op":      "{a} &&",
		"trailing tokens":  "{a} && {b})",
		"eleven children":  "{a}&&{b}&&{c}&&{d}&&{e}&&{f}&&{g}&&{h}&&{i}&&{j}&&{k}",
		"too long":         "{a} && {" + strings.Repeat("b", CompositeMaxExpressionLen) + "}",
	} {
		if _, err := CompositeOperands(in); err == nil {
			t.Errorf("%s: %q was accepted", name, in)
		}
	}
	ops, err := CompositeOperands("{c} && (!{a} || {b})")
	if err != nil || strings.Join(ops, ",") != "c,a,b" {
		t.Fatalf("operands = %v, %v", ops, err)
	}
}

func TestResolveCompositeExpressionSubstitutesIDs(t *testing.T) {
	got, err := ResolveCompositeExpression("{errors} && !{deploy}", map[string]string{"errors": "K1", "deploy": "K2"})
	if err != nil || got != "({K1} && (!{K2}))" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := ResolveCompositeExpression("{errors} && {other}", map[string]string{"errors": "K1"}); err == nil ||
		!strings.Contains(err.Error(), "{other}") {
		t.Fatalf("an unknown key must be named, got %v", err)
	}
}

func TestCompositeErrorHint(t *testing.T) {
	if !strings.Contains(CompositeErrorHint(errors.New(`API error (status 409): {"code":"child_referenced"}`)), "composite alert still uses") {
		t.Fatal("child_referenced needs a hint")
	}
	if CompositeErrorHint(errors.New("API error (status 500): boom")) != "" || CompositeErrorHint(nil) != "" {
		t.Fatal("other errors have no hint")
	}
}

func TestCompositeAlertClientRequests(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		switch {
		case r.Method == http.MethodPost:
			fmt.Fprint(w, `{"code":200,"id":"C1"}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/A1"):
			fmt.Fprint(w, `{"id":"A1","alert_type":"scheduled","name":"a"}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/GONE"):
			http.Error(w, `{"code":404}`, http.StatusNotFound)
		default:
			fmt.Fprint(w, `{}`)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "u", "p", "", true)
	ctx := context.Background()
	if id, err := c.CreateCompositeAlert(ctx, "o", "F 1", CompositeAlertWrite{Name: "n"}); err != nil || id != "C1" {
		t.Fatalf("create = %q, %v", id, err)
	}
	if err := c.UpdateCompositeAlert(ctx, "o", "C1", "F1", CompositeAlertWrite{Name: "n"}); err != nil {
		t.Fatal(err)
	}
	if got, err := c.GetCompositeAlert(ctx, "o", "GONE"); got != nil || err != nil {
		t.Fatalf("a missing composite reads as nil, got %+v %v", got, err)
	}
	if _, err := c.GetCompositeAlert(ctx, "o", "A1"); err == nil || !strings.Contains(err.Error(), "not a composite") {
		t.Fatalf("an ordinary alert must not pass for a composite, got %v", err)
	}
	want := "POST /api/v2/o/alerts?folder=F+1,PUT /api/v2/o/alerts/C1?folder=F1,GET /api/v2/o/alerts/GONE,GET /api/v2/o/alerts/A1"
	if strings.Join(calls, ",") != want {
		t.Fatalf("calls = %v", calls)
	}
}
