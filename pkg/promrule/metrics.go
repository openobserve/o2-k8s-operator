package promrule

import "strings"

// promqlKeywords are identifiers that can appear where a metric name could, but are not one.
var promqlKeywords = map[string]bool{
	"and": true, "or": true, "unless": true, "bool": true, "offset": true,
	"by": true, "without": true, "on": true, "ignoring": true,
	"group_left": true, "group_right": true, "atan2": true,
	"inf": true, "nan": true, "start": true, "end": true,
	"sum": true, "min": true, "max": true, "avg": true, "group": true,
	"stddev": true, "stdvar": true, "count": true, "count_values": true,
	"bottomk": true, "topk": true, "quantile": true, "limitk": true, "limit_ratio": true,
}

// groupingKeywords take a parenthesised list of label names, not an expression.
var groupingKeywords = map[string]bool{
	"by": true, "without": true, "on": true, "ignoring": true,
	"group_left": true, "group_right": true,
}

// MetricCandidates returns the metric names an expression selects, in order of
// appearance, without duplicates. It is a lexer, not a parser: it only needs to
// find selectors well enough to anchor an alert on an existing stream.
func MetricCandidates(expr string) []string {
	l := lexer{src: expr}
	var out []string
	seen := map[string]bool{}
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	for {
		tok, ok := l.next()
		if !ok {
			return out
		}
		switch tok.kind {
		case tokIdent:
			if l.handleIdent(tok.text) {
				add(tok.text)
			}
		case tokLBrace:
			add(l.selectorName())
		}
	}
}

type tokenKind int

const (
	tokIdent tokenKind = iota
	tokLBrace
	tokOther
)

type token struct {
	kind tokenKind
	text string
}

type lexer struct {
	src string
	pos int
}

func (l *lexer) next() (token, bool) {
	l.skipSpace()
	if l.pos >= len(l.src) {
		return token{}, false
	}
	c := l.src[l.pos]
	switch {
	case c == '"' || c == '\'' || c == '`':
		l.skipString(c)
		return token{kind: tokOther}, true
	case c == '#':
		for l.pos < len(l.src) && l.src[l.pos] != '\n' {
			l.pos++
		}
		return token{kind: tokOther}, true
	case c == '[':
		l.skipUntil(']')
		return token{kind: tokOther}, true
	case c == '{':
		l.pos++
		return token{kind: tokLBrace}, true
	case isIdentStart(c):
		start := l.pos
		for l.pos < len(l.src) && isIdentChar(l.src[l.pos]) {
			l.pos++
		}
		return token{kind: tokIdent, text: l.src[start:l.pos]}, true
	case isDigit(c):
		for l.pos < len(l.src) && (isIdentChar(l.src[l.pos]) || l.src[l.pos] == '.') {
			l.pos++
		}
		return token{kind: tokOther}, true
	default:
		l.pos++
		return token{kind: tokOther}, true
	}
}

// handleIdent reports whether ident is a metric name, consuming any trailing
// label matchers or grouping list so they are not mistaken for metrics.
func (l *lexer) handleIdent(ident string) bool {
	lower := strings.ToLower(ident)
	if groupingKeywords[lower] {
		l.skipSpace()
		if l.peek() == '(' {
			l.skipUntil(')')
		}
		return false
	}
	if promqlKeywords[lower] {
		return false
	}
	l.skipSpace()
	switch l.peek() {
	case '(':
		return false
	case '{':
		l.pos++
		l.skipMatchers()
	}
	return true
}

// selectorName handles a selector with no leading metric name, e.g. {__name__="up"}.
func (l *lexer) selectorName() string {
	start := l.pos
	l.skipMatchers()
	body := l.src[start:l.pos]
	idx := strings.Index(body, "__name__")
	if idx < 0 {
		return ""
	}
	rest := strings.TrimSpace(body[idx+len("__name__"):])
	if !strings.HasPrefix(rest, "=") || strings.HasPrefix(rest, "=~") {
		return ""
	}
	rest = strings.TrimSpace(rest[1:])
	if rest == "" || (rest[0] != '"' && rest[0] != '\'') {
		return ""
	}
	q := rest[0]
	end := strings.IndexByte(rest[1:], q)
	if end < 0 {
		return ""
	}
	return rest[1 : end+1]
}

// skipMatchers advances past the closing brace of a label matcher block, honouring quoted strings.
func (l *lexer) skipMatchers() {
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch c {
		case '"', '\'', '`':
			l.skipString(c)
		case '}':
			l.pos++
			return
		default:
			l.pos++
		}
	}
}

func (l *lexer) skipString(q byte) {
	l.pos++
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if c == '\\' && q != '`' {
			l.pos += 2
			continue
		}
		l.pos++
		if c == q {
			return
		}
	}
}

func (l *lexer) skipUntil(close byte) {
	for l.pos < len(l.src) && l.src[l.pos] != close {
		l.pos++
	}
	if l.pos < len(l.src) {
		l.pos++
	}
}

func (l *lexer) skipSpace() {
	for l.pos < len(l.src) && (l.src[l.pos] == ' ' || l.src[l.pos] == '\t' || l.src[l.pos] == '\n' || l.src[l.pos] == '\r') {
		l.pos++
	}
}

func (l *lexer) peek() byte {
	if l.pos < len(l.src) {
		return l.src[l.pos]
	}
	return 0
}

func isIdentStart(c byte) bool {
	return c == '_' || c == ':' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdentChar(c byte) bool {
	return isIdentStart(c) || isDigit(c)
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}
