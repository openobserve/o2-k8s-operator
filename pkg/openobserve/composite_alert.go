package openobserve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
	"unicode"
)

// Limits the server enforces on a composite expression.
const (
	CompositeMinChildren      = 2
	CompositeMaxChildren      = 10
	CompositeMaxExpressionLen = 4 * 1024
)

// CompositeCondition is a composite's boolean expression over brace-wrapped alert IDs and its truth policy.
type CompositeCondition struct {
	Expression            string `json:"expression"`
	WarningCountsAsFiring bool   `json:"warning_counts_as_firing"`
	StaleChildPolicy      string `json:"stale_child_policy"`
}

// CompositeAlertWrite is the create and update body of a composite alert.
type CompositeAlertWrite struct {
	AlertType          string             `json:"alert_type"`
	Name               string             `json:"name"`
	Description        string             `json:"description"`
	Enabled            bool               `json:"enabled"`
	Destinations       []string           `json:"destinations"`
	Template           string             `json:"template,omitempty"`
	ContextAttributes  map[string]string  `json:"context_attributes,omitempty"`
	CompositeCondition CompositeCondition `json:"composite_condition"`
	// TriggerCondition carries only silence: the server refuses every schedule field on a composite.
	TriggerCondition struct {
		Silence int64 `json:"silence"`
	} `json:"trigger_condition"`
	PendingPeriodSec int64    `json:"pending_period_sec"`
	Priority         *int64   `json:"priority,omitempty"`
	Tags             []string `json:"tags"`
}

// CompositeAlert is a composite as GET /api/v2/{org}/alerts/{id} returns it.
type CompositeAlert struct {
	ID                 string             `json:"id"`
	AlertType          string             `json:"alert_type"`
	FolderID           string             `json:"folderId"`
	Name               string             `json:"name"`
	Description        *string            `json:"description"`
	Enabled            bool               `json:"enabled"`
	Destinations       []string           `json:"destinations"`
	Template           *string            `json:"template"`
	ContextAttributes  map[string]string  `json:"context_attributes"`
	CompositeCondition CompositeCondition `json:"composite_condition"`
	TriggerCondition   struct {
		Silence int64 `json:"silence"`
	} `json:"trigger_condition"`
	PendingPeriodSec int64            `json:"pending_period_sec"`
	Priority         *int64           `json:"priority"`
	Tags             []string         `json:"tags"`
	Children         []CompositeChild `json:"children"`
}

// CreateCompositeAlert creates a composite in folderID and returns its ID.
func (c *Client) CreateCompositeAlert(ctx context.Context, org, folderID string, body CompositeAlertWrite) (string, error) {
	body.AlertType = "composite"
	url := fmt.Sprintf("%s/api/v2/%s/alerts?folder=%s", c.BaseURL, neturl.PathEscape(org), neturl.QueryEscape(folderID))
	resp, err := c.sendJSON(ctx, http.MethodPost, url, body)
	if err != nil {
		return "", fmt.Errorf("failed to create composite alert %s: %w", body.Name, err)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp, &created); err != nil || created.ID == "" {
		return "", fmt.Errorf("OpenObserve created composite alert %s but returned no id", body.Name)
	}
	return created.ID, nil
}

// UpdateCompositeAlert replaces a composite; the server keeps it in its folder.
func (c *Client) UpdateCompositeAlert(ctx context.Context, org, alertID, folderID string, body CompositeAlertWrite) error {
	body.AlertType = "composite"
	url := fmt.Sprintf("%s/api/v2/%s/alerts/%s?folder=%s", c.BaseURL, neturl.PathEscape(org), neturl.PathEscape(alertID), neturl.QueryEscape(folderID))
	if _, err := c.sendJSON(ctx, http.MethodPut, url, body); err != nil {
		return fmt.Errorf("failed to update composite alert %s: %w", body.Name, err)
	}
	return nil
}

// GetCompositeAlert reads a composite; it returns nil when the ID does not exist and an error when it names another alert type.
func (c *Client) GetCompositeAlert(ctx context.Context, org, alertID string) (*CompositeAlert, error) {
	url := fmt.Sprintf("%s/api/v2/%s/alerts/%s", c.BaseURL, neturl.PathEscape(org), neturl.PathEscape(alertID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	body, err := c.send(ctx, req)
	if IsNotFoundError(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read composite alert %s: %w", alertID, err)
	}
	var out CompositeAlert
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("failed to decode composite alert %s: %w", alertID, err)
	}
	if out.Name == "" {
		return nil, nil
	}
	if out.AlertType != "composite" {
		return nil, fmt.Errorf("alert %s is a %s alert, not a composite alert", alertID, out.AlertType)
	}
	return &out, nil
}

// CompositeErrorHint explains the server's machine-readable composite error codes; it returns "" for other errors.
func CompositeErrorHint(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "child_referenced"):
		return "a composite alert still uses this alert as a child; delete the composite or remove the child from its expression first"
	case strings.Contains(msg, "child_not_eligible"):
		return "real-time alerts cannot be composite children: they keep no scheduled state for a composite to read"
	case strings.Contains(msg, "child_is_composite"), strings.Contains(msg, "composite_too_deep"), strings.Contains(msg, "composite_cycle"):
		return "this server does not allow the composite nesting the expression asks for; name the other composite's children directly"
	case strings.Contains(msg, "child_not_accessible"):
		return "a child alert does not exist in this organization or the Config's account may not read it"
	case strings.Contains(msg, "composite_writes_disabled"):
		return "composite writes are disabled on this server (ZO_ALERT_COMPOSITE_WRITES_ENABLED=false)"
	case strings.Contains(msg, "composite_super_cluster_unsupported"):
		return "composite alerts are not available on super-cluster deployments"
	case strings.Contains(msg, "composite_graph_lock_unavailable"):
		return "another composite write for this organization was in flight; the next reconcile retries"
	}
	return ""
}

// sendJSON sends v as a JSON body and returns the response body.
func (c *Client) sendJSON(ctx context.Context, method, url string, v interface{}) ([]byte, error) {
	payload, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	return c.send(ctx, req)
}

type compositeTokenKind int

const (
	compositeTokIdent compositeTokenKind = iota
	compositeTokAnd
	compositeTokOr
	compositeTokNot
	compositeTokLParen
	compositeTokRParen
)

type compositeToken struct {
	kind compositeTokenKind
	text string
}

// compositeExpr is a parsed expression: an operand (ident), a binary && or ||, or a negation.
type compositeExpr struct {
	kind  compositeTokenKind
	ident string
	left  *compositeExpr
	right *compositeExpr
}

type compositeParser struct {
	tokens []compositeToken
	pos    int
}

func (p *compositeParser) peek() *compositeToken {
	if p.pos < len(p.tokens) {
		return &p.tokens[p.pos]
	}
	return nil
}

// parseBinary parses operands joined by op; && binds tighter than || because parseOr calls it with parseAnd.
func (p *compositeParser) parseBinary(op compositeTokenKind, next func() (*compositeExpr, error)) (*compositeExpr, error) {
	lhs, err := next()
	if err != nil {
		return nil, err
	}
	for t := p.peek(); t != nil && t.kind == op; t = p.peek() {
		p.pos++
		rhs, err := next()
		if err != nil {
			return nil, err
		}
		lhs = &compositeExpr{kind: op, left: lhs, right: rhs}
	}
	return lhs, nil
}

func (p *compositeParser) parseOr() (*compositeExpr, error) {
	return p.parseBinary(compositeTokOr, p.parseAnd)
}

func (p *compositeParser) parseAnd() (*compositeExpr, error) {
	return p.parseBinary(compositeTokAnd, p.parseUnary)
}

func (p *compositeParser) parseUnary() (*compositeExpr, error) {
	if t := p.peek(); t != nil && t.kind == compositeTokNot {
		p.pos++
		inner, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &compositeExpr{kind: compositeTokNot, left: inner}, nil
	}
	t := p.peek()
	if t == nil {
		return nil, fmt.Errorf("unexpected end of expression")
	}
	switch t.kind {
	case compositeTokIdent:
		p.pos++
		return &compositeExpr{kind: compositeTokIdent, ident: t.text}, nil
	case compositeTokLParen:
		p.pos++
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if next := p.peek(); next == nil || next.kind != compositeTokRParen {
			return nil, fmt.Errorf("unclosed (")
		}
		p.pos++
		return inner, nil
	default:
		return nil, fmt.Errorf("unexpected operator or ) in expression")
	}
}

func compositeTokenize(input string) ([]compositeToken, error) {
	if len(input) > CompositeMaxExpressionLen {
		return nil, fmt.Errorf("expression exceeds %d bytes", CompositeMaxExpressionLen)
	}
	runes := []rune(input)
	var out []compositeToken
	for i := 0; i < len(runes); {
		r := runes[i]
		switch {
		case unicode.IsSpace(r):
			i++
		case r == '(':
			out = append(out, compositeToken{kind: compositeTokLParen})
			i++
		case r == ')':
			out = append(out, compositeToken{kind: compositeTokRParen})
			i++
		case r == '!':
			out = append(out, compositeToken{kind: compositeTokNot})
			i++
		case r == '&' || r == '|':
			if i+1 >= len(runes) || runes[i+1] != r {
				return nil, fmt.Errorf("expected %c%c", r, r)
			}
			kind := compositeTokAnd
			if r == '|' {
				kind = compositeTokOr
			}
			out = append(out, compositeToken{kind: kind})
			i += 2
		case r == '{':
			end := i + 1
			for end < len(runes) && runes[end] != '}' {
				end++
			}
			if end == len(runes) {
				return nil, fmt.Errorf("unclosed {")
			}
			ident := strings.TrimSpace(string(runes[i+1 : end]))
			if ident == "" || strings.ContainsRune(ident, '{') {
				return nil, fmt.Errorf("operands must be brace-wrapped names such as {errors}")
			}
			out = append(out, compositeToken{kind: compositeTokIdent, text: ident})
			i = end + 1
		default:
			return nil, fmt.Errorf("unexpected character %q; use {name}, &&, ||, ! and parentheses", r)
		}
	}
	return out, nil
}

func parseCompositeExpression(input string) (*compositeExpr, error) {
	tokens, err := compositeTokenize(input)
	if err != nil {
		return nil, err
	}
	if len(tokens) == 0 {
		return nil, fmt.Errorf("empty expression")
	}
	p := &compositeParser{tokens: tokens}
	expr, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.pos != len(p.tokens) {
		return nil, fmt.Errorf("unexpected tokens after the expression")
	}
	return expr, nil
}

// render prints the fully parenthesized form the server stores, with each operand mapped through name.
func (e *compositeExpr) render(name func(string) string) string {
	switch e.kind {
	case compositeTokIdent:
		return "{" + name(e.ident) + "}"
	case compositeTokAnd:
		return "(" + e.left.render(name) + " && " + e.right.render(name) + ")"
	case compositeTokOr:
		return "(" + e.left.render(name) + " || " + e.right.render(name) + ")"
	default:
		return "(!" + e.left.render(name) + ")"
	}
}

func (e *compositeExpr) operands(out *[]string) {
	if e.kind == compositeTokIdent {
		*out = append(*out, e.ident)
		return
	}
	e.left.operands(out)
	if e.right != nil {
		e.right.operands(out)
	}
}

// CompositeOperands returns an expression's operands in order, refusing repeats and child counts the server refuses.
func CompositeOperands(expression string) ([]string, error) {
	expr, err := parseCompositeExpression(expression)
	if err != nil {
		return nil, err
	}
	var ops []string
	expr.operands(&ops)
	seen := map[string]bool{}
	for _, op := range ops {
		if seen[op] {
			return nil, fmt.Errorf("{%s} is used more than once; the server refuses a repeated child", op)
		}
		seen[op] = true
	}
	if len(ops) < CompositeMinChildren || len(ops) > CompositeMaxChildren {
		return nil, fmt.Errorf("a composite needs %d to %d distinct children, the expression has %d", CompositeMinChildren, CompositeMaxChildren, len(ops))
	}
	return ops, nil
}

// ResolveCompositeExpression rewrites an expression over child keys into the server's canonical form over alert IDs.
func ResolveCompositeExpression(expression string, ids map[string]string) (string, error) {
	expr, err := parseCompositeExpression(expression)
	if err != nil {
		return "", err
	}
	var missing []string
	out := expr.render(func(key string) string {
		id, ok := ids[key]
		if !ok {
			missing = append(missing, key)
		}
		return id
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("the expression uses {%s}, which is not a child", strings.Join(missing, "}, {"))
	}
	return out, nil
}

// CanonicalCompositeExpression is the server's fully parenthesized form of an expression over alert IDs.
func CanonicalCompositeExpression(expression string) (string, error) {
	expr, err := parseCompositeExpression(expression)
	if err != nil {
		return "", err
	}
	return expr.render(func(id string) string { return id }), nil
}
